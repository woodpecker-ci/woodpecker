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

package gitlab

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"go.woodpecker-ci.org/woodpecker/v3/server/model"
	"go.woodpecker-ci.org/woodpecker/v3/server/store"
	store_mocks "go.woodpecker-ci.org/woodpecker/v3/server/store/mocks"
)

const refreshedAccessToken = "refreshed-access-token"

// newTokenRefreshingServer serves a GitLab OAuth token endpoint and rejects
// API requests made with any token other than the refreshed one.
func newTokenRefreshingServer(t *testing.T) (*GitLab, *atomic.Int32) {
	t.Helper()

	var tokenRequests atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/oauth/token", func(w http.ResponseWriter, r *http.Request) {
		tokenRequests.Add(1)
		assert.Equal(t, "refresh_token", r.FormValue("grant_type"))
		assert.Equal(t, "old-refresh-token", r.FormValue("refresh_token"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w,
			`{"access_token":%q,"refresh_token":"new-refresh-token","token_type":"Bearer","expires_in":7200}`,
			refreshedAccessToken)
	})
	mux.HandleFunc("/api/v4/projects/1", func(w http.ResponseWriter, r *http.Request) {
		if !hasRefreshedToken(r) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"401 Unauthorized"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":1,"path_with_namespace":"owner/repo","default_branch":"main"}`))
	})
	mux.HandleFunc("/api/v4/projects/1/repository/files/", func(w http.ResponseWriter, r *http.Request) {
		if !hasRefreshedToken(r) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"401 Unauthorized"}`))
			return
		}
		_, _ = w.Write([]byte("pipeline:\n  test:\n    image: alpine\n"))
	})
	mux.HandleFunc("/api/v4/projects/1/repository/tree", func(w http.ResponseWriter, r *http.Request) {
		if !hasRefreshedToken(r) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"401 Unauthorized"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[{"id":"abc","name":"pipeline.yml","type":"blob","path":".woodpecker/pipeline.yml","mode":"100644"}]`))
	})

	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	return load(server.URL + "?client_id=test&client_secret=test"), &tokenRequests
}

func hasRefreshedToken(r *http.Request) bool {
	auth := r.Header.Get("Authorization")
	privateToken := r.Header.Get("PRIVATE-TOKEN")
	return strings.Contains(auth, refreshedAccessToken) || privateToken == refreshedAccessToken
}

func expiredTokenUser() *model.User {
	return &model.User{
		ID:           7678,
		Login:        "expired-user",
		AccessToken:  "expired-access-token",
		RefreshToken: "old-refresh-token",
		Expiry:       time.Now().UTC().Add(-time.Hour).Unix(),
	}
}

func expiredTokenContext(t *testing.T, user *model.User) (context.Context, *store_mocks.MockStore) {
	t.Helper()

	mockStore := store_mocks.NewMockStore(t)
	mockStore.On("GetUser", user.ID).Return(user, nil)
	mockStore.On("UpdateUser", mock.Anything).Return(nil)
	return store.InjectToContext(t.Context(), mockStore), mockStore
}

func TestFileRefreshesExpiredToken(t *testing.T) {
	client, tokenRequests := newTokenRefreshingServer(t)
	user := expiredTokenUser()
	ctx, _ := expiredTokenContext(t, user)

	repo := &model.Repo{ForgeRemoteID: "1", Owner: "owner", Name: "repo", FullName: "owner/repo"}
	pipeline := &model.Pipeline{Commit: "abc123"}

	data, err := client.File(ctx, user, repo, pipeline, ".woodpecker.yml")
	require.NoError(t, err)
	assert.Contains(t, string(data), "pipeline:")
	assert.Equal(t, int32(1), tokenRequests.Load())
	assert.Equal(t, refreshedAccessToken, user.AccessToken)
}

func TestDirRefreshesExpiredToken(t *testing.T) {
	client, tokenRequests := newTokenRefreshingServer(t)
	user := expiredTokenUser()
	ctx, _ := expiredTokenContext(t, user)

	repo := &model.Repo{ForgeRemoteID: "1", Owner: "owner", Name: "repo", FullName: "owner/repo"}
	pipeline := &model.Pipeline{Commit: "abc123"}

	files, err := client.Dir(ctx, user, repo, pipeline, ".woodpecker")
	require.NoError(t, err)
	require.Len(t, files, 1)
	assert.Contains(t, string(files[0].Data), "pipeline:")
	assert.Equal(t, int32(1), tokenRequests.Load())
	assert.Equal(t, refreshedAccessToken, user.AccessToken)
}
