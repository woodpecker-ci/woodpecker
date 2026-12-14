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

package gitlab

import (
	"testing"

	"github.com/stretchr/testify/assert"
	gitlab "gitlab.com/gitlab-org/api/client-go/v3"
)

func TestIsRead(t *testing.T) {
	tests := []struct {
		name       string
		visibility gitlab.VisibilityValue
		level      gitlab.AccessLevelValue
		want       bool
	}{
		{"private guest", gitlab.PrivateVisibility, gitlab.GuestPermissions, false},
		{"private reporter", gitlab.PrivateVisibility, gitlab.ReporterPermissions, true},
		{"internal guest", gitlab.InternalVisibility, gitlab.GuestPermissions, true},
		{"public reporter", gitlab.PublicVisibility, gitlab.ReporterPermissions, true},
		{"public guest", gitlab.PublicVisibility, gitlab.GuestPermissions, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			proj := &gitlab.Project{Visibility: tt.visibility}
			member := &gitlab.ProjectMember{AccessLevel: tt.level}
			assert.Equal(t, tt.want, isRead(proj, member))
		})
	}
}
