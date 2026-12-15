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

package rpc

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"go.woodpecker-ci.org/woodpecker/v3/rpc/proto"
)

type authClientFunc func(context.Context, *proto.AuthRequest, ...grpc.CallOption) (*proto.AuthResponse, error)

func (f authClientFunc) Auth(ctx context.Context, req *proto.AuthRequest, opts ...grpc.CallOption) (*proto.AuthResponse, error) {
	return f(ctx, req, opts...)
}

func testAuthInterceptor(token string, auth authClientFunc) *AuthInterceptor {
	return &AuthInterceptor{
		authClient:  &AuthClient{client: auth},
		accessToken: token,
	}
}

func TestAuthInterceptorAttachToken(t *testing.T) {
	t.Parallel()

	interceptor := &AuthInterceptor{accessToken: "token"}
	base := metadata.AppendToOutgoingContext(t.Context(), "extra", "value")
	ctx := interceptor.attachToken(base)

	md, ok := metadata.FromOutgoingContext(ctx)
	require.True(t, ok)
	assert.Equal(t, []string{"token"}, md.Get("token"))
	assert.Equal(t, []string{"value"}, md.Get("extra"))
}

func TestAuthInterceptorPreservesErrors(t *testing.T) {
	interceptor := testAuthInterceptor("token", func(context.Context, *proto.AuthRequest, ...grpc.CallOption) (*proto.AuthResponse, error) {
		return &proto.AuthResponse{AccessToken: "new-token"}, nil
	})
	permissionErr := status.Error(codes.PermissionDenied, "denied")

	err := interceptor.Unary()(
		t.Context(), "/proto.Woodpecker/Next", nil, nil, nil,
		func(context.Context, string, any, any, *grpc.ClientConn, ...grpc.CallOption) error {
			return permissionErr
		},
	)

	assert.Equal(t, permissionErr, err)
}

// TestAuthInterceptorTokenConcurrency exercises Token()/setToken under the race
// detector to prove access to the stored token is concurrency-safe.
func TestAuthInterceptorTokenConcurrency(t *testing.T) {
	interceptor := &AuthInterceptor{accessToken: "initial"}

	var wg sync.WaitGroup
	var writes int64

	for range 8 {
		wg.Go(func() {
			for i := range 1000 {
				interceptor.setToken(fmt.Sprintf("token-%d", i))
				atomic.AddInt64(&writes, 1)
			}
		})
	}
	for range 8 {
		wg.Go(func() {
			for range 1000 {
				_ = interceptor.Token()
				_ = interceptor.attachToken(t.Context())
			}
		})
	}

	wg.Wait()
	assert.Equal(t, int64(8000), writes)
	assert.NotEmpty(t, interceptor.Token())
}

// TestRefreshTokenDedup proves that concurrent RefreshToken calls sharing the
// same stale token collapse into a single re-authentication, so a burst of
// RPCs failing at once does not stampede the auth server.
func TestRefreshTokenDedup(t *testing.T) {
	ts := startTestServer(t)
	ctx := t.Context()

	authConn := ts.dial(t)
	defer authConn.Close()

	authClient := NewAuthGrpcClient(authConn, "agent-secret", 42)
	interceptor, err := NewAuthInterceptor(ctx, authClient, time.Hour)
	require.NoError(t, err)

	stale := interceptor.Token()
	require.Equal(t, 1, ts.auth.authCalls())

	// Fire many concurrent refreshes that all observed the same stale token.
	// Exactly one of them should reach the server; the rest see the token has
	// already changed and skip.
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			assert.NoError(t, interceptor.RefreshToken(ctx, stale))
		})
	}
	wg.Wait()

	assert.Equal(t, 2, ts.auth.authCalls(), "concurrent stale refreshes should collapse into one re-auth")
	assert.NotEqual(t, stale, interceptor.Token())
}
