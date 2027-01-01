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

//go:build !windows

package local

import (
	"io"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.woodpecker-ci.org/woodpecker/v3/pipeline/backend/types"
)

func TestStepDirectory(t *testing.T) {
	hostDir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	tests := []struct {
		name       string
		workingDir string
		want       string
	}{
		{name: "workspace", workingDir: "/woodpecker/src", want: "."},
		{name: "subdirectory", workingDir: "/woodpecker/src/web/app", want: "web/app"},
		{name: "absolute path on the host", workingDir: hostDir, want: hostDir},
		{name: "workspace base", workingDir: "/woodpecker", want: "."},
		{name: "sibling with the same prefix", workingDir: "/woodpecker/src-other", want: "."},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			backend, _ := New().(*local)
			backend.tempDir = t.TempDir()
			taskUUID := "test-step-directory"
			require.NoError(t, backend.SetupWorkflow(t.Context(), &types.Config{}, taskUUID))
			t.Cleanup(func() {
				assert.NoError(t, backend.DestroyWorkflow(t.Context(), &types.Config{}, taskUUID))
			})
			state, err := backend.getWorkflowState(taskUUID)
			require.NoError(t, err)

			step := &types.Step{
				UUID:          "step",
				Name:          "step",
				Type:          types.StepTypeCommands,
				Image:         "sh",
				Commands:      []string{"pwd -P"},
				WorkingDir:    tt.workingDir,
				WorkspaceBase: "/woodpecker",
				Environment:   map[string]string{"CI_WORKSPACE": "/woodpecker/src"},
			}
			require.NoError(t, backend.StartStep(t.Context(), step, taskUUID))
			output, err := backend.TailStep(t.Context(), step, taskUUID)
			require.NoError(t, err)
			logs, err := io.ReadAll(output)
			require.NoError(t, err)

			workspace, err := filepath.EvalSymlinks(state.workspaceDir)
			require.NoError(t, err)
			want := tt.want
			if !filepath.IsAbs(want) {
				want = filepath.Join(workspace, want)
			}
			assert.Contains(t, string(logs), "\n"+want+"\n")
		})
	}
}

func TestStepDirectoryMissing(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")
	step := &types.Step{
		WorkingDir:    missing,
		WorkspaceBase: "/woodpecker",
		Environment:   map[string]string{"CI_WORKSPACE": "/woodpecker/src"},
	}

	_, err := stepDir(step, t.TempDir())

	assert.ErrorContains(t, err, missing)
}
