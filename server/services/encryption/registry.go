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
	"fmt"

	"go.woodpecker-ci.org/woodpecker/v3/server/model"
)

// registryAD binds the password to the unique scope and address of the registry,
// which exist before the insert, so a create is a single insert.
func registryAD(registry *model.Registry) string {
	return fmt.Sprintf("registry/%d/%d/%s", registry.OrgID, registry.RepoID, registry.Address)
}

func (s *encryptedStore) openRegistry(registry *model.Registry) (err error) {
	if registry.Password, err = s.open(registry.Password, registry.EncryptionKeyID, registryAD(registry)); err != nil {
		return fmt.Errorf("could not decrypt registry %d: %w", registry.ID, err)
	}
	registry.EncryptionKeyID = ""
	return nil
}

func (s *encryptedStore) sealRegistry(registry *model.Registry) (err error) {
	registry.Password, registry.EncryptionKeyID, err = s.seal(registry.Password, registryAD(registry))
	return err
}

func (s *encryptedStore) rewriteRegistries() (conflicts int, err error) {
	registries, err := s.Store.RegistryListAll()
	if err != nil {
		return 0, err
	}
	for _, registry := range registries {
		if registry.EncryptionKeyID == s.keyID {
			continue
		}
		oldPassword, oldKeyID := registry.Password, registry.EncryptionKeyID
		if err := s.openRegistry(registry); err != nil {
			return 0, err
		}
		if err := s.sealRegistry(registry); err != nil {
			return 0, err
		}
		swapped, err := s.RegistrySwapPassword(registry, oldPassword, oldKeyID)
		if err != nil {
			return 0, err
		}
		if !swapped {
			conflicts++
		}
	}
	return conflicts, nil
}

func (s *encryptedStore) RegistryFind(repo *model.Repo, addr string) (*model.Registry, error) {
	return opened(s.openRegistry)(s.Store.RegistryFind(repo, addr))
}

func (s *encryptedStore) RegistryList(repo *model.Repo, includeGlobalAndOrg bool, p *model.ListOptionsWithAll) ([]*model.Registry, error) {
	return openedAll(s.openRegistry)(s.Store.RegistryList(repo, includeGlobalAndOrg, p))
}

func (s *encryptedStore) RegistryListAll() ([]*model.Registry, error) {
	return openedAll(s.openRegistry)(s.Store.RegistryListAll())
}

func (s *encryptedStore) OrgRegistryFind(orgID int64, addr string) (*model.Registry, error) {
	return opened(s.openRegistry)(s.Store.OrgRegistryFind(orgID, addr))
}

func (s *encryptedStore) OrgRegistryList(orgID int64, p *model.ListOptionsWithAll) ([]*model.Registry, error) {
	return openedAll(s.openRegistry)(s.Store.OrgRegistryList(orgID, p))
}

func (s *encryptedStore) GlobalRegistryFind(addr string) (*model.Registry, error) {
	return opened(s.openRegistry)(s.Store.GlobalRegistryFind(addr))
}

func (s *encryptedStore) GlobalRegistryList(p *model.ListOptionsWithAll) ([]*model.Registry, error) {
	return openedAll(s.openRegistry)(s.Store.GlobalRegistryList(p))
}

func (s *encryptedStore) RegistryCreate(registry *model.Registry) error {
	sealedRegistry, err := sealed(s, registry, s.sealRegistry)
	if err != nil {
		return err
	}
	if err := s.Store.RegistryCreate(sealedRegistry); err != nil {
		return err
	}
	registry.ID = sealedRegistry.ID
	return nil
}

func (s *encryptedStore) RegistryUpdate(registry *model.Registry) error {
	sealedRegistry, err := sealed(s, registry, s.sealRegistry)
	if err != nil {
		return err
	}
	return s.Store.RegistryUpdate(sealedRegistry)
}
