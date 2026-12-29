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

package scenarios

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.woodpecker-ci.org/woodpecker/v3/e2e/setup"
	forge_types "go.woodpecker-ci.org/woodpecker/v3/server/forge/types"
	"go.woodpecker-ci.org/woodpecker/v3/server/model"
	"go.woodpecker-ci.org/woodpecker/v3/server/pipeline"
)

var (
	// The build takes a second so that on the old order, the newer build runs
	// a whole second before the older release: start times are in seconds.
	queueOrderBuild = []byte(`
skip_clone: true
steps:
  - name: build
    image: dummy
    commands:
      - echo build
    environment:
      SLEEP: "1s"
`)

	queueOrderRelease = []byte(`
skip_clone: true
depends_on: [build]
steps:
  - name: release
    image: dummy
    commands:
      - echo release
`)
)

// TestReleasedWorkflowRunsBeforeLaterPipelines queues an older and a newer
// pipeline on an agent with one slot. When the older build has finished, the
// older pipeline's release workflow must run before the newer pipeline's
// build, instead of waiting for it at the tail of the queue.
func TestReleasedWorkflowRunsBeforeLaterPipelines(t *testing.T) {
	env := setup.StartServer(t.Context(), t, []*forge_types.FileMeta{
		{Name: ".woodpecker/build.yaml", Data: queueOrderBuild},
		{Name: ".woodpecker/release.yaml", Data: queueOrderRelease},
	})
	agent := setup.StartAgent(t, env.GRPCAddr, setup.WithCapacity(1))
	setup.WaitForAgentRegistered(t, env.Store, agent)

	// queue both pipelines before anything starts, the older one first
	env.Queue.Pause()
	older, err := pipeline.Create(t.Context(), env.Store, env.Fixtures.Repo, env.DummyPipeline(model.EventPush))
	require.NoError(t, err)
	waitForNextSecond(t, env, older)
	draft := env.DummyPipeline(model.EventPush)
	draft.Commit = "cafebabe"
	newer, err := pipeline.Create(t.Context(), env.Store, env.Fixtures.Repo, draft)
	require.NoError(t, err)
	env.Queue.Resume()

	olderBuild := finishedWorkflow(t, env, older, "build")
	olderRelease := finishedWorkflow(t, env, older, "release")
	newerBuild := finishedWorkflow(t, env, newer, "build")
	require.LessOrEqual(t, olderBuild.Finished, newerBuild.Started, "the older build did not run first")
	assert.LessOrEqual(t, olderRelease.Started, newerBuild.Started,
		"the older pipeline's release started after the newer pipeline's build")
}

// waitForNextSecond waits until a pipeline created now would be created after
// the given one: pipelines are ordered by their creation time in seconds.
func waitForNextSecond(t *testing.T, env *setup.ServerEnv, p *model.Pipeline) {
	t.Helper()
	stored, err := env.Store.GetPipeline(p.ID)
	require.NoError(t, err)
	time.Sleep(time.Until(time.Unix(stored.Created+1, 0)))
}

// finishedWorkflow waits for the pipeline to succeed and returns its workflow
// of the given name.
func finishedWorkflow(t *testing.T, env *setup.ServerEnv, p *model.Pipeline, name string) *model.Workflow {
	t.Helper()
	finished := setup.WaitForPipeline(t, env.Store, p.ID)
	require.Equal(t, model.StatusSuccess, finished.Status)
	workflows, err := env.Store.WorkflowGetTree(finished)
	require.NoError(t, err)
	for _, workflow := range workflows {
		if workflow.Name == name {
			return workflow
		}
	}
	require.Failf(t, "workflow not found", "pipeline %d has no workflow %q", p.ID, name)
	return nil
}
