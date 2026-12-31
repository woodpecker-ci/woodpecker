// Copyright 2023 Woodpecker Authors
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

package yaml

import (
	"codeberg.org/6543/xyaml/v2"
	"go.yaml.in/yaml/v4"

	"go.woodpecker-ci.org/woodpecker/v3/pipeline/frontend/yaml/types"
)

const (
	// Set to allow deeply nested k8s backend_options for node affinity.
	maxMergeDepth uint16 = 15

	stringTag    = "!!str"
	timestampTag = "!!timestamp"
)

// ParseBytes parses the configuration from bytes b.
func ParseBytes(b []byte) (*types.Workflow, error) {
	out := new(types.Workflow)
	err := Unmarshal(b, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Unmarshal resolves YAML sequence merges with Woodpecker's supported maximum
// nesting depth before unmarshalling into out.
// Dates are kept as the string that is written in the config.
func Unmarshal(b []byte, out any) error {
	node := new(yaml.Node)
	if err := xyaml.NewParser(xyaml.WithDepth(maxMergeDepth)).Unmarshal(b, node); err != nil {
		return err
	}
	timestampsToStrings(node, make(map[*yaml.Node]struct{}))
	return node.Decode(out)
}

// timestampsToStrings marks timestamps as strings. Else yaml decodes them into
// a time.Time where the type is not known, like for settings and environment.
func timestampsToStrings(node *yaml.Node, seen map[*yaml.Node]struct{}) {
	// merged sequences share their nodes, so visit every node only once
	if _, ok := seen[node]; ok {
		return
	}
	seen[node] = struct{}{}

	if node.Kind == yaml.ScalarNode && node.ShortTag() == timestampTag {
		node.Tag = stringTag
	}
	for _, child := range node.Content {
		timestampsToStrings(child, seen)
	}
}

// ParseString parses the configuration from string s.
func ParseString(s string) (*types.Workflow, error) {
	return ParseBytes(
		[]byte(s),
	)
}
