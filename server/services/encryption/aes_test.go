// Copyright 2023 Woodpecker Authors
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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tink-crypto/tink-go/v2/subtle/random"

	store_mocks "go.woodpecker-ci.org/woodpecker/v3/server/store/mocks"
)

func TestValidateKeyAcrossRestart(t *testing.T) {
	password := string(random.GetRandomBytes(32))

	// first service instance: enable encryption and store the sample
	first := &aesEncryptionService{}
	require.NoError(t, first.loadCipher(password))
	sample, err := first.Encrypt(first.keyID, keyIDAssociatedData)
	require.NoError(t, err)

	// second service instance ("after restart"): same password, stored sample
	s := store_mocks.NewMockStore(t)
	s.On("ServerConfigGet", ciphertextSampleConfigKey).Return(sample, nil)

	second := &aesEncryptionService{store: s}
	require.NoError(t, second.loadCipher(password))
	assert.NoError(t, second.validateKey())
}

func TestValidateKeyWrongPassword(t *testing.T) {
	// sample was created with a different password -> key must be rejected
	first := &aesEncryptionService{}
	require.NoError(t, first.loadCipher("correct-password"))
	sample, err := first.Encrypt(first.keyID, keyIDAssociatedData)
	require.NoError(t, err)

	s := store_mocks.NewMockStore(t)
	s.On("ServerConfigGet", ciphertextSampleConfigKey).Return(sample, nil)

	second := &aesEncryptionService{store: s}
	require.NoError(t, second.loadCipher("wrong-password"))
	assert.Error(t, second.validateKey())
}
