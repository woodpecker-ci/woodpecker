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
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tink-crypto/tink-go/v2/aead"
	insecure_clear_text_keyset "github.com/tink-crypto/tink-go/v2/insecurecleartextkeyset"
	"github.com/tink-crypto/tink-go/v2/keyset"
	"github.com/tink-crypto/tink-go/v2/tink"
	"github.com/urfave/cli/v3"
)

func loadKeyWith(t *testing.T, args ...string) (tink.AEAD, string, error) {
	t.Helper()
	var (
		key   tink.AEAD
		keyID string
		err   error
	)
	cmd := &cli.Command{
		Flags: []cli.Flag{
			&cli.StringFlag{Name: rawKeyFlag},
			&cli.StringFlag{Name: tinkKeysetFlag},
		},
		Action: func(_ context.Context, c *cli.Command) error {
			key, keyID, err = loadKey(c)
			return nil
		},
	}
	require.NoError(t, cmd.Run(t.Context(), append([]string{"woodpecker-server"}, args...)))
	return key, keyID, err
}

func TestLoadKey(t *testing.T) {
	t.Run("no key configured", func(t *testing.T) {
		key, _, err := loadKeyWith(t)
		require.NoError(t, err)
		assert.Nil(t, key)

		// a blank WOODPECKER_ENCRYPTION_KEY is trimmed to an empty value
		key, _, err = loadKeyWith(t, "--encryption-raw-key", "")
		require.NoError(t, err)
		assert.Nil(t, key)
	})

	t.Run("raw key and keyset at once", func(t *testing.T) {
		_, _, err := loadKeyWith(t, "--encryption-raw-key", "key", "--encryption-tink-keyset", "keyset.json")
		assert.Error(t, err)
	})

	t.Run("raw key", func(t *testing.T) {
		key, id, err := loadKeyWith(t, "--encryption-raw-key", "key")
		require.NoError(t, err)
		require.NotNil(t, key)
		_, wantID, err := rawAESKey("key")
		require.NoError(t, err)
		assert.Equal(t, wantID, id)
	})
}

func TestRawAESKey(t *testing.T) {
	t.Run("known vector", func(t *testing.T) {
		// Pins the raw key -> AES key derivation (SHAKE256, 32 bytes), the key
		// id and the ciphertext format (nonce, then sealed data) so that
		// refactorings do not silently break decryption of existing data. The
		// ciphertext was made with another AES-GCM implementation.
		key, id, err := rawAESKey("this-is-a-test-password")
		require.NoError(t, err)
		assert.Equal(t, "da16b2a62af81502faa8906f134df2220dcaa1bd44ef8112810b150d4e7563a2", id)

		plaintext, err := decrypt(key, "AAECAwQFBgcICQoLf+8y1zKVbljfIM/6J1LKLDEEh4t5+hYlGw==", "associated-data")
		require.NoError(t, err)
		assert.Equal(t, "plaintext", plaintext)
	})

	t.Run("the key id identifies the key", func(t *testing.T) {
		_, id, err := rawAESKey("key")
		require.NoError(t, err)
		_, sameID, err := rawAESKey("key")
		require.NoError(t, err)
		_, otherID, err := rawAESKey("other")
		require.NoError(t, err)

		assert.Equal(t, id, sameID)
		assert.NotEqual(t, id, otherID)
		assert.Len(t, id, 64)
	})

	t.Run("the key id does not reveal the key", func(t *testing.T) {
		// The key id is stored (encrypted) in the database.
		_, id, err := rawAESKey("this-is-a-test-password")
		require.NoError(t, err)

		// the AES key derived from this raw key
		key := "fd0331e5103fcd88306554e97f1e25e1b7fa73622ed18dd8a396d194f9271f6a"
		assert.NotContains(t, id, key)
	})
}

func TestTinkKey(t *testing.T) {
	t.Run("the key id is the primary key id", func(t *testing.T) {
		handle, err := keyset.NewHandle(aead.AES256GCMKeyTemplate())
		require.NoError(t, err)
		path := filepath.Join(t.TempDir(), "keyset.json")
		file, err := os.Create(path)
		require.NoError(t, err)
		require.NoError(t, insecure_clear_text_keyset.Write(handle, keyset.NewJSONWriter(file)))
		require.NoError(t, file.Close())

		key, id, err := tinkKey(path)
		require.NoError(t, err)
		require.NotNil(t, key)
		assert.Equal(t, strconv.FormatUint(uint64(handle.KeysetInfo().GetPrimaryKeyId()), 10), id)
	})

	t.Run("a missing or broken keyset file", func(t *testing.T) {
		_, _, err := tinkKey(filepath.Join(t.TempDir(), "missing.json"))
		assert.ErrorContains(t, err, "failed opening encryption keyset file")

		path := filepath.Join(t.TempDir(), "broken.json")
		require.NoError(t, os.WriteFile(path, []byte("{"), 0o600))
		_, _, err = tinkKey(path)
		assert.ErrorContains(t, err, "failed reading encryption keyset from file")
	})
}
