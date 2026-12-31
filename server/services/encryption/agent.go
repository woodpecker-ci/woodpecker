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

// agentTokenAD binds the token to its hash, which exists before the insert, so
// a create is a single insert.
func agentTokenAD(agent *model.Agent) string {
	return "agent/" + agent.TokenHash
}

func (s *encryptedStore) openAgent(agent *model.Agent) (err error) {
	if agent.Token, err = s.open(agent.Token, agent.EncryptionKeyID, agentTokenAD(agent)); err != nil {
		return fmt.Errorf("could not decrypt token of agent %d: %w", agent.ID, err)
	}
	agent.EncryptionKeyID = ""
	return nil
}

// sealAgent also sets the hash agents are looked up by, as only the plaintext
// gives it.
func (s *encryptedStore) sealAgent(agent *model.Agent) (err error) {
	agent.TokenHash = model.HashAgentToken(agent.Token)
	agent.Token, agent.EncryptionKeyID, err = s.seal(agent.Token, agentTokenAD(agent))
	return err
}

func (s *encryptedStore) rewriteAgents() (conflicts int, err error) {
	agents, err := s.Store.AgentList(&model.ListOptionsWithAll{All: true})
	if err != nil {
		return 0, err
	}
	for _, agent := range agents {
		if agent.EncryptionKeyID == s.keyID {
			continue
		}
		oldToken, oldKeyID := agent.Token, agent.EncryptionKeyID
		if err := s.openAgent(agent); err != nil {
			return 0, err
		}
		if err := s.sealAgent(agent); err != nil {
			return 0, err
		}
		swapped, err := s.AgentSwapToken(agent, oldToken, oldKeyID)
		if err != nil {
			return 0, err
		}
		if !swapped {
			conflicts++
		}
	}
	return conflicts, nil
}

func (s *encryptedStore) AgentFind(id int64) (*model.Agent, error) {
	return opened(s.openAgent)(s.Store.AgentFind(id))
}

func (s *encryptedStore) AgentFindByToken(token string) (*model.Agent, error) {
	return opened(s.openAgent)(s.Store.AgentFindByToken(token))
}

func (s *encryptedStore) AgentList(p *model.ListOptionsWithAll) ([]*model.Agent, error) {
	return openedAll(s.openAgent)(s.Store.AgentList(p))
}

func (s *encryptedStore) AgentListForOrg(orgID int64, p *model.ListOptionsWithAll) ([]*model.Agent, error) {
	return openedAll(s.openAgent)(s.Store.AgentListForOrg(orgID, p))
}

func (s *encryptedStore) AgentCreate(agent *model.Agent) error {
	return s.writeAgent(agent, s.Store.AgentCreate)
}

func (s *encryptedStore) AgentUpdate(agent *model.Agent) error {
	return s.writeAgent(agent, s.Store.AgentUpdate)
}

// writeAgent writes a sealed copy of agent and takes over what the database
// set, like the id and timestamps.
func (s *encryptedStore) writeAgent(agent *model.Agent, write func(*model.Agent) error) error {
	sealedAgent, err := sealed(s, agent, s.sealAgent)
	if err != nil {
		return err
	}
	if err := write(sealedAgent); err != nil {
		return err
	}
	token := agent.Token
	*agent = *sealedAgent
	agent.Token, agent.EncryptionKeyID = token, ""
	return nil
}
