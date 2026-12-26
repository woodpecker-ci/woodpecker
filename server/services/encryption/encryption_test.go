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

package encryption

import (
	"context"
	"errors"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tink-crypto/tink-go/v2/aead"
	"github.com/tink-crypto/tink-go/v2/keyset"
	"github.com/tink-crypto/tink-go/v2/tink"
	"github.com/urfave/cli/v3"

	"go.woodpecker-ci.org/woodpecker/v3/server/services/encryption/types"
	store_mocks "go.woodpecker-ci.org/woodpecker/v3/server/store/mocks"
	store_types "go.woodpecker-ci.org/woodpecker/v3/server/store/types"
)

// fakeClient is a minimal EncryptionClient that records whether the service was
// set and can be made to fail on demand.
type fakeClient struct {
	setErr  error
	service types.EncryptionService
}

func (c *fakeClient) SetEncryptionService(svc types.EncryptionService) error {
	c.service = svc
	return c.setErr
}
func (c *fakeClient) EnableEncryption() error                           { return nil }
func (c *fakeClient) MigrateEncryption(_ types.EncryptionService) error { return nil }

func TestNoEncryptionService(t *testing.T) {
	t.Parallel()

	svc := &noEncryption{}

	t.Run("encrypt and decrypt are passthrough", func(t *testing.T) {
		t.Parallel()
		ct, err := svc.Encrypt("plaintext", "associated")
		require.NoError(t, err)
		assert.Equal(t, "plaintext", ct)

		pt, err := svc.Decrypt("ciphertext", "associated")
		require.NoError(t, err)
		assert.Equal(t, "ciphertext", pt)
	})

	t.Run("disable is a no-op", func(t *testing.T) {
		t.Parallel()
		assert.NoError(t, svc.Disable())
	})
}

func TestNoEncryptionBuilder(t *testing.T) {
	t.Parallel()

	t.Run("wires service into all clients", func(t *testing.T) {
		t.Parallel()
		c1, c2 := &fakeClient{}, &fakeClient{}
		svc, err := noEncryptionBuilder{}.WithClients([]types.EncryptionClient{c1, c2}).Build()
		require.NoError(t, err)
		assert.NotNil(t, svc)
		assert.Same(t, svc, c1.service)
		assert.Same(t, svc, c2.service)
	})

	t.Run("propagates client error", func(t *testing.T) {
		t.Parallel()
		wantErr := errors.New("set failed")
		_, err := noEncryptionBuilder{}.
			WithClients([]types.EncryptionClient{&fakeClient{setErr: wantErr}}).
			Build()
		assert.ErrorIs(t, err, wantErr)
	})
}

func build(t *testing.T, s *store_mocks.MockStore, client types.EncryptionClient, args ...string) error {
	t.Helper()
	var err error
	cmd := &cli.Command{
		Flags: []cli.Flag{
			&cli.StringFlag{Name: rawKeyFlag},
			&cli.StringFlag{Name: tinkKeysetFlag},
			&cli.BoolFlag{Name: disableFlag},
		},
		Action: func(_ context.Context, c *cli.Command) error {
			err = Encryption(c, s).WithClient(client).Build()
			return nil
		},
	}
	require.NoError(t, cmd.Run(t.Context(), append([]string{"woodpecker"}, args...)))
	return err
}

func TestBuildWhileNotEnabled(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		args []string
	}{
		{name: "without a key"},
		{name: "disable flag with a key", args: []string{"--encryption-raw-key", "secret", "--encryption-disable-flag"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			// the strict mock fails on any write, so nothing gets encrypted
			s := store_mocks.NewMockStore(t)
			s.On("ServerConfigGet", keyIDConfigKey).Return("", store_types.ErrRecordNotExist)
			client := &fakeClient{}
			require.NoError(t, build(t, s, client, tt.args...))
			assert.IsType(t, &noEncryption{}, client.service)
		})
	}
}

func TestBuildFails(t *testing.T) {
	t.Parallel()

	t.Run("enabled without a key", func(t *testing.T) {
		t.Parallel()
		s := store_mocks.NewMockStore(t)
		s.On("ServerConfigGet", keyIDConfigKey).Return("sample", nil)
		assert.Error(t, build(t, s, &fakeClient{}))
	})

	t.Run("store error", func(t *testing.T) {
		t.Parallel()
		s := store_mocks.NewMockStore(t)
		s.On("ServerConfigGet", keyIDConfigKey).Return("", errors.New("db down"))
		assert.Error(t, build(t, s, &fakeClient{}))
	})
}

func TestValidate(t *testing.T) {
	t.Parallel()

	rawService := func(t *testing.T, s *store_mocks.MockStore, rawKey string) *encryptionService {
		key, keyID, err := rawAESKey(rawKey)
		require.NoError(t, err)
		return &encryptionService{store: s, key: key, keyID: keyID}
	}
	tinkService := func(t *testing.T, s *store_mocks.MockStore) *encryptionService {
		handle, err := keyset.NewHandle(aead.AES256GCMKeyTemplate())
		require.NoError(t, err)
		var key tink.AEAD
		key, err = aead.New(handle)
		require.NoError(t, err)
		return &encryptionService{store: s, key: key, keyID: strconv.FormatUint(uint64(handle.KeysetInfo().GetPrimaryKeyId()), 10)}
	}
	storeKeyID := func(t *testing.T, s *store_mocks.MockStore, svc *encryptionService, keyID string) {
		encrypted, err := svc.Encrypt(keyID, keyIDAssociatedData)
		require.NoError(t, err)
		s.On("ServerConfigGet", keyIDConfigKey).Return(encrypted, nil)
	}

	t.Run("not enabled without a stored key id", func(t *testing.T) {
		t.Parallel()
		s := store_mocks.NewMockStore(t)
		s.On("ServerConfigGet", keyIDConfigKey).Return("", store_types.ErrRecordNotExist)
		assert.ErrorIs(t, rawService(t, s, "key").validate(), errEncryptionNotEnabled)
	})

	t.Run("valid after a restart with the same key", func(t *testing.T) {
		t.Parallel()
		s := store_mocks.NewMockStore(t)
		before := rawService(t, s, "key")
		storeKeyID(t, s, before, before.keyID)
		assert.NoError(t, rawService(t, s, "key").validate())
	})

	t.Run("rotated when the stored key id is another key of the keyset", func(t *testing.T) {
		t.Parallel()
		s := store_mocks.NewMockStore(t)
		svc := tinkService(t, s)
		storeKeyID(t, s, svc, "old-key-id")
		assert.ErrorIs(t, svc.validate(), errEncryptionKeyRotated)
	})

	t.Run("invalid with another raw key", func(t *testing.T) {
		t.Parallel()
		s := store_mocks.NewMockStore(t)
		other := rawService(t, s, "other")
		storeKeyID(t, s, other, other.keyID)
		assert.ErrorIs(t, rawService(t, s, "key").validate(), errEncryptionKeyInvalid)
	})

	t.Run("invalid with another tink keyset", func(t *testing.T) {
		t.Parallel()
		s := store_mocks.NewMockStore(t)
		other := tinkService(t, s)
		storeKeyID(t, s, other, other.keyID)
		assert.ErrorIs(t, tinkService(t, s).validate(), errEncryptionKeyInvalid)
	})
}
