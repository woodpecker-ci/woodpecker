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

package kubernetes

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	kube_errors "k8s.io/apimachinery/pkg/api/errors"
	kube_runtime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	kube_testing "k8s.io/client-go/testing"

	"go.woodpecker-ci.org/woodpecker/v3/pipeline/backend/types"
)

var errQuotaConflict = kube_errors.NewConflict(
	schema.GroupResource{Resource: "resourcequotas"}, "ci",
	errors.New("the object has been modified; please apply your changes to the latest version and try again"),
)

// conflictOnce makes the first create of the resource fail the way the API server does
// when it loses a race updating a ResourceQuota, and counts all creates.
func conflictOnce(client *fake.Clientset, resource string, err error) *int {
	calls := new(int)
	client.PrependReactor("create", resource, func(kube_testing.Action) (bool, kube_runtime.Object, error) {
		*calls++
		if *calls == 1 {
			return true, nil, err
		}
		return false, nil, nil
	})
	return calls
}

func TestCreatesRetryOnQuotaConflict(t *testing.T) {
	createRetryInterval = time.Millisecond
	t.Cleanup(func() { createRetryInterval = 100 * time.Millisecond })

	tests := []struct {
		name     string
		resource string
		create   func(ctx context.Context, e *kube) error
	}{
		{"pod", "pods", func(ctx context.Context, e *kube) error {
			err := startPod(ctx, e, makeStep("01he8bebctabr3kgk0qj36d2me"), BackendOptions{}, "01he8bebctabr3kgk0qj36d2me")
			return err
		}},
		{"service", "services", func(ctx context.Context, e *kube) error {
			_, err := startHeadlessService(ctx, e, "test-ns", "01he8bebctabr3kgk0qj36d2me")
			return err
		}},
		{"volume", "persistentvolumeclaims", func(ctx context.Context, e *kube) error {
			e.config.VolumeSize = "1Gi"
			err := startVolume(ctx, e, "data", "test-ns")
			return err
		}},
		{"registry secret", "secrets", func(ctx context.Context, e *kube) error {
			step := makeStep("01he8bebctabr3kgk0qj36d2me")
			step.Image = "registry.example.com/ci/app:1"
			step.AuthConfig = types.Auth{Username: "u", Password: "p"}
			return startRegistrySecret(ctx, e, step)
		}},
		{"step secret", "secrets", func(ctx context.Context, e *kube) error {
			return startStepSecret(ctx, e, makeStep("01he8bebctabr3kgk0qj36d2me"))
		}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			client := fake.NewClientset()
			calls := conflictOnce(client, tc.resource, errQuotaConflict)

			require.NoError(t, tc.create(t.Context(), makeEngine(client)))
			assert.Equal(t, 2, *calls, "create should be sent again after the conflict")
		})
	}
}

func TestCreateDoesNotRetryOtherErrors(t *testing.T) {
	createRetryInterval = time.Millisecond
	t.Cleanup(func() { createRetryInterval = 100 * time.Millisecond })

	tests := []struct {
		name string
		err  error
		is   func(error) bool
	}{
		{"forbidden", kube_errors.NewForbidden(schema.GroupResource{Resource: "pods"}, "p", assert.AnError), kube_errors.IsForbidden},
		{"already exists", kube_errors.NewAlreadyExists(schema.GroupResource{Resource: "pods"}, "p"), kube_errors.IsAlreadyExists},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			client := fake.NewClientset()
			calls := conflictOnce(client, "pods", tc.err)

			err := startPod(t.Context(), makeEngine(client), &types.Step{UUID: "01he8bebctabr3kgk0qj36d2me", Name: "s", OrgID: 1}, BackendOptions{}, "01he8bebctabr3kgk0qj36d2me")
			require.Error(t, err)
			assert.True(t, tc.is(err))
			assert.Equal(t, 1, *calls)
		})
	}
}

func TestCreateStopsRetryingWhenContextCanceled(t *testing.T) {
	createRetryInterval = time.Millisecond
	t.Cleanup(func() { createRetryInterval = 100 * time.Millisecond })

	client := fake.NewClientset()
	calls := 0
	client.PrependReactor("create", "pods", func(kube_testing.Action) (bool, kube_runtime.Object, error) {
		calls++
		return true, nil, errQuotaConflict
	})

	ctx, cancel := context.WithCancelCause(t.Context())
	cancel(nil)

	err := startPod(ctx, makeEngine(client), &types.Step{UUID: "01he8bebctabr3kgk0qj36d2me", Name: "s", OrgID: 1}, BackendOptions{}, "01he8bebctabr3kgk0qj36d2me")
	require.ErrorIs(t, err, context.Canceled)
	assert.True(t, kube_errors.IsConflict(err))
	assert.Equal(t, 1, calls)
}
