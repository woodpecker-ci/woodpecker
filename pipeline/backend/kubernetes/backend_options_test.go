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

package kubernetes

import (
	"testing"

	"github.com/stretchr/testify/assert"
	kube_core_v1 "k8s.io/api/core/v1"
	kube_meta_v1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	backend_types "go.woodpecker-ci.org/woodpecker/v3/pipeline/backend/types"
)

func TestParseBackendOptions(t *testing.T) {
	tests := []struct {
		name    string
		step    *backend_types.Step
		want    BackendOptions
		wantErr bool
	}{
		{
			name: "nil options",
			step: &backend_types.Step{BackendOptions: nil},
			want: BackendOptions{},
		},
		{
			name: "empty options",
			step: &backend_types.Step{BackendOptions: make(map[string]any)},
			want: BackendOptions{},
		},
		{
			name: "full k8s options",
			step: &backend_types.Step{
				BackendOptions: map[string]any{
					"kubernetes": map[string]any{
						"nodeSelector":                 map[string]string{"storage": "ssd"},
						"serviceAccountName":           "wp-svc-acc",
						"automountServiceAccountToken": false,
						"workspaceVolume":              false,
						"workspaceMounts": []map[string]any{
							{
								"mountPath": "/cache/go",
								"subPath":   "cache/go",
								"readOnly":  true,
							},
						},
						"labels":      map[string]string{"app": "test"},
						"annotations": map[string]string{"apps.kubernetes.io/pod-index": "0"},
						"tolerations": []map[string]any{
							{"key": "net-port", "value": "100Mbit", "effect": TaintEffectNoSchedule},
						},
						"affinity": map[string]any{
							"podAffinity": map[string]any{
								"requiredDuringSchedulingIgnoredDuringExecution": []map[string]any{
									{
										"labelSelector": make(map[string]any),
										"matchLabelKeys": []string{
											"woodpecker-ci.org/task-uuid",
										},
										"topologyKey": "kubernetes.io/hostname",
									},
								},
							},
						},
						"resources": map[string]any{
							"requests": map[string]string{"memory": "128Mi", "cpu": "1000m"},
							"limits":   map[string]string{"memory": "256Mi", "cpu": "2"},
						},
						"securityContext": map[string]any{
							"privileged":               newBool(true),
							"runAsNonRoot":             newBool(true),
							"runAsUser":                newInt64(101),
							"runAsGroup":               newInt64(101),
							"fsGroup":                  newInt64(101),
							"fsGroupChangePolicy":      "OnRootMismatch",
							"allowPrivilegeEscalation": newBool(false),
							"capabilities": map[string]any{
								"drop": []string{"ALL"},
							},
							"seccompProfile": map[string]any{
								"type":             "Localhost",
								"localhostProfile": "profiles/audit.json",
							},
							"apparmorProfile": map[string]any{
								"type":             "Localhost",
								"localhostProfile": "k8s-apparmor-example-deny-write",
							},
						},
						"hostUsers": false,
						"secrets": []map[string]any{
							{
								"name": "aws",
								"key":  "access-key",
								"target": map[string]any{
									"env": "AWS_SECRET_ACCESS_KEY",
								},
							},
							{
								"name": "reg-cred",
								"key":  ".dockerconfigjson",
								"target": map[string]any{
									"file": "~/.docker/config.json",
								},
							},
						},
					},
				},
			},
			want: func() BackendOptions {
				fsGroupChangePolicy := kube_core_v1.PodFSGroupChangePolicy("OnRootMismatch")
				return BackendOptions{
					NodeSelector:                 map[string]string{"storage": "ssd"},
					ServiceAccountName:           "wp-svc-acc",
					AutomountServiceAccountToken: newBool(false),
					WorkspaceVolume:              newBool(false),
					WorkspaceMounts: []WorkspaceMount{
						{
							MountPath: "/cache/go",
							SubPath:   "cache/go",
							ReadOnly:  true,
						},
					},
					HostUsers:   newBool(false),
					Labels:      map[string]string{"app": "test"},
					Annotations: map[string]string{"apps.kubernetes.io/pod-index": "0"},
					Tolerations: []Toleration{{Key: "net-port", Value: "100Mbit", Effect: TaintEffectNoSchedule}},
					Affinity: &kube_core_v1.Affinity{
						PodAffinity: &kube_core_v1.PodAffinity{
							RequiredDuringSchedulingIgnoredDuringExecution: []kube_core_v1.PodAffinityTerm{
								{
									LabelSelector: &kube_meta_v1.LabelSelector{},
									MatchLabelKeys: []string{
										"woodpecker-ci.org/task-uuid",
									},
									TopologyKey: "kubernetes.io/hostname",
								},
							},
						},
					},
					Resources: Resources{
						Requests: map[string]string{"memory": "128Mi", "cpu": "1000m"},
						Limits:   map[string]string{"memory": "256Mi", "cpu": "2"},
					},
					SecurityContext: &SecurityContext{
						Privileged:               newBool(true),
						RunAsNonRoot:             newBool(true),
						RunAsUser:                newInt64(101),
						RunAsGroup:               newInt64(101),
						FSGroup:                  newInt64(101),
						FsGroupChangePolicy:      &fsGroupChangePolicy,
						AllowPrivilegeEscalation: newBool(false),
						Capabilities:             &Capabilities{Drop: []string{"ALL"}},
						SeccompProfile: &SecProfile{
							Type:             "Localhost",
							LocalhostProfile: "profiles/audit.json",
						},
						ApparmorProfile: &SecProfile{
							Type:             "Localhost",
							LocalhostProfile: "k8s-apparmor-example-deny-write",
						},
					},
					Secrets: []SecretRef{
						{
							Name:   "aws",
							Key:    "access-key",
							Target: SecretTarget{Env: "AWS_SECRET_ACCESS_KEY"},
						},
						{
							Name:   "reg-cred",
							Key:    ".dockerconfigjson",
							Target: SecretTarget{File: "~/.docker/config.json"},
						},
					},
				}
			}(),
		},
		{
			name: "number options",
			step: &backend_types.Step{BackendOptions: map[string]any{
				"kubernetes": map[string]any{
					"resources": map[string]any{
						"requests": map[string]int{"memory": 128, "cpu": 1000},
						"limits":   map[string]int{"memory": 256, "cpu": 2},
					},
				},
			}},
			want: BackendOptions{
				Resources: Resources{
					Requests: map[string]string{"memory": "128", "cpu": "1000"},
					Limits:   map[string]string{"memory": "256", "cpu": "2"},
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseBackendOptions(tt.step)
			if tt.wantErr {
				assert.Error(t, err)
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}
