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

package migration

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pipeline_errors "go.woodpecker-ci.org/woodpecker/v3/pipeline/errors"
)

// pipelineV033 mirrors the `pipelines` table as it was created before the errors
// column was widened: xorm maps the plain `json` tag to TEXT on MySQL/MariaDB.
type pipelineV033 struct {
	ID     int64                            `xorm:"pk autoincr 'id'"`
	Errors []*pipeline_errors.PipelineError `json:"errors" xorm:"json 'errors'"`
}

func (pipelineV033) TableName() string { return "pipelines" }

func TestWidenPipelineErrorsColumn(t *testing.T) {
	engine, closeDB := testDB(t, true)
	defer closeDB()

	require.NoError(t, engine.Sync(new(pipelineV033)))
	defer func() {
		assert.NoError(t, engine.DropTables(new(pipelineV033)))
	}()

	sess := engine.NewSession()
	defer sess.Close()
	require.NoError(t, widenPipelineErrorsColumn.MigrateSession(sess))
	require.NoError(t, sess.Commit())

	// A pipeline with many matrix axes produces far more than 64 KiB of
	// non-blocking linter warnings, which does not fit into a MySQL/MariaDB
	// TEXT column.
	warnings := make([]*pipeline_errors.PipelineError, 0, 350)
	for range 350 {
		warnings = append(warnings, &pipeline_errors.PipelineError{
			Type:      pipeline_errors.PipelineErrorTypeBadHabit,
			Message:   strings.Repeat("w", 200),
			IsWarning: true,
		})
	}

	inserted := &pipelineV033{Errors: warnings}
	_, err := engine.Insert(inserted)
	require.NoError(t, err)

	stored := &pipelineV033{}
	has, err := engine.ID(inserted.ID).Get(stored)
	require.NoError(t, err)
	require.True(t, has)
	assert.Len(t, stored.Errors, len(warnings))
}
