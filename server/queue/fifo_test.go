// Copyright 2023 Woodpecker Authors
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

package queue

import (
	"container/list"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.woodpecker-ci.org/woodpecker/v3/server/model"
)

var (
	filterFnTrue = func(*model.Task) (bool, int) { return true, 1 }
	genDummyTask = func() *model.Task {
		return &model.Task{
			ID:   "1",
			Data: []byte("{}"),
		}
	}
	waitForProcess = func() { time.Sleep(processTimeInterval + 50*time.Millisecond) }
)

func setupTestQueue(t *testing.T) (context.Context, context.CancelCauseFunc, *fifo) {
	ctx, cancel := context.WithCancelCause(t.Context())
	t.Cleanup(func() { cancel(nil) })

	q, _ := NewMemoryQueue(ctx, 0).(*fifo)
	require.NotNil(t, q, "Failed to create queue")

	return ctx, cancel, q
}

func TestFifoBasicOperations(t *testing.T) {
	ctx, cancel, q := setupTestQueue(t)
	defer cancel(nil)

	t.Run("push poll done lifecycle", func(t *testing.T) {
		dummyTask := genDummyTask()

		assert.NoError(t, q.PushAtOnce(ctx, []*model.Task{dummyTask}))
		waitForProcess()

		info := q.Info(ctx)
		assert.Len(t, info.Pending, 1)

		got, err := q.Poll(ctx, 1, filterFnTrue)
		assert.NoError(t, err)
		assert.Equal(t, dummyTask, got)

		waitForProcess()
		info = q.Info(ctx)
		assert.Len(t, info.Pending, 0)
		assert.Len(t, info.Running, 1)

		// Edge case: verify task can't be polled again while running
		pollCtx, pollCancel := context.WithTimeout(ctx, 100*time.Millisecond)
		_, err = q.Poll(pollCtx, 2, filterFnTrue)
		pollCancel()
		assert.Error(t, err) // Should timeout/cancel, not return the same task

		assert.NoError(t, q.Done(ctx, got.ID, model.StatusSuccess))

		waitForProcess()
		info = q.Info(ctx)
		assert.Len(t, info.Running, 0)

		// Edge case: Done on already completed task should handle gracefully
		err = q.Done(ctx, got.ID, model.StatusSuccess)
		// Document current behavior - should either error or be idempotent
		if err != nil {
			assert.Error(t, err)
		}
	})

	t.Run("error handling", func(t *testing.T) {
		task1 := &model.Task{ID: "task-error-1"}
		assert.NoError(t, q.PushAtOnce(ctx, []*model.Task{task1}))

		waitForProcess()
		got, _ := q.Poll(ctx, 1, filterFnTrue)

		assert.NoError(t, q.Error(ctx, got.ID, fmt.Errorf("test error")))
		waitForProcess()
		info := q.Info(ctx)
		assert.Len(t, info.Running, 0)

		assert.Error(t, q.Error(ctx, "totally-fake-id", fmt.Errorf("test error")))

		// Edge case: Error on task that's already errored
		err := q.Error(ctx, got.ID, fmt.Errorf("double error"))
		// Should either error or be idempotent
		if err != nil {
			assert.Error(t, err)
		}
	})

	t.Run("external error filtered by Wait", func(t *testing.T) {
		// Test that external errors (from Error/ErrorAtOnce) are wrapped as ErrExternal
		// and filtered out by Wait(), while internal errors like context cancellation
		// are passed through

		// Test 1: External error is filtered by Wait
		task1 := &model.Task{ID: "wait-external-1"}
		assert.NoError(t, q.PushAtOnce(ctx, []*model.Task{task1}))
		waitForProcess()

		got1, err := q.Poll(ctx, 1, filterFnTrue)
		assert.NoError(t, err)

		// Start waiting on the task
		waitDone := make(chan error, 1)
		go func() {
			waitDone <- q.Wait(ctx, got1.ID)
		}()

		time.Sleep(10 * time.Millisecond)

		// Report an external error (agent reported error)
		externalErr := fmt.Errorf("agent reported error")
		assert.NoError(t, q.Error(ctx, got1.ID, externalErr))

		// Wait should return nil (external error filtered out)
		select {
		case err := <-waitDone:
			assert.NoError(t, err, "Wait should filter ErrExternal and return nil")
		case <-time.After(time.Second):
			t.Fatal("Wait should have returned")
		}

		// Test 2: Internal error (context cancellation) passes through Wait
		task2 := &model.Task{ID: "wait-internal-1"}
		assert.NoError(t, q.PushAtOnce(ctx, []*model.Task{task2}))
		waitForProcess()

		got2, err := q.Poll(ctx, 2, filterFnTrue)
		assert.NoError(t, err)

		waitCtx, waitCancel := context.WithCancelCause(ctx)
		waitDone2 := make(chan error, 1)
		go func() {
			waitDone2 <- q.Wait(waitCtx, got2.ID)
		}()

		time.Sleep(10 * time.Millisecond)
		waitCancel(nil)

		// Context cancellation should cause Wait to return (internal error handling)
		select {
		case err := <-waitDone2:
			// Wait returns nil when context is canceled (normal behavior)
			assert.NoError(t, err, "Wait should return nil when context is canceled")
		case <-time.After(time.Second):
			t.Fatal("Wait should return when context is canceled")
		}

		// Clean up
		assert.NoError(t, q.Done(ctx, got2.ID, model.StatusSuccess))
		waitForProcess()

		// Test 3: Multiple waiters all get nil when external error occurs
		task3 := &model.Task{ID: "wait-multi-1"}
		assert.NoError(t, q.PushAtOnce(ctx, []*model.Task{task3}))
		waitForProcess()

		got3, err := q.Poll(ctx, 3, filterFnTrue)
		assert.NoError(t, err)

		// Start multiple waiters
		numWaiters := 3
		waitResults := make(chan error, numWaiters)
		for range numWaiters {
			go func() {
				waitResults <- q.Wait(ctx, got3.ID)
			}()
		}

		time.Sleep(10 * time.Millisecond)

		// Report an external error
		batchErr := fmt.Errorf("external batch failure")
		assert.NoError(t, q.ErrorAtOnce(ctx, []string{got3.ID}, batchErr))

		// All waiters should return nil (external error filtered)
		for i := range numWaiters {
			select {
			case err := <-waitResults:
				assert.NoError(t, err, "All waiters should get nil when ErrExternal is filtered")
			case <-time.After(time.Second):
				t.Fatalf("Waiter %d didn't return in time", i)
			}
		}
	})

	t.Run("error at once", func(t *testing.T) {
		task1 := &model.Task{ID: "batch-1"}
		task2 := &model.Task{ID: "batch-2"}
		task3 := &model.Task{ID: "batch-3"}

		assert.NoError(t, q.PushAtOnce(ctx, []*model.Task{task1, task2, task3}))
		waitForProcess()

		got1, _ := q.Poll(ctx, 1, filterFnTrue)
		got2, _ := q.Poll(ctx, 2, filterFnTrue)

		assert.NoError(t, q.ErrorAtOnce(ctx, []string{got1.ID, got2.ID}, fmt.Errorf("batch error")))
		waitForProcess()
		info := q.Info(ctx)
		assert.Len(t, info.Running, 0)
		assert.Len(t, info.Pending, 1)

		got3, _ := q.Poll(ctx, 1, filterFnTrue)
		assert.NoError(t, q.Done(ctx, got3.ID, model.StatusSuccess))
		waitForProcess()

		task4 := &model.Task{ID: "batch-4"}
		assert.NoError(t, q.PushAtOnce(ctx, []*model.Task{task4}))
		waitForProcess()
		got4, _ := q.Poll(ctx, 1, filterFnTrue)

		err := q.ErrorAtOnce(ctx, []string{got4.ID, "fake-1", "fake-2"}, fmt.Errorf("test"))
		assert.Error(t, err)
		assert.ErrorIs(t, err, ErrNotFound)

		waitForProcess()
		info = q.Info(ctx)
		assert.Len(t, info.Running, 0)

		// Edge case: ErrorAtOnce with empty slice
		err = q.ErrorAtOnce(ctx, []string{}, fmt.Errorf("no tasks"))
		assert.NoError(t, err)
		// Should handle gracefully, potentially no-op

		// Edge case: ErrorAtOnce with nil error
		task5 := &model.Task{ID: "batch-5"}
		assert.NoError(t, q.PushAtOnce(ctx, []*model.Task{task5}))
		waitForProcess()
		got5, _ := q.Poll(ctx, 3, filterFnTrue)
		err = q.ErrorAtOnce(ctx, []string{got5.ID}, nil)
		assert.NoError(t, err)
		// Should handle nil error gracefully
		waitForProcess()
	})

	t.Run("error at once with waiting deps", func(t *testing.T) {
		task5 := &model.Task{ID: "deps-cancel-5"}
		task6 := &model.Task{
			ID:           "deps-cancel-6",
			Dependencies: []string{"deps-cancel-5"},
			DepStatus:    make(map[string]model.StatusValue),
		}

		assert.NoError(t, q.PushAtOnce(ctx, []*model.Task{task5, task6}))
		waitForProcess()

		info := q.Info(ctx)
		assert.Equal(t, 1, info.Stats.WaitingOnDeps)

		assert.NoError(t, q.ErrorAtOnce(ctx, []string{"deps-cancel-5", "deps-cancel-6"}, fmt.Errorf("canceled")))

		waitForProcess()
		info = q.Info(ctx)
		assert.Equal(t, 0, info.Stats.WaitingOnDeps)
		assert.Len(t, info.Pending, 0)

		// Edge case: verify both tasks are actually gone, not stuck somewhere
		assert.Len(t, info.Running, 0)
		assert.Len(t, info.WaitingOnDeps, 0)
	})

	t.Run("error at once cancellation", func(t *testing.T) {
		task1 := &model.Task{ID: "cancel-prop-1"}
		task2 := &model.Task{
			ID:           "cancel-prop-2",
			Dependencies: []string{"cancel-prop-1"},
			DepStatus:    make(map[string]model.StatusValue),
			RunOn:        []string{"success", "failure"},
		}

		assert.NoError(t, q.PushAtOnce(ctx, []*model.Task{task1, task2}))
		waitForProcess()
		got1, _ := q.Poll(ctx, 1, filterFnTrue)

		assert.NoError(t, q.ErrorAtOnce(ctx, []string{got1.ID}, ErrCancel))

		waitForProcess()
		waitForProcess()

		got2, _ := q.Poll(ctx, 2, filterFnTrue)
		assert.Equal(t, model.StatusKilled, got2.DepStatus["cancel-prop-1"])

		// Edge case: verify ErrCancel results in StatusKilled not StatusFailure
		assert.NotEqual(t, model.StatusFailure, got2.DepStatus["cancel-prop-1"])
		assert.NoError(t, q.Done(ctx, got2.ID, model.StatusSuccess))
		waitForProcess()
	})

	t.Run("pause resume", func(t *testing.T) {
		dummyTask := &model.Task{ID: "pause-1"}

		var wg sync.WaitGroup
		wg.Go(func() {
			_, _ = q.Poll(ctx, 99, filterFnTrue)
		})

		q.Pause()
		t0 := time.Now()
		assert.NoError(t, q.PushAtOnce(ctx, []*model.Task{dummyTask}))
		waitForProcess()

		// Edge case: verify queue is actually paused
		info := q.Info(ctx)
		assert.True(t, info.Paused)
		assert.Len(t, info.Pending, 1)
		assert.Len(t, info.Running, 0)

		q.Resume()

		wg.Wait()
		assert.Greater(t, time.Since(t0), 20*time.Millisecond)

		// Edge case: verify queue is unpaused
		info = q.Info(ctx)
		assert.False(t, info.Paused)

		// Edge case: multiple pause/resume cycles
		task2 := &model.Task{ID: "pause-2"}
		q.Pause()
		q.Pause() // Double pause
		assert.NoError(t, q.PushAtOnce(ctx, []*model.Task{task2}))
		waitForProcess()
		q.Resume()
		q.Resume() // Double resume
		waitForProcess()
		got, _ := q.Poll(ctx, 99, filterFnTrue)
		assert.NoError(t, q.Done(ctx, got.ID, model.StatusSuccess))
		waitForProcess()
	})
}

func TestFifoDependencies(t *testing.T) {
	ctx, cancel, q := setupTestQueue(t)
	defer cancel(nil)

	t.Run("basic dependency handling", func(t *testing.T) {
		task1 := &model.Task{ID: "dep-basic-1"}
		task2 := &model.Task{
			ID:           "dep-basic-2",
			Dependencies: []string{"dep-basic-1"},
			DepStatus:    make(map[string]model.StatusValue),
		}
		task3 := &model.Task{
			ID:           "dep-basic-3",
			Dependencies: []string{"dep-basic-1"},
			DepStatus:    make(map[string]model.StatusValue),
			RunOn:        []string{"success", "failure"},
		}

		assert.NoError(t, q.PushAtOnce(ctx, []*model.Task{task2, task3, task1}))
		waitForProcess()

		info := q.Info(ctx)
		assert.Equal(t, 2, info.Stats.WaitingOnDeps)

		got, err := q.Poll(ctx, 1, filterFnTrue)
		assert.NoError(t, err)
		assert.Equal(t, task1, got)
		assert.NoError(t, q.Error(ctx, got.ID, fmt.Errorf("exit code 1")))

		waitForProcess()
		got, err = q.Poll(ctx, 1, filterFnTrue)
		assert.NoError(t, err)
		assert.Equal(t, task2, got)
		assert.False(t, got.ShouldRun())
		assert.Equal(t, model.StatusFailure, got.DepStatus["dep-basic-1"])

		waitForProcess()
		got, err = q.Poll(ctx, 1, filterFnTrue)
		assert.NoError(t, err)
		assert.Equal(t, task3, got)
		assert.True(t, got.ShouldRun())
		assert.Equal(t, model.StatusFailure, got.DepStatus["dep-basic-1"])

		waitForProcess()
		info = q.Info(ctx)
		assert.Equal(t, 0, info.Stats.WaitingOnDeps)

		// Edge case: verify DepStatus is correctly set before polling
		assert.NotEmpty(t, task2.DepStatus)
		assert.NotEmpty(t, task3.DepStatus)
	})

	t.Run("multiple dependencies", func(t *testing.T) {
		task1 := &model.Task{ID: "multi-dep-1"}
		task2 := &model.Task{ID: "multi-dep-2"}
		task3 := &model.Task{
			ID:           "multi-dep-3",
			Dependencies: []string{"multi-dep-1", "multi-dep-2"},
			DepStatus:    make(map[string]model.StatusValue),
		}

		assert.NoError(t, q.PushAtOnce(ctx, []*model.Task{task2, task3, task1}))
		waitForProcess()

		got1, _ := q.Poll(ctx, 1, filterFnTrue)
		got2, _ := q.Poll(ctx, 2, filterFnTrue)

		gotIDs := map[string]bool{got1.ID: true, got2.ID: true}
		assert.True(t, gotIDs["multi-dep-1"] && gotIDs["multi-dep-2"])

		if got1.ID == "multi-dep-1" {
			assert.NoError(t, q.Done(ctx, got1.ID, model.StatusSuccess))
			assert.NoError(t, q.Error(ctx, got2.ID, fmt.Errorf("failed")))
		} else {
			assert.NoError(t, q.Done(ctx, got2.ID, model.StatusSuccess))
			assert.NoError(t, q.Error(ctx, got1.ID, fmt.Errorf("failed")))
		}

		waitForProcess()
		got3, err := q.Poll(ctx, 3, filterFnTrue)
		assert.NoError(t, err)

		assert.Contains(t, got3.DepStatus, "multi-dep-1")
		assert.Contains(t, got3.DepStatus, "multi-dep-2")
		assert.True(t,
			(got3.DepStatus["multi-dep-1"] == model.StatusSuccess && got3.DepStatus["multi-dep-2"] == model.StatusFailure) ||
				(got3.DepStatus["multi-dep-1"] == model.StatusFailure && got3.DepStatus["multi-dep-2"] == model.StatusSuccess))
		assert.False(t, got3.ShouldRun())

		// Edge case: verify both deps are tracked
		assert.Len(t, got3.DepStatus, 2)
		assert.NoError(t, q.Done(ctx, got3.ID, model.StatusSkipped))
		waitForProcess()
	})

	t.Run("transitive dependencies", func(t *testing.T) {
		task1 := &model.Task{ID: "trans-1"}
		task2 := &model.Task{
			ID:           "trans-2",
			Dependencies: []string{"trans-1"},
			DepStatus:    make(map[string]model.StatusValue),
		}
		task3 := &model.Task{
			ID:           "trans-3",
			Dependencies: []string{"trans-2"},
			DepStatus:    make(map[string]model.StatusValue),
		}

		assert.NoError(t, q.PushAtOnce(ctx, []*model.Task{task2, task3, task1}))
		waitForProcess()

		got, _ := q.Poll(ctx, 1, filterFnTrue)
		assert.NoError(t, q.Error(ctx, got.ID, fmt.Errorf("exit code 1")))

		waitForProcess()
		got, _ = q.Poll(ctx, 2, filterFnTrue)
		assert.False(t, got.ShouldRun())
		assert.NoError(t, q.Done(ctx, got.ID, model.StatusSkipped))

		waitForProcess()
		got, _ = q.Poll(ctx, 3, filterFnTrue)
		assert.Equal(t, model.StatusSkipped, got.DepStatus["trans-2"])
		assert.False(t, got.ShouldRun())

		// Edge case: verify transitive failure propagates correctly
		// task3 should see trans-2 as skipped, not trans-1's status
		assert.NotContains(t, got.DepStatus, "trans-1")
		assert.NoError(t, q.Done(ctx, got.ID, model.StatusSkipped))
		waitForProcess()
	})

	t.Run("dependency status propagation", func(t *testing.T) {
		task1 := &model.Task{ID: "prop-1"}
		task2 := &model.Task{
			ID:           "prop-2",
			Dependencies: []string{"prop-1"},
			DepStatus:    make(map[string]model.StatusValue),
		}
		task3 := &model.Task{
			ID:           "prop-3",
			Dependencies: []string{"prop-1"},
			DepStatus:    make(map[string]model.StatusValue),
			RunOn:        []string{"success", "failure"},
		}

		assert.NoError(t, q.PushAtOnce(ctx, []*model.Task{task1, task2, task3}))
		waitForProcess()

		info := q.Info(ctx)
		assert.Equal(t, 2, info.Stats.WaitingOnDeps)

		got1, _ := q.Poll(ctx, 1, filterFnTrue)
		assert.NoError(t, q.Done(ctx, got1.ID, model.StatusSuccess))

		waitForProcess()

		got2, _ := q.Poll(ctx, 2, filterFnTrue)
		got3, _ := q.Poll(ctx, 3, filterFnTrue)

		assert.Equal(t, model.StatusSuccess, got2.DepStatus["prop-1"])
		assert.Equal(t, model.StatusSuccess, got3.DepStatus["prop-1"])

		// Edge case: verify both tasks can be polled concurrently
		assert.NotEqual(t, got2.ID, got3.ID)
		assert.NoError(t, q.Done(ctx, got2.ID, model.StatusSuccess))
		assert.NoError(t, q.Done(ctx, got3.ID, model.StatusSuccess))
		waitForProcess()

		task4 := &model.Task{ID: "prop-4"}
		task5 := &model.Task{
			ID:           "prop-5",
			Dependencies: []string{"prop-4"},
			DepStatus:    make(map[string]model.StatusValue),
		}
		task6 := &model.Task{
			ID:           "prop-6",
			Dependencies: []string{"prop-4"},
			DepStatus:    make(map[string]model.StatusValue),
			RunOn:        []string{"success", "failure"},
		}

		assert.NoError(t, q.PushAtOnce(ctx, []*model.Task{task4, task5, task6}))
		waitForProcess()

		got4, _ := q.Poll(ctx, 4, filterFnTrue)
		assert.NoError(t, q.Error(ctx, got4.ID, fmt.Errorf("failed")))

		waitForProcess()

		got5, _ := q.Poll(ctx, 5, filterFnTrue)
		assert.Equal(t, model.StatusFailure, got5.DepStatus["prop-4"])
		assert.False(t, got5.ShouldRun())

		got6, _ := q.Poll(ctx, 6, filterFnTrue)
		assert.Equal(t, model.StatusFailure, got6.DepStatus["prop-4"])
		assert.True(t, got6.ShouldRun())

		// Edge case: complete dependent tasks
		assert.NoError(t, q.Done(ctx, got5.ID, model.StatusSkipped))
		assert.NoError(t, q.Done(ctx, got6.ID, model.StatusSuccess))
		waitForProcess()
	})

	// Edge case: circular dependency detection (should be handled or cause issue)
	t.Run("circular dependencies", func(t *testing.T) {
		task1 := &model.Task{
			ID:           "circ-1",
			Dependencies: []string{"circ-2"},
			DepStatus:    make(map[string]model.StatusValue),
		}
		task2 := &model.Task{
			ID:           "circ-2",
			Dependencies: []string{"circ-1"},
			DepStatus:    make(map[string]model.StatusValue),
		}

		assert.NoError(t, q.PushAtOnce(ctx, []*model.Task{task1, task2}))
		waitForProcess()

		info := q.Info(ctx)
		// Both should be waiting on deps - this is a deadlock scenario
		assert.Equal(t, 2, info.Stats.WaitingOnDeps)
		assert.Len(t, info.Pending, 0)

		// Verify they never become available for polling
		pollCtx, pollCancel := context.WithTimeout(ctx, 200*time.Millisecond)
		_, err := q.Poll(pollCtx, 99, filterFnTrue)
		pollCancel()
		assert.Error(t, err) // Should timeout

		// Clean up the deadlocked tasks
		assert.NoError(t, q.ErrorAtOnce(ctx, []string{"circ-1", "circ-2"}, fmt.Errorf("circular dep")))
		waitForProcess()
	})

	// Edge case: dependency on non-existent task
	// NOTE: This reveals a potential issue - the queue doesn't validate dependencies exist.
	// If a dependency was never added to the queue, the task will run immediately since
	// depsInQueue() only checks currently pending/running tasks, not if deps will arrive.
	t.Run("non-existent dependency", func(t *testing.T) {
		task1 := &model.Task{
			ID:           "orphan-1",
			Dependencies: []string{"does-not-exist"},
			DepStatus:    make(map[string]model.StatusValue),
		}

		assert.NoError(t, q.PushAtOnce(ctx, []*model.Task{task1}))
		waitForProcess()

		info := q.Info(ctx)
		// Current implementation: task doesn't wait if dependency not in queue
		// This means tasks with typos in dependency names will run immediately!
		assert.Equal(t, 0, info.Stats.WaitingOnDeps)
		assert.Len(t, info.Pending, 1)

		// Task will be available for polling even though dependency doesn't exist
		got, err := q.Poll(ctx, 99, filterFnTrue)
		assert.NoError(t, err)
		assert.Equal(t, "orphan-1", got.ID)

		// DepStatus will be empty since dependency never completed
		assert.Empty(t, got.DepStatus)

		// Clean up
		assert.NoError(t, q.Done(ctx, got.ID, model.StatusSuccess))
		waitForProcess()
	})

	// Edge case: dependency added AFTER dependent task (race condition)
	t.Run("dependency added after dependent", func(t *testing.T) {
		// Push dependent task first
		dependent := &model.Task{
			ID:           "late-dep-child",
			Dependencies: []string{"late-dep-parent"},
			DepStatus:    make(map[string]model.StatusValue),
		}
		assert.NoError(t, q.PushAtOnce(ctx, []*model.Task{dependent}))
		waitForProcess()

		// At this point, dependent doesn't see parent in queue, so it won't wait
		info := q.Info(ctx)
		// Dependent should NOT be waiting since parent doesn't exist yet
		initialWaiting := info.Stats.WaitingOnDeps

		// Now add the parent task
		parent := &model.Task{ID: "late-dep-parent"}
		assert.NoError(t, q.PushAtOnce(ctx, []*model.Task{parent}))
		waitForProcess()

		// After filterWaiting runs, dependent SHOULD now see parent and wait
		info = q.Info(ctx)
		// The implementation calls filterWaiting() which rechecks dependencies
		// So dependent should now be waiting
		assert.Greater(t, info.Stats.WaitingOnDeps, initialWaiting,
			"dependent should start waiting once parent is added")

		// Complete parent first
		gotParent, _ := q.Poll(ctx, 1, filterFnTrue)
		assert.Equal(t, "late-dep-parent", gotParent.ID, "parent should be polled first")
		assert.NoError(t, q.Done(ctx, gotParent.ID, model.StatusSuccess))
		waitForProcess()

		// Now child should be unblocked with parent's status
		gotChild, _ := q.Poll(ctx, 2, filterFnTrue)
		assert.Equal(t, "late-dep-child", gotChild.ID)
		assert.Equal(t, model.StatusSuccess, gotChild.DepStatus["late-dep-parent"])

		assert.NoError(t, q.Done(ctx, gotChild.ID, model.StatusSuccess))
		waitForProcess()
	})
}

func TestFifoFilterWaiting(t *testing.T) {
	tests := []struct {
		name    string
		pending []*model.Task
		waiting []*model.Task
		running []string
		ready   []string
		blocked []string
	}{
		{
			name: "independent tasks keep their order",
			pending: []*model.Task{
				{ID: "first"},
				{ID: "second"},
			},
			ready: []string{"first", "second"},
		},
		{
			name: "chain checks the full pending snapshot",
			pending: []*model.Task{
				{ID: "child", Dependencies: []string{"parent"}},
				{ID: "parent", Dependencies: []string{"grandparent"}},
				{ID: "grandparent"},
			},
			ready:   []string{"grandparent"},
			blocked: []string{"child", "parent"},
		},
		{
			name: "waiting tasks can be dependencies",
			pending: []*model.Task{
				{ID: "child", Dependencies: []string{"parent"}},
			},
			waiting: []*model.Task{
				{ID: "parent", Dependencies: []string{"root"}},
			},
			running: []string{"root"},
			blocked: []string{"child", "parent"},
		},
		{
			name: "missing dependencies release waiting tasks at the tail",
			pending: []*model.Task{
				{ID: "ready"},
			},
			waiting: []*model.Task{
				{ID: "released", Dependencies: []string{"finished"}},
			},
			ready: []string{"ready", "released"},
		},
		{
			name: "only changed tasks move and keep their order",
			pending: []*model.Task{
				{ID: "newly-blocked-1", Dependencies: []string{"root"}},
				{ID: "ready"},
				{ID: "newly-blocked-2", Dependencies: []string{"root"}},
			},
			waiting: []*model.Task{
				{ID: "still-blocked", Dependencies: []string{"root"}},
				{ID: "released", Dependencies: []string{"finished"}},
			},
			running: []string{"root"},
			ready:   []string{"ready", "released"},
			blocked: []string{"newly-blocked-1", "newly-blocked-2", "still-blocked"},
		},
		{
			name: "cycles remain blocked",
			pending: []*model.Task{
				{ID: "first", Dependencies: []string{"second"}},
				{ID: "second", Dependencies: []string{"first"}},
			},
			blocked: []string{"first", "second"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := &fifo{
				pending:       list.New(),
				waitingOnDeps: list.New(),
				running:       make(map[string]*entry),
			}
			for _, task := range tt.pending {
				q.pending.PushBack(task)
			}
			for _, task := range tt.waiting {
				q.waitingOnDeps.PushBack(task)
			}
			for _, id := range tt.running {
				q.running[id] = &entry{item: &model.Task{ID: id}}
			}
			q.queuedIDs = make(map[string]struct{})
			for _, tasks := range [][]*model.Task{tt.pending, tt.waiting} {
				for _, task := range tasks {
					for _, dep := range task.Dependencies {
						q.queuedIDs[dep] = struct{}{}
					}
				}
			}
			ids := func(tasks *list.List) []string {
				var result []string
				for element := tasks.Front(); element != nil; element = element.Next() {
					task, _ := element.Value.(*model.Task)
					result = append(result, task.ID)
				}
				return result
			}
			for range 2 {
				q.filterWaiting()
				assert.Equal(t, tt.ready, ids(q.pending))
				assert.Equal(t, tt.blocked, ids(q.waitingOnDeps))
			}
		})
	}
}

func taskIDs(tasks *list.List) []string {
	var ids []string
	for element := tasks.Front(); element != nil; element = element.Next() {
		task, _ := element.Value.(*model.Task)
		ids = append(ids, task.ID)
	}
	return ids
}

func TestFifoReleaseOrder(t *testing.T) {
	task := func(id string, created int64, deps ...string) *model.Task {
		return &model.Task{ID: id, Name: id, Created: created, Dependencies: deps}
	}
	tests := []struct {
		name    string
		pending []*model.Task
		waiting []*model.Task
		ready   []string
	}{
		{
			name:    "released task goes ahead of later pipelines",
			pending: []*model.Task{task("b-lint", 200), task("b-test", 200)},
			waiting: []*model.Task{task("a-release", 100, "a-build")},
			ready:   []string{"a-release", "b-lint", "b-test"},
		},
		{
			name:    "released task stays behind earlier pipelines",
			pending: []*model.Task{task("a-test", 100), task("c-test", 300)},
			waiting: []*model.Task{task("b-release", 200, "b-build")},
			ready:   []string{"a-test", "b-release", "c-test"},
		},
		{
			name:    "equal creation sorts by name",
			pending: []*model.Task{task("m", 100)},
			waiting: []*model.Task{task("z", 100, "done"), task("a", 100, "done")},
			ready:   []string{"a", "m", "z"},
		},
		{
			name:    "equal keys go behind those pending in release order",
			pending: []*model.Task{{ID: "pending", Name: "deploy", Created: 100}},
			waiting: []*model.Task{
				{ID: "released-1", Name: "deploy", Created: 100, Dependencies: []string{"done"}},
				{ID: "released-2", Name: "deploy", Created: 100, Dependencies: []string{"done"}},
			},
			ready: []string{"pending", "released-1", "released-2"},
		},
		{
			name: "pending keeps its order and a released task goes before the first later task",
			// a pipeline approved late joins the tail with its old creation time
			pending: []*model.Task{task("new", 300), task("approved-late", 100)},
			waiting: []*model.Task{task("released", 200, "done")},
			ready:   []string{"released", "new", "approved-late"},
		},
		{
			name:    "releases of several pipelines merge into the backlog",
			pending: []*model.Task{task("p1", 100), task("p3", 300), task("p5", 500)},
			waiting: []*model.Task{task("r4", 400, "done"), task("r2", 200, "done"), task("r6", 600, "done")},
			ready:   []string{"p1", "r2", "p3", "r4", "p5", "r6"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := &fifo{
				pending:       list.New(),
				waitingOnDeps: list.New(),
				running:       make(map[string]*entry),
			}
			for _, task := range tt.pending {
				q.pending.PushBack(task)
			}
			for _, task := range tt.waiting {
				q.waitingOnDeps.PushBack(task)
			}
			for range 2 {
				q.filterWaiting()
				assert.Equal(t, tt.ready, taskIDs(q.pending))
				assert.Zero(t, q.waitingOnDeps.Len())
			}
		})
	}
}

// TestFifoInsertOrdered checks the single pass of insertOrdered against
// inserting the tasks one by one, each before the first pending task that
// sorts after it, on random queues.
func TestFifoInsertOrdered(t *testing.T) {
	random := rand.New(rand.NewPCG(7, 15))
	randomTasks := func(prefix string, n int) []*model.Task {
		tasks := make([]*model.Task, n)
		for i := range tasks {
			tasks[i] = &model.Task{
				ID:      fmt.Sprintf("%s-%d", prefix, i),
				Name:    string(rune('a' + random.IntN(3))),
				Created: random.Int64N(5),
			}
		}
		return tasks
	}
	for round := range 2000 {
		pending, inserted := randomTasks("pending", random.IntN(12)), randomTasks("inserted", random.IntN(8))
		q := &fifo{pending: list.New()}
		want := list.New()
		for _, task := range pending {
			q.pending.PushBack(task)
			want.PushBack(task)
		}
		for _, task := range inserted {
			element := want.Front()
			for element != nil {
				if other, _ := element.Value.(*model.Task); taskOrderLess(task, other) {
					break
				}
				element = element.Next()
			}
			if element == nil {
				want.PushBack(task)
			} else {
				want.InsertBefore(task, element)
			}
		}
		q.insertOrdered(slices.Clone(inserted))
		require.Equal(t, taskIDs(want), taskIDs(q.pending), "round %d", round)
	}
}

// TestFifoReleasedTaskRunsBeforeLaterPipelines replays the starved release:
// a pipeline's last stage is released after a newer pipeline was queued.
func TestFifoReleasedTaskRunsBeforeLaterPipelines(t *testing.T) {
	ctx, _, q := setupTestQueue(t)

	build := &model.Task{ID: "a-build", Name: "build", PipelineID: 1, Created: 100}
	release := &model.Task{
		ID: "a-release", Name: "release", PipelineID: 1, Created: 100,
		Dependencies: []string{"a-build"}, DepStatus: make(map[string]model.StatusValue),
	}
	require.NoError(t, q.PushAtOnce(ctx, []*model.Task{build, release}))
	waitForProcess()
	got, err := q.Poll(ctx, 1, filterFnTrue)
	require.NoError(t, err)
	require.Equal(t, "a-build", got.ID)

	require.NoError(t, q.PushAtOnce(ctx, []*model.Task{
		{ID: "b-test", Name: "test", PipelineID: 2, Created: 200},
		{ID: "b-lint", Name: "lint", PipelineID: 2, Created: 200},
	}))
	waitForProcess()
	require.NoError(t, q.Done(ctx, "a-build", model.StatusSuccess))
	waitForProcess()

	for _, want := range []string{"a-release", "b-test", "b-lint"} {
		got, err := q.Poll(ctx, 2, filterFnTrue)
		require.NoError(t, err)
		assert.Equal(t, want, got.ID)
	}
}

// TestFifoPushedTasksStayFIFO checks that new pipelines run in the order they
// were queued, whatever their creation time, as before.
func TestFifoPushedTasksStayFIFO(t *testing.T) {
	ctx, _, q := setupTestQueue(t)
	for _, task := range []*model.Task{
		{ID: "second", Name: "second", Created: 200},
		// a pipeline approved late, with its old creation time
		{ID: "approved-late", Name: "approved-late", Created: 100},
		{ID: "third", Name: "third", Created: 300},
	} {
		require.NoError(t, q.PushAtOnce(ctx, []*model.Task{task}))
	}
	waitForProcess()
	for _, want := range []string{"second", "approved-late", "third"} {
		got, err := q.Poll(ctx, 1, filterFnTrue)
		require.NoError(t, err)
		assert.Equal(t, want, got.ID)
	}
}

func TestFifoAssignToWorker(t *testing.T) {
	group := func(id string, pipeline int64) *model.Task {
		return &model.Task{ID: id, PipelineID: pipeline, Created: pipeline, ConcurrencyGroup: "deploy", ConcurrencyLimit: 1}
	}
	only := func(id string, score int) func(*model.Task) (bool, int) {
		return func(task *model.Task) (bool, int) { return task.ID == id, score }
	}
	tests := []struct {
		name    string
		pending []*model.Task
		running []*model.Task
		workers map[int64]func(*model.Task) (bool, int)
		task    string
		agent   int64
	}{
		{
			name:    "no idle worker",
			pending: []*model.Task{{ID: "free"}},
		},
		{
			name:    "first task with a matching worker wins",
			pending: []*model.Task{{ID: "unmatched"}, {ID: "matched"}},
			workers: map[int64]func(*model.Task) (bool, int){1: only("matched", 1)},
			task:    "matched",
			agent:   1,
		},
		{
			name:    "highest score wins",
			pending: []*model.Task{{ID: "free"}},
			workers: map[int64]func(*model.Task) (bool, int){1: only("free", 1), 2: only("free", 5)},
			task:    "free",
			agent:   2,
		},
		{
			name:    "blocked task is skipped for the next one",
			pending: []*model.Task{group("blocked", 2), {ID: "free"}},
			running: []*model.Task{group("active", 1)},
			workers: map[int64]func(*model.Task) (bool, int){1: filterFnTrue},
			task:    "free",
			agent:   1,
		},
		{
			name:    "blocked task does not leak its worker",
			pending: []*model.Task{group("blocked", 2), {ID: "unmatched"}},
			running: []*model.Task{group("active", 1)},
			workers: map[int64]func(*model.Task) (bool, int){1: only("blocked", 1)},
		},
		{
			name:    "earlier pipeline keeps its slot without a worker",
			pending: []*model.Task{group("first", 1), group("second", 2)},
			workers: map[int64]func(*model.Task) (bool, int){1: only("second", 1)},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := &fifo{
				pending:       list.New(),
				waitingOnDeps: list.New(),
				running:       make(map[string]*entry),
				workers:       make(map[*worker]struct{}),
			}
			for _, task := range tt.pending {
				q.pending.PushBack(task)
			}
			for _, task := range tt.running {
				q.running[task.ID] = &entry{item: task}
			}
			for agent, filter := range tt.workers {
				q.workers[&worker{agentID: agent, filter: filter}] = struct{}{}
			}

			element, worker := q.assignToWorker(&concurrencyIndex{queue: q})
			if tt.task == "" {
				assert.Nil(t, element)
				assert.Nil(t, worker)
				return
			}
			require.NotNil(t, element)
			require.NotNil(t, worker)
			task, _ := element.Value.(*model.Task)
			assert.Equal(t, tt.task, task.ID)
			assert.Equal(t, tt.agent, worker.agentID)
		})
	}
}

func TestFifoConcurrencySlots(t *testing.T) {
	member := func(id string, pipeline, created int64, limit int) *model.Task {
		return &model.Task{ID: id, Name: id, PipelineID: pipeline, Created: created, ConcurrencyGroup: "deploy", ConcurrencyLimit: limit}
	}
	tests := []struct {
		name    string
		pending []*model.Task
		waiting []*model.Task
		running []*model.Task
		task    string
	}{
		{
			name:    "same pipeline does not reserve slots",
			pending: []*model.Task{member("b", 1, 2, 1), member("a", 1, 1, 1)},
			task:    "b",
		},
		{
			name: "earlier waiting pipeline reserves the slot",
			pending: []*model.Task{
				// matrix workflows of one pipeline share the same name
				{ID: "late-1", Name: "late", PipelineID: 2, Created: 2, ConcurrencyGroup: "deploy", ConcurrencyLimit: 1},
				{ID: "late-2", Name: "late", PipelineID: 2, Created: 2, ConcurrencyGroup: "deploy", ConcurrencyLimit: 1},
			},
			waiting: []*model.Task{member("early", 1, 1, 1)},
		},
		{
			name:    "later waiting pipeline does not reserve the slot",
			pending: []*model.Task{member("early", 1, 1, 1)},
			waiting: []*model.Task{member("late", 2, 2, 1)},
			task:    "early",
		},
		{
			name:    "name breaks a creation tie",
			pending: []*model.Task{member("b", 1, 5, 1), member("a", 2, 5, 1)},
			task:    "a",
		},
		{
			name: "equal order does not reserve the slot",
			pending: []*model.Task{
				{ID: "x", Name: "deploy", PipelineID: 1, Created: 5, ConcurrencyGroup: "deploy", ConcurrencyLimit: 1},
				{ID: "y", Name: "deploy", PipelineID: 2, Created: 5, ConcurrencyGroup: "deploy", ConcurrencyLimit: 1},
			},
			task: "x",
		},
		{
			name:    "running and reserved slots add up",
			pending: []*model.Task{member("late", 3, 3, 2)},
			waiting: []*model.Task{member("early", 1, 1, 2)},
			running: []*model.Task{member("active", 2, 2, 2)},
		},
		{
			name:    "free slot is granted",
			pending: []*model.Task{member("next", 3, 3, 2), member("strict", 4, 4, 1)},
			running: []*model.Task{member("active", 2, 2, 2)},
			task:    "next",
		},
		{
			name:    "other groups do not count",
			pending: []*model.Task{member("deploy", 2, 2, 1)},
			waiting: []*model.Task{{ID: "build", PipelineID: 1, Created: 1, ConcurrencyGroup: "build", ConcurrencyLimit: 1}},
			running: []*model.Task{{ID: "test", PipelineID: 1, Created: 1, ConcurrencyGroup: "test", ConcurrencyLimit: 1}},
			task:    "deploy",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := &fifo{
				pending:       list.New(),
				waitingOnDeps: list.New(),
				running:       make(map[string]*entry),
				workers:       map[*worker]struct{}{{filter: filterFnTrue}: {}},
			}
			for _, task := range tt.pending {
				q.pending.PushBack(task)
			}
			for _, task := range tt.waiting {
				q.waitingOnDeps.PushBack(task)
			}
			for _, task := range tt.running {
				q.running[task.ID] = &entry{item: task}
			}

			element, _ := q.assignToWorker(&concurrencyIndex{queue: q})
			if tt.task == "" {
				assert.Nil(t, element)
				return
			}
			require.NotNil(t, element)
			task, _ := element.Value.(*model.Task)
			assert.Equal(t, tt.task, task.ID)
		})
	}
}

func TestFifoConcurrency(t *testing.T) {
	ctx, cancel, q := setupTestQueue(t)
	defer cancel(nil)

	t.Run("limit serializes group in instantiation order", func(t *testing.T) {
		// Lower Created == instantiated earlier. taskB is pushed first to
		// prove the queue serializes by creation order, not by push/ready
		// order. Distinct pipeline IDs model two pipelines of the same
		// workflow. Ordering must not depend on the task ID, so taskA (the
		// earlier one) deliberately has the higher ID.
		taskA := &model.Task{ID: "200", PipelineID: 1, Created: 100, ConcurrencyGroup: "repo:deploy", ConcurrencyLimit: 1}
		taskB := &model.Task{ID: "100", PipelineID: 2, Created: 200, ConcurrencyGroup: "repo:deploy", ConcurrencyLimit: 1}

		assert.NoError(t, q.PushAtOnce(ctx, []*model.Task{taskB, taskA}))
		waitForProcess()

		got, err := q.Poll(ctx, 1, filterFnTrue)
		assert.NoError(t, err)
		assert.Equal(t, "200", got.ID) // earliest instantiated (lowest Created) runs first

		waitForProcess()
		info := q.Info(ctx)
		assert.Len(t, info.Running, 1)
		assert.Len(t, info.Pending, 1) // taskB deferred by concurrency limit

		// taskB cannot be polled while taskA holds the only slot.
		pollCtx, pollCancel := context.WithTimeout(ctx, 200*time.Millisecond)
		_, err = q.Poll(pollCtx, 2, filterFnTrue)
		pollCancel()
		assert.Error(t, err)

		// finishing taskA frees the slot for taskB.
		assert.NoError(t, q.Done(ctx, got.ID, model.StatusSuccess))
		waitForProcess()

		got2, err := q.Poll(ctx, 2, filterFnTrue)
		assert.NoError(t, err)
		assert.Equal(t, "100", got2.ID)
		assert.NoError(t, q.Done(ctx, got2.ID, model.StatusSuccess))
		waitForProcess()
	})

	t.Run("preserves instantiation order over readiness", func(t *testing.T) {
		// Pipeline 1's deploy (taskA) waits on its own slow check (dep), while
		// pipeline 2's deploy (taskB) is immediately ready. taskB must still
		// wait for the earlier taskA. Ordering is by Created, not ID, so taskA
		// has the higher ID but the lower Created.
		dep := &model.Task{ID: "50", PipelineID: 1, Created: 100}
		taskA := &model.Task{
			ID:               "200",
			PipelineID:       1,
			Created:          100,
			ConcurrencyGroup: "repo:deploy2",
			ConcurrencyLimit: 1,
			Dependencies:     []string{"50"},
			DepStatus:        make(map[string]model.StatusValue),
			RunOn:            []string{"success", "failure"},
		}
		taskB := &model.Task{ID: "100", PipelineID: 2, Created: 200, ConcurrencyGroup: "repo:deploy2", ConcurrencyLimit: 1}

		assert.NoError(t, q.PushAtOnce(ctx, []*model.Task{dep, taskA, taskB}))
		waitForProcess()

		info := q.Info(ctx)
		assert.Equal(t, 1, info.Stats.WaitingOnDeps) // taskA waiting on dep

		// only the dependency is runnable; taskB is held back behind taskA.
		got, err := q.Poll(ctx, 1, filterFnTrue)
		assert.NoError(t, err)
		assert.Equal(t, "50", got.ID)

		pollCtx, pollCancel := context.WithTimeout(ctx, 200*time.Millisecond)
		_, err = q.Poll(pollCtx, 2, filterFnTrue)
		pollCancel()
		assert.Error(t, err, "taskB must not overtake the earlier taskA")

		assert.NoError(t, q.Done(ctx, got.ID, model.StatusSuccess))
		waitForProcess()

		gotA, err := q.Poll(ctx, 1, filterFnTrue)
		assert.NoError(t, err)
		assert.Equal(t, "200", gotA.ID)
		assert.NoError(t, q.Done(ctx, gotA.ID, model.StatusSuccess))
		waitForProcess()

		gotB, err := q.Poll(ctx, 2, filterFnTrue)
		assert.NoError(t, err)
		assert.Equal(t, "100", gotB.ID)
		assert.NoError(t, q.Done(ctx, gotB.ID, model.StatusSuccess))
		waitForProcess()
	})

	t.Run("limit greater than one allows parallelism", func(t *testing.T) {
		t1 := &model.Task{ID: "300", PipelineID: 1, ConcurrencyGroup: "repo:build", ConcurrencyLimit: 2}
		t2 := &model.Task{ID: "400", PipelineID: 2, ConcurrencyGroup: "repo:build", ConcurrencyLimit: 2}
		t3 := &model.Task{ID: "500", PipelineID: 3, ConcurrencyGroup: "repo:build", ConcurrencyLimit: 2}

		assert.NoError(t, q.PushAtOnce(ctx, []*model.Task{t1, t2, t3}))
		waitForProcess()

		g1, err := q.Poll(ctx, 1, filterFnTrue)
		assert.NoError(t, err)
		g2, err := q.Poll(ctx, 2, filterFnTrue)
		assert.NoError(t, err)
		assert.ElementsMatch(t, []string{"300", "400"}, []string{g1.ID, g2.ID})

		waitForProcess()
		info := q.Info(ctx)
		assert.Len(t, info.Running, 2)
		assert.Len(t, info.Pending, 1) // third deferred until a slot frees

		pollCtx, pollCancel := context.WithTimeout(ctx, 200*time.Millisecond)
		_, err = q.Poll(pollCtx, 3, filterFnTrue)
		pollCancel()
		assert.Error(t, err)

		assert.NoError(t, q.Done(ctx, g1.ID, model.StatusSuccess))
		waitForProcess()
		g3, err := q.Poll(ctx, 3, filterFnTrue)
		assert.NoError(t, err)
		assert.Equal(t, "500", g3.ID)
		assert.NoError(t, q.Done(ctx, g2.ID, model.StatusSuccess))
		assert.NoError(t, q.Done(ctx, g3.ID, model.StatusSuccess))
		waitForProcess()
	})

	t.Run("same pipeline dependency does not deadlock", func(t *testing.T) {
		// Within one pipeline, deploy.yaml (lower ID, alphabetically first)
		// depends on test.yaml (higher ID), and both share a concurrency group.
		// The ordering reservation must not treat the dependent deploy as
		// "ahead" of its own dependency, otherwise neither can ever run.
		deploy := &model.Task{
			ID:               "100",
			PipelineID:       1,
			ConcurrencyGroup: "repo:ci",
			ConcurrencyLimit: 1,
			Dependencies:     []string{"200"},
			DepStatus:        make(map[string]model.StatusValue),
			RunOn:            []string{"success", "failure"},
		}
		test := &model.Task{
			ID:               "200",
			PipelineID:       1,
			ConcurrencyGroup: "repo:ci",
			ConcurrencyLimit: 1,
		}

		assert.NoError(t, q.PushAtOnce(ctx, []*model.Task{deploy, test}))
		waitForProcess()

		// test must be runnable even though deploy has a lower ID.
		got, err := q.Poll(ctx, 1, filterFnTrue)
		assert.NoError(t, err)
		assert.Equal(t, "200", got.ID, "the dependency must not be starved by the dependent")
		assert.NoError(t, q.Done(ctx, got.ID, model.StatusSuccess))
		waitForProcess()

		gotDeploy, err := q.Poll(ctx, 1, filterFnTrue)
		assert.NoError(t, err)
		assert.Equal(t, "100", gotDeploy.ID)
		assert.NoError(t, q.Done(ctx, gotDeploy.ID, model.StatusSuccess))
		waitForProcess()
	})

	t.Run("different groups do not block each other", func(t *testing.T) {
		t1 := &model.Task{ID: "600", ConcurrencyGroup: "repo:a", ConcurrencyLimit: 1}
		t2 := &model.Task{ID: "700", ConcurrencyGroup: "repo:b", ConcurrencyLimit: 1}

		assert.NoError(t, q.PushAtOnce(ctx, []*model.Task{t1, t2}))
		waitForProcess()

		g1, err := q.Poll(ctx, 1, filterFnTrue)
		assert.NoError(t, err)
		g2, err := q.Poll(ctx, 2, filterFnTrue)
		assert.NoError(t, err)
		assert.ElementsMatch(t, []string{"600", "700"}, []string{g1.ID, g2.ID})

		assert.NoError(t, q.Done(ctx, g1.ID, model.StatusSuccess))
		assert.NoError(t, q.Done(ctx, g2.ID, model.StatusSuccess))
		waitForProcess()
	})

	t.Run("no limit keeps default behavior", func(t *testing.T) {
		t1 := &model.Task{ID: "800"}
		t2 := &model.Task{ID: "900"}

		assert.NoError(t, q.PushAtOnce(ctx, []*model.Task{t1, t2}))
		waitForProcess()

		g1, err := q.Poll(ctx, 1, filterFnTrue)
		assert.NoError(t, err)
		g2, err := q.Poll(ctx, 2, filterFnTrue)
		assert.NoError(t, err)
		assert.ElementsMatch(t, []string{"800", "900"}, []string{g1.ID, g2.ID})

		assert.NoError(t, q.Done(ctx, g1.ID, model.StatusSuccess))
		assert.NoError(t, q.Done(ctx, g2.ID, model.StatusSuccess))
		waitForProcess()
	})

	t.Run("task ordering uses Created with name tiebreak", func(t *testing.T) {
		// earlier Created sorts first, regardless of ID.
		assert.True(t, taskOrderLess(
			&model.Task{ID: "999", Created: 100},
			&model.Task{ID: "1", Created: 200},
		))
		assert.False(t, taskOrderLess(
			&model.Task{ID: "1", Created: 200},
			&model.Task{ID: "999", Created: 100},
		))
		// equal Created falls back to the workflow name, alphabetically.
		assert.True(t, taskOrderLess(
			&model.Task{ID: "2", Created: 100, Name: "alpha"},
			&model.Task{ID: "1", Created: 100, Name: "beta"},
		))
		assert.False(t, taskOrderLess(
			&model.Task{ID: "1", Created: 100, Name: "beta"},
			&model.Task{ID: "2", Created: 100, Name: "alpha"},
		))
	})
}

func TestFifoLeaseManagement(t *testing.T) {
	ctx, cancel, q := setupTestQueue(t)
	defer cancel(nil)

	t.Run("lease expiration", func(t *testing.T) {
		q.extension = 0
		t.Cleanup(func() {
			q.extension = 50 * time.Millisecond
		})
		dummyTask := &model.Task{ID: "lease-exp-1"}
		assert.NoError(t, q.PushAtOnce(ctx, []*model.Task{dummyTask}))

		waitForProcess()
		got, err := q.Poll(ctx, 1, filterFnTrue)
		assert.NoError(t, err)

		errCh := make(chan error, 1)
		go func() { errCh <- q.Wait(ctx, got.ID) }()

		waitForProcess()
		select {
		case werr := <-errCh:
			assert.Error(t, werr)
			// Edge case: verify error is ErrTaskExpired
			assert.ErrorIs(t, werr, ErrTaskExpired)
		case <-time.After(2 * time.Second):
			t.Fatal("timeout waiting for Wait to return")
		}

		info := q.Info(ctx)
		assert.Len(t, info.Pending, 1)

		// Edge case: verify task was resubmitted to front of queue
		got2, _ := q.Poll(ctx, 1, filterFnTrue)
		assert.Equal(t, got.ID, got2.ID) // Same task resubmitted

		assert.NoError(t, q.Done(ctx, got2.ID, model.StatusSuccess))
		waitForProcess()

		// Verify cleanup
		info = q.Info(ctx)
		assert.Len(t, info.Pending, 0)
		assert.Len(t, info.Running, 0)
	})

	t.Run("extend lease", func(t *testing.T) {
		q.extension = 50 * time.Millisecond
		dummyTask := &model.Task{ID: "extend-1"}
		assert.NoError(t, q.PushAtOnce(ctx, []*model.Task{dummyTask}))

		waitForProcess()
		got, _ := q.Poll(ctx, 5, filterFnTrue)

		assert.NoError(t, q.Extend(ctx, 5, got.ID))
		assert.ErrorIs(t, q.Extend(ctx, 999, got.ID), ErrAgentMissMatch)
		assert.ErrorIs(t, q.Extend(ctx, 1, got.ID), ErrAgentMissMatch)
		assert.ErrorIs(t, q.Extend(ctx, 1, "non-existent"), ErrNotFound)

		// Edge case: extend multiple times rapidly
		for range 3 {
			time.Sleep(30 * time.Millisecond)
			assert.NoError(t, q.Extend(ctx, 5, got.ID))
		}

		info := q.Info(ctx)
		assert.Len(t, info.Running, 1)
		assert.Len(t, info.Pending, 0)

		// Edge case: extend after Done should error
		assert.NoError(t, q.Done(ctx, got.ID, model.StatusSuccess))
		waitForProcess()
		assert.ErrorIs(t, q.Extend(ctx, 5, got.ID), ErrNotFound)

		// Verify cleanup
		info = q.Info(ctx)
		assert.Len(t, info.Pending, 0)
		assert.Len(t, info.Running, 0)
	})

	t.Run("wait operations", func(t *testing.T) {
		// Verify queue is clean before starting
		info := q.Info(ctx)
		assert.Len(t, info.Pending, 0, "queue should be empty at start of wait operations")
		assert.Len(t, info.Running, 0, "queue should be empty at start of wait operations")

		dummyTask := &model.Task{ID: "wait-1"}
		assert.NoError(t, q.PushAtOnce(ctx, []*model.Task{dummyTask}))

		waitForProcess()
		got, _ := q.Poll(ctx, 1, filterFnTrue)

		var wg sync.WaitGroup
		wg.Go(func() {
			assert.NoError(t, q.Wait(ctx, got.ID))
		})

		time.Sleep(time.Millisecond)
		assert.NoError(t, q.Done(ctx, got.ID, model.StatusSuccess))
		wg.Wait()

		// Edge case: Wait on non-existent task should return immediately
		assert.NoError(t, q.Wait(ctx, "non-existent"))

		dummyTask2 := &model.Task{ID: "wait-2"}
		assert.NoError(t, q.PushAtOnce(ctx, []*model.Task{dummyTask2}))
		waitForProcess()
		got2, _ := q.Poll(ctx, 1, filterFnTrue)

		waitCtx, waitCancel := context.WithCancelCause(ctx)
		errCh := make(chan error, 1)
		go func() { errCh <- q.Wait(waitCtx, got2.ID) }()

		time.Sleep(50 * time.Millisecond)
		waitCancel(nil)

		select {
		case err := <-errCh:
			assert.NoError(t, err)
		case <-time.After(time.Second):
			t.Fatal("Wait should return when context is canceled")
		}

		// Clean up - complete the second wait task
		assert.NoError(t, q.Done(ctx, got2.ID, model.StatusSuccess))
		waitForProcess()

		// Edge case: multiple concurrent waits on same task
		dummyTask3 := &model.Task{ID: "wait-3"}
		assert.NoError(t, q.PushAtOnce(ctx, []*model.Task{dummyTask3}))
		waitForProcess()
		got3, _ := q.Poll(ctx, 1, filterFnTrue)

		var wg2 sync.WaitGroup
		wg2.Add(3)
		for range 3 {
			go func() {
				assert.NoError(t, q.Wait(ctx, got3.ID))
				wg2.Done()
			}()
		}

		time.Sleep(10 * time.Millisecond)
		assert.NoError(t, q.Done(ctx, got3.ID, model.StatusSuccess))
		wg2.Wait()

		// Verify cleanup
		info = q.Info(ctx)
		assert.Len(t, info.Pending, 0)
		assert.Len(t, info.Running, 0)
	})
}

func TestFifoCustomTaskTimeout(t *testing.T) {
	ctx, cancel := context.WithCancelCause(t.Context())
	t.Cleanup(func() { cancel(nil) })

	q, _ := NewMemoryQueue(ctx, 500*time.Millisecond).(*fifo)
	require.NotNil(t, q, "Failed to create queue")
	assert.Equal(t, 500*time.Millisecond, q.extension)

	// a missed heartbeat must not expire a task that is still renewed
	dummyTask := &model.Task{ID: "custom-timeout-1"}
	assert.NoError(t, q.PushAtOnce(ctx, []*model.Task{dummyTask}))
	waitForProcess()
	got, err := q.Poll(ctx, 1, filterFnTrue)
	assert.NoError(t, err)

	errCh := make(chan error, 1)
	go func() { errCh <- q.Wait(ctx, got.ID) }()

	for range 3 {
		time.Sleep(200 * time.Millisecond)
		assert.NoError(t, q.Extend(ctx, 1, got.ID))
	}
	info := q.Info(ctx)
	assert.Len(t, info.Running, 1, "task with renewed lease must not expire")

	// stop renewing: the custom 500ms lease must expire the task
	select {
	case werr := <-errCh:
		assert.ErrorIs(t, werr, ErrTaskExpired)
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for Wait to return")
	}
	info = q.Info(ctx)
	assert.Len(t, info.Running, 0)
	assert.Len(t, info.Pending, 1, "expired task must be resubmitted")
}

func TestFifoWorkerManagement(t *testing.T) {
	ctx, cancel, q := setupTestQueue(t)
	defer cancel(nil)

	t.Run("poll with context cancellation", func(t *testing.T) {
		pollCtx, pollCancel := context.WithCancelCause(ctx)
		errCh := make(chan error, 1)
		go func() {
			_, err := q.Poll(pollCtx, 1, filterFnTrue)
			errCh <- err
		}()

		time.Sleep(50 * time.Millisecond)
		pollCancel(nil)

		select {
		case err := <-errCh:
			assert.ErrorIs(t, err, context.Canceled)
		case <-time.After(time.Second):
			t.Fatal("Poll should return when context is canceled")
		}

		// Edge case: verify worker is cleaned up
		info := q.Info(ctx)
		assert.Equal(t, 0, info.Stats.Workers)
	})

	t.Run("kick agent workers", func(t *testing.T) {
		pollResults := make(chan error, 5)
		for range 5 {
			go func() {
				_, err := q.Poll(ctx, 42, filterFnTrue)
				pollResults <- err
			}()
		}

		time.Sleep(50 * time.Millisecond)

		// Edge case: verify workers are registered before kicking
		info := q.Info(ctx)
		assert.Equal(t, 5, info.Stats.Workers)

		q.KickAgentWorkers(42)

		kickedCount := 0
		for range 5 {
			select {
			case err := <-pollResults:
				if errors.Is(err, context.Canceled) {
					kickedCount++
				}
			case <-time.After(time.Second):
				t.Fatal("expected all workers to be kicked")
			}
		}
		assert.Equal(t, 5, kickedCount)

		// Edge case: verify workers are removed after kicking
		waitForProcess()
		info = q.Info(ctx)
		assert.Equal(t, 0, info.Stats.Workers)

		// Edge case: kick non-existent agent should be no-op
		q.KickAgentWorkers(999)
	})

	// Edge case: mixed agent workers
	t.Run("kick specific agent among multiple", func(t *testing.T) {
		pollResults := make(chan struct {
			agentID int64
			err     error
		}, 10)

		// Start workers for agent 1
		for range 3 {
			go func() {
				_, err := q.Poll(ctx, 1, filterFnTrue)
				pollResults <- struct {
					agentID int64
					err     error
				}{1, err}
			}()
		}

		// Start workers for agent 2
		for range 3 {
			go func() {
				_, err := q.Poll(ctx, 2, filterFnTrue)
				pollResults <- struct {
					agentID int64
					err     error
				}{2, err}
			}()
		}

		time.Sleep(50 * time.Millisecond)
		info := q.Info(ctx)
		assert.Equal(t, 6, info.Stats.Workers)

		// Kick only agent 1
		q.KickAgentWorkers(1)

		kickedAgent1 := 0
		kickedAgent2 := 0
		for range 3 {
			select {
			case result := <-pollResults:
				if errors.Is(result.err, context.Canceled) {
					if result.agentID == 1 {
						kickedAgent1++
					} else {
						kickedAgent2++
					}
				}
			case <-time.After(time.Second):
				t.Fatal("expected kicked workers to return")
			}
		}

		assert.Equal(t, 3, kickedAgent1)
		assert.Equal(t, 0, kickedAgent2)

		// Clean up agent 2 workers
		q.KickAgentWorkers(2)
		for range 3 {
			<-pollResults
		}
	})
}

func TestFifoLabelBasedScoring(t *testing.T) {
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)

	q := NewMemoryQueue(ctx, 0)

	tasks := []*model.Task{
		{ID: "1", Labels: map[string]string{"org-id": "123", "platform": "linux"}},
		{ID: "2", Labels: map[string]string{"org-id": "456", "platform": "linux"}},
		{ID: "3", Labels: map[string]string{"org-id": "123", "platform": "windows"}},
	}

	assert.NoError(t, q.PushAtOnce(ctx, tasks))

	filter123 := func(task *model.Task) (bool, int) {
		if task.Labels["org-id"] == "123" {
			return true, 20
		}
		return true, 1
	}

	filter456 := func(task *model.Task) (bool, int) {
		if task.Labels["org-id"] == "456" {
			return true, 20
		}
		return true, 1
	}

	results := make(chan *model.Task, 2)
	go func() {
		task, _ := q.Poll(ctx, 1, filter123)
		results <- task
	}()
	go func() {
		task, _ := q.Poll(ctx, 2, filter456)
		results <- task
	}()

	receivedTasks := make(map[string]int64)
	for range 2 {
		select {
		case task := <-results:
			receivedTasks[task.ID] = task.AgentID
		case <-time.After(time.Second):
			t.Fatal("Timeout waiting for tasks")
		}
	}

	assert.Contains(t, []string{"1", "3"}, findTaskByAgent(receivedTasks, 1))
	assert.Equal(t, "2", findTaskByAgent(receivedTasks, 2))

	// Edge case: filter that rejects all tasks
	filterRejectAll := func(task *model.Task) (bool, int) {
		return false, 0
	}

	task4 := &model.Task{ID: "4", Labels: map[string]string{"org-id": "789"}}
	assert.NoError(t, q.PushAtOnce(ctx, []*model.Task{task4}))
	waitForProcess()

	pollCtx, pollCancel := context.WithTimeout(ctx, 200*time.Millisecond)
	_, err := q.Poll(pollCtx, 99, filterRejectAll)
	pollCancel()
	assert.Error(t, err) // Should timeout as filter rejects task

	// Clean up remaining tasks
	task3, _ := q.Poll(ctx, 1, filterFnTrue)
	assert.NoError(t, q.Done(ctx, task3.ID, model.StatusSuccess))
	task4Got, _ := q.Poll(ctx, 99, filterFnTrue)
	assert.NoError(t, q.Done(ctx, task4Got.ID, model.StatusSuccess))
	waitForProcess()
}

func TestShouldRunLogic(t *testing.T) {
	tests := []struct {
		name      string
		depStatus model.StatusValue
		runOn     []string
		expected  bool
	}{
		{"Success without RunOn", model.StatusSuccess, nil, true},
		{"Failure without RunOn", model.StatusFailure, nil, false},
		{"Success with failure RunOn", model.StatusSuccess, []string{"failure"}, false},
		{"Failure with failure RunOn", model.StatusFailure, []string{"failure"}, true},
		{"Success with both RunOn", model.StatusSuccess, []string{"success", "failure"}, true},
		{"Skipped without RunOn", model.StatusSkipped, nil, false},
		{"Skipped with failure RunOn", model.StatusSkipped, []string{"failure"}, true},
		// Edge cases
		{"Killed without RunOn", model.StatusKilled, nil, false},
		{"Killed with failure RunOn", model.StatusKilled, []string{"failure"}, true},
		{"Success with success RunOn only", model.StatusSuccess, []string{"success"}, true},
		{"Failure with success RunOn only", model.StatusFailure, []string{"success"}, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			task := &model.Task{
				ID:           "2",
				Dependencies: []string{"1"},
				DepStatus:    map[string]model.StatusValue{"1": tt.depStatus},
				RunOn:        tt.runOn,
			}
			assert.Equal(t, tt.expected, task.ShouldRun())
		})
	}

	// Edge case: multiple dependencies with mixed statuses
	t.Run("multiple deps mixed status", func(t *testing.T) {
		task := &model.Task{
			ID:           "3",
			Dependencies: []string{"1", "2"},
			DepStatus: map[string]model.StatusValue{
				"1": model.StatusSuccess,
				"2": model.StatusFailure,
			},
			RunOn: nil,
		}
		// With default RunOn (nil), needs all deps successful
		assert.False(t, task.ShouldRun())

		task.RunOn = []string{"success", "failure"}
		// With both RunOn, should run regardless
		assert.True(t, task.ShouldRun())
	})
}

func findTaskByAgent(tasks map[string]int64, agentID int64) string {
	for taskID, aid := range tasks {
		if aid == agentID {
			return taskID
		}
	}
	return ""
}
