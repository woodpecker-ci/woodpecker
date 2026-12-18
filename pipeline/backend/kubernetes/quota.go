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
	"time"

	"github.com/cenkalti/backoff/v7"
	"github.com/rs/zerolog/log"
	kube_errors "k8s.io/apimachinery/pkg/api/errors"
	kube_meta_v1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// createWithQuotaRetry creates obj and sends the request again if the API
// server could not update a ResourceQuota of the namespace. That happens when
// several objects are created at once and the quota cache of an API server lags
// behind. The object was not created in that case.
func createWithQuotaRetry[T any](
	ctx context.Context,
	create func(context.Context, T, kube_meta_v1.CreateOptions) (T, error),
	obj T,
) (T, error) {
	created, err := backoff.Retry(
		ctx,
		func() (T, error) {
			created, err := create(ctx, obj, kube_meta_v1.CreateOptions{})
			if err != nil && !isResourceQuotaConflict(err) {
				return created, backoff.Permanent(err)
			}
			return created, err
		},
		backoff.WithBackOff(backoff.NewExponentialBackOff()),
		backoff.WithMaxElapsedTime(maxRetryDuration),
		backoff.WithNotify(func(err error, delay time.Duration) {
			log.Warn().Err(err).Dur("backoff", delay).Msg("resource quota conflict on create, retrying with backoff")
		}),
	)
	// hand other API errors to the caller as they are
	if retryErr := backoff.AsRetryError(err); retryErr != nil && errors.Is(retryErr.Cause, backoff.ErrPermanent) {
		return created, retryErr.LastErr
	}
	return created, err
}

// isResourceQuotaConflict reports whether err is a conflict on a ResourceQuota,
// and not on the object that was to be created.
func isResourceQuotaConflict(err error) bool {
	var status kube_errors.APIStatus
	if !kube_errors.IsConflict(err) || !errors.As(err, &status) {
		return false
	}
	details := status.Status().Details
	return details != nil && details.Kind == "resourcequotas"
}
