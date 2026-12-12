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
	"errors"
	"fmt"

	"github.com/urfave/cli/v3"

	"go.woodpecker-ci.org/woodpecker/v3/server/services/encryption/types"
	"go.woodpecker-ci.org/woodpecker/v3/server/store"
	store_types "go.woodpecker-ci.org/woodpecker/v3/server/store/types"
)

const disableFlag = "encryption-disable-flag"

type builder struct {
	store   store.Store
	c       *cli.Command
	clients []types.EncryptionClient
}

func Encryption(c *cli.Command, s store.Store) types.EncryptionBuilder {
	return &builder{store: s, c: c}
}

func (b builder) WithClient(client types.EncryptionClient) types.EncryptionBuilder {
	b.clients = append(b.clients, client)
	return b
}

func (b builder) Build() error {
	_, err := b.store.ServerConfigGet(keyIDConfigKey)
	enabled := err == nil
	if err != nil && !errors.Is(err, store_types.ErrRecordNotExist) {
		return err
	}

	key, keyID, err := loadKey(b.c)
	if err != nil {
		return fmt.Errorf("could not load encryption key: %w", err)
	}

	disable := b.c.Bool(disableFlag)
	if !enabled && (disable || key == nil) {
		_, err := noEncryptionBuilder{}.WithClients(b.clients).Build()
		return err
	}
	if key == nil {
		return errors.New("encryption is enabled, but no encryption key is configured")
	}

	svc := &encryptionService{store: b.store, key: key, keyID: keyID, clients: b.clients}
	for _, client := range b.clients {
		if err := client.SetEncryptionService(svc); err != nil {
			return err
		}
	}

	switch err := svc.validate(); {
	case errors.Is(err, errEncryptionNotEnabled):
		if err := svc.enable(); err != nil {
			return err
		}
	case errors.Is(err, errEncryptionKeyRotated):
		if err := svc.rotate(); err != nil {
			return err
		}
	case err != nil:
		return err
	}

	if disable {
		return svc.Disable()
	}
	return nil
}
