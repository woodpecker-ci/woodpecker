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
	"time"

	"github.com/cenkalti/backoff/v7"
	"github.com/rs/zerolog/log"
	kube_errors "k8s.io/apimachinery/pkg/api/errors"
)

// createRetryInterval is the first wait before a create is sent again after a conflict.
var createRetryInterval = 100 * time.Millisecond

// createRetryOnConflict runs a create call and sends it again when the API server answers
// with a 409 Conflict. In a namespace with a ResourceQuota the API server can lose a race
// while updating the quota usage and returns "Operation cannot be fulfilled on resourcequotas:
// the object has been modified". The object was not created, so sending it again is safe.
// Every other error is returned right away.
func createRetryOnConflict[T any](ctx context.Context, kind, name string, create func() (T, error)) (T, error) {
	b := backoff.NewExponentialBackOff()
	b.InitialInterval = createRetryInterval
	return backoff.Retry(
		ctx,
		func() (T, error) {
			obj, err := create()
			if err != nil && !kube_errors.IsConflict(err) {
				return obj, backoff.Permanent(err)
			}
			return obj, err
		},
		backoff.WithBackOff(b),
		backoff.WithMaxElapsedTime(maxRetryDuration),
		backoff.WithNotify(func(err error, delay time.Duration) {
			log.Warn().Err(err).Str("kind", kind).Str("name", name).Dur("backoff", delay).Msg("conflict on create, retrying")
		}),
	)
}
