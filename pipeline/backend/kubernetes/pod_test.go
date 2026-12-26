// Copyright 2023 Woodpecker Authors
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

package kubernetes

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/kinbiko/jsonassert"
	"github.com/stretchr/testify/assert"
	kube_core_v1 "k8s.io/api/core/v1"
	kube_meta_v1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"go.woodpecker-ci.org/woodpecker/v3/pipeline/backend/types"
)

const taskUUID = "11301"

func TestPodName(t *testing.T) {
	name, err := podName(&types.Step{UUID: "01he8bebctabr3kgk0qj36d2me-0"})
	assert.NoError(t, err)
	assert.Equal(t, "wp-01he8bebctabr3kgk0qj36d2me-0", name)

	name, err = podName(&types.Step{UUID: "01he8bebctabr3kgk0qj36d2me\\0a"})
	assert.NoError(t, err)
	assert.Equal(t, "wp-01he8bebctabr3kgk0qj36d2me-0a", name)

	name, err = podName(&types.Step{UUID: "01he8bebctabr3kgk0qj36d2me-0-services-0..woodpecker-runtime.svc.cluster.local"})
	assert.NoError(t, err)
	assert.Equal(t, "wp-01he8bebctabr3kgk0qj36d2me-0-services-0.woodpecker-runtime.svc.cluster.local", name)
}

func TestStepToPodName(t *testing.T) {
	name, err := stepToPodName(&types.Step{UUID: "01he8bebctabr3kg", Name: "clone", Type: types.StepTypeClone})
	assert.NoError(t, err)
	assert.EqualValues(t, "wp-01he8bebctabr3kg", name)
	name, err = stepToPodName(&types.Step{UUID: "01he8bebctabr3kg", Name: "cache", Type: types.StepTypeCache})
	assert.NoError(t, err)
	assert.EqualValues(t, "wp-01he8bebctabr3kg", name)
	name, err = stepToPodName(&types.Step{UUID: "01he8bebctabr3kg", Name: "release", Type: types.StepTypePlugin})
	assert.NoError(t, err)
	assert.EqualValues(t, "wp-01he8bebctabr3kg", name)
	name, err = stepToPodName(&types.Step{UUID: "01he8bebctabr3kg", Name: "prepare-env", Type: types.StepTypeCommands})
	assert.NoError(t, err)
	assert.EqualValues(t, "wp-01he8bebctabr3kg", name)
	name, err = stepToPodName(&types.Step{UUID: "01he8bebctabr3kg", Name: "postgres", Type: types.StepTypeService, Ports: []types.Port{{Number: 5432}}})
	assert.NoError(t, err)
	assert.EqualValues(t, "wp-svc-01he8bebctabr3kg-postgres", name)
	// Service
	name, err = stepToPodName(&types.Step{UUID: "01he8bebctabr3kg", Name: "postgres", Detached: true, Type: types.StepTypeService, Ports: []types.Port{{Number: 5432}}})
	assert.NoError(t, err)
	assert.EqualValues(t, "wp-svc-01he8bebctabr3kg-postgres", name)
	// Detached long running container
	name, err = stepToPodName(&types.Step{UUID: "01he8bebctabr3kg", Name: "long running", Detached: true})
	assert.NoError(t, err)
	assert.EqualValues(t, "wp-01he8bebctabr3kg", name)
}

func TestPodMeta(t *testing.T) {
	meta, err := podMeta(&types.Step{
		Name:        "postgres",
		UUID:        "01he8bebctabr3kg",
		Type:        types.StepTypeService,
		Image:       "postgres:16",
		WorkingDir:  "/woodpecker/src",
		Environment: map[string]string{"CI": "woodpecker"},
		Ports:       []types.Port{{Number: 5432}},
	}, &config{
		Namespace: "woodpecker",
	}, BackendOptions{}, "wp-01he8bebctabr3kg-0", taskUUID)
	assert.NoError(t, err)
	assert.EqualValues(t, "wp-svc-01he8bebctabr3kg-postgres", meta.Labels[ServiceLabel])
	assert.EqualValues(t, taskUUID, meta.Labels[TaskUUIDLabel])

	// Service
	meta, err = podMeta(&types.Step{
		Name:        "postgres",
		UUID:        "01he8bebctabr3kg",
		Detached:    true,
		Type:        types.StepTypeService,
		Image:       "postgres:16",
		WorkingDir:  "/woodpecker/src",
		Environment: map[string]string{"CI": "woodpecker"},
		Ports:       []types.Port{{Number: 5432}},
	}, &config{
		Namespace: "woodpecker",
	}, BackendOptions{}, "wp-01he8bebctabr3kg-0", taskUUID)
	assert.NoError(t, err)
	assert.EqualValues(t, "wp-svc-01he8bebctabr3kg-postgres", meta.Labels[ServiceLabel])

	// Detached long running container
	meta, err = podMeta(&types.Step{
		Name:        "long running",
		UUID:        "01he8bebctabr3kg",
		Detached:    true,
		Image:       "postgres:16",
		WorkingDir:  "/woodpecker/src",
		Environment: map[string]string{"CI": "woodpecker"},
	}, &config{
		Namespace: "woodpecker",
	}, BackendOptions{}, "wp-01he8bebctabr3kg-0", taskUUID)
	assert.NoError(t, err)
	assert.EqualValues(t, "", meta.Labels[ServiceLabel])
}

// TestStepNameAsLabel verifies that step names are correctly converted to valid
// Kubernetes label values via toLabelValue (replaces the old stepLabel wrapper).
func TestStepNameAsLabel(t *testing.T) {
	tests := []struct {
		name     string
		stepName string
		want     string
	}{
		{
			name:     "spaces converted to dashes and lowercased",
			stepName: "Build image",
			want:     "build-image",
		},
		{
			name:     "leading dot stripped",
			stepName: ".build.image",
			want:     "build.image",
		},
		{
			name:     "simple lowercase name unchanged",
			stepName: "test",
			want:     "test",
		},
		{
			name:     "underscores preserved",
			stepName: "run_tests",
			want:     "run_tests",
		},
		{
			name:     "mixed special characters",
			stepName: "Deploy (production)",
			want:     "deploy-production",
		},
		{
			name:     "consecutive spaces single dash",
			stepName: "step   name",
			want:     "step-name",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := toLabelValue(tt.stepName)
			assert.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

// TestStepNameAsLabelInPod verifies that step labels in a pod use toLabelValue
// and produce valid values that Kubernetes accepts.
func TestStepNameAsLabelInPod(t *testing.T) {
	step := &types.Step{
		Name:        "Build & Deploy (staging)",
		Image:       "alpine:latest",
		UUID:        "01he8bebctabr3kgk0qj36d2me-1",
		WorkingDir:  "/woodpecker/src",
		Environment: make(map[string]string),
	}
	meta, err := podMeta(step, &config{Namespace: "woodpecker"}, BackendOptions{}, "wp-01he8bebctabr3kgk0qj36d2me-1", taskUUID)
	assert.NoError(t, err)
	assert.Equal(t, "build-deploy-staging", meta.Labels[StepLabel])
	assert.Equal(t, "build-deploy-staging", meta.Labels[StepLabelLegacy])
}

// TestStepNameAsLabelLongName verifies that long step names are truncated
// to 63 characters (Kubernetes label value limit).
func TestStepNameAsLabelLongName(t *testing.T) {
	longName := strings.Repeat("a", 100)
	got, err := toLabelValue(longName)
	assert.NoError(t, err)
	assert.LessOrEqual(t, len(got), 63)
}

func TestPodHostnameSanitized(t *testing.T) {
	pod, err := mkPod(&types.Step{
		Name:        "Update repos",
		Image:       "alpine:latest",
		UUID:        "01he8bebctabr3kgk0qj36d2me-1",
		WorkingDir:  "/woodpecker/src",
		Environment: make(map[string]string),
	}, &config{Namespace: "woodpecker"}, "wp-01he8bebctabr3kgk0qj36d2me-1", "linux/amd64", BackendOptions{}, taskUUID)
	assert.NoError(t, err)
	assert.Equal(t, "update-repos", pod.Spec.Hostname)
}

func TestPodClusterDomain(t *testing.T) {
	step := &types.Step{
		Name:  "build",
		Image: "alpine:latest",
		UUID:  "01he8bebctabr3kgk0qj36d2me-0",
	}

	pod, err := mkPod(step, &config{
		Namespace:     "woodpecker",
		ClusterDomain: "k8s.example.com",
	}, "wp-01he8bebctabr3kgk0qj36d2me-0", "linux/amd64", BackendOptions{}, taskUUID)
	assert.NoError(t, err)
	assert.Equal(t, []string{"wp-hsvc-11301.woodpecker.svc.k8s.example.com"}, pod.Spec.DNSConfig.Searches)

	// an unset cluster domain falls back to the Kubernetes default
	pod, err = mkPod(step, &config{Namespace: "woodpecker"}, "wp-01he8bebctabr3kgk0qj36d2me-0", "linux/amd64", BackendOptions{}, taskUUID)
	assert.NoError(t, err)
	assert.Equal(t, []string{"wp-hsvc-11301.woodpecker.svc.cluster.local"}, pod.Spec.DNSConfig.Searches)
}

func TestTinyPod(t *testing.T) {
	const expected = `
	{
		"metadata": {
			"name": "wp-01he8bebctabr3kgk0qj36d2me-0",
			"namespace": "woodpecker",
			"labels": {
				"step": "build-via-gradle",
				"woodpecker-ci.org/step": "build-via-gradle",
				"woodpecker-ci.org/task-uuid": "11301"
			}
		},
		"spec": {
			"volumes": [
				{
					"name": "workspace",
					"persistentVolumeClaim": {
						"claimName": "workspace"
					}
				}
			],
			"containers": [
				{
					"name": "wp-01he8bebctabr3kgk0qj36d2me-0",
					"image": "gradle:8.4.0-jdk21",
					"command": [
						"/bin/sh",
						"-c",
						"echo $CI_SCRIPT | base64 -d | /bin/sh -e"
					],
					"env": [
						"<<UNORDERED>>",
						{
							"name": "CI",
							"value": "woodpecker"
						},
						{
							"name": "SHELL",
							"value": "/bin/sh"
						},
						{
							"name": "CI_SCRIPT",
							"value": "CmlmIFsgLW4gIiRDSV9ORVRSQ19NQUNISU5FIiBdOyB0aGVuCmNhdCA8PEVPRiA+ICRIT01FLy5uZXRyYwptYWNoaW5lICRDSV9ORVRSQ19NQUNISU5FCmxvZ2luICRDSV9ORVRSQ19VU0VSTkFNRQpwYXNzd29yZCAkQ0lfTkVUUkNfUEFTU1dPUkQKRU9GCmNobW9kIDA2MDAgJEhPTUUvLm5ldHJjCmZpCnVuc2V0IENJX05FVFJDX1VTRVJOQU1FCnVuc2V0IENJX05FVFJDX1BBU1NXT1JECnVuc2V0IENJX1NDUklQVApta2RpciAtcCAiL3dvb2RwZWNrZXIvc3JjIgpjZCAiL3dvb2RwZWNrZXIvc3JjIgoKZWNobyAn4pa2ICAnJ2dyYWRsZSBidWlsZCcKZ3JhZGxlIGJ1aWxkCg=="
						}
					],
					"resources": {},
					"volumeMounts": [
						{
							"name": "workspace",
							"mountPath": "/woodpecker/src"
						}
					]
				}
			],
			"restartPolicy": "Never",
			"dnsConfig": {
				"searches": ["wp-hsvc-11301.woodpecker.svc.cluster.local"]
			},
			"subdomain": "wp-hsvc-11301",
			"hostname": "build-via-gradle"
		},
		"status": {}
	}`

	pod, err := mkPod(&types.Step{
		Name:        "build-via-gradle",
		Image:       "gradle:8.4.0-jdk21",
		UUID:        "01he8bebctabr3kgk0qj36d2me-0",
		WorkingDir:  "/woodpecker/src",
		Pull:        false,
		Privileged:  false,
		Commands:    []string{"gradle build"},
		Volumes:     []string{"workspace:/woodpecker/src"},
		Environment: map[string]string{"CI": "woodpecker"},
	}, &config{
		Namespace: "woodpecker",
	}, "wp-01he8bebctabr3kgk0qj36d2me-0", "linux/amd64", BackendOptions{}, taskUUID)
	assert.NoError(t, err)

	podJSON, err := json.Marshal(pod)
	assert.NoError(t, err)

	ja := jsonassert.New(t)
	ja.Assertf(string(podJSON), expected)
}

func TestServiceWorkspaceVolume(t *testing.T) {
	useWorkspaceVolume := true
	disableWorkspaceVolume := false
	step := &types.Step{
		Name:          "postgres",
		Image:         "postgres:16",
		UUID:          "01he8bebctabr3kgk0qj36d2me-0",
		Type:          types.StepTypeService,
		WorkingDir:    "/woodpecker/src",
		WorkspaceBase: "/woodpecker",
		Environment:   make(map[string]string),
		Volumes:       []string{"workspace:/woodpecker", "cache:/cache"},
	}

	pod, err := mkPod(step, &config{Namespace: "woodpecker"}, "wp-svc-postgres", "linux/amd64", BackendOptions{}, taskUUID)
	assert.NoError(t, err)
	assert.Len(t, pod.Spec.Volumes, 2)
	assert.Equal(t, "workspace", pod.Spec.Volumes[0].Name)
	assert.Equal(t, "/woodpecker", pod.Spec.Containers[0].VolumeMounts[0].MountPath)
	assert.Equal(t, "cache", pod.Spec.Volumes[1].Name)
	assert.Equal(t, "/cache", pod.Spec.Containers[0].VolumeMounts[1].MountPath)

	pod, err = mkPod(step, &config{Namespace: "woodpecker"}, "wp-svc-postgres", "linux/amd64", BackendOptions{WorkspaceVolume: &disableWorkspaceVolume}, taskUUID)
	assert.NoError(t, err)
	assert.Len(t, pod.Spec.Volumes, 1)
	assert.Equal(t, "cache", pod.Spec.Volumes[0].Name)
	assert.Len(t, pod.Spec.Containers[0].VolumeMounts, 1)
	assert.Equal(t, "/cache", pod.Spec.Containers[0].VolumeMounts[0].MountPath)

	pod, err = mkPod(step, &config{Namespace: "woodpecker"}, "wp-svc-postgres", "linux/amd64", BackendOptions{WorkspaceVolume: &useWorkspaceVolume}, taskUUID)
	assert.NoError(t, err)
	assert.Len(t, pod.Spec.Volumes, 2)
	assert.Equal(t, "workspace", pod.Spec.Volumes[0].Name)
	assert.Equal(t, "/woodpecker", pod.Spec.Containers[0].VolumeMounts[0].MountPath)
	assert.Equal(t, "cache", pod.Spec.Volumes[1].Name)
	assert.Equal(t, "/cache", pod.Spec.Containers[0].VolumeMounts[1].MountPath)
}

func TestFullPod(t *testing.T) {
	const expected = `
	{
		"metadata": {
			"name": "wp-01he8bebctabr3kgk0qj36d2me-0",
			"namespace": "woodpecker",
			"labels": {
				"app": "test",
				"part-of": "woodpecker-ci",
				"step": "go-test",
				"woodpecker-ci.org/step": "go-test",
				"woodpecker-ci.org/task-uuid": "11301"
			},
			"annotations": {
				"apps.kubernetes.io/pod-index": "0",
				"kubernetes.io/limit-ranger": "LimitRanger plugin set: cpu, memory request and limit for container"
			}
		},
		"spec": {
			"volumes": [
				{
					"name": "woodpecker-cache",
					"persistentVolumeClaim": {
						"claimName": "woodpecker-cache"
					}
				}
			],
			"containers": [
				{
					"name": "wp-01he8bebctabr3kgk0qj36d2me-0",
					"image": "meltwater/drone-cache",
					"command": [
						"/bin/sh",
						"-c"
					],
					"ports": [
						{
							"containerPort": 1234
						},
						{
							"containerPort": 2345,
							"protocol": "TCP"
						},
						{
							"containerPort": 3456,
							"protocol": "UDP"
						}
					],
					"env": [
						"<<UNORDERED>>",
						{
							"name": "CGO",
							"value": "0"
						},
						{
							"name": "CI_SCRIPT",
							"value": "CmlmIFsgLW4gIiRDSV9ORVRSQ19NQUNISU5FIiBdOyB0aGVuCmNhdCA8PEVPRiA+ICRIT01FLy5uZXRyYwptYWNoaW5lICRDSV9ORVRSQ19NQUNISU5FCmxvZ2luICRDSV9ORVRSQ19VU0VSTkFNRQpwYXNzd29yZCAkQ0lfTkVUUkNfUEFTU1dPUkQKRU9GCmNobW9kIDA2MDAgJEhPTUUvLm5ldHJjCmZpCnVuc2V0IENJX05FVFJDX1VTRVJOQU1FCnVuc2V0IENJX05FVFJDX1BBU1NXT1JECnVuc2V0IENJX1NDUklQVApta2RpciAtcCAiL3dvb2RwZWNrZXIvc3JjIgpjZCAiL3dvb2RwZWNrZXIvc3JjIgoKZWNobyAn4pa2ICAnJ2dvIGdldCcKZ28gZ2V0CgplY2hvICfilrYgICcnZ28gdGVzdCcKZ28gdGVzdAo="
						},
						{
							"name": "SHELL",
							"value": "/bin/sh"
						}
					],
					"resources": {
						"limits": {
							"cpu": "2",
							"memory": "256Mi"
						},
						"requests": {
							"cpu": "1",
							"memory": "128Mi"
						}
					},
					"volumeMounts": [
						{
							"name": "woodpecker-cache",
							"mountPath": "/woodpecker/src/cache"
						}
					],
					"imagePullPolicy": "Always",
					"securityContext": {
						"privileged": true,
						"allowPrivilegeEscalation": false,
						"capabilities": {
							"drop": ["ALL"]
						}
					}
				}
			],
			"restartPolicy": "Never",
			"nodeSelector": {
				"storage": "ssd",
				"topology.kubernetes.io/region": "eu-central-1"
			},
			"runtimeClassName": "runc",
			"serviceAccountName": "wp-svc-acc",
			"securityContext": {
				"runAsUser": 101,
				"runAsGroup": 101,
				"runAsNonRoot": true,
				"fsGroup": 101,
				"fsGroupChangePolicy": "OnRootMismatch",
				"appArmorProfile": {
					"type": "Localhost",
					"localhostProfile": "k8s-apparmor-example-deny-write"
				},
				"seccompProfile": {
					"type": "Localhost",
					"localhostProfile": "profiles/audit.json"
				}
			},
			"imagePullSecrets": [
				{
					"name": "regcred"
				},
				{
					"name": "another-pull-secret"
				},
				{
					"name": "wp-01he8bebctabr3kgk0qj36d2me-0"
				}
			],
			"tolerations": [
				{
					"key": "net-port",
					"value": "100Mbit",
					"effect": "NoSchedule"
				}
			],
			"hostAliases": [
				{
					"ip": "1.1.1.1",
					"hostnames": [
						"cloudflare"
					]
				},
				{
					"ip": "2606:4700:4700::64",
					"hostnames": [
						"cf.v6"
					]
				}
			],
			"dnsConfig": {
				"searches": ["wp-hsvc-11301.woodpecker.svc.cluster.local"]},
			"subdomain": "wp-hsvc-11301",
			"hostname": "go-test"
		},
		"status": {}
	}`

	runtimeClass := "runc"
	hostAliases := []types.HostAlias{
		{Name: "cloudflare", IP: "1.1.1.1"},
		{Name: "cf.v6", IP: "2606:4700:4700::64"},
	}
	ports := []types.Port{
		{Number: 1234},
		{Number: 2345, Protocol: "tcp"},
		{Number: 3456, Protocol: "udp"},
	}
	fsGroupChangePolicy := kube_core_v1.PodFSGroupChangePolicy("OnRootMismatch")
	secCtx := SecurityContext{
		Privileged:               newBool(true),
		RunAsNonRoot:             newBool(true),
		RunAsUser:                newInt64(101),
		RunAsGroup:               newInt64(101),
		FSGroup:                  newInt64(101),
		FsGroupChangePolicy:      &fsGroupChangePolicy,
		AllowPrivilegeEscalation: newBool(false),
		Capabilities: &Capabilities{
			Drop: []string{"ALL"},
		},
		SeccompProfile: &SecProfile{
			Type:             "Localhost",
			LocalhostProfile: "profiles/audit.json",
		},
		ApparmorProfile: &SecProfile{
			Type:             "Localhost",
			LocalhostProfile: "k8s-apparmor-example-deny-write",
		},
	}
	pod, err := mkPod(&types.Step{
		UUID:        "01he8bebctabr3kgk0qj36d2me-0",
		Name:        "go-test",
		Image:       "meltwater/drone-cache",
		WorkingDir:  "/woodpecker/src",
		Pull:        true,
		Privileged:  true,
		Commands:    []string{"go get", "go test"},
		Entrypoint:  []string{"/bin/sh", "-c"},
		Volumes:     []string{"woodpecker-cache:/woodpecker/src/cache"},
		Environment: map[string]string{"CGO": "0"},
		ExtraHosts:  hostAliases,
		Ports:       ports,
		AuthConfig: types.Auth{
			Username: "foo",
			Password: "bar",
		},
	}, &config{
		Namespace:                       "woodpecker",
		ImagePullSecretNames:            []string{"regcred", "another-pull-secret"},
		PodLabels:                       map[string]string{"app": "test"},
		PodLabelsAllowFromStep:          true,
		PodAnnotations:                  map[string]string{"apps.kubernetes.io/pod-index": "0"},
		PodAnnotationsAllowFromStep:     true,
		PodTolerationsAllowFromStep:     true,
		PodNodeSelector:                 map[string]string{"topology.kubernetes.io/region": "eu-central-1"},
		PodNodeSelectorAllowFromStep:    true,
		SecurityContext:                 SecurityContextConfig{RunAsNonRoot: false},
		ServiceAccountNameAllowFromStep: true,
		RuntimeClassAllowFromStep:       true,
	},
		"wp-01he8bebctabr3kgk0qj36d2me-0",
		"linux/amd64",
		BackendOptions{
			Labels:             map[string]string{"part-of": "woodpecker-ci"},
			Annotations:        map[string]string{"kubernetes.io/limit-ranger": "LimitRanger plugin set: cpu, memory request and limit for container"},
			NodeSelector:       map[string]string{"storage": "ssd"},
			RuntimeClassName:   &runtimeClass,
			ServiceAccountName: "wp-svc-acc",
			Tolerations:        []Toleration{{Key: "net-port", Value: "100Mbit", Effect: TaintEffectNoSchedule}},
			Resources: Resources{
				Requests: map[string]string{"memory": "128Mi", "cpu": "1000m"},
				Limits:   map[string]string{"memory": "256Mi", "cpu": "2"},
			},
			SecurityContext: &secCtx,
		}, taskUUID)
	assert.NoError(t, err)

	podJSON, err := json.Marshal(pod)
	assert.NoError(t, err)

	ja := jsonassert.New(t)
	ja.Assertf(string(podJSON), expected)
}

func TestPodPrivilege(t *testing.T) {
	createTestPod := func(stepPrivileged, globalRunAsRoot bool, secCtx SecurityContext, hostUsersAndOverrideNonRoot ...bool) (*kube_core_v1.Pod, error) {
		opts := BackendOptions{
			SecurityContext: &secCtx,
		}
		secCtxCfg := SecurityContextConfig{RunAsNonRoot: globalRunAsRoot}
		if len(hostUsersAndOverrideNonRoot) > 0 {
			opts.HostUsers = newBool(hostUsersAndOverrideNonRoot[0])
		}
		if len(hostUsersAndOverrideNonRoot) > 1 {
			secCtxCfg.OverrideNonRootInUserNamespaces = hostUsersAndOverrideNonRoot[1]
		}
		return mkPod(&types.Step{
			Name:       "go-test",
			Image:      "golang:1.16",
			UUID:       "01he8bebctabr3kgk0qj36d2me-0",
			Privileged: stepPrivileged,
		}, &config{
			Namespace:       "woodpecker",
			SecurityContext: secCtxCfg,
		}, "wp-01he8bebctabr3kgk0qj36d2me-0", "linux/amd64", opts, "11301")
	}

	// securty context is requesting user and group 101 (non-root)
	secCtx := SecurityContext{
		RunAsUser:  newInt64(101),
		RunAsGroup: newInt64(101),
		FSGroup:    newInt64(101),
	}
	pod, err := createTestPod(false, false, secCtx)
	assert.NoError(t, err)
	assert.Equal(t, int64(101), *pod.Spec.SecurityContext.RunAsUser)
	assert.Equal(t, int64(101), *pod.Spec.SecurityContext.RunAsGroup)
	assert.Equal(t, int64(101), *pod.Spec.SecurityContext.FSGroup)

	// securty context is requesting root, but step is not privileged
	secCtx = SecurityContext{
		RunAsUser:  newInt64(0),
		RunAsGroup: newInt64(0),
		FSGroup:    newInt64(0),
	}
	pod, err = createTestPod(false, false, secCtx)
	assert.NoError(t, err)
	assert.Equal(t, &kube_core_v1.PodSecurityContext{
		SELinuxOptions:           (*kube_core_v1.SELinuxOptions)(nil),
		WindowsOptions:           (*kube_core_v1.WindowsSecurityContextOptions)(nil),
		RunAsUser:                (*int64)(nil),
		RunAsGroup:               (*int64)(nil),
		RunAsNonRoot:             (*bool)(nil),
		SupplementalGroups:       []int64(nil),
		SupplementalGroupsPolicy: (*kube_core_v1.SupplementalGroupsPolicy)(nil),
		FSGroup:                  newInt64(0),
		Sysctls:                  []kube_core_v1.Sysctl(nil),
		FSGroupChangePolicy:      (*kube_core_v1.PodFSGroupChangePolicy)(nil),
		SeccompProfile:           (*kube_core_v1.SeccompProfile)(nil),
		AppArmorProfile:          (*kube_core_v1.AppArmorProfile)(nil),
	}, pod.Spec.SecurityContext)
	assert.Nil(t, pod.Spec.Containers[0].SecurityContext)

	// securty context is requesting root with hostUsers=false (user namespaces): allowed
	secCtx = SecurityContext{
		RunAsUser:  newInt64(0),
		RunAsGroup: newInt64(0),
		FSGroup:    newInt64(0),
	}
	pod, err = createTestPod(false, false, secCtx, false)
	assert.NoError(t, err)
	assert.Equal(t, int64(0), *pod.Spec.SecurityContext.RunAsUser)
	assert.Equal(t, int64(0), *pod.Spec.SecurityContext.RunAsGroup)
	assert.Equal(t, int64(0), *pod.Spec.SecurityContext.FSGroup)
	assert.False(t, *pod.Spec.HostUsers)

	// securty context is requesting root with hostUsers=true: still blocked
	secCtx = SecurityContext{
		RunAsUser:  newInt64(0),
		RunAsGroup: newInt64(0),
		FSGroup:    newInt64(0),
	}
	pod, err = createTestPod(false, false, secCtx, true)
	assert.NoError(t, err)
	assert.Nil(t, pod.Spec.SecurityContext.RunAsUser)
	assert.Nil(t, pod.Spec.SecurityContext.RunAsGroup)

	// step is not privileged, but security context is requesting privileged
	secCtx = SecurityContext{
		Privileged: newBool(true),
	}
	pod, err = createTestPod(false, false, secCtx)
	assert.NoError(t, err)
	assert.Nil(t, pod.Spec.SecurityContext)
	assert.Equal(t, (*kube_core_v1.PodSecurityContext)(nil), pod.Spec.SecurityContext)

	// step is privileged and security context is requesting privileged
	secCtx = SecurityContext{
		Privileged: newBool(true),
	}
	pod, err = createTestPod(true, false, secCtx)
	assert.NoError(t, err)
	assert.True(t, *pod.Spec.Containers[0].SecurityContext.Privileged)

	// step is privileged and no security context is provided
	secCtx = SecurityContext{}
	pod, err = createTestPod(true, false, secCtx)
	assert.NoError(t, err)
	assert.True(t, *pod.Spec.Containers[0].SecurityContext.Privileged)

	// global runAsNonRoot is true and override is requested value by security context
	secCtx = SecurityContext{
		RunAsNonRoot: newBool(false),
	}
	pod, err = createTestPod(false, true, secCtx)
	assert.NoError(t, err)
	assert.True(t, *pod.Spec.SecurityContext.RunAsNonRoot)

	// global runAsNonRoot is true and override is requested value by security context
	// hostUsers=false and overrideNonRootInUserNamespaces=true: applied
	secCtx = SecurityContext{
		RunAsNonRoot: newBool(false),
	}
	pod, err = createTestPod(false, true, secCtx, false, true)
	assert.NoError(t, err)
	assert.False(t, *pod.Spec.SecurityContext.RunAsNonRoot)

	// global runAsNonRoot is true and override is requested value by security context
	// and hostUsers=false: ignored
	secCtx = SecurityContext{
		RunAsNonRoot: newBool(false),
	}
	pod, err = createTestPod(false, true, secCtx, false)
	assert.NoError(t, err)
	assert.True(t, *pod.Spec.SecurityContext.RunAsNonRoot)

	// global runAsNonRoot is true and override is requested value by security context
	// and hostUsers=true: ignored
	secCtx = SecurityContext{
		RunAsNonRoot: newBool(false),
	}
	pod, err = createTestPod(false, true, secCtx, true)
	assert.NoError(t, err)
	assert.True(t, *pod.Spec.SecurityContext.RunAsNonRoot)

	// non-privileged step with allowPrivilegeEscalation=false: applied
	secCtx = SecurityContext{
		AllowPrivilegeEscalation: newBool(false),
	}
	pod, err = createTestPod(false, false, secCtx)
	assert.NoError(t, err)
	assert.NotNil(t, pod.Spec.Containers[0].SecurityContext)
	assert.False(t, *pod.Spec.Containers[0].SecurityContext.AllowPrivilegeEscalation)
	assert.Nil(t, pod.Spec.Containers[0].SecurityContext.Privileged)

	// non-privileged step with allowPrivilegeEscalation=true: ignored
	secCtx = SecurityContext{
		AllowPrivilegeEscalation: newBool(true),
	}
	pod, err = createTestPod(false, false, secCtx)
	assert.NoError(t, err)
	assert.Nil(t, pod.Spec.Containers[0].SecurityContext)

	// privileged step with allowPrivilegeEscalation=true: ignored
	secCtx = SecurityContext{
		AllowPrivilegeEscalation: newBool(true),
	}
	pod, err = createTestPod(true, false, secCtx)
	assert.NoError(t, err)
	assert.Nil(t, pod.Spec.Containers[0].SecurityContext.AllowPrivilegeEscalation)

	// non-privileged step with capabilities drop: applied
	secCtx = SecurityContext{
		Capabilities: &Capabilities{Drop: []string{"ALL"}},
	}
	pod, err = createTestPod(false, false, secCtx)
	assert.NoError(t, err)
	assert.NotNil(t, pod.Spec.Containers[0].SecurityContext)
	assert.Equal(t, []kube_core_v1.Capability{"ALL"}, pod.Spec.Containers[0].SecurityContext.Capabilities.Drop)
	assert.Nil(t, pod.Spec.Containers[0].SecurityContext.Capabilities.Add)
	assert.Nil(t, pod.Spec.Containers[0].SecurityContext.Privileged)

	// non-privileged step with drop capabilities and allowPrivilegeEscalation=false: both applied
	secCtx = SecurityContext{
		AllowPrivilegeEscalation: newBool(false),
		Capabilities:             &Capabilities{Drop: []string{"ALL"}},
	}
	pod, err = createTestPod(false, false, secCtx)
	assert.NoError(t, err)
	assert.NotNil(t, pod.Spec.Containers[0].SecurityContext)
	assert.Nil(t, pod.Spec.Containers[0].SecurityContext.Privileged)
	assert.False(t, *pod.Spec.Containers[0].SecurityContext.AllowPrivilegeEscalation)
	assert.Equal(t, []kube_core_v1.Capability{"ALL"}, pod.Spec.Containers[0].SecurityContext.Capabilities.Drop)
}

func TestScratchPod(t *testing.T) {
	const expected = `
	{
		"metadata": {
			"name": "wp-01he8bebctabr3kgk0qj36d2me-0",
			"namespace": "woodpecker",
			"labels": {
				"step": "curl-google",
				"woodpecker-ci.org/step": "curl-google",
				"woodpecker-ci.org/task-uuid": "11301"
			}
		},
		"spec": {
			"containers": [
				{
					"name": "wp-01he8bebctabr3kgk0qj36d2me-0",
					"image": "quay.io/curl/curl",
					"command": [
						"/usr/bin/curl",
						"-v",
						"google.com"
					],
					"resources": {}
				}
			],
			"restartPolicy": "Never",
			"dnsConfig": {
				"searches": ["wp-hsvc-11301.woodpecker.svc.cluster.local"]
			},
			"subdomain": "wp-hsvc-11301",
			"hostname": "curl-google"
		},
		"status": {}
	}`

	pod, err := mkPod(&types.Step{
		Name:       "curl-google",
		Image:      "quay.io/curl/curl",
		UUID:       "01he8bebctabr3kgk0qj36d2me-0",
		Entrypoint: []string{"/usr/bin/curl", "-v", "google.com"},
	}, &config{
		Namespace: "woodpecker",
	}, "wp-01he8bebctabr3kgk0qj36d2me-0", "linux/amd64", BackendOptions{}, taskUUID)
	assert.NoError(t, err)

	podJSON, err := json.Marshal(pod)
	assert.NoError(t, err)

	ja := jsonassert.New(t)
	ja.Assertf(string(podJSON), expected)
}

func TestSecrets(t *testing.T) {
	const expected = `
	{
		"metadata": {
			"name": "wp-3kgk0qj36d2me01he8bebctabr-0",
			"namespace": "woodpecker",
			"labels": {
				"step": "test-secrets",
				"woodpecker-ci.org/step": "test-secrets",
				"woodpecker-ci.org/task-uuid": "11301"
			}
		},
		"spec": {
			"volumes": [
				{
					"name": "workspace",
					"persistentVolumeClaim": {
						"claimName": "workspace"
					}
				},
				{
					"name": "reg-cred",
					"secret": {
						"secretName": "reg-cred"
					}
				}
			],
			"containers": [
				{
					"name": "wp-3kgk0qj36d2me01he8bebctabr-0",
					"image": "alpine",
					"envFrom": [
						{
							"secretRef": {
								"name": "ghcr-push-secret"
							}
						}
					],
					"env": [
						{
							"name": "CGO",
							"value": "0"
						},
						{
							"name": "AWS_ACCESS_KEY_ID",
							"valueFrom": {
								"secretKeyRef": {
									"name": "aws-ecr",
									"key": "AWS_ACCESS_KEY_ID"
								}
							}
						},
						{
							"name": "AWS_SECRET_ACCESS_KEY",
							"valueFrom": {
								"secretKeyRef": {
									"name": "aws-ecr",
									"key": "access-key"
								}
							}
						}
					],
					"resources": {},
					"volumeMounts": [
						{
							"name": "workspace",
							"mountPath": "/woodpecker/src"
						},
						{
							"name": "reg-cred",
							"mountPath": "~/.docker/config.json",
							"subPath": ".dockerconfigjson",
							"readOnly": true
						}
					]
				}
			],
			"restartPolicy": "Never",
			"dnsConfig": {
				"searches": ["wp-hsvc-11301.woodpecker.svc.cluster.local"]
			},
			"subdomain": "wp-hsvc-11301",
			"hostname": "test-secrets"
		},
		"status": {}
	}`

	pod, err := mkPod(&types.Step{
		Name:        "test-secrets",
		Image:       "alpine",
		UUID:        "01he8bebctabr3kgk0qj36d2me-0",
		Environment: map[string]string{"CGO": "0"},
		Volumes:     []string{"workspace:/woodpecker/src"},
	}, &config{
		Namespace:                  "woodpecker",
		NativeSecretsAllowFromStep: true,
	}, "wp-3kgk0qj36d2me01he8bebctabr-0", "linux/amd64", BackendOptions{
		Secrets: []SecretRef{
			{
				Name: "ghcr-push-secret",
			},
			{
				Name: "aws-ecr",
				Key:  "AWS_ACCESS_KEY_ID",
			},
			{
				Name:   "aws-ecr",
				Key:    "access-key",
				Target: SecretTarget{Env: "AWS_SECRET_ACCESS_KEY"},
			},
			{
				Name:   "reg-cred",
				Key:    ".dockerconfigjson",
				Target: SecretTarget{File: "~/.docker/config.json"},
			},
		},
	}, taskUUID)
	assert.NoError(t, err)

	podJSON, err := json.Marshal(pod)
	assert.NoError(t, err)

	ja := jsonassert.New(t)
	ja.Assertf(string(podJSON), expected)
}

func TestPodTolerations(t *testing.T) {
	const expected = `
	{
		"metadata": {
			"name": "wp-01he8bebctabr3kgk0qj36d2me-0",
			"namespace": "woodpecker",
			"labels": {
				"step": "toleration-test",
				"woodpecker-ci.org/step": "toleration-test",
				"woodpecker-ci.org/task-uuid": "11301"
			}
		},
		"spec": {
			"containers": [
				{
					"name": "wp-01he8bebctabr3kgk0qj36d2me-0",
					"image": "alpine",
					"resources": {}
				}
			],
			"restartPolicy": "Never",
			"tolerations": [
				{
					"key": "foo",
					"value": "bar",
					"effect": "NoSchedule"
				},
				{
					"key": "baz",
					"value": "qux",
					"effect": "NoExecute"
				}
			],
			"dnsConfig": {
				"searches": ["wp-hsvc-11301.woodpecker.svc.cluster.local"]
			},
			"subdomain": "wp-hsvc-11301",
			"hostname": "toleration-test"
		},
		"status": {}
	}`

	globalTolerations := []Toleration{
		{Key: "foo", Value: "bar", Effect: TaintEffectNoSchedule},
		{Key: "baz", Value: "qux", Effect: TaintEffectNoExecute},
	}

	pod, err := mkPod(&types.Step{
		Name:  "toleration-test",
		Image: "alpine",
		UUID:  "01he8bebctabr3kgk0qj36d2me-0",
	}, &config{
		Namespace:                   "woodpecker",
		PodTolerations:              globalTolerations,
		PodTolerationsAllowFromStep: false,
	}, "wp-01he8bebctabr3kgk0qj36d2me-0", "linux/amd64", BackendOptions{}, taskUUID)
	assert.NoError(t, err)

	podJSON, err := json.Marshal(pod)
	assert.NoError(t, err)

	ja := jsonassert.New(t)
	ja.Assertf(string(podJSON), expected)
}

func TestPodTolerationsAllowFromStep(t *testing.T) {
	const expectedDisallow = `
	{
		"metadata": {
			"name": "wp-01he8bebctabr3kgk0qj36d2me-0",
			"namespace": "woodpecker",
			"labels": {
				"step": "toleration-test",
				"woodpecker-ci.org/step": "toleration-test",
				"woodpecker-ci.org/task-uuid": "11301"
			}
		},
		"spec": {
			"containers": [
				{
					"name": "wp-01he8bebctabr3kgk0qj36d2me-0",
					"image": "alpine",
					"resources": {}
				}
			],
			"restartPolicy": "Never",
			"dnsConfig": {
				"searches": ["wp-hsvc-11301.woodpecker.svc.cluster.local"]
			},
			"subdomain": "wp-hsvc-11301",
			"hostname": "toleration-test"
		},
		"status": {}
	}`
	const expectedAllow = `
	{
		"metadata": {
			"name": "wp-01he8bebctabr3kgk0qj36d2me-0",
			"namespace": "woodpecker",
			"labels": {
				"step": "toleration-test",
				"woodpecker-ci.org/step": "toleration-test",
				"woodpecker-ci.org/task-uuid": "11301"
			}
		},
		"spec": {
			"containers": [
				{
					"name": "wp-01he8bebctabr3kgk0qj36d2me-0",
					"image": "alpine",
					"resources": {}
				}
			],
			"restartPolicy": "Never",
			"tolerations": [
				{
					"key": "custom",
					"value": "value",
					"effect": "NoSchedule"
				}
			],
			"dnsConfig": {
				"searches": ["wp-hsvc-11301.woodpecker.svc.cluster.local"]
			},
			"subdomain": "wp-hsvc-11301",
			"hostname": "toleration-test"
		},
		"status": {}
	}`

	stepTolerations := []Toleration{
		{Key: "custom", Value: "value", Effect: TaintEffectNoSchedule},
	}

	step := &types.Step{
		Name:  "toleration-test",
		Image: "alpine",
		UUID:  "01he8bebctabr3kgk0qj36d2me-0",
	}

	pod, err := mkPod(step, &config{
		Namespace:                   "woodpecker",
		PodTolerationsAllowFromStep: false,
	}, "wp-01he8bebctabr3kgk0qj36d2me-0", "linux/amd64", BackendOptions{
		Tolerations: stepTolerations,
	}, taskUUID)
	assert.NoError(t, err)

	podJSON, err := json.Marshal(pod)
	assert.NoError(t, err)

	ja := jsonassert.New(t)
	ja.Assertf(string(podJSON), expectedDisallow)

	pod, err = mkPod(step, &config{
		Namespace:                   "woodpecker",
		PodTolerationsAllowFromStep: true,
	}, "wp-01he8bebctabr3kgk0qj36d2me-0", "linux/amd64", BackendOptions{
		Tolerations: stepTolerations,
	}, taskUUID)
	assert.NoError(t, err)

	podJSON, err = json.Marshal(pod)
	assert.NoError(t, err)

	ja = jsonassert.New(t)
	ja.Assertf(string(podJSON), expectedAllow)
}

func TestServiceAccountNameAllowFromStep(t *testing.T) {
	step := &types.Step{
		Name:  "sa-test",
		Image: "alpine",
		UUID:  "01he8bebctabr3kgk0qj36d2me-0",
	}

	// When disabled (default), a step-provided service account name must be ignored.
	pod, err := mkPod(step, &config{
		Namespace: "woodpecker",
	}, "wp-01he8bebctabr3kgk0qj36d2me-0", "linux/amd64", BackendOptions{
		ServiceAccountName: "privileged-sa",
	}, taskUUID)
	assert.NoError(t, err)
	assert.Empty(t, pod.Spec.ServiceAccountName)

	// When explicitly enabled by the admin, the step value is honored.
	pod, err = mkPod(step, &config{
		Namespace:                       "woodpecker",
		ServiceAccountNameAllowFromStep: true,
	}, "wp-01he8bebctabr3kgk0qj36d2me-0", "linux/amd64", BackendOptions{
		ServiceAccountName: "privileged-sa",
	}, taskUUID)
	assert.NoError(t, err)
	assert.Equal(t, "privileged-sa", pod.Spec.ServiceAccountName)
}

func TestStepSecret(t *testing.T) {
	const expected = `{
		"metadata": {
			"name": "wp-01he8bebctabr3kgk0qj36d2me-0-step-secret",
			"namespace": "woodpecker"
		},
		"type": "Opaque",
		"stringData": {
			"VERY_SECRET": "secret_value"
		}
	}`

	secret, err := mkStepSecret(&types.Step{
		UUID:  "01he8bebctabr3kgk0qj36d2me-0",
		Name:  "go-test",
		Image: "meltwater/drone-cache",
		SecretMapping: map[string]string{
			"VERY_SECRET": "secret_value",
		},
	}, &config{
		Namespace: "woodpecker",
	})
	assert.NoError(t, err)

	secretJSON, err := json.Marshal(secret)
	assert.NoError(t, err)

	ja := jsonassert.New(t)
	ja.Assertf(string(secretJSON), expected)
}

func TestPodAffinity(t *testing.T) {
	const expected = `
	{
		"metadata": {
			"name": "wp-01he8bebctabr3kgk0qj36d2me-0",
			"namespace": "woodpecker",
			"labels": {
				"step": "affinity-test",
				"woodpecker-ci.org/step": "affinity-test",
				"woodpecker-ci.org/task-uuid": "11301"
			}
		},
		"spec": {
			"containers": [
				{
					"name": "wp-01he8bebctabr3kgk0qj36d2me-0",
					"image": "alpine",
					"resources": {}
				}
			],
			"restartPolicy": "Never",
			"affinity": {
				"podAffinity": {
					"requiredDuringSchedulingIgnoredDuringExecution": [
						{
							"labelSelector": {},
							"matchLabelKeys": ["woodpecker-ci.org/task-uuid"],
							"topologyKey": "kubernetes.io/hostname"
						}
					]
				}
			},
			"dnsConfig": {
				"searches": ["wp-hsvc-11301.woodpecker.svc.cluster.local"]
			},
			"subdomain": "wp-hsvc-11301",
			"hostname": "affinity-test"
		},
		"status": {}
	}`

	agentAffinity := &kube_core_v1.Affinity{
		PodAffinity: &kube_core_v1.PodAffinity{
			RequiredDuringSchedulingIgnoredDuringExecution: []kube_core_v1.PodAffinityTerm{
				{
					LabelSelector:  &kube_meta_v1.LabelSelector{},
					MatchLabelKeys: []string{"woodpecker-ci.org/task-uuid"},
					TopologyKey:    "kubernetes.io/hostname",
				},
			},
		},
	}

	pod, err := mkPod(&types.Step{
		Name:  "affinity-test",
		Image: "alpine",
		UUID:  "01he8bebctabr3kgk0qj36d2me-0",
	}, &config{
		Namespace:                "woodpecker",
		PodAffinity:              agentAffinity,
		PodAffinityAllowFromStep: false,
	}, "wp-01he8bebctabr3kgk0qj36d2me-0", "linux/amd64", BackendOptions{}, taskUUID)
	assert.NoError(t, err)

	podJSON, err := json.Marshal(pod)
	assert.NoError(t, err)

	ja := jsonassert.New(t)
	ja.Assertf(string(podJSON), expected)
}

func TestPodAffinityAllowFromStep(t *testing.T) {
	const expectedDisallow = `
	{
		"metadata": {
			"name": "wp-01he8bebctabr3kgk0qj36d2me-0",
			"namespace": "woodpecker",
			"labels": {
				"step": "affinity-test",
				"woodpecker-ci.org/step": "affinity-test",
				"woodpecker-ci.org/task-uuid": "11301"
			}
		},
		"spec": {
			"containers": [
				{
					"name": "wp-01he8bebctabr3kgk0qj36d2me-0",
					"image": "alpine",
					"resources": {}
				}
			],
			"restartPolicy": "Never",
			"dnsConfig": {
				"searches": ["wp-hsvc-11301.woodpecker.svc.cluster.local"]
			},
			"subdomain": "wp-hsvc-11301",
			"hostname": "affinity-test"
		},
		"status": {}
	}`
	const expectedAllow = `
	{
		"metadata": {
			"name": "wp-01he8bebctabr3kgk0qj36d2me-0",
			"namespace": "woodpecker",
			"labels": {
				"step": "affinity-test",
				"woodpecker-ci.org/step": "affinity-test",
				"woodpecker-ci.org/task-uuid": "11301"
			}
		},
		"spec": {
			"containers": [
				{
					"name": "wp-01he8bebctabr3kgk0qj36d2me-0",
					"image": "alpine",
					"resources": {}
				}
			],
			"restartPolicy": "Never",
			"affinity": {
				"podAntiAffinity": {
					"preferredDuringSchedulingIgnoredDuringExecution": [
						{
							"weight": 100,
							"podAffinityTerm": {
								"labelSelector": {
									"matchLabels": {
										"app": "woodpecker"
									}
								},
								"topologyKey": "kubernetes.io/hostname"
							}
						}
					]
				}
			},
			"dnsConfig": {
				"searches": ["wp-hsvc-11301.woodpecker.svc.cluster.local"]
			},
			"subdomain": "wp-hsvc-11301",
			"hostname": "affinity-test"
		},
		"status": {}
	}`

	stepAffinity := &kube_core_v1.Affinity{
		PodAntiAffinity: &kube_core_v1.PodAntiAffinity{
			PreferredDuringSchedulingIgnoredDuringExecution: []kube_core_v1.WeightedPodAffinityTerm{
				{
					Weight: 100,
					PodAffinityTerm: kube_core_v1.PodAffinityTerm{
						LabelSelector: &kube_meta_v1.LabelSelector{
							MatchLabels: map[string]string{
								"app": "woodpecker",
							},
						},
						TopologyKey: "kubernetes.io/hostname",
					},
				},
			},
		},
	}

	step := &types.Step{
		Name:  "affinity-test",
		Image: "alpine",
		UUID:  "01he8bebctabr3kgk0qj36d2me-0",
	}

	pod, err := mkPod(step, &config{
		Namespace:                "woodpecker",
		PodAffinity:              nil,
		PodAffinityAllowFromStep: false,
	}, "wp-01he8bebctabr3kgk0qj36d2me-0", "linux/amd64", BackendOptions{
		Affinity: stepAffinity,
	}, taskUUID)
	assert.NoError(t, err)

	podJSON, err := json.Marshal(pod)
	assert.NoError(t, err)

	ja := jsonassert.New(t)
	ja.Assertf(string(podJSON), expectedDisallow)

	pod, err = mkPod(step, &config{
		Namespace:                "woodpecker",
		PodAffinity:              nil,
		PodAffinityAllowFromStep: true,
	}, "wp-01he8bebctabr3kgk0qj36d2me-0", "linux/amd64", BackendOptions{
		Affinity: stepAffinity,
	}, taskUUID)
	assert.NoError(t, err)

	podJSON, err = json.Marshal(pod)
	assert.NoError(t, err)

	ja = jsonassert.New(t)
	ja.Assertf(string(podJSON), expectedAllow)
}

func TestPodAffinityStepOverridesAgent(t *testing.T) {
	const expected = `
	{
		"metadata": {
			"name": "wp-01he8bebctabr3kgk0qj36d2me-0",
			"namespace": "woodpecker",
			"labels": {
				"step": "affinity-test",
				"woodpecker-ci.org/step": "affinity-test",
				"woodpecker-ci.org/task-uuid": "11301"
			}
		},
		"spec": {
			"containers": [
				{
					"name": "wp-01he8bebctabr3kgk0qj36d2me-0",
					"image": "alpine",
					"resources": {}
				}
			],
			"restartPolicy": "Never",
			"affinity": {
				"nodeAffinity": {
					"requiredDuringSchedulingIgnoredDuringExecution": {
						"nodeSelectorTerms": [
							{
								"matchExpressions": [
									{
										"key": "disk-type",
										"operator": "In",
										"values": ["ssd"]
									}
								]
							}
						]
					}
				}
			},
			"dnsConfig": {
				"searches": ["wp-hsvc-11301.woodpecker.svc.cluster.local"]
			},
			"subdomain": "wp-hsvc-11301",
			"hostname": "affinity-test"
		},
		"status": {}
	}`

	agentAffinity := &kube_core_v1.Affinity{
		NodeAffinity: &kube_core_v1.NodeAffinity{
			RequiredDuringSchedulingIgnoredDuringExecution: &kube_core_v1.NodeSelector{
				NodeSelectorTerms: []kube_core_v1.NodeSelectorTerm{
					{
						MatchExpressions: []kube_core_v1.NodeSelectorRequirement{
							{
								Key:      "topology.kubernetes.io/zone",
								Operator: kube_core_v1.NodeSelectorOpIn,
								Values:   []string{"eu-central-1a"},
							},
						},
					},
				},
			},
		},
	}

	stepAffinity := &kube_core_v1.Affinity{
		NodeAffinity: &kube_core_v1.NodeAffinity{
			RequiredDuringSchedulingIgnoredDuringExecution: &kube_core_v1.NodeSelector{
				NodeSelectorTerms: []kube_core_v1.NodeSelectorTerm{
					{
						MatchExpressions: []kube_core_v1.NodeSelectorRequirement{
							{
								Key:      "disk-type",
								Operator: kube_core_v1.NodeSelectorOpIn,
								Values:   []string{"ssd"},
							},
						},
					},
				},
			},
		},
	}

	pod, err := mkPod(&types.Step{
		Name:  "affinity-test",
		Image: "alpine",
		UUID:  "01he8bebctabr3kgk0qj36d2me-0",
	}, &config{
		Namespace:                "woodpecker",
		PodAffinity:              agentAffinity,
		PodAffinityAllowFromStep: true,
	}, "wp-01he8bebctabr3kgk0qj36d2me-0", "linux/amd64", BackendOptions{
		Affinity: stepAffinity,
	}, taskUUID)
	assert.NoError(t, err)

	podJSON, err := json.Marshal(pod)
	assert.NoError(t, err)

	ja := jsonassert.New(t)
	ja.Assertf(string(podJSON), expected)
}

func TestHostUsers(t *testing.T) {
	createTestPod := func(hostUsers *bool) (*kube_core_v1.Pod, error) {
		return mkPod(&types.Step{
			Name:  "go-test",
			Image: "golang:1.16",
			UUID:  "01he8bebctabr3kgk0qj36d2me-0",
		}, &config{
			Namespace: "woodpecker",
		}, "wp-01he8bebctabr3kgk0qj36d2me-0", "linux/amd64", BackendOptions{
			HostUsers: hostUsers,
		}, "11301")
	}

	// hostUsers not set: nil (k8s defaults to true)
	pod, err := createTestPod(nil)
	assert.NoError(t, err)
	assert.Nil(t, pod.Spec.HostUsers)

	// hostUsers set to false: enables user namespace isolation
	pod, err = createTestPod(newBool(false))
	assert.NoError(t, err)
	assert.NotNil(t, pod.Spec.HostUsers)
	assert.False(t, *pod.Spec.HostUsers)

	// hostUsers set to true: explicitly use host user namespace
	pod, err = createTestPod(newBool(true))
	assert.NoError(t, err)
	assert.NotNil(t, pod.Spec.HostUsers)
	assert.True(t, *pod.Spec.HostUsers)
}

func TestUserNamespaces(t *testing.T) {
	createTestPod := func(enableUserNamespaces bool, hostUsers *bool) (*kube_core_v1.Pod, error) {
		return mkPod(&types.Step{
			Name:  "go-test",
			Image: "golang:1.16",
			UUID:  "01he8bebctabr3kgk0qj36d2me-0",
		}, &config{
			Namespace:            "woodpecker",
			EnableUserNamespaces: enableUserNamespaces,
		}, "wp-01he8bebctabr3kgk0qj36d2me-0", "linux/amd64", BackendOptions{
			HostUsers: hostUsers,
		}, "11301")
	}

	// default: option not enabled, hostUsers option not explicitly set: nil
	pod, err := createTestPod(false, nil)
	assert.NoError(t, err)
	assert.Nil(t, pod.Spec.HostUsers)

	// option enabled, hostUsers option not explicitly set: false
	pod, err = createTestPod(true, nil)
	assert.NoError(t, err)
	assert.NotNil(t, pod.Spec.HostUsers)
	assert.False(t, *pod.Spec.HostUsers)

	// option enabled, hostUsers option explicitly set to false: false
	pod, err = createTestPod(true, newBool(false))
	assert.NoError(t, err)
	assert.NotNil(t, pod.Spec.HostUsers)
	assert.False(t, *pod.Spec.HostUsers)

	// option enabled, hostUsers option explicitly set to true: true
	pod, err = createTestPod(true, newBool(true))
	assert.NoError(t, err)
	assert.NotNil(t, pod.Spec.HostUsers)
	assert.True(t, *pod.Spec.HostUsers)
}

func TestInitContainer(t *testing.T) {
	const expected = `
	{
		"name": "init-wp-01he8bebctabr3kgk0qj36d2me-0",
		"image": "busybox:stable-musl",
		"imagePullPolicy": "IfNotPresent",
		"args": [
			"mkdir",
			"-p",
			"/woodpecker/src/github.com/woodpecker-ci/woodpecker"
		],
		"resources": {
			"requests": {
				"cpu": "5m",
				"ephemeral-storage": "16Mi",
				"memory": "12Mi"
			},
			"limits": {
				"cpu": "100m",
				"ephemeral-storage": "64Mi",
				"memory": "12Mi"
			}
		},
		"securityContext": {
			"allowPrivilegeEscalation": false,
			"capabilities": {"drop": ["ALL"]}
		},
		"volumeMounts": [
			{
				"name": "workspace",
				"mountPath": "/woodpecker/src"
			}
		]
	}`

	pod, err := mkPod(&types.Step{
		Name:       "clone",
		Image:      "docker.io/woodpeckerci/plugin-git",
		UUID:       "01he8bebctabr3kgk0qj36d2me-0",
		WorkingDir: "/woodpecker/src/github.com/woodpecker-ci/woodpecker",
		Volumes:    []string{"workspace:/woodpecker/src", "other:/other"},
	}, &config{
		Namespace:           "woodpecker",
		PermissionInitImage: "busybox:stable-musl",
	}, "wp-01he8bebctabr3kgk0qj36d2me-0", "linux/amd64", BackendOptions{
		SecurityContext: &SecurityContext{
			RunAsNonRoot: newBool(true),
			RunAsUser:    newInt64(1000),
		},
	}, taskUUID)
	assert.NoError(t, err)

	assert.NotNil(t, pod.Spec.InitContainers)
	assert.NotEmpty(t, pod.Spec.InitContainers)
	assert.Len(t, pod.Spec.InitContainers, 1)
	podJSON, err := json.Marshal(pod.Spec.InitContainers[0])
	assert.NoError(t, err)

	ja := jsonassert.New(t)
	ja.Assertf(string(podJSON), expected)
}

func TestInitContainerDefaults(t *testing.T) {
	pod, err := mkPod(&types.Step{
		Name:       "clone",
		Image:      "docker.io/woodpeckerci/plugin-git",
		UUID:       "01he8bebctabr3kgk0qj36d2me-0",
		WorkingDir: "/woodpecker/src/github.com/woodpecker-ci/woodpecker",
		Volumes:    []string{"workspace:/woodpecker/src"},
	}, &config{
		Namespace:           "woodpecker",
		PermissionInitImage: "busybox:stable-musl",
	}, "wp-01he8bebctabr3kgk0qj36d2me-0", "linux/amd64", BackendOptions{
		SecurityContext: &SecurityContext{
			RunAsNonRoot: newBool(true),
			RunAsUser:    newInt64(1000),
		},
	}, taskUUID)
	assert.NoError(t, err)
	if !assert.Len(t, pod.Spec.InitContainers, 1) {
		return
	}

	initContainer := pod.Spec.InitContainers[0]
	requests := initContainer.Resources.Requests
	limits := initContainer.Resources.Limits

	// A 5m CPU limit throttled the init container for ~10s on some clusters.
	assert.Equal(t, "5m", requests.Cpu().String())
	assert.Equal(t, "100m", limits.Cpu().String())
	assert.Equal(t, "12Mi", requests.Memory().String())
	assert.Equal(t, "12Mi", limits.Memory().String())

	// Explicit ephemeral storage prevents namespace LimitRange defaults from
	// inflating the effective pod request.
	assert.Equal(t, "16Mi", requests.StorageEphemeral().String())
	assert.Equal(t, "64Mi", limits.StorageEphemeral().String())

	// Do not query the registry again when the init image is already present.
	assert.Equal(t, kube_core_v1.PullIfNotPresent, initContainer.ImagePullPolicy)
}

func TestUnrequiredInitContainer(t *testing.T) {
	createTestPod := func(workingDir string, backendOpts BackendOptions) (*kube_core_v1.Pod, error) {
		return mkPod(&types.Step{
			Name:       "init-container-test",
			Image:      "docker.io/woodpeckerci/plugin-git",
			UUID:       "01he8bebctabr3kgk0qj36d2me-0",
			WorkingDir: workingDir,
			Volumes:    []string{"workspace:/woodpecker/src"},
		}, &config{
			Namespace: "woodpecker",
		}, "wp-01he8bebctabr3kgk0qj36d2me-0", "linux/amd64", backendOpts, taskUUID)
	}
	// no security context (pod running as root), does not need init container
	pod, err := createTestPod("/woodpecker/src/github.com/woodpecker-ci/woodpecker", BackendOptions{})
	assert.NoError(t, err)
	assert.Nil(t, pod.Spec.InitContainers)

	// explicit security context requesting root, does not need init container
	pod, err = createTestPod("/woodpecker/src/github.com/woodpecker-ci/woodpecker", BackendOptions{
		SecurityContext: &SecurityContext{
			RunAsNonRoot: newBool(false),
			RunAsUser:    newInt64(0),
		},
	})
	assert.NoError(t, err)
	assert.Nil(t, pod.Spec.InitContainers)

	// working dir is outside of the workspace volume, does not need init container
	pod, err = createTestPod("/tmp", BackendOptions{
		SecurityContext: &SecurityContext{
			RunAsNonRoot: newBool(true),
			RunAsUser:    newInt64(1000),
		},
	})
	assert.NoError(t, err)
	assert.Nil(t, pod.Spec.InitContainers)

	// workingDir is exactly the same as the workspace volume mount path, does not need init container
	pod, err = createTestPod("/woodpecker/src", BackendOptions{
		SecurityContext: &SecurityContext{
			RunAsNonRoot: newBool(true),
			RunAsUser:    newInt64(1000),
		},
	})
	assert.NoError(t, err)
	assert.Nil(t, pod.Spec.InitContainers)
}

func TestNodeSelectorAllowFromStep(t *testing.T) {
	step := &types.Step{
		Name:  "ns-test",
		Image: "alpine",
		UUID:  "01he8bebctabr3kgk0qj36d2me-0",
	}

	// When disabled (default), a step-provided node selector must be ignored.
	pod, err := mkPod(step, &config{
		Namespace: "woodpecker",
	}, "wp-01he8bebctabr3kgk0qj36d2me-0", "linux/amd64", BackendOptions{
		NodeSelector: map[string]string{"attacker-target": "sensitive-node"},
	}, taskUUID)
	assert.NoError(t, err)
	assert.NotContains(t, pod.Spec.NodeSelector, "attacker-target")

	// When explicitly enabled by the admin, the step value is honored.
	pod, err = mkPod(step, &config{
		Namespace:                    "woodpecker",
		PodNodeSelectorAllowFromStep: true,
	}, "wp-01he8bebctabr3kgk0qj36d2me-0", "linux/amd64", BackendOptions{
		NodeSelector: map[string]string{"attacker-target": "sensitive-node"},
	}, taskUUID)
	assert.NoError(t, err)
	assert.Equal(t, "sensitive-node", pod.Spec.NodeSelector["attacker-target"])
}

func TestAutomountServiceAccountToken(t *testing.T) {
	step := &types.Step{
		Name:  "sa-token-test",
		Image: "alpine",
		UUID:  "01he8bebctabr3kgk0qj36d2me-0",
	}

	// Unset: leaves PodSpec.AutomountServiceAccountToken nil so the ServiceAccount default applies.
	pod, err := mkPod(step, &config{Namespace: "woodpecker"}, "wp-01he8bebctabr3kgk0qj36d2me-0", "linux/amd64", BackendOptions{}, taskUUID)
	assert.NoError(t, err)
	assert.Nil(t, pod.Spec.AutomountServiceAccountToken)

	// Explicitly false: applied on the pod spec.
	pod, err = mkPod(step, &config{Namespace: "woodpecker"}, "wp-01he8bebctabr3kgk0qj36d2me-0", "linux/amd64", BackendOptions{
		AutomountServiceAccountToken: newBool(false),
	}, taskUUID)
	assert.NoError(t, err)
	if assert.NotNil(t, pod.Spec.AutomountServiceAccountToken) {
		assert.False(t, *pod.Spec.AutomountServiceAccountToken)
	}

	// Explicitly true: ignored so a step cannot override automountServiceAccountToken: false on the ServiceAccount.
	pod, err = mkPod(step, &config{Namespace: "woodpecker"}, "wp-01he8bebctabr3kgk0qj36d2me-0", "linux/amd64", BackendOptions{
		AutomountServiceAccountToken: newBool(true),
	}, taskUUID)
	assert.NoError(t, err)
	assert.Nil(t, pod.Spec.AutomountServiceAccountToken)

	// Also applies to service pods.
	svcStep := &types.Step{
		Name:  "postgres",
		Image: "postgres:16",
		UUID:  "01he8bebctabr3kgk0qj36d2me-1",
		Type:  types.StepTypeService,
	}
	pod, err = mkPod(svcStep, &config{Namespace: "woodpecker"}, "wp-svc-postgres", "linux/amd64", BackendOptions{
		AutomountServiceAccountToken: newBool(false),
	}, taskUUID)
	assert.NoError(t, err)
	if assert.NotNil(t, pod.Spec.AutomountServiceAccountToken) {
		assert.False(t, *pod.Spec.AutomountServiceAccountToken)
	}
}

func TestWorkspaceMounts(t *testing.T) {
	step := &types.Step{
		Name:          "build",
		Image:         "golang:1.27",
		UUID:          "01he8bebctabr3kgk0qj36d2me-0",
		WorkingDir:    "/woodpecker/src",
		WorkspaceBase: "/woodpecker",
		Environment:   make(map[string]string),
		Volumes:       []string{"wp-ws-123:/woodpecker", "cache:/cache"},
	}

	pod, err := mkPod(step, &config{Namespace: "woodpecker"}, "wp-01he8bebctabr3kgk0qj36d2me-0", "linux/amd64", BackendOptions{
		WorkspaceMounts: []WorkspaceMount{
			{
				MountPath: "/go/pkg/mod/",
				SubPath:   ".cache/gomod/",
				ReadOnly:  true,
			},
			{
				MountPath: "/tmp/shared",
				SubPath:   "shared/out",
				ReadOnly:  false,
			},
		},
	}, taskUUID)
	assert.NoError(t, err)
	// Workspace PVC must not be duplicated in spec.Volumes.
	assert.Len(t, pod.Spec.Volumes, 2)
	assert.Equal(t, []kube_core_v1.VolumeMount{
		{Name: "wp-ws-123", MountPath: "/woodpecker"},
		{Name: "cache", MountPath: "/cache"},
		{Name: "wp-ws-123", MountPath: "/go/pkg/mod", SubPath: ".cache/gomod", ReadOnly: true},
		{Name: "wp-ws-123", MountPath: "/tmp/shared", SubPath: "shared/out", ReadOnly: false},
	}, pod.Spec.Containers[0].VolumeMounts)
}

func TestWorkspaceMountsOnServiceWithWorkspaceVolumeDisabled(t *testing.T) {
	tests := []struct {
		name          string
		workspaceBase string
		wsVolume      string
	}{
		{
			name:          "standard workspace volume",
			workspaceBase: "/woodpecker",
			wsVolume:      "wp-ws-123:/woodpecker",
		},
		{
			name:          "trailing slash on volume mount",
			workspaceBase: "/woodpecker",
			wsVolume:      "wp-ws-123:/woodpecker/",
		},
		{
			name:          "repeated separators and trailing slash on workspaceBase",
			workspaceBase: "/woodpecker/",
			wsVolume:      "wp-ws-123://woodpecker//",
		},
		{
			name:          "read-only suffix on workspace volume",
			workspaceBase: "/woodpecker",
			wsVolume:      "wp-ws-123:/woodpecker/:ro",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			step := &types.Step{
				Name:          "postgres",
				Image:         "postgres:16",
				UUID:          "01he8bebctabr3kgk0qj36d2me-0",
				Type:          types.StepTypeService,
				WorkingDir:    "/woodpecker/src",
				WorkspaceBase: tt.workspaceBase,
				Environment:   make(map[string]string),
				Volumes:       []string{tt.wsVolume, "cache:/cache"},
			}

			pod, err := mkPod(step, &config{Namespace: "woodpecker"}, "wp-svc-postgres", "linux/amd64", BackendOptions{
				WorkspaceVolume: newBool(false),
				WorkspaceMounts: []WorkspaceMount{
					{
						MountPath: "/docker-entrypoint-initdb.d",
						SubPath:   "src/ci/initdb",
						ReadOnly:  true,
					},
				},
			}, taskUUID)
			assert.NoError(t, err)
			// Workspace PVC is still attached to spec.Volumes to back the subPath mount,
			// while the root workspace mount is omitted from the container.
			assert.Len(t, pod.Spec.Volumes, 2)
			assert.Equal(t, "cache", pod.Spec.Volumes[0].Name)
			assert.Equal(t, "wp-ws-123", pod.Spec.Volumes[1].Name)
			assert.Equal(t, []kube_core_v1.VolumeMount{
				{Name: "cache", MountPath: "/cache"},
				{Name: "wp-ws-123", MountPath: "/docker-entrypoint-initdb.d", SubPath: "src/ci/initdb", ReadOnly: true},
			}, pod.Spec.Containers[0].VolumeMounts)
		})
	}
}

func TestWorkspaceMountsInitContainerSkipsReadOnly(t *testing.T) {
	step := &types.Step{
		Name:          "readonly-workdir",
		Image:         "alpine",
		UUID:          "01he8bebctabr3kgk0qj36d2me-0",
		WorkingDir:    "/ro-cache/sub",
		WorkspaceBase: "/woodpecker",
		Environment:   make(map[string]string),
		Volumes:       []string{"wp-ws-123:/woodpecker"},
	}

	pod, err := mkPod(step, &config{
		Namespace:           "woodpecker",
		PermissionInitImage: "busybox:stable-musl",
	}, "wp-01he8bebctabr3kgk0qj36d2me-0", "linux/amd64", BackendOptions{
		SecurityContext: &SecurityContext{
			RunAsNonRoot: newBool(true),
			RunAsUser:    newInt64(1000),
		},
		WorkspaceMounts: []WorkspaceMount{
			{
				MountPath: "/ro-cache",
				SubPath:   "cache",
				ReadOnly:  true,
			},
		},
	}, taskUUID)
	assert.NoError(t, err)
	assert.Nil(t, pod.Spec.InitContainers)
}

func TestWorkspaceMountsValidation(t *testing.T) {
	baseStep := func() *types.Step {
		return &types.Step{
			Name:          "build",
			Image:         "alpine",
			UUID:          "01he8bebctabr3kgk0qj36d2me-0",
			WorkingDir:    "/woodpecker/src",
			WorkspaceBase: "/woodpecker",
			Environment:   make(map[string]string),
			Volumes:       []string{"wp-ws-123:/woodpecker", "cache:/cache"},
		}
	}

	tests := []struct {
		name      string
		step      func() *types.Step
		cfg       *config
		opts      BackendOptions
		errSubstr string
	}{
		{
			name: "missing workspace base",
			step: func() *types.Step {
				s := baseStep()
				s.WorkspaceBase = ""
				return s
			},
			opts: BackendOptions{
				WorkspaceMounts: []WorkspaceMount{{MountPath: "/cache/go", SubPath: "cache/go", ReadOnly: true}},
			},
			errSubstr: "requires a workspace volume",
		},
		{
			name: "missing workspace volume in step volumes",
			step: func() *types.Step {
				s := baseStep()
				s.Volumes = []string{"cache:/cache"}
				return s
			},
			opts: BackendOptions{
				WorkspaceMounts: []WorkspaceMount{{MountPath: "/cache/go", SubPath: "cache/go", ReadOnly: true}},
			},
			errSubstr: "requires a workspace volume",
		},
		{
			name: "empty mountPath",
			step: baseStep,
			opts: BackendOptions{
				WorkspaceMounts: []WorkspaceMount{{MountPath: "", SubPath: "cache/go", ReadOnly: true}},
			},
			errSubstr: "mountPath must not be empty",
		},
		{
			name: "relative mountPath",
			step: baseStep,
			opts: BackendOptions{
				WorkspaceMounts: []WorkspaceMount{{MountPath: "cache/go", SubPath: "cache/go", ReadOnly: true}},
			},
			errSubstr: "must be an absolute path",
		},
		{
			name: "root mountPath",
			step: baseStep,
			opts: BackendOptions{
				WorkspaceMounts: []WorkspaceMount{{MountPath: "/", SubPath: "cache/go", ReadOnly: true}},
			},
			errSubstr: "must not be '/'",
		},
		{
			name: "mountPath with dotdot",
			step: baseStep,
			opts: BackendOptions{
				WorkspaceMounts: []WorkspaceMount{{MountPath: "/cache/../etc", SubPath: "cache/go", ReadOnly: true}},
			},
			errSubstr: "must not contain '.' or '..'",
		},
		{
			name: "mountPath with dot",
			step: baseStep,
			opts: BackendOptions{
				WorkspaceMounts: []WorkspaceMount{{MountPath: "/cache/./go", SubPath: "cache/go", ReadOnly: true}},
			},
			errSubstr: "must not contain '.' or '..'",
		},
		{
			name: "mountPath with colon",
			step: baseStep,
			opts: BackendOptions{
				WorkspaceMounts: []WorkspaceMount{{MountPath: "/cache:ro", SubPath: "cache/go", ReadOnly: true}},
			},
			errSubstr: "contains invalid characters",
		},
		{
			name: "mountPath with backslash",
			step: baseStep,
			opts: BackendOptions{
				WorkspaceMounts: []WorkspaceMount{{MountPath: `/cache\go`, SubPath: "cache/go", ReadOnly: true}},
			},
			errSubstr: "contains invalid characters",
		},
		{
			name: "mountPath with nul byte",
			step: baseStep,
			opts: BackendOptions{
				WorkspaceMounts: []WorkspaceMount{{MountPath: "/cache\x00go", SubPath: "cache/go", ReadOnly: true}},
			},
			errSubstr: "contains invalid characters",
		},
		{
			name: "mountPath with control character",
			step: baseStep,
			opts: BackendOptions{
				WorkspaceMounts: []WorkspaceMount{{MountPath: "/cache\ngo", SubPath: "cache/go", ReadOnly: true}},
			},
			errSubstr: "contains invalid characters",
		},
		{
			name: "mountPath with DEL character",
			step: baseStep,
			opts: BackendOptions{
				WorkspaceMounts: []WorkspaceMount{{MountPath: "/cache\x7fgo", SubPath: "cache/go", ReadOnly: true}},
			},
			errSubstr: "contains invalid characters",
		},
		{
			name: "mountPath with shell expansion",
			step: baseStep,
			opts: BackendOptions{
				WorkspaceMounts: []WorkspaceMount{{MountPath: "/cache/$HOME", SubPath: "cache/go", ReadOnly: true}},
			},
			errSubstr: "contains invalid characters",
		},
		{
			name: "mountPath with backtick",
			step: baseStep,
			opts: BackendOptions{
				WorkspaceMounts: []WorkspaceMount{{MountPath: "/cache/`id`", SubPath: "cache/go", ReadOnly: true}},
			},
			errSubstr: "contains invalid characters",
		},
		{
			name: "mountPath with semicolon",
			step: baseStep,
			opts: BackendOptions{
				WorkspaceMounts: []WorkspaceMount{{MountPath: "/cache;id", SubPath: "cache/go", ReadOnly: true}},
			},
			errSubstr: "contains invalid characters",
		},
		{
			name: "mountPath with pipe",
			step: baseStep,
			opts: BackendOptions{
				WorkspaceMounts: []WorkspaceMount{{MountPath: "/cache|id", SubPath: "cache/go", ReadOnly: true}},
			},
			errSubstr: "contains invalid characters",
		},
		{
			name: "empty subPath",
			step: baseStep,
			opts: BackendOptions{
				WorkspaceMounts: []WorkspaceMount{{MountPath: "/cache/go", SubPath: "", ReadOnly: true}},
			},
			errSubstr: "subPath must not be empty",
		},
		{
			name: "absolute subPath",
			step: baseStep,
			opts: BackendOptions{
				WorkspaceMounts: []WorkspaceMount{{MountPath: "/cache/go", SubPath: "/cache/go", ReadOnly: true}},
			},
			errSubstr: "must be a relative path",
		},
		{
			name: "subPath dot",
			step: baseStep,
			opts: BackendOptions{
				WorkspaceMounts: []WorkspaceMount{{MountPath: "/cache/go", SubPath: ".", ReadOnly: true}},
			},
			errSubstr: "must not contain '.' or '..'",
		},
		{
			name: "subPath dotdot",
			step: baseStep,
			opts: BackendOptions{
				WorkspaceMounts: []WorkspaceMount{{MountPath: "/cache/go", SubPath: "..", ReadOnly: true}},
			},
			errSubstr: "must not contain '.' or '..'",
		},
		{
			name: "subPath traversal",
			step: baseStep,
			opts: BackendOptions{
				WorkspaceMounts: []WorkspaceMount{{MountPath: "/cache/go", SubPath: "cache/../../etc", ReadOnly: true}},
			},
			errSubstr: "must not contain '.' or '..'",
		},
		{
			name: "subPath with backslash",
			step: baseStep,
			opts: BackendOptions{
				WorkspaceMounts: []WorkspaceMount{{MountPath: "/cache/go", SubPath: `cache\go`, ReadOnly: true}},
			},
			errSubstr: "contains invalid characters",
		},
		{
			name: "subPath with nul byte",
			step: baseStep,
			opts: BackendOptions{
				WorkspaceMounts: []WorkspaceMount{{MountPath: "/cache/go", SubPath: "cache\x00go", ReadOnly: true}},
			},
			errSubstr: "contains invalid characters",
		},
		{
			name: "subPath with control character",
			step: baseStep,
			opts: BackendOptions{
				WorkspaceMounts: []WorkspaceMount{{MountPath: "/cache/go", SubPath: "cache\tgo", ReadOnly: true}},
			},
			errSubstr: "contains invalid characters",
		},
		{
			name: "subPath with shell metacharacter",
			step: baseStep,
			opts: BackendOptions{
				WorkspaceMounts: []WorkspaceMount{{MountPath: "/cache/go", SubPath: "cache/$foo", ReadOnly: true}},
			},
			errSubstr: "contains invalid characters",
		},
		{
			name: "conflict with workspace mountPath",
			step: baseStep,
			opts: BackendOptions{
				WorkspaceMounts: []WorkspaceMount{{MountPath: "/woodpecker/", SubPath: "cache/go", ReadOnly: true}},
			},
			errSubstr: "conflicts with an existing volume mount",
		},
		{
			name: "conflict with other pvc mountPath",
			step: baseStep,
			opts: BackendOptions{
				WorkspaceMounts: []WorkspaceMount{{MountPath: "/cache", SubPath: "cache/go", ReadOnly: true}},
			},
			errSubstr: "conflicts with an existing volume mount",
		},
		{
			name: "conflict with native secret file mountPath",
			step: baseStep,
			cfg: &config{
				Namespace:                  "woodpecker",
				NativeSecretsAllowFromStep: true,
			},
			opts: BackendOptions{
				Secrets: []SecretRef{
					{
						Name:   "my-secret",
						Key:    "token",
						Target: SecretTarget{File: "/etc/secret/token"},
					},
				},
				WorkspaceMounts: []WorkspaceMount{{MountPath: "/etc/secret/token", SubPath: "cache/token", ReadOnly: true}},
			},
			errSubstr: "conflicts with an existing volume mount",
		},
		{
			name: "duplicate mountPath in workspaceMounts",
			step: baseStep,
			opts: BackendOptions{
				WorkspaceMounts: []WorkspaceMount{
					{MountPath: "/go/pkg/mod", SubPath: "cache/gomod", ReadOnly: true},
					{MountPath: "/go/pkg/mod/", SubPath: "cache/other", ReadOnly: true},
				},
			},
			errSubstr: "conflicts with an existing volume mount",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := tt.cfg
			if cfg == nil {
				cfg = &config{Namespace: "woodpecker"}
			}
			_, err := mkPod(tt.step(), cfg, "wp-01he8bebctabr3kgk0qj36d2me-0", "linux/amd64", tt.opts, taskUUID)
			assert.Error(t, err)
			assert.ErrorContains(t, err, tt.errSubstr)
		})
	}
}
