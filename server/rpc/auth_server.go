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

package rpc

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"net"
	"strings"

	"github.com/rs/zerolog/log"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	"go.woodpecker-ci.org/woodpecker/v3/rpc/proto"
	"go.woodpecker-ci.org/woodpecker/v3/server/model"
	"go.woodpecker-ci.org/woodpecker/v3/server/store"
	"go.woodpecker-ci.org/woodpecker/v3/server/store/types"
)

// errAgentNotFound marks a permanent auth failure (agent deleted or token
// revoked) so the agent can be told to exit instead of retrying.
var errAgentNotFound = errors.New("agent not found on server")

type WoodpeckerAuthServer struct {
	proto.UnimplementedWoodpeckerAuthServer
	jwtManager       *JWTManager
	agentMasterToken string
	store            store.Store
}

func NewWoodpeckerAuthServer(jwtManager *JWTManager, agentMasterToken string, store store.Store) *WoodpeckerAuthServer {
	return &WoodpeckerAuthServer{jwtManager: jwtManager, agentMasterToken: agentMasterToken, store: store}
}

func (s *WoodpeckerAuthServer) Auth(ctx context.Context, req *proto.AuthRequest) (*proto.AuthResponse, error) {
	agent, err := s.getAgent(req.AgentId, req.AgentToken)
	if err != nil {
		logAuthFailure(ctx, err)
		if errors.Is(err, errAgentNotFound) {
			return nil, status.Error(codes.Unauthenticated, "agent authentication failed")
		}
		return nil, fmt.Errorf("agent could not auth: %w", err)
	}

	accessToken, err := s.jwtManager.Generate(agent.ID)
	if err != nil {
		return nil, err
	}

	return &proto.AuthResponse{
		Status:      "ok",
		AgentId:     agent.ID,
		AccessToken: accessToken,
	}, nil
}

func (s *WoodpeckerAuthServer) getAgent(agentID int64, agentToken string) (*model.Agent, error) {
	// global agent secret auth
	if s.agentMasterToken != "" {
		isMaster := subtle.ConstantTimeCompare([]byte(agentToken), []byte(s.agentMasterToken)) == 1

		if isMaster && agentID == -1 {
			agent := &model.Agent{
				OwnerID:  model.IDNotSet,
				OrgID:    model.IDNotSet,
				Token:    s.agentMasterToken,
				Capacity: -1,
			}
			err := s.store.AgentCreate(agent)
			if err != nil {
				log.Error().Err(err).Msg("error creating system agent")
				return nil, err
			}
			return agent, nil
		}

		if isMaster {
			agent, err := s.store.AgentFind(agentID)
			if err != nil {
				if errors.Is(err, types.ErrRecordNotExist) {
					return nil, fmt.Errorf("%w: AgentID not found in database", errAgentNotFound)
				} else {
					return nil, err
				}
			}
			if !agent.IsSystemAgent() {
				return nil, fmt.Errorf("%w: the agent with this ID is not a system agent", errAgentNotFound)
			}
			return agent, nil
		}
	}

	// individual agent token auth
	if agentID > 0 {
		agent, err := s.store.AgentFind(agentID)
		if err == nil && subtle.ConstantTimeCompare([]byte(agentToken), []byte(agent.Token)) == 1 {
			return agent, nil
		}
		// a stale agent ID (e.g. agent recreated with a new token) falls back to the token lookup
	}

	agent, err := s.store.AgentFindByToken(agentToken)
	if err != nil {
		if errors.Is(err, types.ErrRecordNotExist) {
			return nil, fmt.Errorf("%w: individual agent not found by token", errAgentNotFound)
		}
		return nil, err
	}
	// the hash lookup only finds the row, the token itself is checked here in constant time
	if subtle.ConstantTimeCompare([]byte(agentToken), []byte(agent.Token)) != 1 {
		return nil, fmt.Errorf("%w: individual agent not found by token", errAgentNotFound)
	}
	return agent, nil
}

// logAuthFailure logs a failed agent login in the format the fail2ban docs match.
func logAuthFailure(ctx context.Context, err error) {
	var msg strings.Builder
	msg.WriteString("agent authentication failed")
	event := log.Warn().Err(err)
	if p, ok := peer.FromContext(ctx); ok {
		// a unix socket has no address
		if addr, ok := p.Addr.(*net.TCPAddr); ok {
			msg.WriteString(" from " + addr.IP.String())
			event = event.Str("ip", addr.IP.String())
		}
	}
	if md, ok := metadata.FromIncomingContext(ctx); ok {
		for _, header := range []string{"x-real-ip", "x-forwarded-for"} {
			if ips := forwardedIPs(md.Get(header)); ips != "" {
				msg.WriteString(" " + header + "=" + ips)
				event = event.Str(header, ips)
			}
		}
	}
	event.Msg(msg.String())
}

// forwardedIPs returns the header addresses, or nothing if one is not an IP.
func forwardedIPs(values []string) string {
	var ips []string
	for _, value := range values {
		for entry := range strings.SplitSeq(value, ",") {
			ip := net.ParseIP(strings.TrimSpace(entry))
			if ip == nil {
				return ""
			}
			ips = append(ips, ip.String())
		}
	}
	return strings.Join(ips, ",")
}
