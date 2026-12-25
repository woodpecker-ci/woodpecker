// Copyright 2023 Woodpecker Authors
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
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"
	"google.golang.org/grpc"

	agent_rpc "go.woodpecker-ci.org/woodpecker/v3/agent/rpc"
	"go.woodpecker-ci.org/woodpecker/v3/pipeline/backend/dummy"
	"go.woodpecker-ci.org/woodpecker/v3/pipeline/backend/local"
	"go.woodpecker-ci.org/woodpecker/v3/pipeline/backend/types"
	"go.woodpecker-ci.org/woodpecker/v3/rpc/proto"
)

func TestStringSliceAddToMap(t *testing.T) {
	tests := []struct {
		name     string
		sl       []string
		m        map[string]string
		expected map[string]string
		err      bool
	}{
		{
			name: "add values to map",
			sl:   []string{"foo=bar", "baz=qux=nux"},
			m:    make(map[string]string),
			expected: map[string]string{
				"foo": "bar",
				"baz": "qux=nux",
			},
			err: false,
		},
		{
			name:     "empty slice",
			sl:       []string{},
			m:        make(map[string]string),
			expected: make(map[string]string),
			err:      false,
		},
		{
			name:     "missing value",
			sl:       []string{"foo", "baz=qux"},
			m:        make(map[string]string),
			expected: make(map[string]string),
			err:      true,
		},
		{
			name:     "empty string in slice",
			sl:       []string{"foo=bar", "", "baz=qux"},
			m:        make(map[string]string),
			expected: map[string]string{"foo": "bar", "baz": "qux"},
			err:      false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := stringSliceAddToMap(tt.sl, tt.m)

			if tt.err {
				assert.Error(t, err)
			} else {
				assert.EqualValues(t, tt.expected, tt.m)
			}
		})
	}
}

func TestGrpcDialConfigUsesRegisteredKeepaliveFlags(t *testing.T) {
	t.Setenv("WOODPECKER_KEEPALIVE_TIME", "10m")
	t.Setenv("WOODPECKER_KEEPALIVE_TIMEOUT", "30s")

	app := GenApp(nil)
	var dialConfig agent_rpc.DialConfig
	app.Action = func(_ context.Context, c *cli.Command) error {
		dialConfig = grpcDialConfig(c, AgentConfig{}, false)
		return nil
	}
	assert.NoError(t, app.Run(t.Context(), []string{"woodpecker-agent"}))

	assert.Equal(t, 10*time.Minute, dialConfig.KeepaliveTime)
	assert.Equal(t, 30*time.Second, dialConfig.KeepaliveTimeout)
}

func TestAgentSecretNotInEnvironment(t *testing.T) {
	if _, err := exec.LookPath("env"); err != nil {
		t.Skip("env binary not found")
	}
	t.Setenv("WOODPECKER_AGENT_SECRET", "agent-secret-value")

	app := GenApp(nil)
	var token string
	app.Action = func(_ context.Context, c *cli.Command) error {
		token = c.String("grpc-token")
		return nil
	}
	require.NoError(t, app.Run(t.Context(), []string{"woodpecker-agent"}))

	assert.Equal(t, "agent-secret-value", token)
	_, found := os.LookupEnv("WOODPECKER_AGENT_SECRET")
	assert.False(t, found, "WOODPECKER_AGENT_SECRET still in agent environment")

	// a local backend step must not inherit the secret from the agent
	backend := local.New()
	step := &types.Step{UUID: "env", Name: "env", Type: types.StepTypePlugin, Image: "env"}
	require.NoError(t, backend.SetupWorkflow(t.Context(), &types.Config{}, "task"))
	defer func() { assert.NoError(t, backend.DestroyWorkflow(t.Context(), &types.Config{}, "task")) }()
	require.NoError(t, backend.StartStep(t.Context(), step, "task"))
	output, err := backend.TailStep(t.Context(), step, "task")
	require.NoError(t, err)
	stepEnv, err := io.ReadAll(output)
	require.NoError(t, err)
	_, err = backend.WaitStep(t.Context(), step, "task")
	require.NoError(t, err)

	assert.False(t, strings.Contains(string(stepEnv), "WOODPECKER_AGENT_SECRET="), "local step inherited WOODPECKER_AGENT_SECRET")
}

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
