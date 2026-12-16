// Copyright 2023 Woodpecker Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package rpc

import (
	"context"
	"sync"
	"time"

	"github.com/rs/zerolog/log"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
)

// AuthInterceptor is a client interceptor for authentication.
type AuthInterceptor struct {
	authClient  *AuthClient
	mu          sync.RWMutex
	accessToken string
	refreshMu   sync.Mutex
}

// NewAuthInterceptor returns a new auth interceptor.
func NewAuthInterceptor(ctx context.Context, authClient *AuthClient, refreshDuration time.Duration) (*AuthInterceptor, error) {
	interceptor := &AuthInterceptor{
		authClient: authClient,
	}

	err := interceptor.scheduleRefreshToken(ctx, refreshDuration)
	if err != nil {
		return nil, err
	}

	return interceptor, nil
}

// Unary returns a client interceptor to authenticate unary RPC.
func (interceptor *AuthInterceptor) Unary() grpc.UnaryClientInterceptor {
	return func(
		ctx context.Context,
		method string,
		req, reply any,
		cc *grpc.ClientConn,
		invoker grpc.UnaryInvoker,
		opts ...grpc.CallOption,
	) error {
		return invoker(interceptor.attachToken(ctx), method, req, reply, cc, opts...)
	}
}

// Stream returns a client interceptor to authenticate stream RPC.
func (interceptor *AuthInterceptor) Stream() grpc.StreamClientInterceptor {
	return func(
		ctx context.Context,
		desc *grpc.StreamDesc,
		cc *grpc.ClientConn,
		method string,
		streamer grpc.Streamer,
		opts ...grpc.CallOption,
	) (grpc.ClientStream, error) {
		return streamer(interceptor.attachToken(ctx), desc, cc, method, opts...)
	}
}

func (interceptor *AuthInterceptor) attachToken(ctx context.Context) context.Context {
	return metadata.AppendToOutgoingContext(ctx, "token", interceptor.Token())
}

func (interceptor *AuthInterceptor) Token() string {
	interceptor.mu.RLock()
	defer interceptor.mu.RUnlock()
	return interceptor.accessToken
}

func (interceptor *AuthInterceptor) setToken(token string) {
	interceptor.mu.Lock()
	defer interceptor.mu.Unlock()
	interceptor.accessToken = token
}

// RefreshToken re-authenticates if staleToken still matches the current token.
// Safe to call concurrently; concurrent calls with the same stale token are
// coalesced via refreshMu.
func (interceptor *AuthInterceptor) RefreshToken(ctx context.Context, staleToken string) error {
	interceptor.refreshMu.Lock()
	defer interceptor.refreshMu.Unlock()

	if staleToken != "" && interceptor.Token() != staleToken {
		return nil
	}

	return interceptor.refreshToken(ctx)
}

func (interceptor *AuthInterceptor) scheduleRefreshToken(ctx context.Context, refreshInterval time.Duration) error {
	err := interceptor.refreshToken(ctx)
	if err != nil {
		return err
	}

	go func() {
		wait := refreshInterval

		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
				interceptor.refreshMu.Lock()
				err := interceptor.refreshToken(ctx)
				interceptor.refreshMu.Unlock()
				if err != nil {
					wait = time.Second
				} else {
					wait = refreshInterval
				}
			}
		}
	}()

	return nil
}

// refreshToken authenticates and stores the new access token.
// Callers must hold refreshMu (or be the constructor).
func (interceptor *AuthInterceptor) refreshToken(ctx context.Context) error {
	accessToken, _, err := interceptor.authClient.Auth(ctx)
	if err != nil {
		return err
	}

	interceptor.setToken(accessToken)
	log.Trace().Msg("token refreshed")

	return nil
}
