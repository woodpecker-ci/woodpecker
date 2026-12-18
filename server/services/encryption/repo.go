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

// The secrets are bound to the forge and forge remote id of the repo, which
// exist before the insert, so a create is a single insert.

func webhookSecretAD(repo *model.Repo) string {
	return fmt.Sprintf("repo/%d/%s/webhook-secret", repo.ForgeID, repo.ForgeRemoteID)
}

func cloneTokenAD(repo *model.Repo) string {
	return fmt.Sprintf("repo/%d/%s/clone-token", repo.ForgeID, repo.ForgeRemoteID)
}

func (s *encryptedStore) openRepo(repo *model.Repo) (err error) {
	if repo.WebhookSecret, err = s.open(repo.WebhookSecret, repo.EncryptionKeyID, webhookSecretAD(repo)); err != nil {
		return fmt.Errorf("could not decrypt webhook secret of repo %d: %w", repo.ID, err)
	}
	if repo.CloneSecret != nil {
		// a copy, so whoever holds the stored clone secret keeps it
		cloneSecret := *repo.CloneSecret
		if cloneSecret.Token, err = s.open(cloneSecret.Token, repo.EncryptionKeyID, cloneTokenAD(repo)); err != nil {
			return fmt.Errorf("could not decrypt clone token of repo %d: %w", repo.ID, err)
		}
		repo.CloneSecret = &cloneSecret
	}
	repo.EncryptionKeyID = ""
	return nil
}

func (s *encryptedStore) sealRepo(repo *model.Repo) (err error) {
	if repo.WebhookSecret, repo.EncryptionKeyID, err = s.seal(repo.WebhookSecret, webhookSecretAD(repo)); err != nil {
		return err
	}
	if repo.CloneSecret != nil {
		// a copy, so the caller keeps the plaintext
		cloneSecret := *repo.CloneSecret
		if cloneSecret.Token, _, err = s.seal(cloneSecret.Token, cloneTokenAD(repo)); err != nil {
			return err
		}
		repo.CloneSecret = &cloneSecret
	}
	return nil
}

func (s *encryptedStore) rewriteRepos() (conflicts int, err error) {
	repos, err := s.Store.RepoListAll(false, &model.ListOptionsWithAll{All: true})
	if err != nil {
		return 0, err
	}
	for _, repo := range repos {
		if repo.EncryptionKeyID == s.keyID {
			continue
		}
		oldWebhookSecret, oldCloneSecret, oldKeyID := repo.WebhookSecret, repo.CloneSecret, repo.EncryptionKeyID
		if err := s.openRepo(repo); err != nil {
			return 0, err
		}
		if err := s.sealRepo(repo); err != nil {
			return 0, err
		}
		swapped, err := s.RepoSwapSecrets(repo, oldWebhookSecret, oldCloneSecret, oldKeyID)
		if err != nil {
			return 0, err
		}
		if !swapped {
			conflicts++
		}
	}
	return conflicts, nil
}

func (s *encryptedStore) GetRepo(id int64) (*model.Repo, error) {
	return opened(s.openRepo)(s.Store.GetRepo(id))
}

func (s *encryptedStore) GetRepoForgeID(forgeID int64, remoteID model.ForgeRemoteID) (*model.Repo, error) {
	return opened(s.openRepo)(s.Store.GetRepoForgeID(forgeID, remoteID))
}

func (s *encryptedStore) GetRepoNameFallback(forgeID int64, remoteID model.ForgeRemoteID, fullName string) (*model.Repo, error) {
	return opened(s.openRepo)(s.Store.GetRepoNameFallback(forgeID, remoteID, fullName))
}

func (s *encryptedStore) GetRepoName(fullName string) (*model.Repo, error) {
	return opened(s.openRepo)(s.Store.GetRepoName(fullName))
}

func (s *encryptedStore) RepoList(user *model.User, owned, active bool, filter *model.RepoFilter) ([]*model.Repo, error) {
	return openedAll(s.openRepo)(s.Store.RepoList(user, owned, active, filter))
}

func (s *encryptedStore) RepoListAll(active bool, p *model.ListOptionsWithAll) ([]*model.Repo, error) {
	return openedAll(s.openRepo)(s.Store.RepoListAll(active, p))
}

func (s *encryptedStore) OrgRepoList(org *model.Org, p *model.ListOptionsWithAll) ([]*model.Repo, error) {
	return openedAll(s.openRepo)(s.Store.OrgRepoList(org, p))
}

func (s *encryptedStore) CreateRepo(repo *model.Repo) error {
	sealedRepo, err := sealed(s, repo, s.sealRepo)
	if err != nil {
		return err
	}
	if err := s.Store.CreateRepo(sealedRepo); err != nil {
		return err
	}
	repo.ID = sealedRepo.ID
	return nil
}

func (s *encryptedStore) UpdateRepo(repo *model.Repo) error {
	sealedRepo, err := sealed(s, repo, s.sealRepo)
	if err != nil {
		return err
	}
	return s.Store.UpdateRepo(sealedRepo)
}
