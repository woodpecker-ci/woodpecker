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
	"errors"
	"fmt"

	"github.com/tink-crypto/tink-go/v2/tink"

	"go.woodpecker-ci.org/woodpecker/v3/server/store"
	"go.woodpecker-ci.org/woodpecker/v3/server/store/types"
)

const maxRewritePasses = 10

// errNoKey is returned for an encrypted value on a server without key.
var errNoKey = errors.New("value is encrypted, but no encryption key is configured")

// errSettingsChanged stops a server whose encryption settings are outdated.
var errSettingsChanged = errors.New("another server changed the encryption settings, " +
	"restart this server with the same encryption key and flags")

// encryptedStore encrypts secrets and credentials on write and decrypts them
// on read; the records it returns hold plaintext and an empty key id.
type encryptedStore struct {
	store.Store
	// key decrypts values of every key the data may be encrypted with. It is
	// nil without encryption.
	key tink.AEAD
	// keyID identifies the key new values are encrypted with. Empty stores
	// plaintext.
	keyID string
	// state is the stored key id config as this server left it, empty if
	// there is none.
	state string
	// stop shuts the server down.
	stop func(error)
}

// check stops the server if another server changed the encryption settings
// since this one started, so no server uses an outdated key.
func (s *encryptedStore) check() error {
	state, err := s.ServerConfigGet(keyIDConfigKey)
	if err != nil && !errors.Is(err, types.ErrRecordNotExist) {
		return err
	}
	if state != s.state {
		s.stop(errSettingsChanged)
		return errSettingsChanged
	}
	return nil
}

// seal returns value and key id as they are stored.
func (s *encryptedStore) seal(value, associatedData string) (string, string, error) {
	if s.keyID == "" {
		return value, "", nil
	}
	encrypted, err := encrypt(s.key, value, associatedData)
	return encrypted, s.keyID, err
}

// open returns the plaintext of a stored value.
func (s *encryptedStore) open(value, keyID, associatedData string) (string, error) {
	if keyID == "" {
		return value, nil
	}
	err := errNoKey
	if s.key != nil {
		var plaintext string
		if plaintext, err = decrypt(s.key, value, associatedData); err == nil {
			return plaintext, nil
		}
	}
	// the value may be written with a key another server switched to
	if err := s.check(); err != nil {
		return "", err
	}
	return "", fmt.Errorf("key %s: %w", keyID, err)
}

// rewrite brings every stored value into the form s writes; a value another
// server changed meanwhile gets rewritten in the next pass.
func (s *encryptedStore) rewrite() error {
	for range maxRewritePasses {
		conflicts := 0
		for _, rewrite := range []func() (int, error){s.rewriteSecrets, s.rewriteRegistries, s.rewriteUsers, s.rewriteRepos, s.rewriteAgents} {
			n, err := rewrite()
			if err != nil {
				return err
			}
			conflicts += n
		}
		if conflicts == 0 {
			return nil
		}
	}
	return errors.New("data kept changing while it was being converted")
}

// opened returns a func that opens a record a store method returned.
func opened[T any](open func(*T) error) func(*T, error) (*T, error) {
	return func(record *T, err error) (*T, error) {
		if err != nil {
			return nil, err
		}
		return record, open(record)
	}
}

// openedAll returns a func that opens every record a store method returned.
func openedAll[T any](open func(*T) error) func([]*T, error) ([]*T, error) {
	return func(records []*T, err error) ([]*T, error) {
		if err != nil {
			return nil, err
		}
		for _, record := range records {
			if err := open(record); err != nil {
				return nil, err
			}
		}
		return records, nil
	}
}

// sealed returns a sealed copy of record to write, so the caller keeps the
// plaintext.
func sealed[T any](s *encryptedStore, record *T, seal func(*T) error) (*T, error) {
	if err := s.check(); err != nil {
		return nil, err
	}
	sealedRecord := *record
	return &sealedRecord, seal(&sealedRecord)
}
