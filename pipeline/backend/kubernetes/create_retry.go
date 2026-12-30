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
	"time"

	"github.com/cenkalti/backoff/v7"
	"github.com/rs/zerolog/log"
	kube_errors "k8s.io/apimachinery/pkg/api/errors"
)

// createRetryInterval is the first wait before a create is sent again after a
// ResourceQuota conflict.
const createRetryInterval = 100 * time.Millisecond

// isQuotaConflict reports a create the API server refused only because another
// writer updated the namespace's ResourceQuota usage at the same moment
// ("Operation cannot be fulfilled on resourcequotas ...: the object has been
// modified"). The quota admission plugin rejects the request before the object
// is persisted, so repeating the create is safe; every other error, including
// AlreadyExists and non-quota conflicts, is returned right away.
func isQuotaConflict(err error) bool {
	if !kube_errors.IsConflict(err) {
		return false
	}
	var status kube_errors.APIStatus
	if !errors.As(err, &status) {
		return false
	}
	details := status.Status().Details
	return details != nil && details.Kind == "resourcequotas"
}

// createRetryOnConflict runs a create call and sends it again when the API
// server answers with a 409 Conflict caused by ResourceQuota contention, using
// backoff/v7 exponential backoff starting at createRetryInterval and bounded by
// the same maxRetryDuration as WaitStep.
// Every other error is returned right away.
func createRetryOnConflict[T any](ctx context.Context, kind, name string, create func() (T, error)) (T, error) {
	b := backoff.NewExponentialBackOff()
	b.InitialInterval = createRetryInterval
	obj, err := backoff.Retry(
		ctx,
		func() (T, error) {
			obj, err := create()
			if err != nil && !isQuotaConflict(err) {
				return obj, backoff.Permanent(err)
			}
			return obj, err
		},
		backoff.WithBackOff(b),
		backoff.WithMaxElapsedTime(maxRetryDuration),
		backoff.WithNotify(func(err error, delay time.Duration) {
			log.Warn().Err(err).Str("kind", kind).Str("name", name).Dur("backoff", delay).Msg("resource quota conflict on create, retrying")
		}),
	)
	// backoff/v7 wraps permanent errors in *backoff.RetryError; unwrap them so
	// callers receive the original API error unchanged.
	if errors.Is(err, backoff.ErrPermanent) {
		return obj, backoff.LastError(err)
	}
	return obj, err
}
