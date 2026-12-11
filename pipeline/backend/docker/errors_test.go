// Copyright 2026 Woodpecker Authors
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

package docker

import (
	"errors"
	"testing"

	"github.com/containerd/errdefs"
	"github.com/stretchr/testify/assert"
)

func TestIsErrContainerNotFoundOrNotRunning(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{
			name: "nil error",
			err:  nil,
			want: false,
		},
		{
			name: "errdefs not found",
			err:  errdefs.ErrNotFound,
			want: true,
		},
		{
			// Podman's 404 has a lowercase message that the string checks do not
			// match, so it is only caught by the errdefs sentinel.
			name: "podman lowercase not found",
			err:  errdefs.ErrNotFound.WithMessage(`no container with name or ID "postgres" found: no such container`),
			want: true,
		},
		{
			name: "docker no such container",
			err:  errors.New("Error response from daemon: Cannot kill container: postgres: No such container: postgres"),
			want: true,
		},
		{
			name: "container is not running",
			err:  errors.New("Error response from daemon: Cannot kill container: postgres: Container postgres is not running"),
			want: true,
		},
		{
			name: "podman can only kill running containers",
			err:  errors.New("Error response from podman daemon: can only kill running containers. postgres is in state exited"),
			want: true,
		},
		{
			name: "removal already in progress",
			err:  errors.New("Error response from daemon: removal of container postgres is already in progress"),
			want: true,
		},
		{
			name: "unrelated error",
			err:  errors.New("some other error"),
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, isErrContainerNotFoundOrNotRunning(tt.err))
		})
	}
}

func TestIsErrVolumeInUse(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{
			name: "nil error",
			err:  nil,
			want: false,
		},
		{
			name: "volume in use",
			err:  errors.New("Error response from daemon: remove wp_volume: volume is in use - [abc123def456]"),
			want: true,
		},
		{
			name: "unrelated error",
			err:  errors.New("some other error"),
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, isErrVolumeInUse(tt.err))
		})
	}
}
