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

package cron

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"

	"go.woodpecker-ci.org/woodpecker/v3/woodpecker-go/woodpecker"
	"go.woodpecker-ci.org/woodpecker/v3/woodpecker-go/woodpecker/mocks"
)

func TestUpdateCron(t *testing.T) {
	tests := []struct {
		name           string
		args           []string
		wantLookup     bool
		wantBranch     string
		currentEnabled bool
		wantEnabled    bool
	}{
		{name: "flag not set keeps the current branch", wantLookup: true, wantBranch: "develop"},
		{name: "empty flag resets the branch", args: []string{"--branch", ""}, wantLookup: true},
		{name: "flag sets the branch", args: []string{"--branch", "main"}, wantBranch: "main", wantLookup: true},
		{name: "schedule keeps an enabled cron enabled", args: []string{"--schedule", "@weekly"}, currentEnabled: true, wantEnabled: true, wantLookup: true, wantBranch: "develop"},
		{name: "disable keeps the branch", args: []string{"--enabled=false"}, currentEnabled: true, wantLookup: true, wantBranch: "develop"},
		{name: "enable keeps the branch", args: []string{"--enabled"}, wantEnabled: true, wantLookup: true, wantBranch: "develop"},
		{name: "disable and set branch without lookup", args: []string{"--branch", "main", "--enabled=false"}, currentEnabled: true, wantBranch: "main"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := mocks.NewMockClient(t)
			if tt.wantLookup {
				client.On("CronGet", int64(1), mock.Anything).Return(&woodpecker.Cron{Branch: "develop", Enabled: tt.currentEnabled}, nil)
			}
			client.On("CronUpdate", int64(1), mock.MatchedBy(func(in *woodpecker.Cron) bool {
				return assert.Equal(t, tt.wantBranch, in.Branch) && assert.Equal(t, tt.wantEnabled, in.Enabled)
			})).Return(&woodpecker.Cron{}, nil)

			command := &cli.Command{
				Flags: cronUpdateCmd.Flags,
				Action: func(_ context.Context, c *cli.Command) error {
					_, err := updateCron(c, client, 1)
					return err
				},
			}
			args := append([]string{"update", "--id", "7", "--name", "nightly"}, tt.args...)
			require.NoError(t, command.Run(t.Context(), args))
		})
	}
}
