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
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/go-github/v93/github"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// GitHub limits how fast one identity may create content ("no more than 80
// content-generating requests per minute") and drops a request it refuses.
// Woodpecker posts a commit status per workflow, so a pipeline with many
// workflows posts them in bursts, and a refused final status leaves its check
// pending for good. GitHub asks integrations to send such requests one at a
// time, at least a second apart, and to wait before they retry once limited:
// https://docs.github.com/en/rest/using-the-rest-api/best-practices-for-using-the-rest-api
//
// So Status does not post a status itself. It queues it on the lane of the
// identity the repository's statuses count against, and returns. All posts of
// a status go through the same lane, whichever user's token they use, so they
// cannot overtake each other. A lane sends one status at a time, at most one
// per interval:
//   - Only the latest state of a status is sent. A state queued while an
//     older one still waits replaces it, and keeps its place in the queue.
//   - Final states go before pending ones, so a burst of pending statuses
//     does not hold up the results of other workflows.
//   - A status refused by a rate limit is kept, and the lane waits as long as
//     GitHub asks, or rateLimitWait, growing while it stays limited.
//   - A status that failed with a server or network error is retried with
//     backoff. Any other refusal is final.
//   - A status that could not be sent within retryWindow is given up.
type statusTimings struct {
	interval      time.Duration // between two sends of a lane
	rateLimitWait time.Duration // after a rate limit that does not say how long
	maxPause      time.Duration // cap of rateLimitWait while it grows
	retryDelay    time.Duration // after the first server or network error
	maxRetryDelay time.Duration
	retryWindow   time.Duration
	sendTimeout   time.Duration
}

const (
	statusInterval      = time.Second // GitHub: "wait at least one second between each request"
	statusRateLimitWait = time.Minute // GitHub: "wait for at least one minute before retrying"
	statusMaxPause      = 15 * time.Minute
	statusRetryDelay    = 5 * time.Second
	statusMaxRetryDelay = 2 * time.Minute
	statusRetryWindow   = time.Hour
	statusSendTimeout   = 30 * time.Second

	// A wait doubles at most maxDoublings times, which also keeps the shift
	// that doubles it from overflowing.
	maxDoublings = 10
)

var defaultStatusTimings = statusTimings{
	interval:      statusInterval,
	rateLimitWait: statusRateLimitWait,
	maxPause:      statusMaxPause,
	retryDelay:    statusRetryDelay,
	maxRetryDelay: statusMaxRetryDelay,
	retryWindow:   statusRetryWindow,
	sendTimeout:   statusSendTimeout,
}

// statusKey identifies a status on GitHub, which keeps the last state posted
// for a commit and context, or for a deployment.
type statusKey struct {
	repo       string
	sha        string
	context    string
	deployment int64
}

type queuedStatus struct {
	key   statusKey
	state string // for logs
	final bool   // a final state is sent before pending ones
	send  func(context.Context) error

	seq      uint64    // place in the queue
	queued   time.Time // when this state was queued
	attempts int       // failed sends after a server or network error
	retryAt  time.Time // when a failed send may be retried
}

type statusLane struct {
	name    string
	timings statusTimings

	wake chan struct{} // tells a waiting sender that a status was queued

	mu            sync.Mutex
	queue         map[statusKey]*queuedStatus
	seq           uint64
	sending       bool // a goroutine works the queue
	lastSend      time.Time
	pausedUntil   time.Time
	limitedInARow int
}

type statusLaneRegistry struct {
	timings statusTimings

	mu    sync.Mutex
	lanes map[string]*statusLane
}

func newStatusLaneRegistry(timings statusTimings) *statusLaneRegistry {
	return &statusLaneRegistry{timings: timings, lanes: make(map[string]*statusLane)}
}

// statusLanes outlive the forge clients: the forge manager replaces a client
// that was not used for a while, and its queued statuses must still be sent.
var statusLanes = newStatusLaneRegistry(defaultStatusTimings)

func (r *statusLaneRegistry) lane(name string) *statusLane {
	r.mu.Lock()
	defer r.mu.Unlock()
	l, ok := r.lanes[name]
	if !ok {
		l = &statusLane{
			name:    name,
			timings: r.timings,
			wake:    make(chan struct{}, 1),
			queue:   make(map[statusKey]*queuedStatus),
		}
		r.lanes[name] = l
	}
	return l
}

func (l *statusLane) enqueue(s *queuedStatus) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if older, ok := l.queue[s.key]; ok {
		s.seq = older.seq
	} else {
		l.seq++
		s.seq = l.seq
	}
	l.queue[s.key] = s
	if !l.sending {
		l.sending = true
		go l.run()
		return
	}
	select {
	case l.wake <- struct{}{}:
	default:
	}
}

func (l *statusLane) run() {
	for {
		s, wait, empty := l.next(time.Now())
		switch {
		case empty:
			return
		case s == nil:
			l.sleep(wait)
		default:
			l.send(s)
		}
	}
}

// sleep waits for d, or until a status is queued: when every queued status
// waits for its retry, a new one can be sent before.
func (l *statusLane) sleep(d time.Duration) {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-l.wake:
	}
}

// next takes the status to send now off the queue. Without one, it returns
// how long to wait, or empty when the queue is empty and the lane stopped.
func (l *statusLane) next(now time.Time) (_ *queuedStatus, wait time.Duration, empty bool) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if len(l.queue) == 0 {
		l.sending = false
		return nil, 0, true
	}
	resume := l.lastSend.Add(l.timings.interval)
	if l.pausedUntil.After(resume) {
		resume = l.pausedUntil
	}
	if now.Before(resume) {
		return nil, resume.Sub(now), false
	}

	var best *queuedStatus
	var nextRetry time.Time
	for _, s := range l.queue {
		if now.Before(s.retryAt) {
			if nextRetry.IsZero() || s.retryAt.Before(nextRetry) {
				nextRetry = s.retryAt
			}
			continue
		}
		if best == nil || (s.final && !best.final) || (s.final == best.final && s.seq < best.seq) {
			best = s
		}
	}
	if best == nil {
		return nil, nextRetry.Sub(now), false
	}
	delete(l.queue, best.key)
	return best, 0, false
}

func (l *statusLane) send(s *queuedStatus) {
	ctx, cancel := context.WithTimeout(context.Background(), l.timings.sendTimeout)
	err := s.send(ctx)
	cancel()

	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lastSend = now
	if err == nil {
		l.limitedInARow = 0
		return
	}

	logger := s.logger(l.name).With().Err(err).Logger()
	if wait, limited := l.timings.rateLimited(err, l.limitedInARow, now); limited {
		l.limitedInARow++
		l.pausedUntil = now.Add(wait)
		logger.Warn().Int("queued", len(l.queue)+1).Msgf("github rate limits statuses, sending them again in %s", wait)
		l.requeue(s, time.Time{}, now)
		return
	}
	if retryable(err) {
		s.attempts++
		delay := l.timings.maxRetryDelay
		if s.attempts <= maxDoublings {
			delay = min(l.timings.retryDelay<<(s.attempts-1), l.timings.maxRetryDelay)
		}
		logger.Warn().Msgf("could not send status, retrying in %s", delay)
		l.requeue(s, now.Add(delay), now)
		return
	}
	logger.Error().Msg("github refused status, dropping it")
}

// requeue puts back a status that could not be sent, unless a newer state
// replaced it in the meantime or it has been retried for too long.
func (l *statusLane) requeue(s *queuedStatus, retryAt, now time.Time) {
	if _, newer := l.queue[s.key]; newer {
		return
	}
	if now.Sub(s.queued) > l.timings.retryWindow {
		logger := s.logger(l.name)
		logger.Error().Msgf("giving up on status, not sent within %s", l.timings.retryWindow)
		return
	}
	s.retryAt = retryAt
	l.queue[s.key] = s
}

func (s *queuedStatus) logger(lane string) zerolog.Logger {
	return log.With().Str("lane", lane).Str("repo", s.key.repo).Str("commit", s.key.sha).
		Str("context", s.key.context).Int64("deployment", s.key.deployment).Str("state", s.state).Logger()
}

// rateLimited reports whether err is a rate limit, and how long to wait.
func (t statusTimings) rateLimited(err error, limitedInARow int, now time.Time) (time.Duration, bool) {
	growing := t.maxPause
	if limitedInARow < maxDoublings {
		growing = min(t.rateLimitWait<<limitedInARow, t.maxPause)
	}

	if secondary, ok := errors.AsType[*github.AbuseRateLimitError](err); ok {
		if secondary.RetryAfter != nil && *secondary.RetryAfter > 0 {
			return *secondary.RetryAfter, true
		}
		return growing, true
	}
	if primary, ok := errors.AsType[*github.RateLimitError](err); ok {
		if reset := primary.Rate.Reset.Time; reset.After(now) {
			return reset.Sub(now) + time.Second, true
		}
		return growing, true
	}
	if resp, ok := errors.AsType[*github.ErrorResponse](err); ok && resp.Response != nil {
		code := resp.Response.StatusCode
		if code == http.StatusTooManyRequests ||
			(code == http.StatusForbidden && strings.Contains(strings.ToLower(resp.Message), "rate limit")) {
			return growing, true
		}
	}
	return 0, false
}

// retryable reports whether sending again may help: GitHub failed, or the
// request got no answer. A net.Error covers failed connections and timeouts,
// including a request that ran past its context's deadline.
func retryable(err error) bool {
	if resp, ok := errors.AsType[*github.ErrorResponse](err); ok {
		return resp.Response == nil || resp.Response.StatusCode >= http.StatusInternalServerError
	}
	_, ok := errors.AsType[net.Error](err)
	return ok
}

// idle reports whether no lane has a status to send.
func (r *statusLaneRegistry) idle() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, l := range r.lanes {
		l.mu.Lock()
		sending := l.sending
		l.mu.Unlock()
		if sending {
			return false
		}
	}
	return true
}
