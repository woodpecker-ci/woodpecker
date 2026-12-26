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
	"encoding/base64"
	"errors"
	"fmt"

	"github.com/rs/zerolog/log"
	"github.com/tink-crypto/tink-go/v2/tink"

	"go.woodpecker-ci.org/woodpecker/v3/server/services/encryption/types"
	"go.woodpecker-ci.org/woodpecker/v3/server/store"
	store_types "go.woodpecker-ci.org/woodpecker/v3/server/store/types"
)

const (
	// Server config holding the id of the key the data is encrypted with,
	// encrypted with that key. It exists exactly while encryption is enabled.
	keyIDConfigKey      = "encryption-ciphertext-sample"
	keyIDAssociatedData = "Primary key id"
)

var (
	errEncryptionNotEnabled = errors.New("encryption is not enabled")
	errEncryptionKeyInvalid = errors.New("encryption key does not match the key the data is encrypted with")
	errEncryptionKeyRotated = errors.New("encryption key has a new primary key")
)

// encryptionService encrypts the data of its clients with a raw AES key or a
// tink keyset.
type encryptionService struct {
	store store.Store
	// key decrypts values of every key the data may be encrypted with.
	key tink.AEAD
	// keyID identifies the key new values are encrypted with.
	keyID   string
	clients []types.EncryptionClient
}

func (svc *encryptionService) Encrypt(plaintext, associatedData string) (string, error) {
	return encrypt(svc.key, plaintext, associatedData)
}

func (svc *encryptionService) Decrypt(ciphertext, associatedData string) (string, error) {
	return decrypt(svc.key, ciphertext, associatedData)
}

// Disable decrypts the data of all clients and forgets the key.
func (svc *encryptionService) Disable() error {
	for _, client := range svc.clients {
		if err := client.MigrateEncryption(&noEncryption{}); err != nil {
			return fmt.Errorf("could not decrypt data: %w", err)
		}
	}
	if err := svc.store.ServerConfigDelete(keyIDConfigKey); err != nil {
		return err
	}
	log.Warn().Msg("encryption disabled")
	return nil
}

// validate reports whether the stored key id matches the key.
func (svc *encryptionService) validate() error {
	storedKeyID, err := svc.store.ServerConfigGet(keyIDConfigKey)
	if errors.Is(err, store_types.ErrRecordNotExist) {
		return errEncryptionNotEnabled
	} else if err != nil {
		return err
	}

	keyID, err := svc.Decrypt(storedKeyID, keyIDAssociatedData)
	if err != nil {
		return errEncryptionKeyInvalid
	}
	if keyID != svc.keyID {
		return errEncryptionKeyRotated
	}
	return nil
}

// enable encrypts the data of all clients and stores the key id.
func (svc *encryptionService) enable() error {
	for _, client := range svc.clients {
		if err := client.EnableEncryption(); err != nil {
			return fmt.Errorf("could not encrypt data: %w", err)
		}
	}
	if err := svc.saveKeyID(); err != nil {
		return err
	}
	log.Warn().Msg("encryption enabled")
	return nil
}

// rotate stores the new key id and re-encrypts the data of all clients with
// the new primary key.
func (svc *encryptionService) rotate() error {
	if err := svc.saveKeyID(); err != nil {
		return err
	}
	for _, client := range svc.clients {
		if err := client.MigrateEncryption(svc); err != nil {
			return fmt.Errorf("could not re-encrypt data: %w", err)
		}
	}
	log.Warn().Msg("data re-encrypted with the new primary key")
	return nil
}

func (svc *encryptionService) saveKeyID() error {
	encrypted, err := svc.Encrypt(svc.keyID, keyIDAssociatedData)
	if err != nil {
		return err
	}
	return svc.store.ServerConfigSet(keyIDConfigKey, encrypted)
}

// encrypt encrypts value with key, bound to the associated data, and encodes
// the ciphertext as base64.
func encrypt(key tink.AEAD, value, associatedData string) (string, error) {
	ciphertext, err := key.Encrypt([]byte(value), []byte(associatedData))
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(ciphertext), nil
}

// decrypt reverses encrypt.
func decrypt(key tink.AEAD, value, associatedData string) (string, error) {
	ciphertext, err := base64.StdEncoding.DecodeString(value)
	if err != nil {
		return "", err
	}
	plaintext, err := key.Decrypt(ciphertext, []byte(associatedData))
	if err != nil {
		return "", err
	}
	return string(plaintext), nil
}
