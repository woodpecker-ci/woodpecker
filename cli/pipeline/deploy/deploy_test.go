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

package deploy

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/urfave/cli/v3"

	"go.woodpecker-ci.org/woodpecker/v3/cli/common"
)

func TestDeployLastFiltersOnServer(t *testing.T) {
	var deployed string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch {
		case r.Method == http.MethodPost:
			deployed = r.URL.Path
			_, _ = io.WriteString(w, "{}")
		case q.Get("branch") == "main" && q.Get("event") == "push" && q.Get("status") == "success" && q.Get("perPage") == "1":
			_, _ = io.WriteString(w, `[{"number":3,"branch":"main","event":"push","status":"success"}]`)
		default:
			// the first unfiltered page is full of newer pipelines of other events
			_, _ = io.WriteString(w, `[{"number":60,"branch":"main","event":"cron","status":"success"}]`)
		}
	}))
	defer server.Close()

	root := &cli.Command{
		Name:     "woodpecker-cli",
		Flags:    common.GlobalFlags,
		Commands: []*cli.Command{Command},
	}
	err := root.Run(t.Context(), []string{
		"woodpecker-cli", "--server", server.URL, "--token", "token",
		"deploy", "--branch", "main", "1", "last", "production",
	})

	assert.NoError(t, err)
	assert.Equal(t, "/api/repos/1/pipelines/3", deployed)
}
