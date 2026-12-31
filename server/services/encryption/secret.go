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

// secretAD binds the value to the unique scope and name of the secret, which
// exist before the insert, so a create is a single insert.
func secretAD(secret *model.Secret) string {
	return fmt.Sprintf("secret/%d/%d/%s", secret.OrgID, secret.RepoID, secret.Name)
}

func (s *encryptedStore) openSecret(secret *model.Secret) (err error) {
	if secret.Value, err = s.open(secret.Value, secret.EncryptionKeyID, secretAD(secret)); err != nil {
		return fmt.Errorf("could not decrypt secret %d: %w", secret.ID, err)
	}
	secret.EncryptionKeyID = ""
	return nil
}

func (s *encryptedStore) sealSecret(secret *model.Secret) (err error) {
	secret.Value, secret.EncryptionKeyID, err = s.seal(secret.Value, secretAD(secret))
	return err
}

func (s *encryptedStore) rewriteSecrets() (conflicts int, err error) {
	secrets, err := s.Store.SecretListAll()
	if err != nil {
		return 0, err
	}
	for _, secret := range secrets {
		if secret.EncryptionKeyID == s.keyID {
			continue
		}
		oldValue, oldKeyID := secret.Value, secret.EncryptionKeyID
		if err := s.openSecret(secret); err != nil {
			return 0, err
		}
		if err := s.sealSecret(secret); err != nil {
			return 0, err
		}
		swapped, err := s.SecretSwapValue(secret, oldValue, oldKeyID)
		if err != nil {
			return 0, err
		}
		if !swapped {
			conflicts++
		}
	}
	return conflicts, nil
}

func (s *encryptedStore) SecretFind(repo *model.Repo, name string) (*model.Secret, error) {
	return opened(s.openSecret)(s.Store.SecretFind(repo, name))
}

func (s *encryptedStore) SecretList(repo *model.Repo, includeGlobalAndOrg bool, p *model.ListOptionsWithAll) ([]*model.Secret, error) {
	return openedAll(s.openSecret)(s.Store.SecretList(repo, includeGlobalAndOrg, p))
}

func (s *encryptedStore) SecretListAll() ([]*model.Secret, error) {
	return openedAll(s.openSecret)(s.Store.SecretListAll())
}

func (s *encryptedStore) OrgSecretFind(orgID int64, name string) (*model.Secret, error) {
	return opened(s.openSecret)(s.Store.OrgSecretFind(orgID, name))
}

func (s *encryptedStore) OrgSecretList(orgID int64, p *model.ListOptionsWithAll) ([]*model.Secret, error) {
	return openedAll(s.openSecret)(s.Store.OrgSecretList(orgID, p))
}

func (s *encryptedStore) GlobalSecretFind(name string) (*model.Secret, error) {
	return opened(s.openSecret)(s.Store.GlobalSecretFind(name))
}

func (s *encryptedStore) GlobalSecretList(p *model.ListOptionsWithAll) ([]*model.Secret, error) {
	return openedAll(s.openSecret)(s.Store.GlobalSecretList(p))
}

func (s *encryptedStore) SecretCreate(secret *model.Secret) error {
	sealedSecret, err := sealed(s, secret, s.sealSecret)
	if err != nil {
		return err
	}
	if err := s.Store.SecretCreate(sealedSecret); err != nil {
		return err
	}
	secret.ID = sealedSecret.ID
	return nil
}

func (s *encryptedStore) SecretUpdate(secret *model.Secret) error {
	sealedSecret, err := sealed(s, secret, s.sealSecret)
	if err != nil {
		return err
	}
	return s.Store.SecretUpdate(sealedSecret)
}
