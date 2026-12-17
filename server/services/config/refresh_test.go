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

package config_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"go.woodpecker-ci.org/woodpecker/v3/server/forge/mocks"
	"go.woodpecker-ci.org/woodpecker/v3/server/model"
	"go.woodpecker-ci.org/woodpecker/v3/server/services/config"
	"go.woodpecker-ci.org/woodpecker/v3/server/store"
	store_mocks "go.woodpecker-ci.org/woodpecker/v3/server/store/mocks"
	"go.woodpecker-ci.org/woodpecker/v3/shared/constant"
)

type refreshingForge struct {
	*mocks.MockForge
	*mocks.MockRefresher
}

func TestFetchRefreshesExpiredToken(t *testing.T) {
	mockForge := mocks.NewMockForge(t)
	mockRefresher := mocks.NewMockRefresher(t)
	f := &refreshingForge{MockForge: mockForge, MockRefresher: mockRefresher}

	user := &model.User{
		ID:           7678,
		Login:        "expired-user",
		AccessToken:  "expired-access-token",
		RefreshToken: "old-refresh-token",
		Expiry:       time.Now().UTC().Add(-time.Hour).Unix(),
	}

	mockStore := store_mocks.NewMockStore(t)
	mockStore.On("GetUser", user.ID).Return(user, nil)
	mockStore.On("UpdateUser", mock.Anything).Return(nil)
	mockRefresher.On("Refresh", mock.Anything, user).Return(true, nil).Run(func(args mock.Arguments) {
		refreshed, ok := args.Get(1).(*model.User)
		require.True(t, ok)
		refreshed.AccessToken = "refreshed-access-token"
		refreshed.RefreshToken = "new-refresh-token"
		refreshed.Expiry = time.Now().UTC().Add(2 * time.Hour).Unix()
	})

	mockForge.On("File", mock.Anything, user, mock.Anything, mock.Anything, ".woodpecker.yml").
		Run(func(args mock.Arguments) {
			requester, ok := args.Get(1).(*model.User)
			require.True(t, ok)
			assert.Equal(t, "refreshed-access-token", requester.AccessToken)
		}).
		Return([]byte("pipeline: {}"), nil)

	service := config.NewForge(time.Second, 1, constant.DefaultConfigOrder, []string{".yaml", ".yml"})
	ctx := store.InjectToContext(t.Context(), mockStore)

	files, err := service.Fetch(ctx, f, user, &model.Repo{Config: ".woodpecker.yml"}, &model.Pipeline{Commit: "abc123"}, nil, false)
	require.NoError(t, err)
	require.Len(t, files, 1)
	assert.Equal(t, ".woodpecker.yml", files[0].Name)
	assert.Equal(t, "refreshed-access-token", user.AccessToken)
	mockRefresher.AssertCalled(t, "Refresh", mock.Anything, user)
}
