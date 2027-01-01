// Copyright 2024 Woodpecker Authors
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

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"go.woodpecker-ci.org/woodpecker/v3/pipeline/frontend/metadata"
	"go.woodpecker-ci.org/woodpecker/v3/server"
	forge_mocks "go.woodpecker-ci.org/woodpecker/v3/server/forge/mocks"
	forge_types "go.woodpecker-ci.org/woodpecker/v3/server/forge/types"
	"go.woodpecker-ci.org/woodpecker/v3/server/model"
	"go.woodpecker-ci.org/woodpecker/v3/server/pubsub/memory"
	queue_mocks "go.woodpecker-ci.org/woodpecker/v3/server/queue/mocks"
	"go.woodpecker-ci.org/woodpecker/v3/server/router/middleware/session"
	"go.woodpecker-ci.org/woodpecker/v3/server/scheduler"
	config_service_mocks "go.woodpecker-ci.org/woodpecker/v3/server/services/config/mocks"
	log_mocks "go.woodpecker-ci.org/woodpecker/v3/server/services/log/mocks"
	manager_mocks "go.woodpecker-ci.org/woodpecker/v3/server/services/mocks"
	registry_service_mocks "go.woodpecker-ci.org/woodpecker/v3/server/services/registry/mocks"
	secret_service_mocks "go.woodpecker-ci.org/woodpecker/v3/server/services/secret/mocks"
	store_mocks "go.woodpecker-ci.org/woodpecker/v3/server/store/mocks"
	"go.woodpecker-ci.org/woodpecker/v3/server/store/types"
)

var fakePipeline = &model.Pipeline{
	ID:     2,
	Number: 2,
	Status: model.StatusSuccess,
}

func TestGetPipelines(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("should get pipelines", func(t *testing.T) {
		pipelines := []*model.Pipeline{fakePipeline}

		mockStore := store_mocks.NewMockStore(t)
		mockStore.On("GetPipelineList", mock.Anything, mock.Anything, mock.Anything).Return(pipelines, nil)

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Set("store", mockStore)

		GetPipelines(c)

		mockStore.AssertCalled(t, "GetPipelineList", mock.Anything, mock.Anything, mock.Anything)
		assert.Equal(t, http.StatusOK, c.Writer.Status())
	})

	t.Run("should not parse pipeline filter", func(t *testing.T) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request, _ = http.NewRequest(http.MethodDelete, "/?before=2023-01-16&after=2023-01-15", nil)

		GetPipelines(c)

		assert.Equal(t, http.StatusBadRequest, c.Writer.Status())
	})

	t.Run("should parse pipeline filter", func(t *testing.T) {
		pipelines := []*model.Pipeline{fakePipeline}

		mockStore := store_mocks.NewMockStore(t)
		mockStore.On("GetPipelineList", mock.Anything, mock.Anything, mock.Anything).Return(pipelines, nil)

		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Set("store", mockStore)
		c.Request, _ = http.NewRequest(http.MethodDelete, "/?2023-01-16T15:00:00Z&after=2023-01-15T15:00:00Z", nil)

		GetPipelines(c)

		assert.Equal(t, http.StatusOK, c.Writer.Status())
	})

	t.Run("should parse pipeline filter with tz offset", func(t *testing.T) {
		pipelines := []*model.Pipeline{fakePipeline}

		mockStore := store_mocks.NewMockStore(t)
		mockStore.On("GetPipelineList", mock.Anything, mock.Anything, mock.Anything).Return(pipelines, nil)

		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Set("store", mockStore)
		c.Request, _ = http.NewRequest(http.MethodDelete, "/?before=2023-01-16T15:00:00%2B01:00&after=2023-01-15T15:00:00%2B01:00", nil)

		GetPipelines(c)

		assert.Equal(t, http.StatusOK, c.Writer.Status())
	})

	t.Run("should filter pipelines by events", func(t *testing.T) {
		pipelines := []*model.Pipeline{fakePipeline}
		mockStore := store_mocks.NewMockStore(t)
		mockStore.On("GetPipelineList", mock.Anything, mock.Anything, mock.Anything).Return(pipelines, nil)

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Set("store", mockStore)
		c.Request, _ = http.NewRequest(http.MethodGet, "/?event=push,pull_request", nil)

		GetPipelines(c)

		mockStore.AssertCalled(t, "GetPipelineList", mock.Anything, mock.Anything, &model.PipelineFilter{
			Events: model.WebhookEventList{model.EventPush, model.EventPull},
		})
		assert.Equal(t, http.StatusOK, c.Writer.Status())
	})
}

func TestDownloadStepLogs(t *testing.T) {
	gin.SetMode(gin.TestMode)

	repo := &model.Repo{ID: 1, Owner: "woodpecker-ci", Name: "woodpecker"}
	pipeline := &model.Pipeline{ID: 2, Number: 42}
	step := &model.Step{ID: 3, PipelineID: pipeline.ID, Name: "build"}
	logs := []*model.LogEntry{
		{StepID: step.ID, Line: 0, Data: []byte("first line")},
		{StepID: step.ID, Line: 1, Data: []byte("\x1b[31msecond line\x1b[0m")},
	}

	mockLogStore := log_mocks.NewMockService(t)
	mockLogStore.On("LogFind", mock.Anything, step).Return(logs, nil)

	originalLogStore := server.Config.Services.LogStore
	server.Config.Services.LogStore = mockLogStore
	t.Cleanup(func() {
		server.Config.Services.LogStore = originalLogStore
	})

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Set("repo", repo)
	c.Set("pipeline", pipeline)
	c.Set("step", step)

	DownloadStepLogs(c)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "text/plain; charset=utf-8", w.Header().Get("Content-Type"))
	assert.Equal(t, "attachment; filename=woodpecker-ci-woodpecker-42-build.log", w.Header().Get("Content-Disposition"))
	assert.Equal(t, "first line\n\x1b[31msecond line\x1b[0m", w.Body.String())
}

func TestDeleteStepLogs(t *testing.T) {
	gin.SetMode(gin.TestMode)

	setLogStore := func(t *testing.T) *log_mocks.MockService {
		mockLogStore := log_mocks.NewMockService(t)
		originalLogStore := server.Config.Services.LogStore
		server.Config.Services.LogStore = mockLogStore
		t.Cleanup(func() {
			server.Config.Services.LogStore = originalLogStore
		})
		return mockLogStore
	}

	t.Run("deletes through the log store", func(t *testing.T) {
		step := &model.Step{ID: 3, State: model.StatusSuccess}
		mockLogStore := setLogStore(t)
		mockLogStore.On("LogDelete", mock.Anything, step).Return(nil)

		// the store must not be used to delete logs, the configured log store may not be the database
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Set("store", store_mocks.NewMockStore(t))
		c.Set("step", step)

		DeleteStepLogs(c)

		assert.Equal(t, http.StatusNoContent, c.Writer.Status())
	})

	t.Run("returns the log store error", func(t *testing.T) {
		step := &model.Step{ID: 3, State: model.StatusFailure}
		mockLogStore := setLogStore(t)
		mockLogStore.On("LogDelete", mock.Anything, step).Return(assert.AnError)

		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Set("store", store_mocks.NewMockStore(t))
		c.Set("step", step)

		DeleteStepLogs(c)

		assert.Equal(t, http.StatusInternalServerError, c.Writer.Status())
	})

	t.Run("does not delete logs of a running step", func(t *testing.T) {
		step := &model.Step{ID: 3, State: model.StatusRunning}
		setLogStore(t)

		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Set("store", store_mocks.NewMockStore(t))
		c.Set("step", step)

		DeleteStepLogs(c)

		assert.Equal(t, http.StatusUnprocessableEntity, c.Writer.Status())
	})
}

func TestDeletePipeline(t *testing.T) {
	gin.SetMode(gin.TestMode)

	steps := []*model.Step{{ID: 3, PipelineID: fakePipeline.ID}, {ID: 4, PipelineID: fakePipeline.ID}}

	setLogStore := func(t *testing.T) *log_mocks.MockService {
		mockLogStore := log_mocks.NewMockService(t)
		originalLogStore := server.Config.Services.LogStore
		server.Config.Services.LogStore = mockLogStore
		t.Cleanup(func() {
			server.Config.Services.LogStore = originalLogStore
		})
		return mockLogStore
	}

	t.Run("should delete pipeline", func(t *testing.T) {
		mockStore := store_mocks.NewMockStore(t)
		mockStore.On("StepList", fakePipeline.ID).Return(steps, nil)
		mockStore.On("DeletePipeline", mock.Anything).Return(nil)

		// the logs may live outside the database, so they are deleted through the log store
		mockLogStore := setLogStore(t)
		mockLogStore.On("LogDelete", mock.Anything, steps[0]).Return(nil)
		mockLogStore.On("LogDelete", mock.Anything, steps[1]).Return(nil)

		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Set("store", mockStore)
		c.Set("pipeline", fakePipeline)

		DeletePipeline(c)

		mockStore.AssertCalled(t, "DeletePipeline", mock.Anything)
		assert.Equal(t, http.StatusNoContent, c.Writer.Status())
	})

	t.Run("should keep the pipeline if its logs cannot be deleted", func(t *testing.T) {
		mockStore := store_mocks.NewMockStore(t)
		mockStore.On("StepList", fakePipeline.ID).Return(steps, nil)

		mockLogStore := setLogStore(t)
		mockLogStore.On("LogDelete", mock.Anything, steps[0]).Return(assert.AnError)
		mockLogStore.On("LogDelete", mock.Anything, steps[1]).Return(nil)

		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Set("store", mockStore)
		c.Set("pipeline", fakePipeline)

		DeletePipeline(c)

		mockStore.AssertNotCalled(t, "DeletePipeline", mock.Anything)
		assert.Equal(t, http.StatusInternalServerError, c.Writer.Status())
	})

	t.Run("should not delete pending", func(t *testing.T) {
		fakePipeline := *fakePipeline
		fakePipeline.Status = model.StatusPending

		mockStore := store_mocks.NewMockStore(t)

		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Set("store", mockStore)
		c.Set("pipeline", &fakePipeline)

		DeletePipeline(c)

		mockStore.AssertNotCalled(t, "DeletePipeline", mock.Anything)
		assert.Equal(t, http.StatusUnprocessableEntity, c.Writer.Status())
	})
}

func TestGetPipelineMetadata(t *testing.T) {
	gin.SetMode(gin.TestMode)

	prevPipeline := &model.Pipeline{
		ID:     1,
		Number: 1,
		Status: model.StatusFailure,
	}

	fakeRepo := &model.Repo{ID: 1}

	mockForge := forge_mocks.NewMockForge(t)
	mockForge.On("Config").Return(metadata.Forge{Type: "mock", URL: "https://codeberg.org", Host: "codeberg.org"})

	mockManager := manager_mocks.NewMockManager(t)
	mockManager.On("ForgeFromRepo", fakeRepo).Return(mockForge, nil)
	server.Config.Services.Manager = mockManager

	mockStore := store_mocks.NewMockStore(t)
	mockStore.On("GetPipelineLastBefore", mock.Anything, mock.Anything, int64(2)).Return(prevPipeline, nil)

	t.Run("PipelineMetadata", func(t *testing.T) {
		t.Run("should get pipeline metadata", func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Set("store", mockStore)
			c.Set("forge", mockForge)
			c.Set("repo", fakeRepo)
			c.Set("pipeline", fakePipeline)

			GetPipelineMetadata(c)

			assert.Equal(t, http.StatusOK, w.Code)

			var response metadata.Metadata
			err := json.Unmarshal(w.Body.Bytes(), &response)
			assert.NoError(t, err)

			assert.Equal(t, int64(1), response.Repo.ID)
			assert.Equal(t, int64(2), response.Curr.Number)
			assert.Equal(t, int64(1), response.Prev.Number)
		})
	})
}

func TestCancelPipeline(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("should cancel running pipeline", func(t *testing.T) {
		runningPipeline := &model.Pipeline{
			ID:     2,
			Number: 2,
			Status: model.StatusRunning,
		}

		fakeRepo := &model.Repo{ID: 1}
		fakeUser := &model.User{Login: "testuser"}

		mockForge := forge_mocks.NewMockForge(t)
		mockStore := store_mocks.NewMockStore(t)
		mockStore.On("WorkflowGetTree", mock.Anything).Return([]*model.Workflow{}, nil)
		mockStore.On("UpdatePipeline", mock.Anything).Return(nil)

		mockManager := manager_mocks.NewMockManager(t)
		mockManager.On("ForgeFromRepo", fakeRepo).Return(mockForge, nil)
		server.Config.Services.Manager = mockManager
		server.Config.Services.Scheduler = scheduler.NewScheduler(t.Context(), mockStore, nil, memory.New())

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Set("store", mockStore)
		c.Set("repo", fakeRepo)
		c.Set("user", fakeUser)
		c.Set("pipeline", runningPipeline)

		CancelPipeline(c)

		assert.Equal(t, http.StatusNoContent, c.Writer.Status())
	})
}

func TestCreatePipeline(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// 1. normal: config fetch succeeds (no error, returns config) -> success
	t.Run("normal workflow - config can be read", func(t *testing.T) {
		mockStore := store_mocks.NewMockStore(t)
		mockConfigService := config_service_mocks.NewMockService(t)
		mockSecretService := secret_service_mocks.NewMockService(t)
		mockRegistryService := registry_service_mocks.NewMockService(t)

		fakeRepo := &model.Repo{ID: 1, UserID: 1, FullName: "test/repo"}
		fakeUser := &model.User{ID: 1, Login: "testuser", Email: "test@example.com", Avatar: "avatar.png", Hash: "hash123"}
		fakeCommit := &model.Commit{SHA: "abc123", ForgeURL: "https://example.com/commit/abc123"}

		mockForge := forge_mocks.NewMockForge(t)
		mockForge.On("Config").Return(metadata.Forge{Type: "mock", URL: "https://example.com", Host: "example.com"}).Maybe()
		mockForge.On("BranchHead", mock.Anything, fakeUser, fakeRepo, "main").Return(fakeCommit, nil)
		mockForge.On("Netrc", fakeUser, fakeRepo).Return(&model.Netrc{
			Machine:  "example.com",
			Login:    "testuser",
			Password: "testpass",
		}, nil).Maybe()
		mockForge.On("Status", mock.Anything, fakeUser, fakeRepo, mock.Anything, mock.Anything).Return(nil).Maybe()

		mockSecretService.On("SecretListPipeline", mock.Anything, fakeRepo, mock.Anything, mock.Anything, mock.Anything).Return([]*model.Secret{}, nil).Maybe()
		mockRegistryService.On("RegistryListPipeline", mock.Anything, fakeRepo, mock.Anything, mock.Anything).Return([]*model.Registry{}, nil).Maybe()

		mockManager := manager_mocks.NewMockManager(t)
		mockManager.On("ForgeFromRepo", fakeRepo).Return(mockForge, nil)
		mockManager.On("ConfigServiceFromRepo", fakeRepo).Return(mockConfigService)
		mockManager.On("SecretServiceFromRepo", fakeRepo).Return(mockSecretService).Maybe()
		mockManager.On("RegistryServiceFromRepo", fakeRepo).Return(mockRegistryService).Maybe()
		mockManager.On("EnvironmentService").Return(nil).Maybe()
		server.Config.Services.Manager = mockManager

		mockQueue := queue_mocks.NewMockQueue(t)
		mockQueue.On("Push", mock.Anything, mock.Anything).Return(nil).Maybe()
		mockQueue.On("PushAtOnce", mock.Anything, mock.Anything).Return(nil).Maybe()
		server.Config.Services.Scheduler = scheduler.NewScheduler(t.Context(), mockStore, mockQueue, memory.New())

		// mimic the valid config data
		configData := []*forge_types.FileMeta{
			{Name: ".woodpecker.yml", Data: []byte("when:\n  event: manual\nsteps:\n  test:\n    image: alpine:latest\n    commands:\n      - echo test")},
		}
		mockConfigService.On("Fetch", mock.Anything, mockForge, fakeUser, fakeRepo, mock.Anything, mock.Anything, false).Return(configData, nil)

		mockStore.On("GetUser", int64(1)).Return(fakeUser, nil)
		mockStore.On("CreatePipeline", mock.Anything).Return(nil)
		mockStore.On("GetPipelineLastBefore", fakeRepo, "main", mock.Anything).Return(nil, types.ErrRecordNotExist).Maybe()
		mockStore.On("ConfigPersist", mock.Anything).Return(&model.Config{ID: 1}, nil).Maybe()
		mockStore.On("ConfigFindIdentical", mock.Anything, mock.Anything).Return(nil, nil).Maybe()
		mockStore.On("PipelineConfigCreate", mock.Anything).Return(nil).Maybe()
		mockStore.On("WorkflowsCreate", mock.Anything).Return(nil)
		mockStore.On("UpdatePipeline", mock.Anything).Return(nil).Maybe()
		mockStore.On("OrgGet", mock.Anything).Return(&model.Org{}, nil).Maybe()

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Set("store", mockStore)
		c.Set("repo", fakeRepo)
		c.Set("user", fakeUser)

		c.Request, _ = http.NewRequest(http.MethodPost, "", io.NopCloser(bytes.NewBufferString(`{"branch": "main"}`)))
		c.Request.Header.Set("Content-Type", "application/json")

		CreatePipeline(c)

		// verify the config service was called successfully (no error, returns config)
		mockConfigService.AssertCalled(t, "Fetch", mock.Anything, mockForge, fakeUser, fakeRepo, mock.Anything, mock.Anything, false)
		mockForge.AssertCalled(t, "BranchHead", mock.Anything, fakeUser, fakeRepo, "main")
		mockStore.AssertCalled(t, "GetUser", int64(1))
		mockStore.AssertCalled(t, "CreatePipeline", mock.Anything)
	})

	t.Run("tag mode", func(t *testing.T) {
		mockStore := store_mocks.NewMockStore(t)
		mockConfigService := config_service_mocks.NewMockService(t)
		mockSecretService := secret_service_mocks.NewMockService(t)
		mockRegistryService := registry_service_mocks.NewMockService(t)
		fakeRepo := &model.Repo{ID: 1, UserID: 1, FullName: "test/repo"}
		fakeUser := &model.User{ID: 1, Login: "testuser", Email: "test@example.com", Avatar: "avatar.png", Hash: "hash123"}
		fakeCommit := &model.Commit{SHA: "full-tag-sha", ForgeURL: "https://example.com/commit/full-tag-sha"}

		mockForge := forge_mocks.NewMockForge(t)
		mockForge.On("Config").Return(metadata.Forge{Type: "mock", URL: "https://example.com", Host: "example.com"}).Maybe()
		mockForge.On("TagHead", mock.Anything, fakeUser, fakeRepo, "v1.0.0").Return(fakeCommit, nil)
		mockForge.On("Netrc", fakeUser, fakeRepo).Return(&model.Netrc{Machine: "example.com", Login: "testuser", Password: "testpass"}, nil).Maybe()
		mockForge.On("Status", mock.Anything, fakeUser, fakeRepo, mock.Anything, mock.Anything).Return(nil).Maybe()
		mockSecretService.On("SecretListPipeline", mock.Anything, fakeRepo, mock.Anything, mock.Anything, mock.Anything).Return([]*model.Secret{}, nil).Maybe()
		mockRegistryService.On("RegistryListPipeline", mock.Anything, fakeRepo, mock.Anything, mock.Anything).Return([]*model.Registry{}, nil).Maybe()

		mockManager := manager_mocks.NewMockManager(t)
		mockManager.On("ForgeFromRepo", fakeRepo).Return(mockForge, nil)
		mockManager.On("ConfigServiceFromRepo", fakeRepo).Return(mockConfigService)
		mockManager.On("SecretServiceFromRepo", fakeRepo).Return(mockSecretService).Maybe()
		mockManager.On("RegistryServiceFromRepo", fakeRepo).Return(mockRegistryService).Maybe()
		mockManager.On("EnvironmentService").Return(nil).Maybe()
		server.Config.Services.Manager = mockManager

		mockQueue := queue_mocks.NewMockQueue(t)
		mockQueue.On("Push", mock.Anything, mock.Anything).Return(nil).Maybe()
		mockQueue.On("PushAtOnce", mock.Anything, mock.Anything).Return(nil).Maybe()
		server.Config.Services.Scheduler = scheduler.NewScheduler(t.Context(), mockStore, mockQueue, memory.New())
		configData := []*forge_types.FileMeta{{Name: ".woodpecker.yml", Data: []byte("when:\n  event: manual\nsteps:\n  test:\n    image: alpine:latest")}}
		mockConfigService.On("Fetch", mock.Anything, mockForge, fakeUser, fakeRepo, mock.Anything, mock.Anything, false).Return(configData, nil)
		mockStore.On("GetUser", int64(1)).Return(fakeUser, nil)
		mockStore.On("CreatePipeline", mock.MatchedBy(func(p *model.Pipeline) bool {
			return p.Event == model.EventManual && p.Ref == "refs/tags/v1.0.0" && p.TagTitle == "v1.0.0" && p.Branch == "" && p.Commit == fakeCommit.SHA
		})).Return(nil)
		mockStore.On("GetPipelineLastBefore", fakeRepo, "", mock.Anything).Return(nil, types.ErrRecordNotExist).Maybe()
		mockStore.On("ConfigPersist", mock.Anything).Return(&model.Config{ID: 1}, nil).Maybe()
		mockStore.On("ConfigFindIdentical", mock.Anything, mock.Anything).Return(nil, nil).Maybe()
		mockStore.On("PipelineConfigCreate", mock.Anything).Return(nil).Maybe()
		mockStore.On("WorkflowsCreate", mock.Anything).Return(nil)
		mockStore.On("UpdatePipeline", mock.Anything).Return(nil).Maybe()
		mockStore.On("OrgGet", mock.Anything).Return(&model.Org{}, nil).Maybe()

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Set("store", mockStore)
		c.Set("repo", fakeRepo)
		c.Set("user", fakeUser)
		c.Request, _ = http.NewRequest(http.MethodPost, "", io.NopCloser(bytes.NewBufferString(`{"tag":"v1.0.0"}`)))
		c.Request.Header.Set("Content-Type", "application/json")

		CreatePipeline(c)

		assert.Equal(t, http.StatusOK, w.Code)
		mockForge.AssertCalled(t, "TagHead", mock.Anything, fakeUser, fakeRepo, "v1.0.0")
		mockStore.AssertCalled(t, "CreatePipeline", mock.Anything)
	})

	t.Run("sha mode", func(t *testing.T) {
		mockStore := store_mocks.NewMockStore(t)
		mockConfigService := config_service_mocks.NewMockService(t)
		mockSecretService := secret_service_mocks.NewMockService(t)
		mockRegistryService := registry_service_mocks.NewMockService(t)
		fakeRepo := &model.Repo{ID: 1, UserID: 1, FullName: "test/repo"}
		fakeUser := &model.User{ID: 1, Login: "testuser", Email: "test@example.com", Avatar: "avatar.png", Hash: "hash123"}
		fakeCommit := &model.Commit{SHA: "0123456789abcdef", ForgeURL: "https://example.com/commit/0123456789abcdef"}

		mockForge := forge_mocks.NewMockForge(t)
		mockForge.On("Config").Return(metadata.Forge{Type: "mock", URL: "https://example.com", Host: "example.com"}).Maybe()
		mockForge.On("Commit", mock.Anything, fakeUser, fakeRepo, "deadbeef").Return(fakeCommit, nil)
		mockForge.On("Netrc", fakeUser, fakeRepo).Return(&model.Netrc{Machine: "example.com", Login: "testuser", Password: "testpass"}, nil).Maybe()
		mockForge.On("Status", mock.Anything, fakeUser, fakeRepo, mock.Anything, mock.Anything).Return(nil).Maybe()
		mockSecretService.On("SecretListPipeline", mock.Anything, fakeRepo, mock.Anything, mock.Anything, mock.Anything).Return([]*model.Secret{}, nil).Maybe()
		mockRegistryService.On("RegistryListPipeline", mock.Anything, fakeRepo, mock.Anything, mock.Anything).Return([]*model.Registry{}, nil).Maybe()

		mockManager := manager_mocks.NewMockManager(t)
		mockManager.On("ForgeFromRepo", fakeRepo).Return(mockForge, nil)
		mockManager.On("ConfigServiceFromRepo", fakeRepo).Return(mockConfigService)
		mockManager.On("SecretServiceFromRepo", fakeRepo).Return(mockSecretService).Maybe()
		mockManager.On("RegistryServiceFromRepo", fakeRepo).Return(mockRegistryService).Maybe()
		mockManager.On("EnvironmentService").Return(nil).Maybe()
		server.Config.Services.Manager = mockManager

		mockQueue := queue_mocks.NewMockQueue(t)
		mockQueue.On("Push", mock.Anything, mock.Anything).Return(nil).Maybe()
		mockQueue.On("PushAtOnce", mock.Anything, mock.Anything).Return(nil).Maybe()
		server.Config.Services.Scheduler = scheduler.NewScheduler(t.Context(), mockStore, mockQueue, memory.New())
		configData := []*forge_types.FileMeta{{Name: ".woodpecker.yml", Data: []byte("when:\n  event: manual\nsteps:\n  test:\n    image: alpine:latest")}}
		mockConfigService.On("Fetch", mock.Anything, mockForge, fakeUser, fakeRepo, mock.Anything, mock.Anything, false).Return(configData, nil)
		mockStore.On("GetUser", int64(1)).Return(fakeUser, nil)
		mockStore.On("CreatePipeline", mock.MatchedBy(func(p *model.Pipeline) bool {
			return p.Event == model.EventManual && p.Ref == fakeCommit.SHA && p.TagTitle == "" && p.Branch == "" && p.Commit == fakeCommit.SHA
		})).Return(nil)
		mockStore.On("GetPipelineLastBefore", fakeRepo, "", mock.Anything).Return(nil, types.ErrRecordNotExist).Maybe()
		mockStore.On("ConfigPersist", mock.Anything).Return(&model.Config{ID: 1}, nil).Maybe()
		mockStore.On("ConfigFindIdentical", mock.Anything, mock.Anything).Return(nil, nil).Maybe()
		mockStore.On("PipelineConfigCreate", mock.Anything).Return(nil).Maybe()
		mockStore.On("WorkflowsCreate", mock.Anything).Return(nil)
		mockStore.On("UpdatePipeline", mock.Anything).Return(nil).Maybe()
		mockStore.On("OrgGet", mock.Anything).Return(&model.Org{}, nil).Maybe()

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Set("store", mockStore)
		c.Set("repo", fakeRepo)
		c.Set("user", fakeUser)
		c.Request, _ = http.NewRequest(http.MethodPost, "", io.NopCloser(bytes.NewBufferString(`{"sha":"deadbeef"}`)))
		c.Request.Header.Set("Content-Type", "application/json")

		CreatePipeline(c)

		assert.Equal(t, http.StatusOK, w.Code)
		mockForge.AssertCalled(t, "Commit", mock.Anything, fakeUser, fakeRepo, "deadbeef")
		mockStore.AssertCalled(t, "CreatePipeline", mock.Anything)
	})

	t.Run("invalid both branch and tag", func(t *testing.T) {
		fakeRepo := &model.Repo{ID: 1}
		mockForge := forge_mocks.NewMockForge(t)
		mockManager := manager_mocks.NewMockManager(t)
		mockManager.On("ForgeFromRepo", fakeRepo).Return(mockForge, nil)
		server.Config.Services.Manager = mockManager

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Set("repo", fakeRepo)
		c.Request, _ = http.NewRequest(http.MethodPost, "", io.NopCloser(bytes.NewBufferString(`{"branch":"main","tag":"v1"}`)))
		c.Request.Header.Set("Content-Type", "application/json")

		CreatePipeline(c)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		mockForge.AssertNotCalled(t, "BranchHead", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
		mockForge.AssertNotCalled(t, "TagHead", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
	})

	// 2. abnormal with oldconfig: config fetch fails but returns config data (error + non-nil config) -> continues with fallback
	t.Run("abnormal workflow - cannot read config but has oldconfig", func(t *testing.T) {
		mockStore := store_mocks.NewMockStore(t)
		mockConfigService := config_service_mocks.NewMockService(t)
		mockSecretService := secret_service_mocks.NewMockService(t)
		mockRegistryService := registry_service_mocks.NewMockService(t)

		fakeRepo := &model.Repo{ID: 1, UserID: 1, FullName: "test/repo"}
		fakeUser := &model.User{ID: 1, Login: "testuser", Email: "test@example.com", Avatar: "avatar.png", Hash: "hash123"}
		fakeCommit := &model.Commit{SHA: "abc123", ForgeURL: "https://example.com/commit/abc123"}

		mockForge := forge_mocks.NewMockForge(t)
		mockForge.On("Config").Return(metadata.Forge{Type: "mock", URL: "https://example.com", Host: "example.com"}).Maybe()
		mockForge.On("BranchHead", mock.Anything, fakeUser, fakeRepo, "main").Return(fakeCommit, nil)
		// mock the netrc for parse config
		mockForge.On("Netrc", fakeUser, fakeRepo).Return(&model.Netrc{
			Machine:  "example.com",
			Login:    "testuser",
			Password: "testpass",
		}, nil).Maybe()

		mockForge.On("Status", mock.Anything, fakeUser, fakeRepo, mock.Anything, mock.Anything).Return(nil).Maybe()
		mockSecretService.On("SecretListPipeline", mock.Anything, fakeRepo, mock.Anything, mock.Anything, mock.Anything).Return([]*model.Secret{}, nil).Maybe()
		mockRegistryService.On("RegistryListPipeline", mock.Anything, fakeRepo, mock.Anything, mock.Anything).Return([]*model.Registry{}, nil).Maybe()

		mockManager := manager_mocks.NewMockManager(t)
		mockManager.On("ForgeFromRepo", fakeRepo).Return(mockForge, nil)
		mockManager.On("ConfigServiceFromRepo", fakeRepo).Return(mockConfigService)
		mockManager.On("SecretServiceFromRepo", fakeRepo).Return(mockSecretService).Maybe()
		mockManager.On("RegistryServiceFromRepo", fakeRepo).Return(mockRegistryService).Maybe()
		mockManager.On("EnvironmentService").Return(nil).Maybe()
		server.Config.Services.Manager = mockManager

		mockQueue := queue_mocks.NewMockQueue(t)
		mockQueue.On("Push", mock.Anything, mock.Anything).Return(nil).Maybe()
		mockQueue.On("PushAtOnce", mock.Anything, mock.Anything).Return(nil).Maybe()
		server.Config.Services.Scheduler = scheduler.NewScheduler(t.Context(), mockStore, mockQueue, memory.New())

		// mimic the old config data
		oldConfigData := []*forge_types.FileMeta{
			{Name: ".woodpecker.yml", Data: []byte("when:\n  event: manual\nsteps:\n  test:\n    image: alpine:latest\n    commands:\n      - echo test")},
		}
		mockConfigService.On("Fetch", mock.Anything, mockForge, fakeUser, fakeRepo, mock.Anything, mock.Anything, false).Return(oldConfigData, http.ErrHandlerTimeout)

		mockStore.On("GetUser", int64(1)).Return(fakeUser, nil)
		mockStore.On("CreatePipeline", mock.Anything).Return(nil)
		mockStore.On("GetPipelineLastBefore", fakeRepo, "main", mock.Anything).Return(&model.Pipeline{}, nil).Maybe()
		mockStore.On("ConfigPersist", mock.Anything).Return(&model.Config{ID: 1}, nil).Maybe()
		mockStore.On("ConfigFindIdentical", mock.Anything, mock.Anything).Return(nil, nil).Maybe()
		mockStore.On("PipelineConfigCreate", mock.Anything).Return(nil).Maybe()
		mockStore.On("WorkflowsCreate", mock.Anything).Return(nil)
		mockStore.On("UpdatePipeline", mock.Anything).Return(nil).Maybe()
		mockStore.On("OrgGet", mock.Anything).Return(&model.Org{}, nil).Maybe()

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Set("store", mockStore)
		c.Set("repo", fakeRepo)
		c.Set("user", fakeUser)

		c.Request, _ = http.NewRequest(http.MethodPost, "", io.NopCloser(bytes.NewBufferString(`{"branch": "main"}`)))
		c.Request.Header.Set("Content-Type", "application/json")

		CreatePipeline(c)

		// verify the config service returned error + old config (fallback scenario)
		mockConfigService.AssertCalled(t, "Fetch", mock.Anything, mockForge, fakeUser, fakeRepo, mock.Anything, mock.Anything, false)
		mockStore.AssertCalled(t, "GetUser", int64(1))
		mockStore.AssertCalled(t, "CreatePipeline", mock.Anything)
	})

	// 3. abnormal without oldconfig: config fetch fails without config data (error + nil config) -> fails immediately
	t.Run("abnormal workflow - cannot read config and no oldconfig", func(t *testing.T) {
		mockStore := store_mocks.NewMockStore(t)
		mockConfigService := config_service_mocks.NewMockService(t)

		fakeRepo := &model.Repo{ID: 1, UserID: 1, FullName: "test/repo"}
		fakeUser := &model.User{ID: 1, Login: "testuser", Email: "test@example.com", Avatar: "avatar.png", Hash: "hash123"}
		fakeCommit := &model.Commit{SHA: "abc123", ForgeURL: "https://example.com/commit/abc123"}

		mockForge := forge_mocks.NewMockForge(t)
		mockForge.On("BranchHead", mock.Anything, fakeUser, fakeRepo, "main").Return(fakeCommit, nil)
		mockForge.On("Netrc", fakeUser, fakeRepo).Return(nil, nil).Maybe()
		mockForge.On("Status", mock.Anything, fakeUser, fakeRepo, mock.Anything, mock.Anything).Return(nil).Maybe()

		mockManager := manager_mocks.NewMockManager(t)
		mockManager.On("ForgeFromRepo", fakeRepo).Return(mockForge, nil)
		mockManager.On("ConfigServiceFromRepo", fakeRepo).Return(mockConfigService)
		server.Config.Services.Manager = mockManager
		server.Config.Services.Scheduler = scheduler.NewScheduler(t.Context(), mockStore, nil, memory.New())

		// return nil config with error
		mockConfigService.On("Fetch", mock.Anything, mockForge, fakeUser, fakeRepo, mock.Anything, mock.Anything, false).Return(nil, http.ErrHandlerTimeout)

		mockStore.On("GetUser", int64(1)).Return(fakeUser, nil)
		mockStore.On("CreatePipeline", mock.Anything).Return(nil)
		mockStore.On("UpdatePipeline", mock.Anything).Return(nil)

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Set("store", mockStore)
		c.Set("repo", fakeRepo)
		c.Set("user", fakeUser)

		c.Request, _ = http.NewRequest(http.MethodPost, "", io.NopCloser(bytes.NewBufferString(`{"branch": "main"}`)))
		c.Request.Header.Set("Content-Type", "application/json")

		CreatePipeline(c)

		// verify the config service returned error without any config data
		mockConfigService.AssertCalled(t, "Fetch", mock.Anything, mockForge, fakeUser, fakeRepo, mock.Anything, mock.Anything, false)
		mockStore.AssertCalled(t, "GetUser", int64(1))
		mockStore.AssertCalled(t, "CreatePipeline", mock.Anything)
		mockStore.AssertCalled(t, "UpdatePipeline", mock.Anything)
	})
}

func TestPostPipeline(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// A pipeline that failed before its config was persisted.
	newErroredParent := func() *model.Pipeline {
		return &model.Pipeline{
			ID:      2,
			Number:  2,
			Status:  model.StatusError,
			Event:   model.EventPull,
			Branch:  "main",
			Refspec: "feature:main",
		}
	}

	fakeRepo := &model.Repo{ID: 1, UserID: 1, FullName: "test/repo", CancelPreviousPipelineEvents: []model.WebhookEvent{}}
	fakeUser := &model.User{ID: 1, Login: "testuser", Email: "test@example.com", Avatar: "avatar.png", Hash: "hash123"}
	// The event must match the parent's, or the workflow is filtered out.
	validConfig := []*forge_types.FileMeta{
		{Name: ".woodpecker.yml", Data: []byte("when:\n  event: pull_request\nsteps:\n  test:\n    image: alpine:latest\n    commands:\n      - echo test")},
	}

	// fetchResult is what the config service serves on the fetch. The store is
	// returned so callers can assert which persist calls ran.
	setupPost := func(t *testing.T, parent *model.Pipeline, fetchResult []*forge_types.FileMeta, target string, sessionUser *model.User) (*httptest.ResponseRecorder, *store_mocks.MockStore) {
		mockStore := store_mocks.NewMockStore(t)
		mockConfigService := config_service_mocks.NewMockService(t)
		mockSecretService := secret_service_mocks.NewMockService(t)
		mockRegistryService := registry_service_mocks.NewMockService(t)

		mockForge := forge_mocks.NewMockForge(t)
		mockForge.On("Config").Return(metadata.Forge{Type: "mock", URL: "https://example.com", Host: "example.com"}).Maybe()
		mockForge.On("Netrc", fakeUser, fakeRepo).Return(&model.Netrc{}, nil).Maybe()
		mockForge.On("Status", mock.Anything, fakeUser, fakeRepo, mock.Anything, mock.Anything).Return(nil).Maybe()

		mockSecretService.On("SecretListPipeline", mock.Anything, fakeRepo, mock.Anything, mock.Anything, mock.Anything).Return([]*model.Secret{}, nil).Maybe()
		mockRegistryService.On("RegistryListPipeline", mock.Anything, fakeRepo, mock.Anything, mock.Anything).Return([]*model.Registry{}, nil).Maybe()

		mockManager := manager_mocks.NewMockManager(t)
		mockManager.On("ForgeFromRepo", fakeRepo).Return(mockForge, nil)
		mockManager.On("ForgeFromUser", fakeUser).Return(mockForge, nil).Maybe()
		mockManager.On("ConfigServiceFromRepo", fakeRepo).Return(mockConfigService)
		mockManager.On("SecretServiceFromRepo", fakeRepo).Return(mockSecretService).Maybe()
		mockManager.On("RegistryServiceFromRepo", fakeRepo).Return(mockRegistryService).Maybe()
		mockManager.On("EnvironmentService").Return(nil).Maybe()
		server.Config.Services.Manager = mockManager

		mockQueue := queue_mocks.NewMockQueue(t)
		mockQueue.On("Push", mock.Anything, mock.Anything).Return(nil).Maybe()
		mockQueue.On("PushAtOnce", mock.Anything, mock.Anything).Return(nil).Maybe()
		server.Config.Services.Scheduler = scheduler.NewScheduler(t.Context(), mockStore, mockQueue, memory.New())

		mockConfigService.On("Fetch", mock.Anything, mockForge, fakeUser, fakeRepo, mock.Anything, mock.Anything, true).Return(fetchResult, nil)

		mockStore.On("GetUser", int64(1)).Return(fakeUser, nil)
		mockStore.On("ConfigsForPipeline", parent.ID).Return([]*model.Config{}, nil)
		mockStore.On("CreatePipeline", mock.Anything).Return(nil)
		mockStore.On("GetPipelineLastBefore", fakeRepo, "main", mock.Anything).Return(nil, types.ErrRecordNotExist).Maybe()
		mockStore.On("GetActivePipelineList", fakeRepo).Return([]*model.Pipeline{}, nil).Maybe()
		mockStore.On("ConfigPersist", mock.Anything).Return(&model.Config{ID: 1}, nil).Maybe()
		mockStore.On("ConfigFindIdentical", mock.Anything, mock.Anything).Return(nil, nil).Maybe()
		mockStore.On("PipelineConfigCreate", mock.Anything).Return(nil).Maybe()
		mockStore.On("WorkflowsCreate", mock.Anything).Return(nil).Maybe()
		mockStore.On("UpdatePipeline", mock.Anything).Return(nil).Maybe()
		mockStore.On("OrgGet", mock.Anything).Return(&model.Org{}, nil).Maybe()

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Set("store", mockStore)
		c.Set("repo", fakeRepo)
		c.Set("user", sessionUser)
		c.Set("pipeline", parent)
		c.Request, _ = http.NewRequest(http.MethodPost, target, nil)

		PostPipeline(c)
		return w, mockStore
	}

	// Before the fix, Restart guarded on the empty old config rows.
	t.Run("restart of a config-less errored pipeline succeeds when the fetch yields config", func(t *testing.T) {
		w, mockStore := setupPost(t, newErroredParent(), validConfig, "", fakeUser)

		require.Equal(t, http.StatusOK, w.Code)
		var got model.Pipeline
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
		assert.NotEqual(t, model.StatusError, got.Status, "restart should not land in error status")
		for _, e := range got.Errors {
			assert.NotEqual(t, "pipeline definition not found", e.Message)
		}
		// The config must be compiled into real work, not just fetched.
		assert.NotEmpty(t, got.Workflows, "restart should produce workflows from the fetched config")
		mockStore.AssertCalled(t, "ConfigPersist", mock.Anything)
		mockStore.AssertCalled(t, "PipelineConfigCreate", mock.Anything)
		mockStore.AssertCalled(t, "WorkflowsCreate", mock.Anything)
	})

	// No old config and an empty fetch is a genuine "not found".
	t.Run("restart still errors when no old config and the fetch is empty", func(t *testing.T) {
		w, _ := setupPost(t, newErroredParent(), []*forge_types.FileMeta{}, "", fakeUser)

		require.Equal(t, http.StatusOK, w.Code)
		var got model.Pipeline
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
		assert.Equal(t, model.StatusError, got.Status)
		require.NotEmpty(t, got.Errors)
		assert.Equal(t, "pipeline definition not found", got.Errors[0].Message)
	})

	t.Run("restart of a deployment is forbidden when the repo does not allow deployments", func(t *testing.T) {
		parent := newErroredParent()
		parent.Event = model.EventDeploy

		mockStore := store_mocks.NewMockStore(t)
		mockStore.On("GetUser", int64(1)).Return(fakeUser, nil)
		mockManager := manager_mocks.NewMockManager(t)
		mockManager.On("ForgeFromUser", fakeUser).Return(forge_mocks.NewMockForge(t), nil)
		server.Config.Services.Manager = mockManager

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Set("store", mockStore)
		c.Set("repo", fakeRepo)
		c.Set("user", fakeUser)
		c.Set("pipeline", parent)
		c.Request, _ = http.NewRequest(http.MethodPost, "", nil)

		PostPipeline(c)

		assert.Equal(t, http.StatusForbidden, w.Code)
	})

	t.Run("deployment is attributed to the session user, not the original author or repo owner", func(t *testing.T) {
		fakeRepo.AllowDeploy = true
		t.Cleanup(func() { fakeRepo.AllowDeploy = false })

		parent := newErroredParent()
		parent.Author, parent.Avatar, parent.Email, parent.Sender = "orig", "orig.png", "orig@example.com", "orig"
		deployer := &model.User{ID: 2, Login: "deployer", Email: "deployer@example.com", Avatar: "deployer.png"}
		deployConfig := []*forge_types.FileMeta{
			{Name: ".woodpecker.yml", Data: []byte("when:\n  event: deployment\nsteps:\n  test:\n    image: alpine:latest\n    commands:\n      - echo test")},
		}

		w, _ := setupPost(t, parent, deployConfig, "?event=deployment&deploy_to=prod&deploy_task=migrate", deployer)

		require.Equal(t, http.StatusOK, w.Code)
		var got model.Pipeline
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
		assert.Equal(t, model.EventDeploy, got.Event)
		assert.Equal(t, "deployer", got.Author)
		assert.Equal(t, "deployer.png", got.Avatar)
		assert.Equal(t, "deployer@example.com", got.Email)
		assert.Equal(t, "deployer", got.Sender)
		assert.Equal(t, "migrate", got.DeployTask)
	})

	t.Run("deploy task is ignored when the restart is no deployment", func(t *testing.T) {
		w, _ := setupPost(t, newErroredParent(), validConfig, "?deploy_task=migrate", fakeUser)

		require.Equal(t, http.StatusOK, w.Code)
		var got model.Pipeline
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
		assert.Empty(t, got.DeployTask)
	})

	t.Run("restart parameters are merged into the pipeline variables", func(t *testing.T) {
		parent := newErroredParent()
		parent.AdditionalVariables = map[string]string{"KEEP": "me", "FOO": "old"}

		w, _ := setupPost(t, parent, validConfig, "?FOO=bar&fork=true", fakeUser)

		require.Equal(t, http.StatusOK, w.Code)
		var got model.Pipeline
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
		assert.Equal(t, map[string]string{"KEEP": "me", "FOO": "bar"}, got.AdditionalVariables)
	})

	t.Run("restart parameters on a pipeline without variables", func(t *testing.T) {
		w, _ := setupPost(t, newErroredParent(), validConfig, "?FOO=bar", fakeUser)

		require.Equal(t, http.StatusOK, w.Code)
		var got model.Pipeline
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
		assert.Equal(t, map[string]string{"FOO": "bar"}, got.AdditionalVariables)
	})
}

func TestDeletePipelineLogs(t *testing.T) {
	gin.SetMode(gin.TestMode)

	pipeline := &model.Pipeline{ID: 2, Status: model.StatusFailure}
	steps := []*model.Step{{ID: 3, PipelineID: 2}, {ID: 4, PipelineID: 2}}

	run := func(t *testing.T, firstErr, secondErr error) int {
		mockStore := store_mocks.NewMockStore(t)
		mockStore.On("StepList", pipeline.ID).Return(steps, nil)

		mockLogStore := log_mocks.NewMockService(t)
		mockLogStore.On("LogDelete", mock.Anything, steps[0]).Return(firstErr)
		mockLogStore.On("LogDelete", mock.Anything, steps[1]).Return(secondErr)
		originalLogStore := server.Config.Services.LogStore
		server.Config.Services.LogStore = mockLogStore
		t.Cleanup(func() {
			server.Config.Services.LogStore = originalLogStore
		})

		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Set("store", mockStore)
		c.Set("pipeline", pipeline)

		DeletePipelineLogs(c)

		return c.Writer.Status()
	}

	t.Run("deletes the logs of every step", func(t *testing.T) {
		assert.Equal(t, http.StatusNoContent, run(t, nil, nil))
	})

	t.Run("reports a failed delete and still tries every step", func(t *testing.T) {
		assert.Equal(t, http.StatusInternalServerError, run(t, assert.AnError, nil))
	})

	t.Run("reports a failed delete of the last step", func(t *testing.T) {
		assert.Equal(t, http.StatusInternalServerError, run(t, nil, assert.AnError))
	})
}

func TestGetRepoWorkflows(t *testing.T) {
	gin.SetMode(gin.TestMode)

	fakeRepo := &model.Repo{ID: 1, UserID: 1, FullName: "test/repo", Branch: "develop"}
	fakeUser := &model.User{ID: 1, Login: "testuser"}
	fakeCommit := &model.Commit{SHA: "abc123", ForgeURL: "https://example.com/commit/abc123"}

	configData := []*forge_types.FileMeta{
		{Name: "lint", Data: []byte("steps:\n  - name: lint\n    image: alpine")},
		{Name: "build", Data: []byte("depends_on: [lint]\nsteps:\n  - name: build\n    image: alpine")},
		{Name: "push-only", Data: []byte("when:\n  event: push\nsteps:\n  - name: push\n    image: alpine")},
		{Name: "matrix", Data: []byte("matrix:\n  GO: ['1', '2']\nsteps:\n  - name: test\n    image: golang:${GO}")},
	}
	expectedWorkflows := `[{"name":"build","depends_on":["lint"]},{"name":"lint"},{"name":"matrix"}]`

	// run wires the mocks of a workflow listing, returning the config
	// service's result for the fetch, and serves GET /workflows with the query.
	run := func(t *testing.T, query string, configs []*forge_types.FileMeta, fetchErr error) (*httptest.ResponseRecorder, *forge_mocks.MockForge) {
		t.Helper()

		mockForge := forge_mocks.NewMockForge(t)
		mockForge.On("Config").Return(metadata.Forge{Type: "mock", URL: "https://example.com", Host: "example.com"}).Maybe()
		mockForge.On("BranchHead", mock.Anything, fakeUser, fakeRepo, mock.Anything).Return(fakeCommit, nil).Maybe()
		mockForge.On("TagHead", mock.Anything, fakeUser, fakeRepo, mock.Anything).Return(fakeCommit, nil).Maybe()
		mockForge.On("Commit", mock.Anything, fakeUser, fakeRepo, mock.Anything).Return(fakeCommit, nil).Maybe()

		mockConfigService := config_service_mocks.NewMockService(t)
		mockConfigService.On("Fetch", mock.Anything, mockForge, fakeUser, fakeRepo, mock.Anything, mock.Anything, false).Return(configs, fetchErr)

		mockManager := manager_mocks.NewMockManager(t)
		mockManager.On("ForgeFromRepo", fakeRepo).Return(mockForge, nil)
		mockManager.On("ConfigServiceFromRepo", fakeRepo).Return(mockConfigService)
		mockManager.On("EnvironmentService").Return(nil).Maybe()
		server.Config.Services.Manager = mockManager

		mockStore := store_mocks.NewMockStore(t)
		mockStore.On("GetUser", int64(1)).Return(fakeUser, nil)

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Set("store", mockStore)
		c.Set("repo", fakeRepo)
		c.Set("user", fakeUser)
		c.Request, _ = http.NewRequest(http.MethodGet, "/workflows"+query, nil)

		GetRepoWorkflows(c)
		c.Writer.WriteHeaderNow()

		return w, mockForge
	}

	t.Run("lists the workflows a manual pipeline would run", func(t *testing.T) {
		w, mockForge := run(t, "?branch=main", configData, nil)

		assert.Equal(t, http.StatusOK, w.Code)
		assert.JSONEq(t, expectedWorkflows, w.Body.String(), "should skip other events and list matrix workflows once")
		mockForge.AssertCalled(t, "BranchHead", mock.Anything, fakeUser, fakeRepo, "main")
	})

	t.Run("defaults to the default branch of the repo", func(t *testing.T) {
		w, mockForge := run(t, "", configData, nil)

		assert.Equal(t, http.StatusOK, w.Code)
		mockForge.AssertCalled(t, "BranchHead", mock.Anything, fakeUser, fakeRepo, "develop")
	})

	t.Run("lists the workflows of a tag", func(t *testing.T) {
		w, mockForge := run(t, "?tag=v1.0.0", configData, nil)

		assert.Equal(t, http.StatusOK, w.Code)
		assert.JSONEq(t, expectedWorkflows, w.Body.String())
		mockForge.AssertCalled(t, "TagHead", mock.Anything, fakeUser, fakeRepo, "v1.0.0")
		mockForge.AssertNotCalled(t, "BranchHead", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
	})

	t.Run("lists the workflows of a commit", func(t *testing.T) {
		w, mockForge := run(t, "?sha=abc1234", configData, nil)

		assert.Equal(t, http.StatusOK, w.Code)
		assert.JSONEq(t, expectedWorkflows, w.Body.String())
		mockForge.AssertCalled(t, "Commit", mock.Anything, fakeUser, fakeRepo, "abc1234")
		mockForge.AssertNotCalled(t, "BranchHead", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
	})

	t.Run("rejects more than one source", func(t *testing.T) {
		mockManager := manager_mocks.NewMockManager(t)
		mockManager.On("ForgeFromRepo", fakeRepo).Return(forge_mocks.NewMockForge(t), nil)
		server.Config.Services.Manager = mockManager

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Set("store", store_mocks.NewMockStore(t))
		c.Set("repo", fakeRepo)
		c.Set("user", fakeUser)
		c.Request = httptest.NewRequest(http.MethodGet, "/workflows?branch=main&tag=v1.0.0", nil)

		GetRepoWorkflows(c)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("reports a commit that cannot be resolved", func(t *testing.T) {
		tests := []struct {
			name     string
			err      error
			wantCode int
		}{
			{name: "commit does not exist", err: assert.AnError, wantCode: http.StatusBadRequest},
			{name: "forge does not answer", err: &url.Error{Op: "Get", URL: "https://forge", Err: context.DeadlineExceeded}, wantCode: http.StatusInternalServerError},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				mockForge := forge_mocks.NewMockForge(t)
				mockForge.On("Commit", mock.Anything, fakeUser, fakeRepo, "deadbee").Return(nil, tt.err)
				mockManager := manager_mocks.NewMockManager(t)
				mockManager.On("ForgeFromRepo", fakeRepo).Return(mockForge, nil)
				server.Config.Services.Manager = mockManager

				w := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(w)
				c.Set("store", store_mocks.NewMockStore(t))
				c.Set("repo", fakeRepo)
				c.Set("user", fakeUser)
				c.Request = httptest.NewRequest(http.MethodGet, "/workflows?sha=deadbee", nil)

				GetRepoWorkflows(c)

				assert.Equal(t, tt.wantCode, c.Writer.Status())
				if tt.wantCode == http.StatusBadRequest {
					assert.Contains(t, w.Body.String(), "could not resolve ref")
				}
			})
		}
	})

	t.Run("returns an empty list without config", func(t *testing.T) {
		w, _ := run(t, "?branch=main", nil, &forge_types.ErrConfigNotFound{Configs: []string{".woodpecker.yml"}})

		assert.Equal(t, http.StatusOK, w.Code)
		assert.JSONEq(t, `[]`, w.Body.String())
	})

	t.Run("reports an invalid config", func(t *testing.T) {
		w, _ := run(t, "?branch=main", []*forge_types.FileMeta{{Name: "broken", Data: []byte("steps: [")}}, nil)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), "could not parse pipeline config")
	})

	t.Run("falls back to the old config when fetching fails", func(t *testing.T) {
		w, _ := run(t, "?branch=main", configData, http.ErrHandlerTimeout)

		assert.Equal(t, http.StatusOK, w.Code)
		assert.JSONEq(t, expectedWorkflows, w.Body.String())
	})

	t.Run("fails when fetching fails without old config", func(t *testing.T) {
		w, _ := run(t, "?branch=main", nil, http.ErrHandlerTimeout)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})

	t.Run("requires push access", func(t *testing.T) {
		// no manager expectations: reaching the handler would fail the test
		server.Config.Services.Manager = manager_mocks.NewMockManager(t)

		r := gin.New()
		r.GET("/workflows", func(c *gin.Context) {
			c.Set("user", fakeUser)
			c.Set("perm", &model.Perm{Pull: true})
		}, session.MustPush, GetRepoWorkflows)

		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/workflows", nil))

		assert.Equal(t, http.StatusNotFound, w.Code)
	})
}
