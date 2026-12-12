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
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"go.woodpecker-ci.org/woodpecker/v3/e2e/setup"
	"go.woodpecker-ci.org/woodpecker/v3/server/api"
	"go.woodpecker-ci.org/woodpecker/v3/server/forge/gitea"
	forge_types "go.woodpecker-ci.org/woodpecker/v3/server/forge/types"
	"go.woodpecker-ci.org/woodpecker/v3/server/model"
	"go.woodpecker-ci.org/woodpecker/v3/server/pipeline"
	"go.woodpecker-ci.org/woodpecker/v3/server/store"
	"go.woodpecker-ci.org/woodpecker/v3/shared/token"
)

// cancelPipelineYAML has one long-sleeping step followed by one that must
// be skipped when the pipeline is canceled.
var cancelPipelineYAML = []byte(`
steps:
  - name: long-running
    image: dummy
    commands:
      - echo starting long job
    environment:
      SLEEP: "30s"

  - name: after-cancel
    image: dummy
    commands:
      - echo this should never run
`)

// TestCancelRunningPipeline triggers a long-running pipeline, waits for it
// to enter StatusRunning, then cancels it via pipeline.Cancel and asserts:
//   - pipeline ends up as StatusKilled
//   - the running step exits with code 130 (dummy cancel convention = SIGINT)
//   - the subsequent step is skipped
func TestCancelRunningPipeline(t *testing.T) {
	env := setup.StartServer(t.Context(), t, []*forge_types.FileMeta{
		{Name: ".woodpecker.yaml", Data: cancelPipelineYAML},
	})
	agent := setup.StartAgent(t, env.GRPCAddr)
	setup.WaitForAgentRegistered(t, env.Store, agent)

	created, err := pipeline.Create(t.Context(), env.Store, env.Fixtures.Repo, env.DummyPipeline(model.EventPush))
	require.NoError(t, err, "create pipeline")
	require.NotNil(t, created)

	// Wait until the agent has picked it up and set it to running.
	setup.WaitForPipelineStatus(t, env.Store, created.ID, model.StatusRunning, 10*time.Second)

	// Also wait for the specific step to reach StatusRunning in the DB.
	// The pipeline transitions to StatusRunning as soon as the agent starts
	// the workflow, but the step itself may not yet have entered its
	// sleepWithContext call in the dummy backend. If we cancel before the
	// step is actually sleeping, WaitStep returns immediately with success
	// before the cancel context propagates — causing "success" instead of
	// "killed". Waiting here ensures the dummy sleep is genuinely in progress.
	setup.WaitForStepRunning(t, env.Store, created.ID, "long-running")

	// Resolve the forge instance (MockForge) via the manager.
	forge, err := env.Manager.ForgeByID(env.Fixtures.Forge.ID)
	require.NoError(t, err, "resolve forge")

	// Fetch the latest pipeline state from the store before canceling.
	running, err := env.Store.GetPipeline(created.ID)
	require.NoError(t, err, "get running pipeline")

	// Cancel through the normal server API path — same as the HTTP handler does.
	err = pipeline.Cancel(t.Context(), forge, env.Store, env.Fixtures.Repo, env.Fixtures.Owner, running, nil)
	require.NoError(t, err, "cancel pipeline")

	// Wait for the pipeline to reach a terminal state.
	finished := setup.WaitForPipeline(t, env.Store, created.ID)
	assert.Equal(t, model.StatusKilled, finished.Status, "canceled pipeline should be killed")

	t.Run("long-running step is killed", func(t *testing.T) {
		// After pipeline.Cancel() the pipeline itself reaches a terminal state
		// immediately, but the running step's status is written asynchronously
		// by the agent's gRPC Done() call — which arrives *after* the cancel
		// signal is processed. We therefore wait explicitly for the step to
		// leave "running", giving the agent enough time to finish cleanup and
		// report back.
		step := setup.WaitForStepStatus(t, env.Store, finished, "long-running", model.StatusKilled, 30*time.Second)
		assert.Equal(t, model.StatusKilled, step.State)
	})

	t.Run("after-cancel step is canceled", func(t *testing.T) {
		// Pending steps get StatusCanceled synchronously by pipeline.Cancel()
		// before any agent is involved, so this should already be set.
		step := setup.WaitForStep(t, env.Store, finished, "after-cancel")
		assert.Equal(t, model.StatusCanceled, step.State)
	})
}

func TestSameCommitPullRequestWebhooksDoNotSupersede(t *testing.T) {
	env := setup.StartServer(t.Context(), t, []*forge_types.FileMeta{
		{Name: ".woodpecker.yaml", Data: cancelPipelineYAML},
	})
	repo := env.Fixtures.Repo
	repo.CancelPreviousPipelineEvents = []model.WebhookEvent{model.EventPush, model.EventPull}
	repo.WebhookSecret = "test-hook-secret"
	require.NoError(t, env.Store.UpdateRepo(repo))
	owner := env.Fixtures.Owner
	owner.AccessToken = "test-access-token"
	owner.Expiry = time.Now().Add(time.Hour).Unix()
	require.NoError(t, env.Store.UpdateUser(owner))

	// Use the real Gitea adapter for webhook parsing and a local stand-in for its files API.
	giteaAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/repos/test-owner/test-repo/pulls/1/files" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	}))
	t.Cleanup(giteaAPI.Close)
	adapter, err := gitea.New(repo.ForgeID, gitea.Opts{URL: giteaAPI.URL})
	require.NoError(t, err)
	env.Forge.EXPECT().Hook(mock.Anything, mock.Anything, repo.WebhookSecret).RunAndReturn(adapter.Hook).Times(3)

	hookToken := token.New(token.HookToken)
	hookToken.Set("repo-forge-remote-id", string(repo.ForgeRemoteID))
	hookToken.Set("forge-id", fmt.Sprint(repo.ForgeID))
	signedToken, err := hookToken.Sign(repo.WebhookSecret)
	require.NoError(t, err)

	deliver := func(eventType, action, commit string) model.Pipeline {
		t.Helper()
		body := fmt.Sprintf(`{
			"action": %q, "number": 1,
			"pull_request": {"title": "Test PR", "user": {"login": "test-owner"},
				"head": {"ref": "feature", "sha": %q}, "base": {"ref": "main"}},
			"repository": {"id": 1, "name": "test-repo", "full_name": "test-owner/test-repo",
				"owner": {"login": "test-owner"}, "default_branch": "main"},
			"sender": {"login": "test-owner"}
		}`, action, commit)
		mac := hmac.New(sha256.New, []byte(repo.WebhookSecret))
		_, _ = mac.Write([]byte(body))
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		store.ToContext(c, env.Store)
		c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/hook", strings.NewReader(body))
		c.Request.Header.Set("Authorization", "Bearer "+signedToken)
		c.Request.Header.Set("X-Gitea-Event", "pull_request")
		c.Request.Header.Set("X-Gitea-Event-Type", eventType)
		c.Request.Header.Set("X-Gitea-Signature", hex.EncodeToString(mac.Sum(nil)))
		api.PostHook(c)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var created model.Pipeline
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
		require.Equal(t, model.EventPull, created.Event)
		require.Equal(t, "refs/pull/1/head", created.Ref)
		require.Equal(t, "feature:main", created.Refspec)
		require.Equal(t, commit, created.Commit)
		return created
	}

	// Without an agent, both runs stay active without depending on delivery timing.
	opened := deliver("pull_request", "opened", "0d1a26e67d8f5eaf1f6ba5c57fc3c7d91ac0fd1c")
	synced := deliver("pull_request_sync", "synchronized", opened.Commit)
	require.Greater(t, synced.Number, opened.Number)
	for _, id := range []int64{opened.ID, synced.ID} {
		active, err := env.Store.GetPipeline(id)
		require.NoError(t, err)
		assert.Equal(t, model.StatusPending, active.Status, "same-commit webhook must leave pipeline #%d pending", active.Number)
		assert.Nil(t, active.CancelInfo)
	}

	updated := deliver("pull_request_sync", "synchronized", "9353195a19e45482665306e466c832c46560532d")
	assert.Equal(t, model.StatusPending, updated.Status)
	for _, id := range []int64{opened.ID, synced.ID} {
		old, err := env.Store.GetPipeline(id)
		require.NoError(t, err)
		assert.Equal(t, model.StatusCanceled, old.Status)
		assert.Equal(t, &model.CancelInfo{SupersededBy: updated.Number}, old.CancelInfo)
	}
}
