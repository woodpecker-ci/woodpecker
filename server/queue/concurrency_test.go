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

package queue

import (
	"container/list"
	"testing"

	"github.com/stretchr/testify/require"

	"go.woodpecker-ci.org/woodpecker/v3/server/model"
)

func TestConcurrencyIndexStarts(t *testing.T) {
	tests := []struct {
		name              string
		first, second     *model.Task
		allowedAfterStart bool
	}{
		{
			name:   "same pipeline running task consumes a slot",
			first:  &model.Task{ID: "a", Name: "a", PipelineID: 1, ConcurrencyGroup: "deploy", ConcurrencyLimit: 1},
			second: &model.Task{ID: "b", Name: "b", PipelineID: 1, ConcurrencyGroup: "deploy", ConcurrencyLimit: 1},
		},
		{
			name:   "running task from an earlier pipeline consumes a slot",
			first:  &model.Task{ID: "a", Name: "deploy", PipelineID: 1, ConcurrencyGroup: "deploy", ConcurrencyLimit: 1},
			second: &model.Task{ID: "b", Name: "deploy", PipelineID: 2, ConcurrencyGroup: "deploy", ConcurrencyLimit: 1},
		},
		{
			name:              "reservation becomes running without double counting",
			first:             &model.Task{ID: "a", Created: 1, PipelineID: 1, ConcurrencyGroup: "deploy", ConcurrencyLimit: 2},
			second:            &model.Task{ID: "b", Created: 2, PipelineID: 2, ConcurrencyGroup: "deploy", ConcurrencyLimit: 2},
			allowedAfterStart: true,
		},
		{
			name:   "unlimited start before lazy index construction",
			first:  &model.Task{ID: "a", PipelineID: 1, ConcurrencyGroup: "deploy"},
			second: &model.Task{ID: "b", PipelineID: 2, ConcurrencyGroup: "deploy", ConcurrencyLimit: 1},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := &fifo{
				pending: list.New(), waitingOnDeps: list.New(), running: make(map[string]*entry),
				workers: map[*worker]struct{}{{filter: filterFnTrue}: {}, {filter: filterFnTrue}: {}},
			}
			q.pending.PushBack(tt.first)
			q.pending.PushBack(tt.second)
			index := &concurrencyIndex{queue: q}
			element, worker := q.assignToWorker(index)
			require.NotNil(t, element)
			require.Same(t, tt.first, element.Value)
			index.start(tt.first)
			q.pending.Remove(element)
			delete(q.workers, worker)
			q.running[tt.first.ID] = &entry{item: tt.first}
			element, _ = q.assignToWorker(index)
			require.Equal(t, tt.allowedAfterStart, element != nil)
		})
	}
}

func tiedPipelineTasks(crossGroup bool) (ready, waiting []*model.Task) {
	member := func(id, name, group string, pipeline int64) *model.Task {
		return &model.Task{ID: id, Name: name, PipelineID: pipeline, Created: 5, ConcurrencyGroup: group, ConcurrencyLimit: 1}
	}
	if crossGroup {
		ready = []*model.Task{member("1", "z", "H", 1), member("3", "y", "G", 2)}
		waiting = []*model.Task{member("2", "a", "G", 1), member("4", "b", "H", 2)}
	} else {
		ready = []*model.Task{member("1", "test", "G", 1), member("3", "test", "G", 2)}
		waiting = []*model.Task{member("2", "deploy", "G", 1), member("4", "deploy", "G", 2)}
	}
	for i, task := range waiting {
		task.Dependencies = []string{ready[i].ID}
		task.DepStatus = make(map[string]model.StatusValue)
		task.RunOn = []string{"success"}
	}
	return ready, waiting
}

func TestConcurrencyIndexTiedPipelines(t *testing.T) {
	for _, tt := range []struct {
		name       string
		crossGroup bool
	}{
		{name: "same group"},
		{name: "cross group", crossGroup: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			q := &fifo{pending: list.New(), waitingOnDeps: list.New(), running: make(map[string]*entry)}
			ready, waiting := tiedPipelineTasks(tt.crossGroup)
			q.waitingOnDeps.PushBack(waiting[0])
			q.waitingOnDeps.PushBack(waiting[1])
			q.pending.PushBack(ready[1])
			q.pending.PushBack(ready[0])

			index := &concurrencyIndex{queue: q}
			require.True(t, index.canRun(ready[0]))
			require.False(t, index.canRun(ready[1]))
		})
	}
}

func TestConcurrencyIndexUnlimitedMembers(t *testing.T) {
	q := &fifo{pending: list.New(), waitingOnDeps: list.New(), running: make(map[string]*entry)}
	task := &model.Task{ID: "limited", PipelineID: 2, Created: 2, ConcurrencyGroup: "deploy", ConcurrencyLimit: 1}
	q.pending.PushBack(task)
	q.waitingOnDeps.PushBack(&model.Task{ID: "unlimited", PipelineID: 1, Created: 1, ConcurrencyGroup: "deploy"})
	require.False(t, (&concurrencyIndex{queue: q}).canRun(task))
	q.waitingOnDeps.Init()
	q.running["unlimited"] = &entry{item: &model.Task{ID: "unlimited", ConcurrencyGroup: "deploy"}}
	require.False(t, (&concurrencyIndex{queue: q}).canRun(task))
}

func TestConcurrencyIndexLazy(t *testing.T) {
	q := &fifo{pending: list.New(), waitingOnDeps: list.New(), running: make(map[string]*entry)}
	task := &model.Task{ID: "unlimited"}
	q.pending.PushBack(task)
	index := &concurrencyIndex{queue: q}
	require.True(t, index.canRun(task))
	index.start(task)
	require.Nil(t, index.slots, "unlimited scheduling must not build an index")
}

func TestConcurrencyIndexFullGroup(t *testing.T) {
	q := &fifo{pending: list.New(), waitingOnDeps: list.New(), running: make(map[string]*entry)}
	low := &model.Task{ID: "low", PipelineID: 2, ConcurrencyGroup: "deploy", ConcurrencyLimit: 1}
	high := &model.Task{ID: "high", PipelineID: 1, ConcurrencyGroup: "deploy", ConcurrencyLimit: 2}
	q.pending.PushBack(low)
	q.pending.PushBack(high)
	q.running["active"] = &entry{item: &model.Task{ID: "active", ConcurrencyGroup: "deploy"}}
	index := &concurrencyIndex{queue: q}
	require.False(t, index.canRun(low))
	require.True(t, index.canRun(high), "use the group's maximum candidate limit, not the first limit")
	q.running["other"] = &entry{item: &model.Task{ID: "other", ConcurrencyGroup: "deploy"}}
	index = &concurrencyIndex{queue: q}
	require.False(t, index.canRun(low))
	require.False(t, index.canRun(high))
	require.Empty(t, index.slots, "fully occupied groups need no ordered index")
	delete(q.running, "other")
	require.True(t, (&concurrencyIndex{queue: q}).canRun(high), "the next tick rebuilds occupancy")
}

func TestConcurrencyCounts(t *testing.T) {
	counts := make(concurrencyCounts, 8)
	counts.init()
	for end := range 8 {
		require.Equal(t, end, counts.prefix(end))
	}
	counts.remove(0)
	counts.remove(3)
	counts.remove(6)
	for end, want := range []int{0, 0, 1, 2, 2, 3, 4, 4} {
		require.Equal(t, want, counts.prefix(end))
	}
}

// startNext applies one assignment in the same tick as the previous starts.
func startNext(t *testing.T, index *concurrencyIndex, want *model.Task) int64 {
	t.Helper()
	q := index.queue
	element, w := q.assignToWorker(index)
	require.NotNil(t, element)
	require.Same(t, want, element.Value)
	want.AgentID = w.agentID
	index.start(want)
	q.pending.Remove(element)
	delete(q.workers, w)
	q.running[want.ID] = &entry{item: want}
	return w.agentID
}

func TestConcurrencyPerAgentStarts(t *testing.T) {
	for _, tt := range []struct {
		name  string
		limit int
	}{
		{name: "one task per agent", limit: 1},
		{name: "two tasks per agent", limit: 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			q := &fifo{pending: list.New(), running: make(map[string]*entry), workers: make(map[*worker]struct{})}
			for _, id := range []int64{1, 2} {
				for range 3 {
					q.workers[&worker{agentID: id, filter: filterFnTrue}] = struct{}{}
				}
			}
			index := &concurrencyIndex{queue: q}
			for _, id := range []string{"a", "b", "c", "d", "e"} {
				q.pending.PushBack(&model.Task{ID: id, ConcurrencyGroup: "build", ConcurrencyPerAgent: tt.limit})
			}
			counts := make(map[int64]int)
			for range 2 * tt.limit {
				task, _ := q.pending.Front().Value.(*model.Task)
				counts[startNext(t, index, task)]++
			}
			require.Equal(t, map[int64]int{1: tt.limit, 2: tt.limit}, counts)
			element, _ := q.assignToWorker(index)
			require.Nil(t, element)
			require.Nil(t, index.slots)
		})
	}
}

func TestConcurrencyPerAgentMixedStarts(t *testing.T) {
	q := &fifo{pending: list.New(), waitingOnDeps: list.New(), running: make(map[string]*entry), workers: make(map[*worker]struct{})}
	for range 5 {
		q.workers[&worker{agentID: 1, filter: filterFnTrue}] = struct{}{}
	}
	first := &model.Task{ID: "first", ConcurrencyGroup: "build", ConcurrencyLimit: 4}
	strict := &model.Task{ID: "strict", ConcurrencyGroup: "build", ConcurrencyPerAgent: 1}
	second := &model.Task{ID: "second", ConcurrencyGroup: "build", ConcurrencyPerAgent: 2}
	third := &model.Task{ID: "third", ConcurrencyGroup: "build", ConcurrencyLimit: 4}
	fourth := &model.Task{ID: "fourth", ConcurrencyGroup: "build", ConcurrencyPerAgent: 3}
	for _, task := range []*model.Task{first, strict, second, third, fourth} {
		q.pending.PushBack(task)
	}
	// Both fleet-only starts count, even though the first precedes the
	// snapshot and the third ignores the second task's per-agent limit.
	index := &concurrencyIndex{queue: q}
	startNext(t, index, first)
	require.Nil(t, index.perAgent)
	startNext(t, index, second)
	startNext(t, index, third)
	element, _ := q.assignToWorker(index)
	require.Nil(t, element)
}

func TestConcurrencyPerAgentScoring(t *testing.T) {
	q := &fifo{pending: list.New(), running: map[string]*entry{
		"running": {item: &model.Task{ConcurrencyGroup: "build", AgentID: 1}},
		"lint":    {item: &model.Task{AgentID: 1}},
	}, workers: map[*worker]struct{}{
		{agentID: 1, filter: func(task *model.Task) (bool, int) {
			require.NotEqual(t, "build", task.ConcurrencyGroup)
			return true, 10
		}}: {},
		{agentID: 2, filter: filterFnTrue}: {},
	}}
	build := &model.Task{ID: "build", ConcurrencyGroup: "build", ConcurrencyPerAgent: 1}
	light := &model.Task{ID: "light", ConcurrencyGroup: "light", ConcurrencyPerAgent: 1}
	q.pending.PushBack(build)
	q.pending.PushBack(&model.Task{ID: "blocked", ConcurrencyGroup: "build", ConcurrencyPerAgent: 1})
	q.pending.PushBack(light)
	index := &concurrencyIndex{queue: q}
	require.Equal(t, int64(2), startNext(t, index, build))
	require.Equal(t, int64(1), startNext(t, index, light))
}

func TestConcurrencyPerAgentReservations(t *testing.T) {
	for _, tt := range []struct {
		name         string
		limit        int
		youngerFirst bool
		canOvertake  bool
		canOverlap   bool
	}{
		{name: "one slot preserves creation order despite reversed arrival", limit: 1, youngerFirst: true},
		{name: "two slots leave the idle agent waiting for the reservation", limit: 2, canOverlap: true},
		{name: "three slots let the younger task start first", limit: 3, canOvertake: true, canOverlap: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			older := &model.Task{ID: "older", PipelineID: 1, Created: 1, ConcurrencyGroup: "build", ConcurrencyLimit: tt.limit, ConcurrencyPerAgent: 1}
			younger := &model.Task{ID: "younger", PipelineID: 2, Created: 2, ConcurrencyGroup: "build", ConcurrencyLimit: tt.limit, ConcurrencyPerAgent: 1}
			q := &fifo{pending: list.New(), waitingOnDeps: list.New(), running: map[string]*entry{
				"running": {item: &model.Task{ConcurrencyGroup: "build", AgentID: 1}},
			}, workers: map[*worker]struct{}{
				{agentID: 1, filter: onlyTask(older)}:   {},
				{agentID: 2, filter: onlyTask(younger)}: {},
			}}
			q.pending.PushBack(older)
			q.pending.PushBack(younger)
			if tt.youngerFirst {
				q.pending.MoveToFront(q.pending.Back())
			}

			// The older task can only run on the busy agent.
			index := &concurrencyIndex{queue: q}
			if tt.canOvertake {
				startNext(t, index, younger)
			} else {
				element, _ := q.assignToWorker(index)
				require.Nil(t, element)
			}

			delete(q.running, "running")
			index = &concurrencyIndex{queue: q}
			startNext(t, index, older)
			if tt.canOvertake {
				return
			}
			if !tt.canOverlap {
				element, _ := q.assignToWorker(index)
				require.Nil(t, element)
				delete(q.running, older.ID)
				index = &concurrencyIndex{queue: q}
			}
			startNext(t, index, younger)
		})
	}
}

func TestConcurrencyPerAgentTiedPipelines(t *testing.T) {
	q := &fifo{pending: list.New(), waitingOnDeps: list.New(), running: make(map[string]*entry)}
	ready, waiting := tiedPipelineTasks(false)
	for i := range waiting {
		waiting[i].ConcurrencyLimit = 0
		waiting[i].ConcurrencyPerAgent = 1
		q.waitingOnDeps.PushBack(waiting[i])
		q.pending.PushFront(ready[i])
	}

	index := &concurrencyIndex{queue: q}
	require.True(t, index.canRun(ready[0]))
	require.False(t, index.canRun(ready[1]))
}

func TestConcurrencyPerAgentOnlyReservesFleetOrder(t *testing.T) {
	for _, tt := range []struct {
		name    string
		reverse bool
	}{
		{name: "older task arrives first"},
		{name: "younger task arrives first", reverse: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			q := &fifo{pending: list.New(), waitingOnDeps: list.New(), running: make(map[string]*entry)}
			older := &model.Task{ID: "older", PipelineID: 1, Created: 1, ConcurrencyGroup: "build", ConcurrencyPerAgent: 1}
			younger := &model.Task{ID: "younger", PipelineID: 2, Created: 2, ConcurrencyGroup: "build", ConcurrencyLimit: 1}
			q.pending.PushBack(older)
			q.pending.PushBack(younger)
			if tt.reverse {
				q.pending.MoveToFront(q.pending.Back())
			}
			index := &concurrencyIndex{queue: q}
			require.False(t, index.canRun(younger))
			require.True(t, index.canRun(older))
			index.start(older)
			require.False(t, index.canRun(younger))
		})
	}
}
