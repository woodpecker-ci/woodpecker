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
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"
)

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

func TestLintTmpfs(t *testing.T) {
	repoRoot := t.TempDir()

	writeFile(t, filepath.Join(repoRoot, ".woodpecker", "test.yml"), `when:
  event: push

services:
  mysql:
    image: mysql:8.0
    tmpfs:
      - /var/lib/mysql
    environment:
      MYSQL_ROOT_PASSWORD: root

steps:
  test:
    image: alpine
    commands: ["true"]
    volumes:
      - /var/cache:/cache
    tmpfs:
      - /scratch
      - /tmp:size=64m
  publish:
    image: woodpeckerci/plugin-kaniko
    settings:
      repo: foo/bar
    tmpfs: [/tmp]
  noop:
    image: alpine
    commands: ["true"]
    tmpfs: []
`)

	runLintCommand(t, filepath.Join(repoRoot, ".woodpecker"), func(c *cli.Command) {
		require.NoError(t, lint(t.Context(), c))
	}, "--strict")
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

func runLintCommand(t *testing.T, dir string, fn func(c *cli.Command), flags ...string) {
	t.Helper()

	command := &cli.Command{
		Flags: Command.Flags,
		Action: func(_ context.Context, c *cli.Command) error {
			fn(c)
			return nil
		},
	}
	args := append([]string{"woodpecker-cli"}, flags...)
	require.NoError(t, command.Run(t.Context(), append(args, dir)))
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()

	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
}
