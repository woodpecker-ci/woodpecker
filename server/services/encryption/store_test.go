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

package encryption

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.woodpecker-ci.org/woodpecker/v3/server/model"
	"go.woodpecker-ci.org/woodpecker/v3/server/store"
	"go.woodpecker-ci.org/woodpecker/v3/server/store/datastore"
)

func newEncryptedStore(t *testing.T, db store.Store, rawKey string) *encryptedStore {
	t.Helper()
	s := &encryptedStore{Store: db, stop: func(err error) { t.Errorf("unexpected stop: %v", err) }}
	if rawKey != "" {
		s.key, s.keyID = testKey(t, rawKey), "key-id"
	}
	return s
}

func TestEncryptedStore(t *testing.T) {
	db := datastore.NewTestStore(t)
	s := newEncryptedStore(t, db, "key")
	repo := &model.Repo{ID: 1}
	all := &model.ListOptionsWithAll{All: true}

	for _, secret := range []*model.Secret{
		{RepoID: repo.ID, Name: "repo", Value: "repo-value"},
		{OrgID: 2, Name: "org", Value: "org-value"},
		{Name: "global", Value: "global-value"},
	} {
		require.NoError(t, s.SecretCreate(secret))
	}
	for _, registry := range []*model.Registry{
		{RepoID: repo.ID, Address: "repo", Password: "repo-value"},
		{OrgID: 2, Address: "org", Password: "org-value"},
		{Address: "global", Password: "global-value"},
	} {
		require.NoError(t, s.RegistryCreate(registry))
	}
	user := &model.User{ForgeID: 1, ForgeRemoteID: "7", Login: "user", Hash: "hash", AccessToken: "access", RefreshToken: "refresh"}
	require.NoError(t, s.CreateUser(user))
	repoWithSecrets := &model.Repo{
		ForgeID: 1, ForgeRemoteID: "9", OrgID: 2, Owner: "org", Name: "repo", FullName: "org/repo",
		WebhookSecret: "webhook", CloneSecret: &model.CloneSecret{Login: "clone", Token: "clone-token"},
	}
	require.NoError(t, s.CreateRepo(repoWithSecrets))
	require.NoError(t, db.PermUpsert(&model.Perm{UserID: user.ID, RepoID: repoWithSecrets.ID, Pull: true, Push: true}))
	agent := &model.Agent{Name: "agent", Token: "agent-token", OrgID: 2}
	require.NoError(t, s.AgentCreate(agent))

	t.Run("secrets are decrypted by every read", func(t *testing.T) {
		for _, find := range []func() (*model.Secret, error){
			func() (*model.Secret, error) { return s.SecretFind(repo, "repo") },
			func() (*model.Secret, error) { return s.OrgSecretFind(2, "org") },
			func() (*model.Secret, error) { return s.GlobalSecretFind("global") },
		} {
			secret, err := find()
			require.NoError(t, err)
			assert.Equal(t, secret.Name+"-value", secret.Value)
			assert.Empty(t, secret.EncryptionKeyID)
		}
		for _, list := range []func() ([]*model.Secret, error){
			func() ([]*model.Secret, error) { return s.SecretList(repo, true, all) },
			func() ([]*model.Secret, error) { return s.SecretListAll() },
			func() ([]*model.Secret, error) { return s.OrgSecretList(2, all) },
			func() ([]*model.Secret, error) { return s.GlobalSecretList(all) },
		} {
			secrets, err := list()
			require.NoError(t, err)
			require.NotEmpty(t, secrets)
			for _, secret := range secrets {
				assert.Equal(t, secret.Name+"-value", secret.Value)
			}
		}
	})

	t.Run("registry passwords are decrypted by every read", func(t *testing.T) {
		for _, find := range []func() (*model.Registry, error){
			func() (*model.Registry, error) { return s.RegistryFind(repo, "repo") },
			func() (*model.Registry, error) { return s.OrgRegistryFind(2, "org") },
			func() (*model.Registry, error) { return s.GlobalRegistryFind("global") },
		} {
			registry, err := find()
			require.NoError(t, err)
			assert.Equal(t, registry.Address+"-value", registry.Password)
			assert.Empty(t, registry.EncryptionKeyID)
		}
		for _, list := range []func() ([]*model.Registry, error){
			func() ([]*model.Registry, error) { return s.RegistryList(repo, true, all) },
			func() ([]*model.Registry, error) { return s.RegistryListAll() },
			func() ([]*model.Registry, error) { return s.OrgRegistryList(2, all) },
			func() ([]*model.Registry, error) { return s.GlobalRegistryList(all) },
		} {
			registries, err := list()
			require.NoError(t, err)
			require.NotEmpty(t, registries)
			for _, registry := range registries {
				assert.Equal(t, registry.Address+"-value", registry.Password)
			}
		}
	})

	t.Run("user tokens are decrypted by every read", func(t *testing.T) {
		for _, get := range []func() (*model.User, error){
			func() (*model.User, error) { return s.GetUser(user.ID) },
			func() (*model.User, error) { return s.GetUserByRemoteID(1, "7") },
			func() (*model.User, error) { return s.GetUserByLogin(1, "user") },
		} {
			got, err := get()
			require.NoError(t, err)
			assert.Equal(t, "access", got.AccessToken)
			assert.Equal(t, "refresh", got.RefreshToken)
			assert.Empty(t, got.EncryptionKeyID)
		}
		users, err := s.GetUserList(all)
		require.NoError(t, err)
		require.Len(t, users, 1)
		assert.Equal(t, "access", users[0].AccessToken)
	})

	t.Run("repo secrets are decrypted by every read", func(t *testing.T) {
		for _, get := range []func() (*model.Repo, error){
			func() (*model.Repo, error) { return s.GetRepo(repoWithSecrets.ID) },
			func() (*model.Repo, error) { return s.GetRepoForgeID(1, "9") },
			func() (*model.Repo, error) { return s.GetRepoNameFallback(1, "other", "org/repo") },
			func() (*model.Repo, error) { return s.GetRepoName("org/repo") },
		} {
			got, err := get()
			require.NoError(t, err)
			assert.Equal(t, "webhook", got.WebhookSecret)
			assert.Equal(t, "clone-token", got.CloneSecret.Token)
			assert.Empty(t, got.EncryptionKeyID)
		}
		for _, list := range []func() ([]*model.Repo, error){
			func() ([]*model.Repo, error) { return s.RepoList(user, true, false, nil) },
			func() ([]*model.Repo, error) { return s.RepoListAll(false, all) },
			func() ([]*model.Repo, error) { return s.OrgRepoList(&model.Org{ID: 2}, all) },
		} {
			repos, err := list()
			require.NoError(t, err)
			require.Len(t, repos, 1)
			assert.Equal(t, "webhook", repos[0].WebhookSecret)
			assert.Equal(t, "clone-token", repos[0].CloneSecret.Token)
		}
	})

	t.Run("agent tokens are decrypted by every read", func(t *testing.T) {
		for _, get := range []func() (*model.Agent, error){
			func() (*model.Agent, error) { return s.AgentFind(agent.ID) },
			func() (*model.Agent, error) { return s.AgentFindByToken("agent-token") },
		} {
			got, err := get()
			require.NoError(t, err)
			assert.Equal(t, "agent-token", got.Token)
			assert.Empty(t, got.EncryptionKeyID)
		}
		for _, list := range []func() ([]*model.Agent, error){
			func() ([]*model.Agent, error) { return s.AgentList(all) },
			func() ([]*model.Agent, error) { return s.AgentListForOrg(2, all) },
		} {
			agents, err := list()
			require.NoError(t, err)
			require.Len(t, agents, 1)
			assert.Equal(t, "agent-token", agents[0].Token)
		}
	})

	t.Run("a secret is written complete in one insert", func(t *testing.T) {
		reader := newEncryptedStore(t, db, "key")
		var seen *model.Secret
		writer := newEncryptedStore(t, &afterInsertStore{Store: db, after: func() {
			var err error
			seen, err = reader.GlobalSecretFind("complete")
			require.NoError(t, err)
		}}, "key")

		require.NoError(t, writer.SecretCreate(&model.Secret{Name: "complete", Value: "complete-value"}))
		require.NotNil(t, seen)
		assert.Equal(t, "complete-value", seen.Value)
		require.NoError(t, db.SecretDelete(seen))
	})

	t.Run("a failed user create keeps the org it took over", func(t *testing.T) {
		org := &model.Org{Name: "alice", ForgeID: 1}
		require.NoError(t, db.OrgCreate(org))

		failing := newEncryptedStore(t, &failingUpdateUserStore{db}, "key")
		assert.Error(t, failing.CreateUser(&model.User{ForgeID: 1, ForgeRemoteID: "8", Login: "alice", Hash: "alice-hash", AccessToken: "a"}))

		_, err := db.OrgGet(org.ID)
		assert.NoError(t, err)
		alice, err := s.GetUserByLogin(1, "alice")
		require.NoError(t, err)
		assert.Empty(t, alice.AccessToken, "tokens are stored by the next login")
	})

	t.Run("without a key plaintext passes and encrypted values are refused", func(t *testing.T) {
		plain := newEncryptedStore(t, db, "")
		_, err := plain.SecretFind(repo, "repo")
		assert.ErrorIs(t, err, errNoKey)

		require.NoError(t, plain.SecretCreate(&model.Secret{Name: "plain", Value: "plain-value"}))
		stored, err := db.GlobalSecretFind("plain")
		require.NoError(t, err)
		assert.Equal(t, "plain-value", stored.Value)
		assert.Empty(t, stored.EncryptionKeyID)
	})

	t.Run("a ciphertext copied to another record does not decrypt", func(t *testing.T) {
		global, err := db.GlobalSecretFind("global")
		require.NoError(t, err)
		repoSecret, err := db.SecretFind(repo, "repo")
		require.NoError(t, err)
		repoSecret.Value = global.Value
		require.NoError(t, db.SecretUpdate(repoSecret))

		_, err = s.SecretFind(repo, "repo")
		assert.ErrorContains(t, err, "could not decrypt secret")
	})
}

// afterInsertStore runs after once a secret was inserted.
type afterInsertStore struct {
	store.Store
	after func()
}

func (a *afterInsertStore) SecretCreate(secret *model.Secret) error {
	if err := a.Store.SecretCreate(secret); err != nil {
		return err
	}
	a.after()
	return nil
}

type failingUpdateUserStore struct {
	store.Store
}

func (failingUpdateUserStore) UpdateUser(*model.User) error {
	return errors.New("update failed")
}
