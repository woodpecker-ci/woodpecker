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
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha3"
	"encoding/hex"
	"fmt"
	"os"
	"strconv"

	"github.com/tink-crypto/tink-go/v2/aead"
	insecure_clear_text_keyset "github.com/tink-crypto/tink-go/v2/insecurecleartextkeyset"
	"github.com/tink-crypto/tink-go/v2/keyset"
	"github.com/tink-crypto/tink-go/v2/tink"
)

const (
	keyIDDomainSeparation = "woodpecker-encryption-key-id/v1"
	keySize               = 32 // AES-256
)

// rawAESKey derives an AES-256-GCM key from the raw key. Its id is derived
// with domain separation, so it reveals nothing about the key.
func rawAESKey(rawKey string) (tink.AEAD, string, error) {
	key := sha3.SumSHAKE256([]byte(rawKey), keySize)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, "", err
	}
	gcm, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, "", err
	}
	id := sha3.SumSHAKE256(append([]byte(keyIDDomainSeparation), key...), keySize)
	return aesGCM{gcm}, hex.EncodeToString(id), nil
}

// aesGCM adapts AES-GCM with random nonces to tink.AEAD.
type aesGCM struct {
	cipher.AEAD
}

func (a aesGCM) Encrypt(plaintext, associatedData []byte) ([]byte, error) {
	return a.Seal(nil, nil, plaintext, associatedData), nil
}

func (a aesGCM) Decrypt(ciphertext, associatedData []byte) ([]byte, error) {
	return a.Open(nil, nil, ciphertext, associatedData)
}

// tinkKey loads a tink AEAD keyset from a JSON file. Its id is the id of the
// primary key.
func tinkKey(path string) (tink.AEAD, string, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, "", fmt.Errorf("failed opening encryption keyset file: %w", err)
	}
	defer file.Close()

	handle, err := insecure_clear_text_keyset.Read(keyset.NewJSONReader(file))
	if err != nil {
		return nil, "", fmt.Errorf("failed reading encryption keyset from file: %w", err)
	}
	key, err := aead.New(handle)
	if err != nil {
		return nil, "", fmt.Errorf("failed initializing AEAD instance: %w", err)
	}
	return key, strconv.FormatUint(uint64(handle.KeysetInfo().GetPrimaryKeyId()), 10), nil
}
