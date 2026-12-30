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
	"go.woodpecker-ci.org/woodpecker/v3/cli/repo"
)

func TestRegistryDefaultOutput(t *testing.T) {
	const object = `{"address":"registry.example.com","username":"bot"}`

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case !strings.HasSuffix(r.URL.Path, "/registries"):
			_, _ = io.WriteString(w, object)
		case r.URL.Query().Get("page") > "1":
			_, _ = io.WriteString(w, "[]")
		default:
			_, _ = io.WriteString(w, "["+object+"]")
		}
	}))
	defer server.Close()

	root := &cli.Command{
		Name:     "woodpecker-cli",
		Flags:    common.GlobalFlags,
		Commands: []*cli.Command{admin.Command, org.Command, repo.Command},
	}

	for _, args := range []string{
		"admin registry ls",
		"admin registry show --hostname registry.example.com",
		"org registry ls 1",
		"org registry show --hostname registry.example.com 1",
		"repo registry ls 1",
		"repo registry show --hostname registry.example.com 1",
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
			assert.Contains(t, string(out), "registry.example.com")
			assert.Contains(t, string(out), "Username: bot")
		})
	}
}
