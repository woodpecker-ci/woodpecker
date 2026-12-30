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

package cli_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"

	"go.woodpecker-ci.org/woodpecker/v3/cli/admin"
	"go.woodpecker-ci.org/woodpecker/v3/cli/common"
	"go.woodpecker-ci.org/woodpecker/v3/cli/org"
	"go.woodpecker-ci.org/woodpecker/v3/cli/pipeline/deploy"
	"go.woodpecker-ci.org/woodpecker/v3/cli/repo"
)

// Output goes to a terminal, so values must be printed as they are, without HTML escaping.
func TestTemplateOutputIsNotHTMLEscaped(t *testing.T) {
	const value = `a+b <c> & "d"`
	const object = `{"name":"a+b <c> & \"d\"","username":"a+b <c> & \"d\"","message":"a+b <c> & \"d\""}`

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		isList := strings.HasSuffix(r.URL.Path, "/secrets") ||
			strings.HasSuffix(r.URL.Path, "/registries") ||
			strings.HasSuffix(r.URL.Path, "/cron")
		switch {
		case r.Method == http.MethodGet && isList && r.URL.Query().Get("page") > "1":
			_, _ = io.WriteString(w, "[]")
		case r.Method == http.MethodGet && isList:
			_, _ = io.WriteString(w, "["+object+"]")
		default:
			_, _ = io.WriteString(w, object)
		}
	}))
	defer server.Close()

	root := &cli.Command{
		Name:     "woodpecker-cli",
		Flags:    common.GlobalFlags,
		Commands: []*cli.Command{admin.Command, org.Command, repo.Command, deploy.Command},
	}

	for _, args := range []string{
		"admin secret ls",
		"admin secret show --name x",
		"admin registry ls --format {{.Username}}",
		"admin registry show --format {{.Username}} --hostname x",
		"org secret ls 1",
		"org secret show --name x 1",
		"org registry ls --format {{.Username}} 1",
		"org registry show --format {{.Username}} --hostname x 1",
		"repo secret ls 1",
		"repo secret show --name x 1",
		"repo registry ls --format {{.Username}} 1",
		"repo registry show --format {{.Username}} --hostname x 1",
		"repo cron ls 1",
		"repo cron show --id 1 1",
		"repo cron add --name x --schedule @daily 1",
		"repo cron update --id 1 1",
		"deploy 1 2 production",
	} {
		t.Run(args, func(t *testing.T) {
			file, err := os.Create(filepath.Join(t.TempDir(), "stdout"))
			require.NoError(t, err)
			defer file.Close()

			stdout := os.Stdout
			os.Stdout = file
			defer func() { os.Stdout = stdout }()

			argv := append([]string{"woodpecker-cli", "--server", server.URL, "--token", "x"}, strings.Fields(args)...)
			require.NoError(t, root.Run(t.Context(), argv))

			out, err := os.ReadFile(file.Name())
			require.NoError(t, err)
			assert.Contains(t, string(out), value)
		})
	}
}
