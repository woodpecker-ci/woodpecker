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
	"testing"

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
