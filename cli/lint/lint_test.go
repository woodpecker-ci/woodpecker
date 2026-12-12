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

package lint

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"
)

func TestLintImageReferences(t *testing.T) {
	for _, tt := range []struct {
		image   string
		invalid bool
	}{
		{image: "alpine - echo Hello - echo world", invalid: true},
		{image: "/usr/bin/tree"},
		{image: `C:\Program Files\Plugins\build.exe`},
		{image: "./build"},
		{image: "$${IMAGE}", invalid: true},
		{image: "${IMAGE}"},
		{image: "${REGISTRY}/app:${TAG}"},
		{image: "alpine:${TAG:-latest}"},
	} {
		for _, strict := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/strict=%t", tt.image, strict), func(t *testing.T) {
				repoRoot := t.TempDir()
				writeFile(t, filepath.Join(repoRoot, ".woodpecker.yaml"),
					fmt.Sprintf("when: {event: push}\nsteps:\n  build:\n    image: %q\n", tt.image))
				runLintCommand(t, repoRoot, func(c *cli.Command) {
					require.NoError(t, c.Set("strict", strconv.FormatBool(strict)))
					err := lint(t.Context(), c)
					if tt.invalid && strict {
						require.ErrorContains(t, err, "config has errors")
						return
					}
					require.NoError(t, err)
				})
			})
		}
	}
}

func TestLintPrefersWoodpeckerDirectory(t *testing.T) {
	repoRoot := t.TempDir()

	writeFile(t, filepath.Join(repoRoot, ".woodpecker", "pipeline.yaml"), `steps:
  test:
    image: alpine
    commands:
      - echo ok
`)
	writeFile(t, filepath.Join(repoRoot, "compose.yaml"), `services:
  database:
    image: postgres
`)

	runLintCommand(t, repoRoot, func(c *cli.Command) {
		require.NoError(t, lint(t.Context(), c))
	})
}

func TestLintWithFileConfig(t *testing.T) {
	repoRoot := t.TempDir()

	writeFile(t, filepath.Join(repoRoot, ".woodpecker.yml"), `steps:
  test:
    image: alpine
    commands:
      - echo ok
`)

	runLintCommand(t, repoRoot, func(c *cli.Command) {
		require.NoError(t, lint(t.Context(), c))
	})
}

func TestLintWalksAllYAMLWhenNoConfig(t *testing.T) {
	repoRoot := t.TempDir()

	writeFile(t, filepath.Join(repoRoot, "pipeline-a.yaml"), `steps:
  test:
    image: alpine
    commands:
      - echo a
`)
	writeFile(t, filepath.Join(repoRoot, "pipeline-b.yml"), `steps:
  test:
    image: alpine
    commands:
      - echo b
`)

	runLintCommand(t, repoRoot, func(c *cli.Command) {
		require.NoError(t, lint(t.Context(), c))
	})
}

func TestLintKeepsUnknownVariables(t *testing.T) {
	repoRoot := t.TempDir()

	// values of variables are unknown while linting, so they must not end up empty
	writeFile(t, filepath.Join(repoRoot, ".woodpecker.yaml"), `when:
  - branch:
      - ${CI_REPO_DEFAULT_BRANCH}
      - release/*

steps:
  test:
    image: alpine
    commands:
      - echo ok
`)

	runLintCommand(t, repoRoot, func(c *cli.Command) {
		require.NoError(t, lint(t.Context(), c))
	})
}

func TestLintReportsSubstitutionErrors(t *testing.T) {
	repoRoot := t.TempDir()

	writeFile(t, filepath.Join(repoRoot, ".woodpecker.yaml"), `steps:
  test:
    image: alpine
    commands:
      - echo ${CI_COMMIT_SHA
`)

	runLintCommand(t, repoRoot, func(c *cli.Command) {
		require.ErrorContains(t, lint(t.Context(), c), "environment variable substitution failed")
	})
}

func runLintCommand(t *testing.T, dir string, fn func(c *cli.Command)) {
	t.Helper()

	command := &cli.Command{
		Flags: Command.Flags,
		Action: func(_ context.Context, c *cli.Command) error {
			fn(c)
			return nil
		},
	}
	require.NoError(t, command.Run(t.Context(), []string{"woodpecker-cli", dir}))
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()

	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
}
