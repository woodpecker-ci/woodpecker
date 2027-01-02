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
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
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
				out := runLintCommand(t, repoRoot, func(c *cli.Command) {
					require.NoError(t, c.Set("strict", strconv.FormatBool(strict)))
					err := lint(t.Context(), c)
					if tt.invalid && strict {
						require.EqualError(t, err, ".woodpecker.yaml has errors")
						return
					}
					require.NoError(t, err)
				})
				switch {
				case tt.invalid && strict:
					assert.Equal(t, "🔥 .woodpecker.yaml has 1 errors:\n└── ❌ steps.build.image  Invalid container image reference\n", out)
				case tt.invalid:
					assert.Equal(t, "⚠️  .woodpecker.yaml has 1 warnings:\n└── ⚠️  steps.build.image  Invalid container image reference\n", out)
				default:
					assert.Equal(t, "✅ .woodpecker.yaml is valid\n", out)
				}
			})
		}
	}
}

func TestLintDirImageReference(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "build.yaml"), "when: {event: push}\nsteps: {build: {image: 'alpine - echo Hello'}}\n")
	writeFile(t, filepath.Join(dir, "test.yml"), "when: {event: push}\ndepends_on: [build]\nsteps: {test: {image: alpine}}\n")

	for _, strict := range []bool{false, true} {
		t.Run(fmt.Sprintf("strict=%t", strict), func(t *testing.T) {
			out := runLintCommand(t, dir, func(c *cli.Command) {
				require.NoError(t, c.Set("strict", strconv.FormatBool(strict)))
				err := lint(t.Context(), c)
				if strict {
					require.EqualError(t, err, "ERRORS: build.yaml has errors")
					return
				}
				require.NoError(t, err)
			})
			want := "⚠️  build.yaml has 1 warnings:\n└── ⚠️  steps.build.image  Invalid container image reference\n"
			if strict {
				want = "🔥 build.yaml has 1 errors:\n└── ❌ steps.build.image  Invalid container image reference\n"
			}
			assert.Equal(t, want+"✅ test.yml is valid\n", out)
		})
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

func TestLintIgnoresSubdirectories(t *testing.T) {
	repoRoot := t.TempDir()

	writeFile(t, filepath.Join(repoRoot, ".woodpecker", "pipeline.yaml"), `steps:
  test:
    image: alpine
    commands:
      - echo ok
`)
	// the server does not load workflows from subdirectories
	writeFile(t, filepath.Join(repoRoot, ".woodpecker", "sub", "pipeline.yaml"), `steps: [`)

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

	out := runLintCommand(t, repoRoot, func(c *cli.Command) {
		require.EqualError(t, lint(t.Context(), c), ".woodpecker.yaml has errors")
	})
	assert.Contains(t, out, "environment variable substitution failed")
}

func TestLintDirNamesBrokenFiles(t *testing.T) {
	repoRoot := t.TempDir()

	writeFile(t, filepath.Join(repoRoot, ".woodpecker", "good.yaml"), `when:
  event: push
steps:
  test:
    image: alpine
    commands:
      - echo ok
`)
	writeFile(t, filepath.Join(repoRoot, ".woodpecker", "broken.yaml"), `steps:
  test:
    image: alpine
    commands:
      - echo ${CI_COMMIT_SHA
`)

	out := runLintCommand(t, repoRoot, func(c *cli.Command) {
		require.EqualError(t, lint(t.Context(), c), "ERRORS: broken.yaml has errors")
	})
	assert.Contains(t, out, "✅ good.yaml is valid")
	assert.Contains(t, out, "🔥 broken.yaml has 1 errors:\n└── ❌ compile time environment variable substitution failed")
}

func TestLintWorkflowDependsOnOnlyForDir(t *testing.T) {
	repoRoot := t.TempDir()

	file := filepath.Join(repoRoot, ".woodpecker", "test.yaml")
	writeFile(t, file, `when:
  event: push
depends_on: [build]
steps:
  test:
    image: alpine
    commands:
      - echo ok
`)

	// a single file does not know the other workflows
	runLintCommand(t, file, func(c *cli.Command) {
		require.NoError(t, lint(t.Context(), c))
	})

	out := runLintCommand(t, repoRoot, func(c *cli.Command) {
		require.EqualError(t, lint(t.Context(), c), "ERRORS: test.yaml has errors")
	})
	assert.Contains(t, out, `🔥 test.yaml has 1 errors:
└── ❌ depends_on  Workflow "build" does not exist`)
}

func TestLintDirKeepsWarnings(t *testing.T) {
	repoRoot := t.TempDir()

	// no event filter is a bad habit warning
	writeFile(t, filepath.Join(repoRoot, ".woodpecker", "build.yaml"), `steps:
  test:
    image: alpine
    commands:
      - echo ok
`)

	out := runLintCommand(t, repoRoot, func(c *cli.Command) {
		require.NoError(t, lint(t.Context(), c))
	})
	assert.Contains(t, out, "⚠️  build.yaml has 1 warnings:")
}

// runLintCommand runs fn as the action of a lint command for dir and returns its output.
func runLintCommand(t *testing.T, dir string, fn func(c *cli.Command)) string {
	t.Helper()

	var out strings.Builder
	command := &cli.Command{
		Writer: &out,
		Flags:  Command.Flags,
		Action: func(_ context.Context, c *cli.Command) error {
			fn(c)
			return nil
		},
	}
	require.NoError(t, command.Run(t.Context(), []string{"woodpecker-cli", dir}))
	return out.String()
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()

	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
}
