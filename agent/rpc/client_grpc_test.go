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
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cenkalti/backoff/v7"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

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

func TestRetryRPCUnauthenticatedHonorsFiniteTimeout(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	c := &client{connectionRetryTimeout: time.Nanosecond}
	var attempts int

	_, err := retryRPC(ctx, c, "test", func() (struct{}, error) {
		attempts++
		return struct{}{}, classifyRPCErr(ctx, status.Error(codes.Unauthenticated, "expired token"))
	})

	require.Error(t, err)
	assert.ErrorIs(t, err, backoff.ErrMaxElapsedTime)
	assert.Equal(t, 1, attempts)
}

func TestRetryRPCUnauthenticatedRetriesUntilContextCancellation(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	c := &client{connectionRetryTimeout: 0}
	var attempts int

	_, err := retryRPC(ctx, c, "test", func() (struct{}, error) {
		attempts++
		if attempts == 3 {
			cancel(nil)
		}
		return struct{}{}, classifyRPCErr(ctx, status.Error(codes.Unauthenticated, "expired token"))
	})

	require.NoError(t, err)
	assert.Equal(t, 3, attempts)
}

type logRecorderClient struct {
	proto.WoodpeckerClient

	mu            sync.Mutex
	batches       [][]*proto.LogEntry
	entriesAtDone int
	doneCtxErr    error
	onLog         func(ctx context.Context) // optional, runs on each Log call
}

func (l *logRecorderClient) Done(ctx context.Context, _ *proto.DoneRequest, _ ...grpc.CallOption) (*proto.Empty, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.doneCtxErr = ctx.Err()
	for _, b := range l.batches {
		l.entriesAtDone += len(b)
	}
	return &proto.Empty{}, nil
}

func (l *logRecorderClient) Log(ctx context.Context, in *proto.LogRequest, _ ...grpc.CallOption) (*proto.Empty, error) {
	if l.onLog != nil {
		l.onLog(ctx)
	}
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

func TestDoneFlushesQueuedLogs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		recorder := &logRecorderClient{}
		c := &client{
			client:       recorder,
			conn:         newTestConn(t),
			logs:         make(chan *proto.LogEntry, 100),
			flushLogsReq: make(chan chan struct{}),
		}
		defer c.conn.Close()
		go c.processLogs(t.Context())

		const total = 42
		for i := range total {
			c.EnqueueLog(&rpc.LogEntry{StepUUID: "step", Line: i, Data: []byte("line")})
		}

		start := time.Now()
		require.NoError(t, c.Done(t.Context(), "1", rpc.WorkflowState{}))
		assert.Equal(t, total, recorder.entriesAtDone)
		assert.Zero(t, time.Since(start), "must not wait for the next periodic flush")
	})
}

func TestDoneIsNotBlockedByLogsOfOtherWorkflows(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// a slow server, so the other workflow fills the queue again during each Log call
		recorder := &logRecorderClient{onLog: func(context.Context) { time.Sleep(time.Millisecond) }}
		c := &client{
			client:       recorder,
			conn:         newTestConn(t),
			logs:         make(chan *proto.LogEntry, 10),
			flushLogsReq: make(chan chan struct{}),
		}
		defer c.conn.Close()
		go c.processLogs(t.Context())

		done := make(chan struct{})
		var otherWorkflow sync.WaitGroup
		otherWorkflow.Go(func() {
			entry := &rpc.LogEntry{StepUUID: "other", Data: make([]byte, maxLogBatchSize/2)}
			for {
				select {
				case <-done:
					return
				default:
					c.EnqueueLog(entry)
				}
			}
		})
		time.Sleep(maxLogFlushPeriod)

		start := time.Now()
		require.NoError(t, c.Done(t.Context(), "1", rpc.WorkflowState{}))
		assert.Less(t, time.Since(start), time.Second)

		close(done)
		otherWorkflow.Wait()
		time.Sleep(time.Second) // let the last Log call finish
	})
}

func TestDoneIsReportedWhenLogsCanNotBeSent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		recorder := &logRecorderClient{onLog: func(ctx context.Context) { <-ctx.Done() }}
		c := &client{
			client:       recorder,
			conn:         newTestConn(t),
			logs:         make(chan *proto.LogEntry, 10),
			flushLogsReq: make(chan chan struct{}),
		}
		defer c.conn.Close()
		go c.processLogs(t.Context())
		c.EnqueueLog(&rpc.LogEntry{StepUUID: "step", Data: []byte("line")})

		// like the runner does on shutdown
		ctx, cancel := context.WithTimeout(t.Context(), logFlushTimeout/2)
		defer cancel()
		require.NoError(t, c.Done(ctx, "1", rpc.WorkflowState{}))
		assert.NoError(t, recorder.doneCtxErr, "the flush must leave time to report done")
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
		{"unauthenticated", status.Error(codes.Unauthenticated, "expired token"), true, 0, false},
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
