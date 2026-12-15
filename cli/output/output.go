// Copyright 2024 Woodpecker Authors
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
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strings"
	"text/template"
)

var ErrOutputOptionRequired = errors.New("output option required")

func ParseOutputOptions(out string) (string, []string) {
	out, opt, found := strings.Cut(out, "=")

	if !found {
		return out, nil
	}

	var optList []string

	if opt != "" {
		optList = strings.Split(opt, ",")
	}

	return out, optList
}

// Formatter renders data in a single named output format.
type Formatter interface {
	Render(w io.Writer, data any, opts []string) error
}

// Renderer dispatches an --output spec to a registered formatter.
type Renderer struct {
	writer     io.Writer
	formatters map[string]Formatter
}

// NewRenderer returns a Renderer writing to w with the standard formatters
// registered. Commands opt into the formats they support via Render's
// supported argument and can add or replace formatters with Register.
func NewRenderer(w io.Writer) *Renderer {
	r := &Renderer{
		writer:     w,
		formatters: make(map[string]Formatter),
	}
	r.Register("go-template", templateFormatter{})
	r.Register("go-format", templateFormatter{perItem: true})
	return r
}

// Register adds or replaces the formatter for name.
func (r *Renderer) Register(name string, f Formatter) {
	r.formatters[name] = f
}

// Render parses spec ("<format>[=<options>]") and renders data with the named
// formatter. The supported argument lists the formats the caller accepts; a
// format outside it is rejected with a helpful error instead of silently
// falling back.
func (r *Renderer) Render(spec string, data any, supported ...string) error {
	name, opts := ParseOutputOptions(spec)
	if !slices.Contains(supported, name) {
		return fmt.Errorf("unsupported output format %q (supported: %s)", name, strings.Join(supported, ", "))
	}
	f, ok := r.formatters[name]
	if !ok {
		return fmt.Errorf("unknown output format %q", name)
	}
	return f.Render(r.writer, data, opts)
}

// templateFormatter renders data with a Go template, either once over the whole
// data set (go-template) or once per item (go-format).
type templateFormatter struct {
	perItem bool
}

func (f templateFormatter) Render(w io.Writer, data any, opts []string) error {
	if len(opts) < 1 {
		return fmt.Errorf("%w: missing template", ErrOutputOptionRequired)
	}

	tmpl, err := template.New("_").Parse(opts[0] + "\n")
	if err != nil {
		return err
	}

	if !f.perItem {
		return tmpl.Execute(w, data)
	}

	return forEach(data, func(item any) error {
		return tmpl.Execute(w, item)
	})
}

// forEach calls fn once per element of a slice or array, or once with data if
// it is not a slice.
func forEach(data any, fn func(item any) error) error {
	v := reflect.ValueOf(data)
	if v.Kind() != reflect.Slice && v.Kind() != reflect.Array {
		return fn(data)
	}
	for i := 0; i < v.Len(); i++ {
		if err := fn(v.Index(i).Interface()); err != nil {
			return err
		}
	}
	return nil
}
