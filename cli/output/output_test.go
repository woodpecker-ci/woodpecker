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

package output

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseOutputOptions(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		in   string
		out  string
		opts []string
	}{
		{
			in:  "output",
			out: "output",
		},
		{
			in:   "output=a",
			out:  "output",
			opts: []string{"a"},
		},
		{
			in:  "output=",
			out: "output",
		},
		{
			in:   "output=a,b",
			out:  "output",
			opts: []string{"a", "b"},
		},
	}

	for _, tt := range testCases {
		out, opts := ParseOutputOptions(tt.in)
		assert.Equal(t, tt.out, out)
		assert.Equal(t, tt.opts, opts)
	}
}

type renderTestItem struct {
	Name string
}

func TestRendererRender(t *testing.T) {
	t.Parallel()

	items := []renderTestItem{{Name: "a"}, {Name: "b"}}

	t.Run("go-template", func(t *testing.T) {
		t.Parallel()

		var buf bytes.Buffer
		r := NewRenderer(&buf)
		err := r.Render("go-template={{range . }}{{.Name}}{{end}}", items, "table", "go-template", "go-format")
		require.NoError(t, err)
		assert.Equal(t, "ab\n", buf.String())
	})

	t.Run("go-format", func(t *testing.T) {
		t.Parallel()

		var buf bytes.Buffer
		r := NewRenderer(&buf)
		err := r.Render("go-format={{.Name}}", items, "table", "go-template", "go-format")
		require.NoError(t, err)
		assert.Equal(t, "a\nb\n", buf.String())
	})

	t.Run("missing template", func(t *testing.T) {
		t.Parallel()

		var buf bytes.Buffer
		r := NewRenderer(&buf)
		err := r.Render("go-template", items, "table", "go-template", "go-format")
		assert.ErrorIs(t, err, ErrOutputOptionRequired)
	})

	t.Run("unsupported format", func(t *testing.T) {
		t.Parallel()

		var buf bytes.Buffer
		r := NewRenderer(&buf)
		err := r.Render("json", items, "table")
		assert.ErrorContains(t, err, `unsupported output format "json"`)
	})

	t.Run("unknown format", func(t *testing.T) {
		t.Parallel()

		var buf bytes.Buffer
		r := NewRenderer(&buf)
		err := r.Render("json", items, "table", "json")
		assert.ErrorContains(t, err, `unknown output format "json"`)
	})
}
