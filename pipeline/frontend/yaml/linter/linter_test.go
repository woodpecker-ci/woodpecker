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

package linter_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.woodpecker-ci.org/woodpecker/v3/pipeline/errors"
	"go.woodpecker-ci.org/woodpecker/v3/pipeline/frontend/yaml"
	"go.woodpecker-ci.org/woodpecker/v3/pipeline/frontend/yaml/linter"
)

func TestLint(t *testing.T) {
	testdatas := []struct{ Title, Data string }{{
		Title: "map", Data: `
when:
  event: push

steps:
  build:
    image: docker
    volumes:
      - /tmp:/tmp
    commands:
      - go build
      - go test
  publish:
    image: woodpeckerci/plugin-kaniko
    settings:
      repo: foo/bar
      foo: bar
services:
  redis:
    image: redis
`,
	}, {
		Title: "list", Data: `
when:
  event: push

steps:
  - name: build
    image: docker
    volumes:
      - /tmp:/tmp
    commands:
      - go build
      - go test
  - name: publish
    image: woodpeckerci/plugin-kaniko
    settings:
      repo: foo/bar
      foo: bar
services:
  - name: redis
    image: redis
`,
	}, {
		Title: "merge maps", Data: `
when:
  event: push

variables:
  step_template: &base-step
    image: golang:1.19
    commands:
      - go version

steps:
  test base step:
    <<: *base-step
  test base step with latest image:
    <<: *base-step
    image: golang:latest
`,
	}, {
		Title: "explicitly privileged container",
		Data:  "{steps: { build: { image: plugins/docker, privileged: true, settings: { test: 'true' } } }, when: { branch: main, event: push } }",
	}, {
		Title: "kubernetes workspaceMounts with trusted volumes",
		Data: `
when:
  event: push
steps:
  - name: build
    image: golang
    commands:
      - go test ./...
    backend_options:
      kubernetes:
        automountServiceAccountToken: false
        workspaceMounts:
          - mountPath: /go/pkg/mod
            subPath: .cache/gomod
            readOnly: true
services:
  - name: postgres
    image: postgres:16
    backend_options:
      kubernetes:
        workspaceVolume: false
        workspaceMounts:
          - mountPath: /docker-entrypoint-initdb.d
            subPath: ci/initdb
            readOnly: true
`,
	}}

	for _, testd := range testdatas {
		t.Run(testd.Title, func(t *testing.T) {
			conf, err := yaml.ParseString(testd.Data)
			require.NoError(t, err)

			assert.NoError(t, linter.New(linter.WithTrusted(linter.TrustedConfiguration{
				Network:  true,
				Volumes:  true,
				Security: true,
			})).Lint([]*linter.WorkflowConfig{{
				File:      testd.Title,
				RawConfig: testd.Data,
				Workflow:  conf,
			}}), "expected lint returns no errors")
		})
	}
}

func TestLintDeeplyNestedBackendOptions(t *testing.T) {
	config := `
when:
  event: push
steps:
  test:
    image: golang
    backend_options:
      kubernetes:
        affinity:
          nodeAffinity:
            requiredDuringSchedulingIgnoredDuringExecution:
              nodeSelectorTerms:
                - matchExpressions:
                    - key: accelerator
                      operator: In
                      values:
                        - nvidia-tesla-v100
`

	workflow, err := yaml.ParseString(config)
	require.NoError(t, err)

	err = linter.New().Lint([]*linter.WorkflowConfig{{
		File:      "deep.yml",
		RawConfig: config,
		Workflow:  workflow,
	}})
	require.NoError(t, err)
}

func TestLintErrors(t *testing.T) {
	testdata := []struct {
		from string
		want string
	}{
		{
			from: "",
			want: "Invalid or missing `steps` section",
		},
		{
			from: "steps: { build: { image: '' }  }",
			want: "Invalid or missing image",
		},
		{
			from: "steps: { build: { image: golang, privileged: true }  }",
			want: "Insufficient trust level to use `privileged` mode",
		},
		{
			from: "steps: { build: { image: golang, dns: [ 8.8.8.8 ] }  }",
			want: "Insufficient trust level to use custom `dns`",
		},

		{
			from: "steps: { build: { image: golang, dns_search: [ example.com ] }  }",
			want: "Insufficient trust level to use `dns_search`",
		},
		{
			from: "steps: { build: { image: golang, devices: [ '/dev/tty0:/dev/tty0' ] }  }",
			want: "Insufficient trust level to use `devices`",
		},
		{
			from: "steps: { build: { image: golang, extra_hosts: [ 'somehost:162.242.195.82' ] }  }",
			want: "Insufficient trust level to use `extra_hosts`",
		},
		{
			from: "steps: { build: { image: golang, network_mode: host }  }",
			want: "Insufficient trust level to use `network_mode`",
		},
		{
			from: "steps: { build: { image: golang, volumes: [ '/opt/data:/var/lib/mysql' ] }  }",
			want: "Insufficient trust level to use `volumes`",
		},
		{
			from: "steps: { build: { image: golang, backend_options: { kubernetes: { workspaceMounts: [ { mountPath: /go/pkg/mod, subPath: .cache/gomod, readOnly: true } ] } } } }",
			want: "Insufficient trust level to use `backend_options.kubernetes.workspaceMounts`",
		},
		{
			from: "steps: { build: { image: golang, backend_options: { kubernetes: { workspacemounts: [ { mountPath: /go/pkg/mod, subPath: .cache/gomod } ] } } } }",
			want: "Insufficient trust level to use `backend_options.kubernetes.workspaceMounts`",
		},
		{
			from: "steps: { build: { image: golang, backend_options: { kubernetes: { WORKSPACEMOUNTS: [ { mountPath: /go/pkg/mod, subPath: .cache/gomod } ] } } } }",
			want: "Insufficient trust level to use `backend_options.kubernetes.workspaceMounts`",
		},
		{
			from: "steps: { build: { image: golang, backend_options: { kubernetes: { workspaceMounts: { mountPath: /go/pkg/mod, subPath: .cache/gomod } } } } }",
			want: "Insufficient trust level to use `backend_options.kubernetes.workspaceMounts`",
		},
		{
			from: "steps: { build: { image: golang } }\nservices: { db: { image: postgres, backend_options: { kubernetes: { workspaceMounts: [ { mountPath: /init, subPath: ci/init, readOnly: true } ] } } } }",
			want: "Insufficient trust level to use `backend_options.kubernetes.workspaceMounts`",
		},
		{
			from: "clone: { git: { image: woodpeckerci/plugin-git, backend_options: { kubernetes: { workspaceMounts: [ { mountPath: /tmp/cache, subPath: cache } ] } } } }\nsteps: { build: { image: golang } }",
			want: "Insufficient trust level to use `backend_options.kubernetes.workspaceMounts`",
		},
		{
			from: "steps: { build: { image: golang, network_mode: 'container:name' }  }",
			want: "Insufficient trust level to use `network_mode`",
		},
		{
			from: "steps: { build: { image: golang, settings: { test: 'true' }, commands: [ 'echo ja', 'echo nein' ] } }",
			want: "Cannot configure both `commands` and `settings`",
		},
		{
			from: "steps: { build: { image: golang, settings: { test: 'true' }, entrypoint: [ '/bin/fish' ] } }",
			want: "Cannot configure both `entrypoint` and `settings`",
		},
		{
			from: "steps: { build: { image: golang, settings: { test: 'true' }, environment: { 'TEST': 'true' } } }",
			want: "Should not configure both `environment` and `settings`",
		},
		{
			from: "{pipeline: { build: { image: golang, settings: { test: 'true' } } }, when: { branch: main, event: push } }",
			want: "Additional property pipeline is not allowed",
		},
		{
			from: "{steps: { build: { image: plugins/docker, settings: { test: 'true' } } }, when: { branch: main, event: push } }",
			want: "The formerly privileged plugin `plugins/docker` is no longer privileged by default, if required, add it to `WOODPECKER_PLUGINS_PRIVILEGED`",
		},
		{
			from: "{steps: { build: { image: golang, settings: { test: 'true' } } }, when: { branch: main, event: push }, clone: { git: { image: some-other/plugin-git:v1.1.0 } } }",
			want: "Specified clone image does not match allow list, netrc is not injected",
		},
		{
			from: "steps: { build: { image: golang }, publish: { image: golang, depends_on: [ binary ] } }",
			want: "One or more of the specified dependencies do not exist",
		},
		{
			from: "{steps: { build: { image: golang } }, services: [ { name: database, image: mysql }, { name: database, image: postgres } ] }",
			want: "Service names must be unique, `database` is used more than once",
		},
	}

	for _, tt := range testdata {
		conf, err := yaml.ParseString(tt.from)
		require.NoError(t, err)

		lerr := linter.New().Lint([]*linter.WorkflowConfig{{
			File:      tt.from,
			RawConfig: tt.from,
			Workflow:  conf,
		}})
		assert.Error(t, lerr, "expected lint error for configuration", tt.from)

		lerrors := errors.GetPipelineErrors(lerr)
		found := false
		for _, lerr := range lerrors {
			if lerr.Message == tt.want {
				found = true
				break
			}
		}
		assert.True(t, found, "Expected error %q, got %q", tt.want, lerrors)
	}
}

func TestDeprecations(t *testing.T) {
	testdata := []struct {
		from string
		want string // empty = expect no deprecation warning
	}{
		{from: `steps: { build: { image: golang, commands: ["echo $CI_COMMIT_PRERELEASE"] } }`, want: "Usage of `CI_COMMIT_PRERELEASE` is deprecated, use `CI_PIPELINE_RELEASE_PRE`"},
		{from: `steps: { build: { image: golang, commands: ["echo $$CI_COMMIT_PRERELEASE"] } }`, want: "Usage of `CI_COMMIT_PRERELEASE` is deprecated, use `CI_PIPELINE_RELEASE_PRE`"},
		{from: `steps: { build: { image: golang, commands: ["echo ${CI_COMMIT_PRERELEASE}"] } }`, want: "Usage of `CI_COMMIT_PRERELEASE` is deprecated, use `CI_PIPELINE_RELEASE_PRE`"},
		{from: `steps: { build: { image: golang, commands: ["echo ${CI_COMMIT_AUTHOR_AVATAR}"] } }`, want: "Usage of `CI_COMMIT_AUTHOR_AVATAR` is deprecated, use `CI_PIPELINE_AVATAR`"},
		{from: `steps: { build: { image: golang, commands: ["echo $CI_PREV_COMMIT_AUTHOR_AVATAR"] } }`, want: "Usage of `CI_PREV_COMMIT_AUTHOR_AVATAR` is deprecated, use `CI_PREV_PIPELINE_AVATAR`"},
		// new names must not warn
		{from: `steps: { build: { image: golang, commands: ["echo $CI_PIPELINE_RELEASE_PRE"] } }`, want: ""},
		{from: `steps: { build: { image: golang, commands: ["echo $CI_PIPELINE_AVATAR"] } }`, want: ""},
		// must not match a longer var name
		{from: `steps: { build: { image: golang, commands: ["echo $CI_COMMIT_PRERELEASE_FOO"] } }`, want: ""},
		// CI_COMMIT_AUTHOR_AVATAR regexp must not fire on CI_PREV_COMMIT_AUTHOR_AVATAR only
		{from: `steps: { build: { image: golang, commands: ["echo $CI_PREV_COMMIT_AUTHOR_AVATAR"] } }`, want: "Usage of `CI_PREV_COMMIT_AUTHOR_AVATAR` is deprecated, use `CI_PREV_PIPELINE_AVATAR`"},
	}

	for _, tt := range testdata {
		conf, err := yaml.ParseString(tt.from)
		require.NoError(t, err)

		lerr := linter.New().Lint([]*linter.WorkflowConfig{{
			File:      tt.from,
			RawConfig: tt.from,
			Workflow:  conf,
		}})

		found := ""
		for _, e := range errors.GetPipelineErrors(lerr) {
			if e.Type == errors.PipelineErrorTypeDeprecation && !strings.Contains(e.Message, "runs_on") {
				found = e.Message
				break
			}
		}
		assert.Equal(t, tt.want, found, "config %q", tt.from)
	}
}

func TestBadHabits(t *testing.T) {
	testdata := []struct {
		from string
		want string
	}{
		{
			from: "steps: { build: { image: golang } }",
			want: "Consider adding a `when` block with an `event` filter to this step or the entire workflow",
		},
		{
			from: "when: [{branch: xyz}, {event: push}]\nsteps: { build: { image: golang } }",
			want: "Consider adding a `when` block with an `event` filter to this step or the entire workflow",
		},
		{
			from: "steps: { build: { image: golang, when: [{branch: main}] } }",
			want: "Set an event filter for all steps or the entire workflow on all items of the `when` block",
		},
	}

	for _, tt := range testdata {
		conf, err := yaml.ParseString(tt.from)
		require.NoError(t, err)

		lerr := linter.New().Lint([]*linter.WorkflowConfig{{
			File:      tt.from,
			RawConfig: tt.from,
			Workflow:  conf,
		}})
		assert.Error(t, lerr, "expected lint error for configuration", tt.from)

		lerrors := errors.GetPipelineErrors(lerr)
		found := false
		for _, lerr := range lerrors {
			if lerr.Message == tt.want {
				found = true
				break
			}
		}
		assert.True(t, found, "Expected error %q, got %q", tt.want, lerrors)
	}
}

func TestLintWorkflowDependencies(t *testing.T) {
	const steps = "when: { event: push }\nsteps: { build: { image: golang } }\n"

	testdata := []struct {
		name  string
		files map[string]string
		want  []string
	}{
		{
			name: "existing and optional dependencies",
			files: map[string]string{
				"build":  steps,
				"test":   steps + "depends_on: [build]",
				"deploy": steps + "depends_on: [test, { name: docs, optional: true }]",
			},
		},
		{
			name: "missing dependency",
			files: map[string]string{
				"test": steps + "depends_on: [build]",
			},
			want: []string{`test: Workflow "build" does not exist`},
		},
		{
			name: "dependency cycle",
			files: map[string]string{
				"a": steps + "depends_on: [b]",
				"b": steps + "depends_on: [a]",
			},
			want: []string{"a: Workflow dependency cycle: a -> b -> a"},
		},
	}

	for _, tt := range testdata {
		t.Run(tt.name, func(t *testing.T) {
			var configs []*linter.WorkflowConfig
			for name, data := range tt.files {
				conf, err := yaml.ParseString(data)
				require.NoError(t, err)
				configs = append(configs, &linter.WorkflowConfig{File: name, RawConfig: data, Workflow: conf})
			}

			// without the option every workflow is linted on its own
			require.NoError(t, linter.New().Lint(configs))

			var got []string
			for _, lerr := range errors.GetPipelineErrors(linter.New(linter.WithWorkflowDependencies()).Lint(configs)) {
				got = append(got, errors.GetLinterData(lerr).File+": "+lerr.Message)
			}
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestLintWorkflowDependenciesDuplicateNames(t *testing.T) {
	const steps = "when: { event: push }\nsteps: { build: { image: golang } }\n"
	parse := func(name, data string) *linter.WorkflowConfig {
		conf, err := yaml.ParseString(data)
		require.NoError(t, err)
		return &linter.WorkflowConfig{File: name, RawConfig: data, Workflow: conf}
	}

	configs := []*linter.WorkflowConfig{
		parse("build", steps+"depends_on: [a]"),
		parse("build", steps),
		parse("a", steps+"depends_on: [build]"),
	}

	var got []string
	for _, lerr := range errors.GetPipelineErrors(linter.New(linter.WithWorkflowDependencies()).Lint(configs)) {
		got = append(got, errors.GetLinterData(lerr).File+": "+lerr.Message)
	}
	assert.Contains(t, got, "a: Workflow dependency cycle: a -> build -> a")
}

func TestLintWorkspaceMountsTrust(t *testing.T) {
	t.Run("untrusted allows automountServiceAccountToken without workspaceMounts", func(t *testing.T) {
		data := "when: { event: push }\nsteps: { build: { image: golang, backend_options: { kubernetes: { automountServiceAccountToken: false } } } }\n"
		conf, err := yaml.ParseString(data)
		require.NoError(t, err)
		require.NoError(t, linter.New().Lint([]*linter.WorkflowConfig{{
			File:      "automount-only",
			RawConfig: data,
			Workflow:  conf,
		}}))
	})

	t.Run("untrusted does not raise trust error for empty or null workspaceMounts", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			data string
		}{
			{
				name: "empty list",
				data: "when: { event: push }\nsteps: { build: { image: golang, backend_options: { kubernetes: { workspaceMounts: [] } } } }\n",
			},
			{
				name: "null value",
				data: "when: { event: push }\nsteps: { build: { image: golang, backend_options: { kubernetes: { workspaceMounts: null } } } }\n",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				conf, err := yaml.ParseString(tc.data)
				require.NoError(t, err)
				lerr := linter.New().Lint([]*linter.WorkflowConfig{{
					File:      tc.name,
					RawConfig: tc.data,
					Workflow:  conf,
				}})
				for _, pe := range errors.GetPipelineErrors(lerr) {
					assert.True(t, pe.IsWarning, "expected only non-blocking schema warning, got blocking error: %v", pe)
					assert.NotContains(t, pe.Message, "Insufficient trust level")
				}
			})
		}
	})

	t.Run("trusted volumes only allows workspaceMounts", func(t *testing.T) {
		data := `
when:
  event: push
clone:
  - name: git
    image: woodpeckerci/plugin-git
    backend_options:
      kubernetes:
        workspaceMounts:
          - mountPath: /tmp/cache
            subPath: .cache/git
steps:
  - name: build
    image: golang
    commands:
      - go test ./...
    backend_options:
      kubernetes:
        workspaceMounts:
          - mountPath: /go/pkg/mod
            subPath: .cache/gomod
            readOnly: true
services:
  - name: postgres
    image: postgres:16
    backend_options:
      kubernetes:
        workspaceVolume: false
        workspaceMounts:
          - mountPath: /docker-entrypoint-initdb.d
            subPath: ci/initdb
            readOnly: true
`
		conf, err := yaml.ParseString(data)
		require.NoError(t, err)
		require.NoError(t, linter.New(linter.WithTrusted(linter.TrustedConfiguration{
			Volumes: true,
		})).Lint([]*linter.WorkflowConfig{{
			File:      "volumes-only",
			RawConfig: data,
			Workflow:  conf,
		}}))
	})

	t.Run("untrusted rejects map[any]any kubernetes backend options", func(t *testing.T) {
		data := "when: { event: push }\nsteps: { build: { image: golang } }\n"
		conf, err := yaml.ParseString(data)
		require.NoError(t, err)
		conf.Steps.ContainerList[0].BackendOptions = map[string]any{
			"kubernetes": map[any]any{
				"workspaceMounts": []any{
					map[string]any{"mountPath": "/go/pkg/mod", "subPath": ".cache/gomod"},
				},
			},
		}

		lerr := linter.New().Lint([]*linter.WorkflowConfig{{
			File:      "map-any-any",
			RawConfig: data,
			Workflow:  conf,
		}})
		require.Error(t, lerr)
		assert.Contains(t, lerr.Error(), "Insufficient trust level to use `backend_options.kubernetes.workspaceMounts`")
	})
}
