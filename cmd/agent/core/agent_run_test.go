// Copyright 2026 Woodpecker Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

//go:build test

package core

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"
	"google.golang.org/grpc"

	"go.woodpecker-ci.org/woodpecker/v3/pipeline/backend/dummy"
	"go.woodpecker-ci.org/woodpecker/v3/pipeline/backend/types"
	"go.woodpecker-ci.org/woodpecker/v3/rpc/proto"
)

// oneWorkflowServer hands out a single workflow and counts the log lines it got before it was done.
type oneWorkflowServer struct {
	proto.UnimplementedWoodpeckerServer
	proto.UnimplementedWoodpeckerAuthServer

	payload     []byte
	handedOut   atomic.Bool
	lines       atomic.Int64
	linesAtDone atomic.Int64
}

func (s *oneWorkflowServer) Auth(context.Context, *proto.AuthRequest) (*proto.AuthResponse, error) {
	return &proto.AuthResponse{Status: "ok", AgentId: 1, AccessToken: "token"}, nil
}

func (s *oneWorkflowServer) Version(context.Context, *proto.Empty) (*proto.VersionResponse, error) {
	return &proto.VersionResponse{GrpcVersion: proto.Version}, nil
}

func (s *oneWorkflowServer) RegisterAgent(context.Context, *proto.RegisterAgentRequest) (*proto.RegisterAgentResponse, error) {
	return &proto.RegisterAgentResponse{AgentId: 1}, nil
}

func (s *oneWorkflowServer) UnregisterAgent(context.Context, *proto.Empty) (*proto.Empty, error) {
	return new(proto.Empty), nil
}

func (s *oneWorkflowServer) ReportHealth(context.Context, *proto.ReportHealthRequest) (*proto.Empty, error) {
	return new(proto.Empty), nil
}

func (s *oneWorkflowServer) Next(ctx context.Context, _ *proto.NextRequest) (*proto.NextResponse, error) {
	if s.handedOut.Swap(true) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return &proto.NextResponse{Workflow: &proto.Workflow{Id: "1", Payload: s.payload}}, nil
}

func (s *oneWorkflowServer) Init(context.Context, *proto.InitRequest) (*proto.Empty, error) {
	return new(proto.Empty), nil
}

func (s *oneWorkflowServer) Wait(ctx context.Context, _ *proto.WaitRequest) (*proto.WaitResponse, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func (s *oneWorkflowServer) Update(context.Context, *proto.UpdateRequest) (*proto.Empty, error) {
	return new(proto.Empty), nil
}

func (s *oneWorkflowServer) Log(_ context.Context, req *proto.LogRequest) (*proto.Empty, error) {
	s.lines.Add(int64(len(req.GetLogEntries())))
	return new(proto.Empty), nil
}

func (s *oneWorkflowServer) Done(context.Context, *proto.DoneRequest) (*proto.Empty, error) {
	s.linesAtDone.Store(s.lines.Load())
	return new(proto.Empty), nil
}

// tailBackend is the dummy backend with a custom step output.
type tailBackend struct {
	types.Backend
	tail func(ctx context.Context) io.Reader
}

func (b *tailBackend) TailStep(ctx context.Context, _ *types.Step, _ string) (io.ReadCloser, error) {
	return io.NopCloser(b.tail(ctx)), nil
}

func TestRunSendsAllLogsBeforeExit(t *testing.T) {
	const lines = 500 // more than the log entry buffer holds
	output := strings.Repeat("line\n", lines)

	runAgent := func(ctx context.Context, t *testing.T, tail func(ctx context.Context) io.Reader, args ...string) *oneWorkflowServer {
		t.Helper()

		payload, err := json.Marshal(&types.Config{Stages: []*types.Stage{{Steps: []*types.Step{{
			UUID: "step", Name: "step", Type: types.StepTypeCommands, OnSuccess: true, Environment: map[string]string{"CI_REPO": "owner/repo"},
		}}}}})
		require.NoError(t, err)
		server := &oneWorkflowServer{payload: payload}

		listener, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		grpcServer := grpc.NewServer()
		proto.RegisterWoodpeckerServer(grpcServer, server)
		proto.RegisterWoodpeckerAuthServer(grpcServer, server)
		go func() { _ = grpcServer.Serve(listener) }()
		t.Cleanup(grpcServer.Stop)

		backends := []types.Backend{&tailBackend{Backend: dummy.New(), tail: tail}}
		app := GenApp(backends)
		app.Action = func(ctx context.Context, c *cli.Command) error { return run(ctx, c, backends) }
		args = append([]string{
			"woodpecker-agent", "--server", listener.Addr().String(), "--backend-engine", "dummy",
			"--healthcheck=false", "--agent-config", "",
		}, args...)

		exited := make(chan error, 1)
		go func() { exited <- app.Run(ctx, args) }()
		select {
		case err := <-exited:
			require.NoError(t, err)
		case <-time.After(20 * time.Second):
			t.Fatal("agent did not exit")
		}
		return server
	}

	t.Run("single workflow", func(t *testing.T) {
		server := runAgent(t.Context(), t, func(context.Context) io.Reader {
			return strings.NewReader(output)
		}, "--single-workflow")
		assert.EqualValues(t, lines, server.linesAtDone.Load())
	})

	t.Run("step still prints after the shutdown signal", func(t *testing.T) {
		ctx, shutdown := context.WithCancelCause(t.Context())
		server := runAgent(ctx, t, func(stepCtx context.Context) io.Reader {
			shutdown(nil)
			<-stepCtx.Done()
			time.Sleep(100 * time.Millisecond) // let everything that reacts to the shutdown finish first
			return strings.NewReader(output)
		})
		assert.EqualValues(t, lines, server.linesAtDone.Load())
	})
}
