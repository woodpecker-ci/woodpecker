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

package github

import (
	"context"
	"errors"
	"hash/fnv"
	"math/rand/v2"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/go-github/v93/github"
	"github.com/rs/zerolog/log"
)

// A final status GitHub refuses (rate limit, 5xx, no answer) would leave its
// check pending for good, so it is sent again in the background: after the
// wait GitHub asks for, or statusRetryWait, doubling each time. A newer post
// of the same status cancels the retry.
const (
	statusRetries      = 5
	statusRetryTimeout = 30 * time.Second
)

type statusKey struct {
	repo, sha, context string
	deployment         int64
}

type statusRetry struct{ timer *time.Timer }

var (
	statusRetriesMu sync.Mutex
	pendingRetries  = make(map[statusKey]*statusRetry)
	// Guarded by statusRetriesMu. Tests shorten them.
	statusRetryWait    = time.Minute
	statusRetrySpacing = time.Second
	// Posts of one status are made one at a time, so a retry cannot land
	// after a newer post.
	statusKeyLocks [64]sync.Mutex
)

func statusKeyLock(key statusKey) *sync.Mutex {
	h := fnv.New32a()
	_, _ = h.Write([]byte(key.repo + "\x00" + key.sha + "\x00" + key.context))
	return &statusKeyLocks[(h.Sum32()+uint32(key.deployment))%uint32(len(statusKeyLocks))]
}

// postStatus posts a status, and schedules a retry if a final one failed in
// a way that sending it again may fix.
func postStatus(ctx context.Context, key statusKey, final bool, post func(context.Context) error) error {
	lock := statusKeyLock(key)
	lock.Lock()
	defer lock.Unlock()

	statusRetriesMu.Lock()
	if r, ok := pendingRetries[key]; ok {
		r.timer.Stop()
		delete(pendingRetries, key)
	}
	statusRetriesMu.Unlock()

	err := post(ctx)
	if err != nil && final {
		if wait, ok := retryAfter(err); ok {
			scheduleStatusRetry(key, 0, wait, post) //nolint:contextcheck // retried after the caller's context ends
		}
	}
	return err
}

// scheduleStatusRetry waits at least what GitHub asked for, and at least
// statusRetryWait doubled per attempt. The statuses of a refused burst would
// be sent again as a burst, so each retry also waits statusRetrySpacing per
// retry already waiting, which sends them about one per statusRetrySpacing,
// and a random part of its wait.
func scheduleStatusRetry(key statusKey, attempt int, githubWait time.Duration, post func(context.Context) error) {
	statusRetriesMu.Lock()
	defer statusRetriesMu.Unlock()
	wait := max(githubWait, statusRetryWait<<attempt)
	wait += rand.N(wait/2) + time.Duration(len(pendingRetries))*statusRetrySpacing //nolint:gosec,mnd // jitter, not security
	r := &statusRetry{}
	r.timer = time.AfterFunc(wait, func() { retryStatus(key, r, attempt, post) })
	pendingRetries[key] = r
	log.Warn().Str("repo", key.repo).Str("commit", key.sha).Str("context", key.context).
		Msgf("github did not take a final status, sending it again in %s", wait)
}

func retryStatus(key statusKey, r *statusRetry, attempt int, post func(context.Context) error) {
	lock := statusKeyLock(key)
	lock.Lock()
	defer lock.Unlock()

	statusRetriesMu.Lock()
	current := pendingRetries[key] == r
	if current {
		delete(pendingRetries, key)
	}
	statusRetriesMu.Unlock()
	if !current {
		return // a newer post replaced it
	}

	ctx, cancel := context.WithTimeout(context.Background(), statusRetryTimeout)
	defer cancel()
	err := post(ctx)
	if err == nil {
		return
	}
	if wait, ok := retryAfter(err); ok && attempt+1 < statusRetries {
		scheduleStatusRetry(key, attempt+1, wait, post)
		return
	}
	log.Error().Err(err).Str("repo", key.repo).Str("commit", key.sha).Str("context", key.context).
		Msg("giving up on a final status github did not take")
}

// retryAfter reports whether sending a status again may help, and how long
// GitHub asked to wait, if it did.
func retryAfter(err error) (time.Duration, bool) {
	if e, ok := errors.AsType[*github.AbuseRateLimitError](err); ok {
		if e.RetryAfter != nil {
			return *e.RetryAfter, true
		}
		return 0, true
	}
	if e, ok := errors.AsType[*github.RateLimitError](err); ok {
		return time.Until(e.Rate.Reset.Time), true
	}
	if e, ok := errors.AsType[*github.ErrorResponse](err); ok {
		if e.Response == nil {
			return 0, true
		}
		code := e.Response.StatusCode
		return 0, code == http.StatusTooManyRequests || code >= http.StatusInternalServerError ||
			(code == http.StatusForbidden && strings.Contains(strings.ToLower(e.Message), "rate limit"))
	}
	// no answer: a failed connection or a timeout, or the caller gave up
	// waiting, which a retry with a context of its own does not
	_, ok := errors.AsType[net.Error](err)
	return 0, ok || errors.Is(err, context.Canceled)
}
