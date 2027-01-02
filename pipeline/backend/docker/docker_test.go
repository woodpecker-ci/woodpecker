// Copyright 2026 Woodpecker Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package docker

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"

	backend_types "go.woodpecker-ci.org/woodpecker/v3/pipeline/backend/types"
	"go.woodpecker-ci.org/woodpecker/v3/shared/httputil"
)

type testCert struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

// newTestCert creates a certificate signed by parent, or a self-signed CA if parent is nil.
func newTestCert(t *testing.T, tmpl *x509.Certificate, parent *testCert) *testCert {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	tmpl.SerialNumber = big.NewInt(time.Now().UnixNano())
	tmpl.NotBefore = time.Now().Add(-time.Minute)
	tmpl.NotAfter = time.Now().Add(time.Hour)
	signer, signerKey := tmpl, key
	if parent == nil {
		tmpl.IsCA = true
		tmpl.BasicConstraintsValid = true
		tmpl.KeyUsage = x509.KeyUsageCertSign
	} else {
		signer, signerKey = parent.cert, parent.key
	}

	der, err := x509.CreateCertificate(rand.Reader, tmpl, signer, &key.PublicKey, signerKey)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	return &testCert{cert: cert, key: key}
}

func (c *testCert) tlsCertificate() tls.Certificate {
	return tls.Certificate{Certificate: [][]byte{c.cert.Raw}, PrivateKey: c.key}
}

// writeTestCerts writes ca.pem, cert.pem and key.pem for a client certificate signed by ca into a new dir.
func writeTestCerts(t *testing.T, ca *testCert) string {
	t.Helper()

	clientCert := newTestCert(t, &x509.Certificate{
		Subject:     pkix.Name{CommonName: "woodpecker-agent"},
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}, ca)
	keyDER, err := x509.MarshalECPrivateKey(clientCert.key)
	require.NoError(t, err)

	dir := t.TempDir()
	write := func(name, typ string, der []byte) {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), pem.EncodeToMemory(&pem.Block{Type: typ, Bytes: der}), 0o600))
	}
	write("ca.pem", "CERTIFICATE", ca.cert.Raw)
	write("cert.pem", "CERTIFICATE", clientCert.cert.Raw)
	write("key.pem", "EC PRIVATE KEY", keyDER)
	return dir
}

// fakeDaemon answers the requests docker.Load sends and records what it received.
type fakeDaemon struct {
	mu          sync.Mutex
	userAgents  []string
	clientCerts []string
}

func (d *fakeDaemon) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	d.userAgents = append(d.userAgents, r.UserAgent())
	if r.TLS != nil && len(r.TLS.PeerCertificates) > 0 {
		d.clientCerts = append(d.clientCerts, r.TLS.PeerCertificates[0].Subject.CommonName)
	}
	d.mu.Unlock()

	w.Header().Set("Api-Version", "1.51")
	if strings.HasSuffix(r.URL.Path, "/info") {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"OSType":"linux","Architecture":"x86_64"}`))
		return
	}
	_, _ = w.Write([]byte("OK"))
}

// newTLSDaemon starts a fake daemon that requires a client certificate signed by clientCA
// and presents a server certificate signed by serverCA.
func newTLSDaemon(t *testing.T, serverCA, clientCA *testCert) (*fakeDaemon, string) {
	t.Helper()

	serverCert := newTestCert(t, &x509.Certificate{
		Subject:     pkix.Name{CommonName: "docker"},
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}, serverCA)
	clientCAs := x509.NewCertPool()
	clientCAs.AddCert(clientCA.cert)

	daemon := &fakeDaemon{}
	srv := httptest.NewUnstartedServer(daemon)
	srv.TLS = &tls.Config{
		Certificates: []tls.Certificate{serverCert.tlsCertificate()},
		ClientAuth:   tls.RequireAndVerifyClientCert,
		ClientCAs:    clientCAs,
	}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return daemon, "tcp://" + srv.Listener.Addr().String()
}

// load runs docker.Load with the given agent arguments.
func load(t *testing.T, args ...string) (*backend_types.BackendInfo, error) {
	t.Helper()

	// the flags also read the docker environment variables, which must not leak into the test
	for _, env := range []string{"DOCKER_HOST", "DOCKER_CERT_PATH", "DOCKER_TLS_VERIFY", "DOCKER_API_VERSION"} {
		t.Setenv(env, "")
		require.NoError(t, os.Unsetenv(env))
	}

	var info *backend_types.BackendInfo
	cmd := &cli.Command{
		Flags: Flags,
		Action: func(ctx context.Context, c *cli.Command) error {
			var err error
			info, err = New().Load(context.WithValue(ctx, backend_types.CliCommand, c))
			return err
		},
	}
	err := cmd.Run(t.Context(), append([]string{"agent"}, args...))
	return info, err
}

func TestHTTPClientOfOptsWithHost(t *testing.T) {
	ca := newTestCert(t, &x509.Certificate{Subject: pkix.Name{CommonName: "ca"}}, nil)

	httpClient, err := httpClientOfOpts(writeTestCerts(t, ca), true)
	require.NoError(t, err)
	require.NotNil(t, httpClient)

	// client.WithHost has to configure the transport of the TLS client for the given host.
	_, err = client.New(client.WithHTTPClient(httpClient), client.WithHost("tcp://127.0.0.1:2376"))
	assert.NoError(t, err)
}

func TestLoad(t *testing.T) {
	userAgent := httputil.UserAgent("backend-docker")

	t.Run("tls with custom host", func(t *testing.T) {
		ca := newTestCert(t, &x509.Certificate{Subject: pkix.Name{CommonName: "ca"}}, nil)
		daemon, host := newTLSDaemon(t, ca, ca)

		info, err := load(t, "--backend-docker-host="+host, "--backend-docker-cert="+writeTestCerts(t, ca), "--backend-docker-tls-verify=true")
		require.NoError(t, err)
		assert.Equal(t, "linux/amd64", info.Platform)

		require.NotEmpty(t, daemon.userAgents)
		for _, ua := range daemon.userAgents {
			assert.Equal(t, userAgent, ua)
		}
		require.Len(t, daemon.clientCerts, len(daemon.userAgents), "every request has to present the client certificate")
		for _, cn := range daemon.clientCerts {
			assert.Equal(t, "woodpecker-agent", cn)
		}
	})

	t.Run("tls verify rejects unknown server certificate", func(t *testing.T) {
		ca := newTestCert(t, &x509.Certificate{Subject: pkix.Name{CommonName: "ca"}}, nil)
		otherCA := newTestCert(t, &x509.Certificate{Subject: pkix.Name{CommonName: "other-ca"}}, nil)
		daemon, host := newTLSDaemon(t, otherCA, ca)

		_, err := load(t, "--backend-docker-host="+host, "--backend-docker-cert="+writeTestCerts(t, ca), "--backend-docker-tls-verify=true")
		assert.ErrorContains(t, err, "certificate signed by unknown authority")
		assert.Empty(t, daemon.userAgents)
	})

	t.Run("tls without verify accepts unknown server certificate", func(t *testing.T) {
		ca := newTestCert(t, &x509.Certificate{Subject: pkix.Name{CommonName: "ca"}}, nil)
		otherCA := newTestCert(t, &x509.Certificate{Subject: pkix.Name{CommonName: "other-ca"}}, nil)
		daemon, host := newTLSDaemon(t, otherCA, ca)

		_, err := load(t, "--backend-docker-host="+host, "--backend-docker-cert="+writeTestCerts(t, ca), "--backend-docker-tls-verify=false")
		require.NoError(t, err)
		assert.NotEmpty(t, daemon.clientCerts)
	})

	t.Run("unusable certificates do not fall back to plain connection", func(t *testing.T) {
		daemon := &fakeDaemon{}
		srv := httptest.NewServer(daemon)
		t.Cleanup(srv.Close)

		_, err := load(t, "--backend-docker-host=tcp://"+srv.Listener.Addr().String(), "--backend-docker-cert="+t.TempDir())
		assert.ErrorContains(t, err, "ca.pem")
		assert.Empty(t, daemon.userAgents)
	})

	t.Run("plain custom host", func(t *testing.T) {
		daemon := &fakeDaemon{}
		srv := httptest.NewServer(daemon)
		t.Cleanup(srv.Close)

		info, err := load(t, "--backend-docker-host=tcp://"+srv.Listener.Addr().String())
		require.NoError(t, err)
		assert.Equal(t, "linux/amd64", info.Platform)

		require.NotEmpty(t, daemon.userAgents)
		for _, ua := range daemon.userAgents {
			assert.Equal(t, userAgent, ua)
		}
	})
}

// fakeContainerAPI is an in-memory stand-in for the container calls used by
// StartStep/WaitStep/DestroyStep. It needs no Docker daemon.
type fakeContainerAPI struct {
	client.APIClient // unused methods panic on purpose

	removed   bool
	exitCode  int
	oomKilled bool
	inspects  int

	// waitGate, when non-nil, makes ContainerWait block until it is closed, so a
	// test can run DestroyStep concurrently with a WaitStep still in flight.
	waitGate <-chan struct{}
}

func (f *fakeContainerAPI) notFound() error {
	// Podman's lowercase wording, which the string checks do not match.
	return errdefs.ErrNotFound.WithMessage(`no container with name or ID "postgres" found: no such container`)
}

func (f *fakeContainerAPI) ContainerCreate(context.Context, client.ContainerCreateOptions) (client.ContainerCreateResult, error) {
	return client.ContainerCreateResult{}, nil
}

func (f *fakeContainerAPI) ContainerStart(context.Context, string, client.ContainerStartOptions) (client.ContainerStartResult, error) {
	return client.ContainerStartResult{}, nil
}

func (f *fakeContainerAPI) ContainerStop(context.Context, string, client.ContainerStopOptions) (client.ContainerStopResult, error) {
	if f.removed {
		return client.ContainerStopResult{}, f.notFound()
	}
	return client.ContainerStopResult{}, nil
}

func (f *fakeContainerAPI) ContainerKill(context.Context, string, client.ContainerKillOptions) (client.ContainerKillResult, error) {
	if f.removed {
		return client.ContainerKillResult{}, f.notFound()
	}
	return client.ContainerKillResult{}, errors.New("is not running")
}

func (f *fakeContainerAPI) ContainerRemove(context.Context, string, client.ContainerRemoveOptions) (client.ContainerRemoveResult, error) {
	if f.removed {
		return client.ContainerRemoveResult{}, f.notFound()
	}
	f.removed = true
	return client.ContainerRemoveResult{}, nil
}

func (f *fakeContainerAPI) ContainerInspect(context.Context, string, client.ContainerInspectOptions) (client.ContainerInspectResult, error) {
	f.inspects++
	if f.removed {
		return client.ContainerInspectResult{}, f.notFound()
	}
	return client.ContainerInspectResult{Container: container.InspectResponse{
		State: &container.State{ExitCode: f.exitCode, OOMKilled: f.oomKilled},
	}}, nil
}

func (f *fakeContainerAPI) ContainerWait(ctx context.Context, _ string, _ client.ContainerWaitOptions) client.ContainerWaitResult {
	resultC := make(chan container.WaitResponse, 1)
	errC := make(chan error, 1)
	if f.waitGate != nil {
		select {
		case <-f.waitGate:
		case <-ctx.Done():
			errC <- ctx.Err()
			return client.ContainerWaitResult{Result: resultC, Error: errC}
		}
	}
	if f.removed {
		errC <- f.notFound()
	} else {
		resultC <- container.WaitResponse{StatusCode: int64(f.exitCode)}
	}
	return client.ContainerWaitResult{Result: resultC, Error: errC}
}

type waitOutcome struct {
	resp container.WaitResponse
	err  error
}

type fakeAPIClient struct {
	client.APIClient
	waitOutcomes []waitOutcome
	waitCalls    int
	inspect      client.ContainerInspectResult
	inspectErr   error
}

func (f *fakeAPIClient) ContainerWait(_ context.Context, _ string, _ client.ContainerWaitOptions) client.ContainerWaitResult {
	i := f.waitCalls
	f.waitCalls++

	resultC := make(chan container.WaitResponse, 1)
	errC := make(chan error, 1)
	if f.waitOutcomes[i].err != nil {
		errC <- f.waitOutcomes[i].err
	} else {
		resultC <- f.waitOutcomes[i].resp
	}
	return client.ContainerWaitResult{Result: resultC, Error: errC}
}

func newWaitTestStep() *backend_types.Step {
	return &backend_types.Step{Name: "postgres", UUID: "uuid-1", Type: backend_types.StepTypeService, Detached: true}
}

// A detached service is stopped and removed by the workflow teardown before its
// background goroutine calls WaitStep. It must still be reported as exited.
func TestWaitStepAfterDestroyStep(t *testing.T) {
	ctx := t.Context()
	step := newWaitTestStep()
	api := &fakeContainerAPI{}
	e := &docker{client: api}

	require.NoError(t, e.StartStep(ctx, step, "task"))
	require.NoError(t, e.DestroyStep(ctx, step, "task"))
	require.True(t, api.removed)

	state, err := e.WaitStep(ctx, step, "task")
	require.NoError(t, err)
	assert.True(t, state.Exited)
	assert.Equal(t, 0, state.ExitCode)

	// nothing is kept once WaitStep has returned
	assert.Empty(t, e.stepStates)
}

// completeStep destroys a step again after WaitStep returned. The container is
// already gone, and the engine answers with a not-found error, which must be
// ignored.
func TestDestroyStepTwiceAroundWaitStep(t *testing.T) {
	ctx := t.Context()
	step := newWaitTestStep()
	api := &fakeContainerAPI{}
	e := &docker{client: api}

	require.NoError(t, e.StartStep(ctx, step, "task"))
	require.NoError(t, e.DestroyStep(ctx, step, "task"))

	state, err := e.WaitStep(ctx, step, "task")
	require.NoError(t, err)
	assert.True(t, state.Exited)

	require.NoError(t, e.DestroyStep(ctx, step, "task"))
}

func TestWaitStepAfterDestroyStepKeepsExitCode(t *testing.T) {
	ctx := t.Context()
	step := newWaitTestStep()
	api := &fakeContainerAPI{exitCode: 3}
	e := &docker{client: api}

	require.NoError(t, e.StartStep(ctx, step, "task"))
	require.NoError(t, e.DestroyStep(ctx, step, "task"))

	state, err := e.WaitStep(ctx, step, "task")
	require.NoError(t, err)
	assert.Equal(t, 3, state.ExitCode)
}

// A step that was waited on before it is destroyed (the normal case) must not
// cost an extra inspect call or leave anything behind.
func TestDestroyStepAfterWaitStepRecordsNothing(t *testing.T) {
	ctx := t.Context()
	step := newWaitTestStep()
	api := &fakeContainerAPI{}
	e := &docker{client: api}

	require.NoError(t, e.StartStep(ctx, step, "task"))
	_, err := e.WaitStep(ctx, step, "task")
	require.NoError(t, err)
	inspectsAfterWait := api.inspects

	require.NoError(t, e.DestroyStep(ctx, step, "task"))
	assert.Equal(t, inspectsAfterWait, api.inspects)
	assert.Empty(t, e.stepStates)
}

// A container that disappeared without DestroyStep recording it is still an error.
func TestWaitStepNotFoundWithoutRecordedState(t *testing.T) {
	step := newWaitTestStep()
	e := &docker{client: &fakeContainerAPI{removed: true}}

	_, err := e.WaitStep(t.Context(), step, "task")
	require.Error(t, err)
	assert.True(t, errdefs.IsNotFound(err))
}

// An OOM-killed detached step torn down before WaitStep must still report
// OOMKilled through the state DestroyStep recorded.
func TestWaitStepAfterDestroyStepKeepsOOMKilled(t *testing.T) {
	ctx := t.Context()
	step := newWaitTestStep()
	api := &fakeContainerAPI{oomKilled: true}
	e := &docker{client: api}

	require.NoError(t, e.StartStep(ctx, step, "task"))
	require.NoError(t, e.DestroyStep(ctx, step, "task"))

	state, err := e.WaitStep(ctx, step, "task")
	require.NoError(t, err)
	assert.True(t, state.OOMKilled)
}

// A WaitStep whose ContainerWait is still in flight when DestroyStep removes the
// container (the actual race for a detached step) must still report the state
// DestroyStep recorded instead of failing with "no such container".
func TestWaitStepConcurrentWithDestroyStep(t *testing.T) {
	ctx := t.Context()
	step := newWaitTestStep()
	gate := make(chan struct{})
	api := &fakeContainerAPI{waitGate: gate}
	e := &docker{client: api}

	require.NoError(t, e.StartStep(ctx, step, "task"))

	stateC := make(chan *backend_types.State, 1)
	errC := make(chan error, 1)
	go func() {
		state, err := e.WaitStep(ctx, step, "task")
		if err != nil {
			errC <- err
			return
		}
		stateC <- state
	}()

	// DestroyStep removes the container while WaitStep is blocked in ContainerWait.
	require.NoError(t, e.DestroyStep(ctx, step, "task"))
	close(gate)

	select {
	case state := <-stateC:
		assert.True(t, state.Exited)
		assert.Equal(t, 0, state.ExitCode)
	case err := <-errC:
		t.Fatalf("WaitStep returned unexpected error: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("WaitStep did not return after the container was destroyed")
	}

	assert.Empty(t, e.stepStates)
}

func TestStateFromInspect(t *testing.T) {
	tests := []struct {
		name      string
		info      client.ContainerInspectResult
		exitCode  int
		oomKilled bool
	}{
		{
			name:     "normal exit",
			info:     client.ContainerInspectResult{Container: container.InspectResponse{State: &container.State{ExitCode: 3}}},
			exitCode: 3,
		},
		{
			name:     "windows sentinel maps to -1",
			info:     client.ContainerInspectResult{Container: container.InspectResponse{State: &container.State{ExitCode: math.MaxUint32}}},
			exitCode: -1,
		},
		{
			name:      "oom killed",
			info:      client.ContainerInspectResult{Container: container.InspectResponse{State: &container.State{OOMKilled: true}}},
			oomKilled: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			state := stateFromInspect(tt.info)
			assert.True(t, state.Exited)
			assert.Equal(t, tt.exitCode, state.ExitCode)
			assert.Equal(t, tt.oomKilled, state.OOMKilled)
		})
	}
}

func (f *fakeAPIClient) ContainerInspect(_ context.Context, _ string, _ client.ContainerInspectOptions) (client.ContainerInspectResult, error) {
	return f.inspect, f.inspectErr
}

func TestWaitStepRetriesTransientError(t *testing.T) {
	fake := &fakeAPIClient{
		waitOutcomes: []waitOutcome{
			{err: errors.New("error during connect: backoff: maximum elapsed time exceeded (last error: rpc error: code = Unavailable desc = unavailable)")},
			{err: errors.New("error during connect: connection refused")},
			{resp: container.WaitResponse{StatusCode: 0}},
		},
		inspect: client.ContainerInspectResult{
			Container: container.InspectResponse{State: &container.State{ExitCode: 0}},
		},
	}
	d := &docker{client: fake}
	step := &backend_types.Step{UUID: "test"}

	state, err := d.WaitStep(t.Context(), step, "task")

	require.NoError(t, err)
	require.NotNil(t, state)
	assert.True(t, state.Exited)
	assert.Equal(t, 0, state.ExitCode)
	assert.Equal(t, 3, fake.waitCalls)
}

func TestWaitStepNoRetryOnContainerError(t *testing.T) {
	fake := &fakeAPIClient{
		waitOutcomes: []waitOutcome{
			{resp: container.WaitResponse{Error: &container.WaitExitError{Message: "exit code 1"}}},
		},
	}
	d := &docker{client: fake}
	step := &backend_types.Step{UUID: "test"}

	_, err := d.WaitStep(t.Context(), step, "task")

	require.Error(t, err)
	assert.ErrorContains(t, err, "ContainerWait error")
	assert.Equal(t, 1, fake.waitCalls)
}

func TestWaitStepNoRetryOnNotFound(t *testing.T) {
	fake := &fakeAPIClient{
		waitOutcomes: []waitOutcome{
			{err: errors.New("Error response from daemon: No such container: wp_test")},
		},
	}
	d := &docker{client: fake}
	step := &backend_types.Step{UUID: "test"}

	_, err := d.WaitStep(t.Context(), step, "task")

	require.Error(t, err)
	assert.Equal(t, 1, fake.waitCalls)
}

func TestWaitStepContextCanceled(t *testing.T) {
	ctx, cancel := context.WithCancelCause(t.Context())
	cancel(context.Canceled)

	fake := &fakeAPIClient{
		waitOutcomes: []waitOutcome{
			{err: errors.New("error during connect: connection refused")},
		},
	}
	d := &docker{client: fake}
	step := &backend_types.Step{UUID: "test"}

	_, err := d.WaitStep(ctx, step, "task")

	require.Error(t, err)
}

// fakeSetupAPI is an in-memory stand-in for the volume/network calls used by
// SetupWorkflow. It needs no Docker daemon.
type fakeSetupAPI struct {
	client.APIClient // unused methods panic on purpose

	volumeExists  bool
	networkErr    error
	volumeRemoved bool
	removeForce   bool
}

func (f *fakeSetupAPI) VolumeInspect(context.Context, string, client.VolumeInspectOptions) (client.VolumeInspectResult, error) {
	if !f.volumeExists {
		return client.VolumeInspectResult{}, errdefs.ErrNotFound.WithMessage("no such volume")
	}
	return client.VolumeInspectResult{}, nil
}

func (f *fakeSetupAPI) VolumeCreate(context.Context, client.VolumeCreateOptions) (client.VolumeCreateResult, error) {
	f.volumeExists = true
	return client.VolumeCreateResult{}, nil
}

func (f *fakeSetupAPI) NetworkCreate(context.Context, string, client.NetworkCreateOptions) (client.NetworkCreateResult, error) {
	return client.NetworkCreateResult{}, f.networkErr
}

func (f *fakeSetupAPI) VolumeRemove(_ context.Context, _ string, opts client.VolumeRemoveOptions) (client.VolumeRemoveResult, error) {
	f.volumeRemoved = true
	f.removeForce = opts.Force
	return client.VolumeRemoveResult{}, nil
}

// Regression test for #7828: a resubmitted attempt whose network creation
// fails because the first attempt still holds the network must not remove
// the first attempt's volume.
func TestSetupWorkflowNetworkConflictKeepsPreExistingVolume(t *testing.T) {
	api := &fakeSetupAPI{
		volumeExists: true,
		networkErr:   errors.New("network with name wp_1_0_default already exists"),
	}
	e := &docker{client: api}
	conf := &backend_types.Config{Volume: "wp_1_0", Network: "wp_1_0_default"}

	err := e.SetupWorkflow(t.Context(), conf, "task")

	require.Error(t, err)
	assert.False(t, api.volumeRemoved, "pre-existing volume of another attempt must not be removed")
}

func TestSetupWorkflowNetworkFailureRemovesOwnVolume(t *testing.T) {
	api := &fakeSetupAPI{networkErr: errors.New("could not create network")}
	e := &docker{client: api}
	conf := &backend_types.Config{Volume: "wp_1_0", Network: "wp_1_0_default"}

	err := e.SetupWorkflow(t.Context(), conf, "task")

	require.Error(t, err)
	assert.True(t, api.volumeRemoved, "volume created by this attempt should be removed after failed setup")
	assert.False(t, api.removeForce, "volume removal after failed setup must not be forced")
}
