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
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"

	"go.woodpecker-ci.org/woodpecker/v3/cli/common"
)

func TestCronCommandsSendID(t *testing.T) {
	tests := []struct {
		command     *cli.Command
		wantMethods []string
	}{
		{command: cronShowCmd, wantMethods: []string{http.MethodGet}},
		{command: cronUpdateCmd, wantMethods: []string{http.MethodGet, http.MethodPatch}},
		{command: cronDeleteCmd, wantMethods: []string{http.MethodDelete}},
	}

	for _, tt := range tests {
		t.Run(tt.command.Name, func(t *testing.T) {
			var requests []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests = append(requests, r.Method+" "+r.URL.Path)
				_, _ = io.WriteString(w, "{}")
			}))
			defer server.Close()

			root := &cli.Command{
				Name:     "woodpecker-cli",
				Flags:    common.GlobalFlags,
				Commands: []*cli.Command{tt.command},
			}
			err := root.Run(t.Context(), []string{
				"woodpecker-cli", "--server", server.URL, "--token", "token",
				tt.command.Name, "--id", "7", "1",
			})

			require.NoError(t, err)

			expectedRequests := make([]string, 0, len(tt.wantMethods))
			for _, m := range tt.wantMethods {
				expectedRequests = append(expectedRequests, m+" /api/repos/1/cron/7")
			}

			assert.Equal(t, expectedRequests, requests)
		})
	}
}
