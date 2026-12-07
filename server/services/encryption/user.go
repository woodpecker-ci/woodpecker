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

// The tokens are bound to the user id.

func accessTokenAD(user *model.User) string {
	return fmt.Sprintf("user/%d/access-token", user.ID)
}

func refreshTokenAD(user *model.User) string {
	return fmt.Sprintf("user/%d/refresh-token", user.ID)
}

func (s *encryptedStore) openUser(user *model.User) (err error) {
	if user.AccessToken, err = s.open(user.AccessToken, user.EncryptionKeyID, accessTokenAD(user)); err != nil {
		return fmt.Errorf("could not decrypt access token of user %d: %w", user.ID, err)
	}
	if user.RefreshToken, err = s.open(user.RefreshToken, user.EncryptionKeyID, refreshTokenAD(user)); err != nil {
		return fmt.Errorf("could not decrypt refresh token of user %d: %w", user.ID, err)
	}
	user.EncryptionKeyID = ""
	return nil
}

func (s *encryptedStore) sealUser(user *model.User) (err error) {
	if user.AccessToken, user.EncryptionKeyID, err = s.seal(user.AccessToken, accessTokenAD(user)); err != nil {
		return err
	}
	user.RefreshToken, _, err = s.seal(user.RefreshToken, refreshTokenAD(user))
	return err
}

func (s *encryptedStore) rewriteUsers() (conflicts int, err error) {
	users, err := s.Store.GetUserList(&model.ListOptionsWithAll{All: true})
	if err != nil {
		return 0, err
	}
	for _, user := range users {
		if user.EncryptionKeyID == s.keyID {
			continue
		}
		oldAccessToken, oldRefreshToken, oldKeyID := user.AccessToken, user.RefreshToken, user.EncryptionKeyID
		if err := s.openUser(user); err != nil {
			return 0, err
		}
		if err := s.sealUser(user); err != nil {
			return 0, err
		}
		swapped, err := s.UserSwapTokens(user, oldAccessToken, oldRefreshToken, oldKeyID)
		if err != nil {
			return 0, err
		}
		if !swapped {
			conflicts++
		}
	}
	return conflicts, nil
}

func (s *encryptedStore) GetUser(id int64) (*model.User, error) {
	return opened(s.openUser)(s.Store.GetUser(id))
}

func (s *encryptedStore) GetUserByRemoteID(forgeID int64, remoteID model.ForgeRemoteID) (*model.User, error) {
	return opened(s.openUser)(s.Store.GetUserByRemoteID(forgeID, remoteID))
}

func (s *encryptedStore) GetUserByLogin(forgeID int64, login string) (*model.User, error) {
	return opened(s.openUser)(s.Store.GetUserByLogin(forgeID, login))
}

func (s *encryptedStore) GetUserList(p *model.ListOptionsWithAll) ([]*model.User, error) {
	return openedAll(s.openUser)(s.Store.GetUserList(p))
}

// CreateUser stores the tokens after the insert, as they are bound to the user
// id; if that fails, the next login stores them.
func (s *encryptedStore) CreateUser(user *model.User) error {
	if err := s.check(); err != nil {
		return err
	}
	if s.keyID == "" {
		return s.Store.CreateUser(user)
	}
	withoutTokens := *user
	withoutTokens.AccessToken, withoutTokens.RefreshToken = "", ""
	if err := s.Store.CreateUser(&withoutTokens); err != nil {
		return err
	}
	user.ID, user.OrgID = withoutTokens.ID, withoutTokens.OrgID
	return s.UpdateUser(user)
}

func (s *encryptedStore) UpdateUser(user *model.User) error {
	sealedUser, err := sealed(s, user, s.sealUser)
	if err != nil {
		return err
	}
	return s.Store.UpdateUser(sealedUser)
}
