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

package kubernetes

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	kube_errors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	kube_testing "k8s.io/client-go/testing"

	"go.woodpecker-ci.org/woodpecker/v3/pipeline/backend/types"
)

func TestCreateRetriesResourceQuotaConflict(t *testing.T) {
	step := &types.Step{
		UUID:          "01he8bebctabr3kgk0qj36d2me",
		Name:          "build",
		Image:         "alpine",
		AuthConfig:    types.Auth{Username: "user", Password: "pass"},
		SecretMapping: map[string]string{"TOKEN": "secret"},
	}

	creates := map[string]func(context.Context, *kube) error{
		"pods": func(ctx context.Context, e *kube) error {
			_, err := startPod(ctx, e, step, BackendOptions{}, "11301")
			return err
		},
		"persistentvolumeclaims": func(ctx context.Context, e *kube) error {
			_, err := startVolume(ctx, e, "workspace", "woodpecker")
			return err
		},
		"services": func(ctx context.Context, e *kube) error {
			_, err := startHeadlessService(ctx, e, "woodpecker", "11301")
			return err
		},
		"registry secret": func(ctx context.Context, e *kube) error {
			return startRegistrySecret(ctx, e, step)
		},
		"step secret": func(ctx context.Context, e *kube) error {
			return startStepSecret(ctx, e, step)
		},
	}

	// newEngine fails the first `failures` create calls with err.
	newEngine := func(err error, failures int, calls *int) *kube {
		client := fake.NewClientset()
		client.PrependReactor("create", "*", func(kube_testing.Action) (bool, runtime.Object, error) {
			*calls++
			return *calls <= failures, nil, err
		})
		return &kube{
			client: client,
			config: &config{Namespace: "woodpecker", VolumeSize: "1G"},
		}
	}

	quotaConflict := kube_errors.NewConflict(schema.GroupResource{Resource: "resourcequotas"}, "ci",
		errors.New("the object has been modified; please apply your changes to the latest version and try again"))
	otherConflict := kube_errors.NewConflict(schema.GroupResource{Resource: "pods"}, "build", errors.New("conflict"))

	for name, create := range creates {
		t.Run(name, func(t *testing.T) {
			calls := 0
			assert.NoError(t, create(t.Context(), newEngine(quotaConflict, 2, &calls)))
			assert.Equal(t, 3, calls)

			calls = 0
			assert.Equal(t, otherConflict, create(t.Context(), newEngine(otherConflict, 1, &calls)))
			assert.Equal(t, 1, calls)

			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			calls = 0
			err := create(ctx, newEngine(quotaConflict, 1, &calls))
			assert.ErrorIs(t, err, context.Canceled)
			assert.Equal(t, 1, calls)
		})
	}
}
