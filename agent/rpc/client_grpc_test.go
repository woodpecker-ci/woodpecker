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

package rpc

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cenkalti/backoff/v7"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	"go.woodpecker-ci.org/woodpecker/v3/rpc"
	"go.woodpecker-ci.org/woodpecker/v3/rpc/proto"
)

func TestSetConnectionRetryTimeout(t *testing.T) {
	tc := []struct {
		name    string
		timeout time.Duration
	}{
		{"finite", 5 * time.Minute},
		{"zero means infinite", 0},
	}

	for _, c := range tc {
		t.Run(c.name, func(t *testing.T) {
			cl := &client{}
			SetConnectionRetryTimeout(c.timeout)(cl)
			assert.Equal(t, c.timeout, cl.connectionRetryTimeout)
		})
	}
}

func TestIsConnected(t *testing.T) {
	cl := &client{conn: newTestConn(t)}
	defer cl.conn.Close()

	t.Run("idle connection reports connected", func(t *testing.T) {
		assert.True(t, cl.IsConnected())
	})

	t.Run("closed connection reports not connected", func(t *testing.T) {
		assert.NoError(t, cl.conn.Close())
		assert.False(t, cl.IsConnected())
	})
}

func TestClassifyRPCErrUnauthenticatedIsRetryable(t *testing.T) {
	t.Parallel()

	err := status.Error(codes.Unauthenticated, "expired token")
	classified := classifyRPCErr(t.Context(), err)

	assert.Equal(t, codes.Unauthenticated, status.Code(classified))
	assert.False(t, errors.Is(classified, backoff.ErrPermanent))
}

type logRecorderClient struct {
	proto.WoodpeckerClient

	mu      sync.Mutex
	batches [][]*proto.LogEntry
}

func (l *logRecorderClient) Log(_ context.Context, in *proto.LogRequest, _ ...grpc.CallOption) (*proto.Empty, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.batches = append(l.batches, in.GetLogEntries())
	return &proto.Empty{}, nil
}

// sent returns the number of Log calls and the total number of entries sent.
func (l *logRecorderClient) sent() (batches, entries int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, b := range l.batches {
		entries += len(b)
	}
	return len(l.batches), entries
}

func TestProcessLogsFlushesContinuousStream(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancelCause(t.Context())
		defer cancel(nil)

		recorder := &logRecorderClient{}
		c := &client{
			client: recorder,
			logs:   make(chan *proto.LogEntry, 10),
		}
		go c.processLogs(ctx)

		// Emit a small log line more often than maxLogFlushPeriod, so the stream
		// never goes quiet long enough for an idle timeout to fire.
		const interval = maxLogFlushPeriod / 4
		const total = 20 // 5 * maxLogFlushPeriod of continuous output
		for i := range total {
			c.EnqueueLog(&rpc.LogEntry{StepUUID: "step", Line: i, Data: []byte("line")})
			time.Sleep(interval)
			synctest.Wait()
		}

		// While output is still streaming, logs must have been flushed
		// periodically instead of being held back until the stream goes quiet.
		batches, entries := recorder.sent()
		assert.GreaterOrEqual(t, batches, 4)
		assert.Greater(t, entries, total-4)

		// Once the stream is idle everything must be delivered.
		time.Sleep(maxLogFlushPeriod)
		synctest.Wait()
		_, entries = recorder.sent()
		assert.Equal(t, total, entries)

		cancel(nil)
		synctest.Wait()
	})
}

func newTestWindow(window time.Duration) *failureWindowBackOff {
	b := newFailureWindowBackOff(window)
	b.BackOff = backoff.NewConstantBackOff(time.Millisecond)
	return b
}

// failAfter runs a failing attempt that lasts d.
func failAfter(b *failureWindowBackOff, d time.Duration) {
	started := time.Now()
	time.Sleep(d)
	b.attemptFailed(started)
}

func TestFailureWindowBackOff(t *testing.T) {
	t.Parallel()

	t.Run("stops once the window elapsed since the first failure", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			b := newTestWindow(time.Minute)
			failAfter(b, 0)
			assert.Equal(t, time.Millisecond, b.NextBackOff())
			time.Sleep(59 * time.Second)
			assert.Equal(t, time.Millisecond, b.NextBackOff())
			time.Sleep(2 * time.Second)
			assert.Equal(t, backoff.Stop, b.NextBackOff())
		})
	})

	t.Run("reset starts over", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			b := newTestWindow(time.Minute)
			failAfter(b, 0)
			time.Sleep(2 * time.Minute)
			assert.Equal(t, backoff.Stop, b.NextBackOff())
			b.Reset()
			assert.Equal(t, time.Millisecond, b.NextBackOff())
		})
	})

	t.Run("an attempt that outlived the window starts a new streak", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			b := newTestWindow(time.Minute)
			failAfter(b, 0)
			failAfter(b, 3*time.Hour)
			assert.Equal(t, time.Millisecond, b.NextBackOff())
			failAfter(b, 30*time.Second)
			assert.Equal(t, time.Millisecond, b.NextBackOff())
			failAfter(b, 31*time.Second)
			assert.Equal(t, backoff.Stop, b.NextBackOff(), "new streak is bounded by the window too")
		})
	})

	t.Run("zero window never stops", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			b := newTestWindow(0)
			failAfter(b, 0)
			time.Sleep(24 * time.Hour)
			assert.Equal(t, time.Millisecond, b.NextBackOff())
		})
	})
}

func TestRetryRPCWindowStartsAtFirstFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &client{connectionRetryTimeout: time.Minute}
		var attempts int

		_, err := retryRPC(t.Context(), c, "test", func() (struct{}, error) {
			attempts++
			if attempts == 1 {
				time.Sleep(5 * time.Minute) // long poll
				return struct{}{}, classifyRPCErr(t.Context(), status.Error(codes.Unavailable, "server restarting"))
			}
			return struct{}{}, nil
		})

		require.NoError(t, err)
		assert.Equal(t, 2, attempts)
	})
}

func TestRetryRPCLongAttemptStartsNewFailureStreak(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &client{connectionRetryTimeout: time.Minute}
		var attempts int

		_, err := retryRPC(t.Context(), c, "test", func() (struct{}, error) {
			attempts++
			switch attempts {
			case 1:
				return struct{}{}, classifyRPCErr(t.Context(), status.Error(codes.Unavailable, "server restarting"))
			case 2:
				time.Sleep(5 * time.Minute) // reconnected long poll
				return struct{}{}, classifyRPCErr(t.Context(), status.Error(codes.Unavailable, "server restarting again"))
			default:
				return struct{}{}, nil
			}
		})

		require.NoError(t, err)
		assert.Equal(t, 3, attempts)
	})
}

func TestRetryRPCGivesUpAfterWindow(t *testing.T) {
	t.Parallel()

	const window = time.Minute
	tc := []struct {
		name               string
		err                error
		classify           bool
		firstAttempt       time.Duration
		wantConnectionLost bool
	}{
		// the guard error is returned by the operations as-is
		{"not connected guard", errNotConnected, false, 0, true},
		{"transport unavailable", status.Error(codes.Unavailable, "connection refused"), true, 0, false},
		{"after a long poll", status.Error(codes.Unavailable, "connection refused"), true, 5 * time.Minute, false},
	}

	for _, tt := range tc {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				c := &client{connectionRetryTimeout: window}
				var attempts int
				var firstFailure time.Time

				_, err := retryRPC(t.Context(), c, "test", func() (struct{}, error) {
					attempts++
					if attempts == 1 {
						time.Sleep(tt.firstAttempt)
						firstFailure = time.Now()
					}
					if tt.classify {
						return struct{}{}, classifyRPCErr(t.Context(), tt.err)
					}
					return struct{}{}, tt.err
				})

				require.Error(t, err)
				assert.Greater(t, attempts, 1, "must retry before giving up")
				assert.LessOrEqual(t, time.Since(firstFailure), window)
				// next backoff is at most 10s plus 50% jitter
				assert.Greater(t, time.Since(firstFailure), window-15*time.Second, "must not give up early")
				if tt.wantConnectionLost {
					assert.ErrorIs(t, err, ErrConnectionLost)
				} else {
					assert.ErrorIs(t, err, backoff.ErrMaxElapsedTime)
					assert.NotErrorIs(t, err, ErrConnectionLost)
				}
			})
		})
	}
}

// fakeRefresher is a test double for the auth interceptor.
type fakeRefresher struct {
	mu         sync.Mutex
	token      string
	gen        int
	refreshN   int
	refreshErr error
}

func (f *fakeRefresher) Token() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.token
}

func (f *fakeRefresher) RefreshToken(_ context.Context, staleToken string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refreshN++
	if f.refreshErr != nil {
		return f.refreshErr
	}
	if staleToken == "" || staleToken == f.token {
		f.gen++
		f.token = fmt.Sprintf("token-%d", f.gen)
	}
	return nil
}

func (f *fakeRefresher) refreshCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.refreshN
}

func isPermanent(err error) bool {
	return errors.Is(err, backoff.ErrPermanent)
}

func TestWithAuthRefresh(t *testing.T) {
	unauth := status.Error(codes.Unauthenticated, "token is expired")

	t.Run("recovers after one refresh", func(t *testing.T) {
		fr := &fakeRefresher{token: "token-0"}
		c := &client{auth: fr}

		var calls int
		op := func() (int, error) {
			calls++
			if calls == 1 {
				return 0, unauth // first attempt: expired token
			}
			return 7, nil // after refresh: success
		}

		wrapped := withAuthRefresh(t.Context(), c, "test", op)

		_, err := wrapped()
		require.Error(t, err)
		assert.Equal(t, codes.Unauthenticated, status.Code(err))
		assert.False(t, isPermanent(err))
		assert.Equal(t, 1, fr.refreshCalls())

		res, err := wrapped()
		require.NoError(t, err)
		assert.Equal(t, 7, res)
		assert.Equal(t, 1, fr.refreshCalls(), "should not refresh again on success")
	})

	t.Run("gives up after re-auth succeeds without resolving the rejection", func(t *testing.T) {
		fr := &fakeRefresher{token: "token-0"}
		c := &client{auth: fr}

		op := func() (int, error) { return 0, unauth }
		wrapped := withAuthRefresh(t.Context(), c, "test", op)

		for i := range maxAuthRefreshes {
			_, err := wrapped()
			require.Error(t, err)
			assert.False(t, isPermanent(err), "attempt %d should still be retryable", i)
		}
		assert.Equal(t, maxAuthRefreshes, fr.refreshCalls())

		_, err := wrapped()
		require.Error(t, err)
		assert.True(t, isPermanent(err), "should be permanent once successful re-auths are exhausted")
		assert.Equal(t, maxAuthRefreshes, fr.refreshCalls(), "no further refresh after giving up")
	})

	t.Run("keeps retrying when refresh itself fails", func(t *testing.T) {
		fr := &fakeRefresher{token: "token-0", refreshErr: errors.New("server down")}
		c := &client{auth: fr}

		op := func() (int, error) { return 0, unauth }
		wrapped := withAuthRefresh(t.Context(), c, "test", op)

		for range 5 {
			_, err := wrapped()
			require.Error(t, err)
			assert.False(t, isPermanent(err), "transient re-auth failures must not count toward the cap")
		}
	})

	t.Run("permanent refresh rejection surfaces ErrAgentDeleted", func(t *testing.T) {
		rejected := status.Error(codes.Unauthenticated, "agent not found")
		fr := &fakeRefresher{token: "token-0", refreshErr: rejected}
		c := &client{auth: fr}

		op := func() (int, error) { return 0, unauth }
		wrapped := withAuthRefresh(t.Context(), c, "test", op)

		_, err := wrapped()
		require.Error(t, err)
		assert.True(t, isPermanent(err))
		assert.ErrorIs(t, err, ErrAgentDeleted)
		assert.Equal(t, 1, fr.refreshCalls())
	})

	t.Run("passes non-auth errors through untouched", func(t *testing.T) {
		fr := &fakeRefresher{token: "token-0"}
		c := &client{auth: fr}

		other := status.Error(codes.Unavailable, "try later")
		op := func() (int, error) { return 0, other }
		wrapped := withAuthRefresh(t.Context(), c, "test", op)

		_, err := wrapped()
		assert.Equal(t, other, err)
		assert.Equal(t, 0, fr.refreshCalls(), "non-auth errors must not trigger a refresh")
	})

	t.Run("nil refresher makes unauthenticated permanent", func(t *testing.T) {
		c := &client{} // no auth refresher configured

		op := func() (int, error) { return 0, unauth }
		wrapped := withAuthRefresh(t.Context(), c, "test", op)

		_, err := wrapped()
		require.Error(t, err)
		assert.True(t, isPermanent(err))
	})
}

// tokenRegistry tracks which access tokens the fake server accepts.
type tokenRegistry struct {
	mu    sync.Mutex
	valid map[string]bool
}

func newTokenRegistry() *tokenRegistry {
	return &tokenRegistry{valid: make(map[string]bool)}
}

func (r *tokenRegistry) add(token string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.valid[token] = true
}

func (r *tokenRegistry) isValid(token string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.valid[token]
}

// authorize lets Auth through unauthenticated; rejects calls with invalid tokens.
func (r *tokenRegistry) authorize(ctx context.Context, fullMethod string) error {
	if fullMethod == proto.WoodpeckerAuth_Auth_FullMethodName {
		return nil
	}
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return status.Error(codes.Unauthenticated, "metadata is not provided")
	}
	tokens := md.Get("token")
	if len(tokens) == 0 || !r.isValid(tokens[0]) {
		return status.Error(codes.Unauthenticated, "access token is invalid: token is expired")
	}
	return nil
}

func (r *tokenRegistry) unaryInterceptor(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	if err := r.authorize(ctx, info.FullMethod); err != nil {
		return nil, err
	}
	return handler(ctx, req)
}

// fakeAuthServer hands out tokens. The first token is never registered as valid,
// simulating the agent holding a dead token; subsequent tokens are valid.
type fakeAuthServer struct {
	proto.UnimplementedWoodpeckerAuthServer

	registry *tokenRegistry
	agentID  int64

	mu    sync.Mutex
	calls int
}

func (s *fakeAuthServer) Auth(_ context.Context, _ *proto.AuthRequest) (*proto.AuthResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++

	token := fmt.Sprintf("token-%d", s.calls)
	if s.calls > 1 {
		s.registry.add(token)
	}

	return &proto.AuthResponse{AccessToken: token, AgentId: s.agentID}, nil
}

func (s *fakeAuthServer) authCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

// fakeWoodpeckerServer counts ReportHealth calls that passed the authorizer.
type fakeWoodpeckerServer struct {
	proto.UnimplementedWoodpeckerServer

	mu                 sync.Mutex
	authedHealthChecks int
}

func (s *fakeWoodpeckerServer) ReportHealth(_ context.Context, _ *proto.ReportHealthRequest) (*proto.Empty, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.authedHealthChecks++
	return &proto.Empty{}, nil
}

func (s *fakeWoodpeckerServer) healthChecks() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.authedHealthChecks
}

// testServer is an in-process gRPC server over bufconn.
type testServer struct {
	auth   *fakeAuthServer
	wp     *fakeWoodpeckerServer
	dialer func(context.Context, string) (net.Conn, error)
}

func startTestServer(t *testing.T) *testServer {
	t.Helper()

	registry := newTokenRegistry()
	ts := &testServer{
		auth: &fakeAuthServer{registry: registry, agentID: 42},
		wp:   &fakeWoodpeckerServer{},
	}

	lis := bufconn.Listen(1024 * 1024)
	grpcServer := grpc.NewServer(grpc.UnaryInterceptor(registry.unaryInterceptor))
	proto.RegisterWoodpeckerAuthServer(grpcServer, ts.auth)
	proto.RegisterWoodpeckerServer(grpcServer, ts.wp)

	go func() {
		_ = grpcServer.Serve(lis)
	}()
	t.Cleanup(grpcServer.Stop)

	ts.dialer = func(ctx context.Context, _ string) (net.Conn, error) {
		return lis.DialContext(ctx)
	}
	return ts
}

func (ts *testServer) dial(t *testing.T, opts ...grpc.DialOption) *grpc.ClientConn {
	t.Helper()
	base := []grpc.DialOption{
		grpc.WithContextDialer(ts.dialer),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	}
	conn, err := grpc.NewClient("passthrough:///bufnet", append(base, opts...)...)
	require.NoError(t, err)
	return conn
}

// TestExpiredTokenRecovery is the regression test for issue #4144.
func TestExpiredTokenRecovery(t *testing.T) {
	ts := startTestServer(t)
	ctx := t.Context()

	authConn := ts.dial(t)
	defer authConn.Close()

	authClient := NewAuthGrpcClient(authConn, "agent-secret", 42)
	interceptor, err := NewAuthInterceptor(ctx, authClient, time.Hour)
	require.NoError(t, err)

	require.Equal(t, 1, ts.auth.authCalls())
	expired := interceptor.Token()
	require.NotEmpty(t, expired)

	mainConn := ts.dial(
		t,
		grpc.WithUnaryInterceptor(interceptor.Unary()),
		grpc.WithStreamInterceptor(interceptor.Stream()),
	)
	defer mainConn.Close()

	client := NewGrpcClient(
		ctx, mainConn,
		SetConnectionRetryTimeout(30*time.Second),
		SetAuthRefresher(interceptor),
	)

	err = client.ReportHealth(ctx)
	require.NoError(t, err)

	assert.GreaterOrEqual(t, ts.auth.authCalls(), 2)
	assert.NotEqual(t, expired, interceptor.Token())
	assert.GreaterOrEqual(t, ts.wp.healthChecks(), 1)
}

// TestWithAuthRefreshConcurrentDedup proves concurrent stale RPCs collapse into one re-auth.
func TestWithAuthRefreshConcurrentDedup(t *testing.T) {
	ts := startTestServer(t)
	ctx := t.Context()

	authConn := ts.dial(t)
	defer authConn.Close()

	authClient := NewAuthGrpcClient(authConn, "agent-secret", 42)
	interceptor, err := NewAuthInterceptor(ctx, authClient, time.Hour)
	require.NoError(t, err)
	require.Equal(t, 1, ts.auth.authCalls())

	c := &client{auth: interceptor}

	const callers = 16
	var entered sync.WaitGroup
	var done sync.WaitGroup
	start := make(chan struct{})

	for range callers {
		entered.Add(1)
		done.Go(func() {
			wrapped := withAuthRefresh(ctx, c, "test", func() (struct{}, error) {
				entered.Done()
				<-start
				return struct{}{}, status.Error(codes.Unauthenticated, "expired")
			})

			_, err := wrapped()
			assert.Error(t, err)
		})
	}

	entered.Wait()
	close(start)
	done.Wait()

	assert.Equal(t, 2, ts.auth.authCalls(), "concurrent stale RPCs should collapse into one re-auth")
}
