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
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tink-crypto/tink-go/v2/aead"
	insecure_clear_text_keyset "github.com/tink-crypto/tink-go/v2/insecurecleartextkeyset"
	"github.com/tink-crypto/tink-go/v2/keyset"
	"github.com/urfave/cli/v3"

	"go.woodpecker-ci.org/woodpecker/v3/server/model"
	"go.woodpecker-ci.org/woodpecker/v3/server/store"
	"go.woodpecker-ci.org/woodpecker/v3/server/store/datastore"
)

// TestSetup walks one database through the life of a server: it starts
// without encryption, gets a key, restarts, gets disabled, crashes in the
// middle of every data rewrite, rotates tink keys and shares the database
// with other servers. After every start the data read through the store has
// to match what was written, and the data at rest has to be either all
// plaintext or all encrypted.
func TestSetup(t *testing.T) {
	db := datastore.NewTestStore(t)
	want := newData()

	t.Run("without a key data is stored in plaintext", func(t *testing.T) {
		s := start(t, db)
		want.add(t, s, "plain")
		want.check(t, s, db, false)
	})

	t.Run("a raw key encrypts existing and new data", func(t *testing.T) {
		s := start(t, db, "--encryption-raw-key", "key-1")
		want.check(t, s, db, true)

		want.add(t, s, "encrypted")
		want.check(t, s, db, true)
	})

	t.Run("writes keep the plaintext in the caller's struct", func(t *testing.T) {
		s := start(t, db, "--encryption-raw-key", "key-1")

		secret := &model.Secret{Name: "caller", Value: "caller-value"}
		require.NoError(t, s.SecretCreate(secret))
		assert.NotZero(t, secret.ID)
		assert.Equal(t, "caller-value", secret.Value)
		secret.Value = "caller-value-2"
		require.NoError(t, s.SecretUpdate(secret))
		assert.Equal(t, "caller-value-2", secret.Value)
		want.secrets["caller"] = "caller-value-2"

		registry := &model.Registry{Address: "caller.example.com", Username: "u", Password: "caller-password"}
		require.NoError(t, s.RegistryCreate(registry))
		assert.NotZero(t, registry.ID)
		assert.Equal(t, "caller-password", registry.Password)
		want.registries["caller.example.com"] = "caller-password"

		user := newUser("caller")
		require.NoError(t, s.CreateUser(user))
		assert.NotZero(t, user.ID)
		assert.NotZero(t, user.OrgID)
		assert.Equal(t, "caller-access", user.AccessToken)
		assert.Empty(t, user.EncryptionKeyID)
		want.users["caller"] = tokens{"caller-access", "caller-refresh"}

		repo := newRepo("caller", repoSecrets{"caller-webhook", "caller-clone"})
		require.NoError(t, s.CreateRepo(repo))
		assert.NotZero(t, repo.ID)
		assert.Equal(t, "caller-webhook", repo.WebhookSecret)
		assert.Equal(t, "caller-clone", repo.CloneSecret.Token)
		repo.CloneSecret.Token = "caller-clone-2"
		require.NoError(t, s.UpdateRepo(repo))
		assert.Equal(t, "caller-clone-2", repo.CloneSecret.Token)
		assert.Empty(t, repo.EncryptionKeyID)
		want.repos["caller"] = repoSecrets{"caller-webhook", "caller-clone-2"}

		agent := &model.Agent{Name: "caller", Token: "caller-token"}
		require.NoError(t, s.AgentCreate(agent))
		assert.NotZero(t, agent.ID)
		assert.NotZero(t, agent.Created)
		assert.Equal(t, "caller-token", agent.Token)
		assert.Empty(t, agent.EncryptionKeyID)
		want.agents["caller"] = "caller-token"

		want.check(t, s, db, true)
	})

	t.Run("a restart with the same key leaves stored data alone", func(t *testing.T) {
		before := snapshot(t, db)
		s := start(t, db, "--encryption-raw-key", "key-1")
		want.check(t, s, db, true)
		assert.Equal(t, before, snapshot(t, db))
	})

	t.Run("a missing or wrong key stops the start", func(t *testing.T) {
		_, err := setupWith(t, db)
		assert.ErrorContains(t, err, "no encryption key is configured")
		_, err = setupWith(t, db, "--encryption-raw-key", "key-2")
		assert.ErrorContains(t, err, "does not match")
		_, err = setupWith(t, db, "--encryption-raw-key", "key-1", "--encryption-tink-keyset", "/nonexistent")
		assert.ErrorContains(t, err, "at the same time")

		want.check(t, start(t, db, "--encryption-raw-key", "key-1"), db, true)
	})

	t.Run("the disable flag decrypts everything", func(t *testing.T) {
		s := start(t, db, "--encryption-raw-key", "key-1", "--encryption-disable-flag")
		want.check(t, s, db, false)

		s = start(t, db)
		want.add(t, s, "disabled")
		want.check(t, s, db, false)

		// without encryption the flag changes nothing
		before := snapshot(t, db)
		want.check(t, start(t, db, "--encryption-raw-key", "key-1", "--encryption-disable-flag"), db, false)
		assert.Equal(t, before, snapshot(t, db))
	})

	t.Run("an interrupted enable never serves ciphertext and resumes", func(t *testing.T) {
		_, err := setupWith(t, crashAfter(db, 3), "--encryption-raw-key", "key-1")
		require.ErrorIs(t, err, errCrash)

		// the key is recorded first, so a start without it does not serve
		// ciphertext
		_, err = setupWith(t, db)
		require.Error(t, err)

		want.check(t, start(t, db, "--encryption-raw-key", "key-1"), db, true)
	})

	t.Run("an interrupted disable resumes with or without the flag", func(t *testing.T) {
		_, err := setupWith(t, crashAfter(db, 3), "--encryption-raw-key", "key-1", "--encryption-disable-flag")
		require.ErrorIs(t, err, errCrash)

		// the admin changes their mind and keeps encryption
		want.check(t, start(t, db, "--encryption-raw-key", "key-1"), db, true)

		_, err = setupWith(t, crashAfter(db, 3), "--encryption-raw-key", "key-1", "--encryption-disable-flag")
		require.ErrorIs(t, err, errCrash)
		_, err = setupWith(t, db)
		require.Error(t, err)

		want.check(t, start(t, db, "--encryption-raw-key", "key-1", "--encryption-disable-flag"), db, false)
		want.check(t, start(t, db, "--encryption-raw-key", "key-1"), db, true)
	})

	t.Run("a value written during a disable gets decrypted", func(t *testing.T) {
		// a server with the key updates a secret right before this one forgets
		// the key
		other := start(t, db, "--encryption-raw-key", "key-1")
		interleaving := &interleavingStore{Store: db, beforeDelete: func() {
			secret, err := other.GlobalSecretFind("plain")
			require.NoError(t, err)
			secret.Value = "plain-updated-during-disable"
			require.NoError(t, other.SecretUpdate(secret))
			want.secrets["plain"] = secret.Value
		}}
		want.check(t, start(t, interleaving, "--encryption-raw-key", "key-1", "--encryption-disable-flag"), db, false)
		want.check(t, start(t, db, "--encryption-raw-key", "key-1"), db, true)
	})

	t.Run("a crash while creating leaves no plaintext and no partial record", func(t *testing.T) {
		crashing := crashAfter(db, 0)
		s := start(t, crashing, "--encryption-raw-key", "key-1")

		assert.ErrorIs(t, s.SecretCreate(&model.Secret{Name: "crash", Value: "crash-value"}), errCrash)
		assert.ErrorIs(t, s.RegistryCreate(&model.Registry{Address: "crash.example.com", Password: "crash-password"}), errCrash)
		assert.ErrorIs(t, s.CreateRepo(newRepo("crash", repoSecrets{"crash-webhook", "crash-clone"})), errCrash)
		assert.ErrorIs(t, s.AgentCreate(&model.Agent{Name: "crash", Token: "crash-token"}), errCrash)
		crashing.budget = 1
		assert.ErrorIs(t, s.CreateUser(newUser("crash")), errCrash)
		requireNoPlaintext(t, db, "crash-value", "crash-password", "crash-access", "crash-refresh", "crash-webhook", "crash-clone", "crash-token")

		// a secret, registry, repo or agent is created completely or not at
		// all, so the create can be retried
		s = start(t, db, "--encryption-raw-key", "key-1")
		require.NoError(t, s.SecretCreate(&model.Secret{Name: "crash", Value: "crash-value"}))
		want.secrets["crash"] = "crash-value"
		require.NoError(t, s.RegistryCreate(&model.Registry{Address: "crash.example.com", Password: "crash-password"}))
		want.registries["crash.example.com"] = "crash-password"
		want.repos["crash"] = repoSecrets{"crash-webhook", "crash-clone"}
		require.NoError(t, s.CreateRepo(newRepo("crash", want.repos["crash"])))
		require.NoError(t, s.AgentCreate(&model.Agent{Name: "crash", Token: "crash-token"}))
		want.agents["crash"] = "crash-token"

		// the user exists without tokens until the next login stores them
		user, err := s.GetUserByLogin(1, "crash")
		require.NoError(t, err)
		assert.Empty(t, user.AccessToken)
		user.AccessToken, user.RefreshToken = "crash-access", "crash-refresh"
		require.NoError(t, s.UpdateUser(user))
		want.users["crash"] = tokens{"crash-access", "crash-refresh"}

		want.check(t, s, db, true)
	})

	keys := newKeyset(t)
	keysDir := t.TempDir()

	t.Run("tink encrypts and rotates to a new primary key", func(t *testing.T) {
		start(t, db, "--encryption-raw-key", "key-1", "--encryption-disable-flag")

		s := start(t, db, "--encryption-tink-keyset", keys.write(t, keysDir, "first.json"))
		want.check(t, s, db, true)
		want.add(t, s, "tink")

		oldKey := keys.rotate(t)
		s = start(t, db, "--encryption-tink-keyset", keys.write(t, keysDir, "both.json"))
		want.check(t, s, db, true)

		// with only the new key left everything must have been re-encrypted
		keys.remove(t, oldKey)
		s = start(t, db, "--encryption-tink-keyset", keys.write(t, keysDir, "second.json"))
		want.check(t, s, db, true)
	})

	t.Run("an interrupted tink rotation resumes", func(t *testing.T) {
		oldKey := keys.rotate(t)
		rotating := keys.write(t, keysDir, "rotating.json")
		_, err := setupWith(t, crashAfter(db, 3), "--encryption-tink-keyset", rotating)
		require.ErrorIs(t, err, errCrash)

		want.check(t, start(t, db, "--encryption-tink-keyset", rotating), db, true)

		keys.remove(t, oldKey)
		want.check(t, start(t, db, "--encryption-tink-keyset", keys.write(t, keysDir, "rotated.json")), db, true)
	})

	t.Run("a value changed during a rotation gets rewritten", func(t *testing.T) {
		oldKey := keys.rotate(t)
		current := keys.write(t, keysDir, "current.json")

		// a write still in flight on a server that did not see the rotation yet
		// lands after this one listed the secrets
		interleaving := &interleavingStore{Store: db, before: func() {
			secret, err := db.GlobalSecretFind("plain")
			require.NoError(t, err)
			secret.Value, secret.EncryptionKeyID = "plain-updated-during-rotation", ""
			require.NoError(t, db.SecretUpdate(secret))
			want.secrets["plain"] = secret.Value
		}}
		want.check(t, start(t, interleaving, "--encryption-tink-keyset", current), db, true)

		keys.remove(t, oldKey)
		want.check(t, start(t, db, "--encryption-tink-keyset", keys.write(t, keysDir, "after-concurrent.json")), db, true)
	})

	t.Run("a server stops once another one changed the encryption settings", func(t *testing.T) {
		old := start(t, db, "--encryption-tink-keyset", keys.write(t, keysDir, "old.json"))
		keys.rotate(t)
		start(t, db, "--encryption-tink-keyset", keys.write(t, keysDir, "new.json"))

		// it neither writes with its old key ...
		before := snapshot(t, db)
		stopped := expectStop(t, old)
		secret := &model.Secret{Name: "plain", Value: "stale"}
		assert.ErrorIs(t, old.SecretUpdate(secret), errSettingsChanged)
		assert.ErrorIs(t, *stopped, errSettingsChanged)
		assert.Equal(t, before, snapshot(t, db))

		// ... nor reads what it cannot decrypt
		stopped = expectStop(t, old)
		_, err := old.SecretListAll()
		assert.ErrorIs(t, err, errSettingsChanged)
		assert.ErrorIs(t, *stopped, errSettingsChanged)

		// a server without key stops once encryption got enabled, and one with
		// key once it got disabled
		plain := start(t, datastore.NewTestStore(t))
		shared := plain.Store
		start(t, shared, "--encryption-raw-key", "key-1")
		stopped = expectStop(t, plain)
		assert.ErrorIs(t, plain.CreateUser(newUser("stale")), errSettingsChanged)
		assert.ErrorIs(t, *stopped, errSettingsChanged)

		encrypting := start(t, shared, "--encryption-raw-key", "key-1")
		start(t, shared, "--encryption-raw-key", "key-1", "--encryption-disable-flag")
		stopped = expectStop(t, encrypting)
		assert.ErrorIs(t, encrypting.RegistryCreate(&model.Registry{Address: "stale.example.com"}), errSettingsChanged)
		assert.ErrorIs(t, *stopped, errSettingsChanged)
	})

	t.Run("a keyset without the key in use stops the start", func(t *testing.T) {
		_, err := setupWith(t, db, "--encryption-tink-keyset", newKeyset(t).write(t, t.TempDir(), "other.json"))
		assert.ErrorContains(t, err, "does not match")
	})

	t.Run("the disable flag decrypts tink encrypted data", func(t *testing.T) {
		s := start(t, db, "--encryption-tink-keyset", keys.write(t, keysDir, "last.json"), "--encryption-disable-flag")
		want.check(t, s, db, false)
	})
}

// start runs the server setup and requires it to succeed.
func start(t *testing.T, db store.Store, args ...string) *encryptedStore {
	t.Helper()
	s, err := setupWith(t, db, args...)
	require.NoError(t, err)
	es, ok := s.(*encryptedStore)
	require.True(t, ok)
	return es
}

// expectStop records the next stop of s instead of failing the test.
func expectStop(t *testing.T, s *encryptedStore) *error {
	t.Helper()
	var stopped error
	s.stop = func(err error) { stopped = err }
	return &stopped
}

// setupWith runs the server setup. The store fails the test if it stops the
// server.
func setupWith(t *testing.T, db store.Store, args ...string) (store.Store, error) {
	t.Helper()
	var (
		s        store.Store
		setupErr error
	)
	cmd := &cli.Command{
		Flags: []cli.Flag{
			&cli.StringFlag{Name: rawKeyFlag},
			&cli.StringFlag{Name: tinkKeysetFlag},
			&cli.BoolFlag{Name: disableFlag},
		},
		Action: func(_ context.Context, c *cli.Command) error {
			s, setupErr = Setup(c, db, func(err error) { t.Errorf("unexpected stop: %v", err) })
			return nil
		},
	}
	require.NoError(t, cmd.Run(t.Context(), append([]string{"woodpecker-server"}, args...)))
	return s, setupErr
}

type tokens struct{ access, refresh string }

// repoSecrets are the webhook secret and the clone token of a repo; an empty
// clone token stands for no clone secret.
type repoSecrets struct{ webhook, clone string }

// data is what the test wrote through the store and expects to read back.
type data struct {
	secrets    map[string]string
	registries map[string]string
	users      map[string]tokens
	repos      map[string]repoSecrets
	agents     map[string]string
}

func newData() *data {
	return &data{
		secrets:    make(map[string]string),
		registries: make(map[string]string),
		users:      make(map[string]tokens),
		repos:      make(map[string]repoSecrets),
		agents:     make(map[string]string),
	}
}

func newUser(login string) *model.User {
	return &model.User{
		ForgeID:       1,
		ForgeRemoteID: model.ForgeRemoteID(login),
		Login:         login,
		Hash:          login + "-hash",
		AccessToken:   login + "-access",
		RefreshToken:  login + "-refresh",
	}
}

func newRepo(name string, secrets repoSecrets) *model.Repo {
	repo := &model.Repo{
		ForgeID:       1,
		ForgeRemoteID: model.ForgeRemoteID(name),
		Owner:         "owner",
		Name:          name,
		FullName:      "owner/" + name,
		WebhookSecret: secrets.webhook,
	}
	if secrets.clone != "" {
		repo.CloneSecret = &model.CloneSecret{Login: "clone", Token: secrets.clone, ForgeRemoteID: "7"}
	}
	return repo
}

func cloneToken(repo *model.Repo) string {
	if repo.CloneSecret == nil {
		return ""
	}
	return repo.CloneSecret.Token
}

// add writes a global secret, a repo secret, a registry, a user and a repo,
// and updates older records, all named after the phase.
func (d *data) add(t *testing.T, s store.Store, phase string) {
	t.Helper()
	require.NoError(t, s.SecretCreate(&model.Secret{Name: phase, Value: phase + "-value"}))
	d.secrets[phase] = phase + "-value"
	require.NoError(t, s.SecretCreate(&model.Secret{RepoID: 1, Name: phase + "-repo", Value: phase + "-repo-value"}))
	d.secrets[phase+"-repo"] = phase + "-repo-value"

	require.NoError(t, s.RegistryCreate(&model.Registry{Address: phase + ".example.com", Username: "u", Password: phase + "-password"}))
	d.registries[phase+".example.com"] = phase + "-password"

	require.NoError(t, s.CreateUser(newUser(phase)))
	d.users[phase] = tokens{phase + "-access", phase + "-refresh"}

	d.repos[phase] = repoSecrets{phase + "-webhook", phase + "-clone"}
	require.NoError(t, s.CreateRepo(newRepo(phase, d.repos[phase])))

	require.NoError(t, s.AgentCreate(&model.Agent{Name: phase, Token: phase + "-token"}))
	d.agents[phase] = phase + "-token"

	if phase == "plain" {
		d.repos["no-clone"] = repoSecrets{webhook: "no-clone-webhook"}
		require.NoError(t, s.CreateRepo(newRepo("no-clone", d.repos["no-clone"])))
		return
	}
	secret, err := s.GlobalSecretFind("plain")
	require.NoError(t, err)
	secret.Value = "plain-updated-in-" + phase
	require.NoError(t, s.SecretUpdate(secret))
	d.secrets["plain"] = secret.Value

	registry, err := s.GlobalRegistryFind("plain.example.com")
	require.NoError(t, err)
	registry.Password = "plain-password-updated-in-" + phase
	require.NoError(t, s.RegistryUpdate(registry))
	d.registries["plain.example.com"] = registry.Password

	user, err := s.GetUserByLogin(1, "plain")
	require.NoError(t, err)
	user.AccessToken = "plain-access-updated-in-" + phase
	require.NoError(t, s.UpdateUser(user))
	d.users["plain"] = tokens{user.AccessToken, user.RefreshToken}

	repo, err := s.GetRepoName("owner/plain")
	require.NoError(t, err)
	repo.CloneSecret.Token = "plain-clone-updated-in-" + phase
	require.NoError(t, s.UpdateRepo(repo))
	d.repos["plain"] = repoSecrets{repo.WebhookSecret, repo.CloneSecret.Token}

	agent, err := s.AgentFindByToken(d.agents["plain"])
	require.NoError(t, err)
	agent.Token = "plain-token-updated-in-" + phase
	require.NoError(t, s.AgentUpdate(agent))
	d.agents["plain"] = agent.Token
}

// check compares the data read through s with what was written, and the data
// at rest in db with the expected form.
func (d *data) check(t *testing.T, s, db store.Store, encrypted bool) {
	t.Helper()

	secrets, err := s.SecretListAll()
	require.NoError(t, err)
	got := make(map[string]string)
	for _, secret := range secrets {
		got[secret.Name] = secret.Value
	}
	assert.Equal(t, d.secrets, got, "secrets")

	registries, err := s.RegistryListAll()
	require.NoError(t, err)
	got = make(map[string]string)
	for _, registry := range registries {
		got[registry.Address] = registry.Password
	}
	assert.Equal(t, d.registries, got, "registries")

	users, err := s.GetUserList(&model.ListOptionsWithAll{All: true})
	require.NoError(t, err)
	gotUsers := make(map[string]tokens)
	for _, user := range users {
		gotUsers[user.Login] = tokens{user.AccessToken, user.RefreshToken}
	}
	assert.Equal(t, d.users, gotUsers, "users")

	repos, err := s.RepoListAll(false, &model.ListOptionsWithAll{All: true})
	require.NoError(t, err)
	gotRepos := make(map[string]repoSecrets)
	for _, repo := range repos {
		gotRepos[repo.Name] = repoSecrets{repo.WebhookSecret, cloneToken(repo)}
	}
	assert.Equal(t, d.repos, gotRepos, "repos")

	agents, err := s.AgentList(&model.ListOptionsWithAll{All: true})
	require.NoError(t, err)
	gotAgents := make(map[string]string)
	for _, agent := range agents {
		gotAgents[agent.Name] = agent.Token
	}
	assert.Equal(t, d.agents, gotAgents, "agents")
	for name, token := range d.agents {
		agent, err := s.AgentFindByToken(token)
		if assert.NoError(t, err, "agent %s by token", name) {
			assert.Equal(t, name, agent.Name)
		}
	}

	stored := snapshot(t, db)
	for key, value := range stored {
		if key == keyIDConfigKey {
			continue
		}
		assert.Equal(t, encrypted, value.keyID != "", "key id of %s", key)
		assert.Equal(t, encrypted, value.value != d.plaintext(key), "stored form of %s", key)
	}
	_, hasKeyID := stored[keyIDConfigKey]
	assert.Equal(t, encrypted, hasKeyID, "stored key id")
}

// plaintext returns the expected plaintext of a snapshot key.
func (d *data) plaintext(key string) string {
	kind, name, _ := strings.Cut(key, " ")
	switch kind {
	case "secret":
		return d.secrets[name]
	case "registry":
		return d.registries[name]
	case "access-token":
		return d.users[name].access
	case "refresh-token":
		return d.users[name].refresh
	case "webhook-secret":
		return d.repos[name].webhook
	case "clone-token":
		return d.repos[name].clone
	case "agent-token":
		return d.agents[name]
	}
	return ""
}

type stored struct{ value, keyID string }

// snapshot returns the values at rest, keyed by kind and name.
func snapshot(t *testing.T, db store.Store) map[string]stored {
	t.Helper()
	values := make(map[string]stored)
	secrets, err := db.SecretListAll()
	require.NoError(t, err)
	for _, secret := range secrets {
		values["secret "+secret.Name] = stored{secret.Value, secret.EncryptionKeyID}
	}
	registries, err := db.RegistryListAll()
	require.NoError(t, err)
	for _, registry := range registries {
		values["registry "+registry.Address] = stored{registry.Password, registry.EncryptionKeyID}
	}
	users, err := db.GetUserList(&model.ListOptionsWithAll{All: true})
	require.NoError(t, err)
	for _, user := range users {
		values["access-token "+user.Login] = stored{user.AccessToken, user.EncryptionKeyID}
		values["refresh-token "+user.Login] = stored{user.RefreshToken, user.EncryptionKeyID}
	}
	repos, err := db.RepoListAll(false, &model.ListOptionsWithAll{All: true})
	require.NoError(t, err)
	for _, repo := range repos {
		values["webhook-secret "+repo.Name] = stored{repo.WebhookSecret, repo.EncryptionKeyID}
		if repo.CloneSecret != nil {
			values["clone-token "+repo.Name] = stored{repo.CloneSecret.Token, repo.EncryptionKeyID}
		}
	}
	agents, err := db.AgentList(&model.ListOptionsWithAll{All: true})
	require.NoError(t, err)
	for _, agent := range agents {
		values["agent-token "+agent.Name] = stored{agent.Token, agent.EncryptionKeyID}
	}
	if keyID, err := db.ServerConfigGet(keyIDConfigKey); err == nil {
		values[keyIDConfigKey] = stored{value: keyID}
	}
	return values
}

func requireNoPlaintext(t *testing.T, db store.Store, plaintexts ...string) {
	t.Helper()
	for key, value := range snapshot(t, db) {
		for _, plaintext := range plaintexts {
			assert.NotEqual(t, plaintext, value.value, "plaintext at rest in %s", key)
		}
	}
}

var errCrash = errors.New("server crashed")

// crashingStore fails every write once its budget is used up, like a server
// that dies in the middle of a run.
type crashingStore struct {
	store.Store
	budget int
}

func crashAfter(db store.Store, writes int) *crashingStore {
	return &crashingStore{Store: db, budget: writes}
}

func (c *crashingStore) write() error {
	if c.budget == 0 {
		return errCrash
	}
	c.budget--
	return nil
}

func (c *crashingStore) SecretCreate(secret *model.Secret) error {
	if err := c.write(); err != nil {
		return err
	}
	return c.Store.SecretCreate(secret)
}

func (c *crashingStore) SecretSwapValue(secret *model.Secret, oldValue, oldKeyID string) (bool, error) {
	if err := c.write(); err != nil {
		return false, err
	}
	return c.Store.SecretSwapValue(secret, oldValue, oldKeyID)
}

func (c *crashingStore) RegistryCreate(registry *model.Registry) error {
	if err := c.write(); err != nil {
		return err
	}
	return c.Store.RegistryCreate(registry)
}

func (c *crashingStore) RegistrySwapPassword(registry *model.Registry, oldPassword, oldKeyID string) (bool, error) {
	if err := c.write(); err != nil {
		return false, err
	}
	return c.Store.RegistrySwapPassword(registry, oldPassword, oldKeyID)
}

func (c *crashingStore) CreateUser(user *model.User) error {
	if err := c.write(); err != nil {
		return err
	}
	return c.Store.CreateUser(user)
}

func (c *crashingStore) UpdateUser(user *model.User) error {
	if err := c.write(); err != nil {
		return err
	}
	return c.Store.UpdateUser(user)
}

func (c *crashingStore) UserSwapTokens(user *model.User, oldAccessToken, oldRefreshToken, oldKeyID string) (bool, error) {
	if err := c.write(); err != nil {
		return false, err
	}
	return c.Store.UserSwapTokens(user, oldAccessToken, oldRefreshToken, oldKeyID)
}

func (c *crashingStore) CreateRepo(repo *model.Repo) error {
	if err := c.write(); err != nil {
		return err
	}
	return c.Store.CreateRepo(repo)
}

func (c *crashingStore) RepoSwapSecrets(repo *model.Repo, oldWebhookSecret string, oldCloneSecret *model.CloneSecret, oldKeyID string) (bool, error) {
	if err := c.write(); err != nil {
		return false, err
	}
	return c.Store.RepoSwapSecrets(repo, oldWebhookSecret, oldCloneSecret, oldKeyID)
}

func (c *crashingStore) AgentCreate(agent *model.Agent) error {
	if err := c.write(); err != nil {
		return err
	}
	return c.Store.AgentCreate(agent)
}

func (c *crashingStore) AgentSwapToken(agent *model.Agent, oldToken, oldKeyID string) (bool, error) {
	if err := c.write(); err != nil {
		return false, err
	}
	return c.Store.AgentSwapToken(agent, oldToken, oldKeyID)
}

func (c *crashingStore) ServerConfigSet(key, value string) error {
	if err := c.write(); err != nil {
		return err
	}
	return c.Store.ServerConfigSet(key, value)
}

func (c *crashingStore) ServerConfigDelete(key string) error {
	if err := c.write(); err != nil {
		return err
	}
	return c.Store.ServerConfigDelete(key)
}

// interleavingStore runs before once right after the secrets were listed,
// and beforeDelete once before the stored key id gets deleted, like another
// server writing meanwhile.
type interleavingStore struct {
	store.Store
	before       func()
	beforeDelete func()
}

func (i *interleavingStore) SecretListAll() ([]*model.Secret, error) {
	secrets, err := i.Store.SecretListAll()
	if i.before != nil {
		before := i.before
		i.before = nil
		before()
	}
	return secrets, err
}

func (i *interleavingStore) ServerConfigDelete(key string) error {
	if i.beforeDelete != nil {
		beforeDelete := i.beforeDelete
		i.beforeDelete = nil
		beforeDelete()
	}
	return i.Store.ServerConfigDelete(key)
}

// tinkKeys is a tink keyset the test rotates like an admin would.
type tinkKeys struct {
	manager *keyset.Manager
}

func newKeyset(t *testing.T) *tinkKeys {
	t.Helper()
	handle, err := keyset.NewHandle(aead.AES256GCMKeyTemplate())
	require.NoError(t, err)
	return &tinkKeys{manager: keyset.NewManagerFromHandle(handle)}
}

// rotate adds a new primary key and returns the id of the old one.
func (k *tinkKeys) rotate(t *testing.T) uint32 {
	t.Helper()
	handle, err := k.manager.Handle()
	require.NoError(t, err)
	old := handle.KeysetInfo().GetPrimaryKeyId()
	id, err := k.manager.Add(aead.AES256GCMKeyTemplate())
	require.NoError(t, err)
	require.NoError(t, k.manager.SetPrimary(id))
	return old
}

func (k *tinkKeys) remove(t *testing.T, id uint32) {
	t.Helper()
	require.NoError(t, k.manager.Disable(id))
	require.NoError(t, k.manager.Delete(id))
}

func (k *tinkKeys) write(t *testing.T, dir, name string) string {
	t.Helper()
	handle, err := k.manager.Handle()
	require.NoError(t, err)
	path := filepath.Join(dir, name)
	file, err := os.Create(path)
	require.NoError(t, err)
	require.NoError(t, insecure_clear_text_keyset.Write(handle, keyset.NewJSONWriter(file)))
	require.NoError(t, file.Close())
	return path
}
