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

// Package encryption encrypts secrets and credentials at rest.
package encryption

import (
	"errors"
	"fmt"

	"github.com/rs/zerolog/log"
	"github.com/urfave/cli/v3"

	"go.woodpecker-ci.org/woodpecker/v3/server/store"
	"go.woodpecker-ci.org/woodpecker/v3/server/store/types"
)

const (
	disableFlag = "encryption-disable-flag"

	// Server config holding the id of the key the data is encrypted with,
	// encrypted with that key. It exists exactly while encryption is enabled.
	keyIDConfigKey      = "encryption-ciphertext-sample"
	keyIDAssociatedData = "Primary key id"
)

// Setup brings the data at rest into the configured state and returns s
// wrapped to keep it there. An interrupted run continues on the next start.
func Setup(c *cli.Command, s store.Store, stop func(error)) (store.Store, error) {
	key, keyID, err := loadKey(c)
	if err != nil {
		return nil, fmt.Errorf("could not load encryption key: %w", err)
	}

	storedKeyID, err := s.ServerConfigGet(keyIDConfigKey)
	enabled := err == nil
	if err != nil && !errors.Is(err, types.ErrRecordNotExist) {
		return nil, err
	}

	es := &encryptedStore{Store: s, key: key, state: storedKeyID, stop: stop}
	if key == nil {
		if enabled {
			return nil, errors.New("encryption is enabled, but no encryption key is configured")
		}
		return es, nil
	}

	usedKeyID := keyID
	if enabled {
		if usedKeyID, err = decrypt(key, storedKeyID, keyIDAssociatedData); err != nil {
			return nil, fmt.Errorf("encryption key does not match the key the data is encrypted with: %w", err)
		}
	}

	if c.Bool(disableFlag) {
		err = es.disable()
	} else {
		err = es.enable(keyID, usedKeyID)
	}
	if err != nil {
		return nil, err
	}
	return es, nil
}

// enable records the key before it encrypts the data, so a start without the
// key fails and running servers with another key stop.
func (s *encryptedStore) enable(keyID, usedKeyID string) error {
	s.keyID = keyID
	if s.state == "" || usedKeyID != keyID {
		if s.state == "" {
			log.Warn().Msg("enabling encryption")
		} else {
			log.Warn().Msg("re-encrypting data with the new primary key")
		}
		encrypted, err := encrypt(s.key, keyID, keyIDAssociatedData)
		if err != nil {
			return err
		}
		if err := s.ServerConfigSet(keyIDConfigKey, encrypted); err != nil {
			return err
		}
		s.state = encrypted
	}

	if err := s.rewrite(); err != nil {
		return fmt.Errorf("could not encrypt data: %w", err)
	}
	return nil
}

// disable decrypts the data before it forgets the key, so an interrupted run
// still needs the key on the next start.
func (s *encryptedStore) disable() error {
	log.Warn().Msg("disabling encryption")
	if err := s.rewrite(); err != nil {
		return fmt.Errorf("could not decrypt data: %w", err)
	}
	if s.state == "" {
		return nil
	}

	if err := s.ServerConfigDelete(keyIDConfigKey); err != nil {
		return err
	}
	s.state = ""
	// decrypt what servers with the key wrote before they saw the delete
	if err := s.rewrite(); err != nil {
		return fmt.Errorf("could not decrypt data: %w", err)
	}
	return nil
}
