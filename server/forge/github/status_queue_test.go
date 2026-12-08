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
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-github/v93/github"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.woodpecker-ci.org/woodpecker/v3/server"
	"go.woodpecker-ci.org/woodpecker/v3/server/model"
)

var fastStatusTimings = statusTimings{
	interval:      time.Millisecond,
	rateLimitWait: 20 * time.Millisecond,
	maxPause:      100 * time.Millisecond,
	retryDelay:    5 * time.Millisecond,
	maxRetryDelay: 20 * time.Millisecond,
	retryWindow:   time.Minute,
	sendTimeout:   5 * time.Second,
}

func waitForStatuses(t *testing.T, r *statusLaneRegistry) {
	t.Helper()
	require.Eventually(t, r.idle, 30*time.Second, time.Millisecond, "statuses still queued")
}

// sentLog records what a lane sent, in order.
type sentLog struct {
	mu   sync.Mutex
	sent []string
	at   []time.Time
}

func (s *sentLog) add(what string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sent = append(s.sent, what)
	s.at = append(s.at, time.Now())
}

func (s *sentLog) list() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.sent...)
}

func (s *sentLog) times() []time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]time.Time(nil), s.at...)
}

// status returns a status of context name in state, which runs result when
// it is sent: nil sends it, an error fails the send.
func status(log *sentLog, name, state string, result func() error) *queuedStatus {
	return &queuedStatus{
		key:    statusKey{repo: "o/r", sha: "sha", context: name},
		state:  state,
		final:  finalState(model.StatusValue(state)),
		queued: time.Now(),
		send: func(context.Context) error {
			if result != nil {
				if err := result(); err != nil {
					return err
				}
			}
			log.add(name + "=" + state)
			return nil
		},
	}
}

// blockedLane returns a lane whose first send waits for release, so the test
// can queue up statuses behind it.
func blockedLane(t *testing.T, timings statusTimings, log *sentLog) (l *statusLane, release func()) {
	t.Helper()
	l = newStatusLaneRegistry(timings).lane(t.Name())
	gate := make(chan struct{})
	l.enqueue(status(log, "first", "success", func() error {
		<-gate
		return nil
	}))
	require.Eventually(t, func() bool {
		l.mu.Lock()
		defer l.mu.Unlock()
		return len(l.queue) == 0 // taken off the queue: being sent
	}, 5*time.Second, time.Millisecond)
	return l, func() { close(gate) }
}

func waitIdle(t *testing.T, l *statusLane) {
	t.Helper()
	require.Eventually(t, func() bool {
		l.mu.Lock()
		defer l.mu.Unlock()
		return !l.sending
	}, 30*time.Second, time.Millisecond, "lane still sending")
}

// statusRequest is the request go-github attaches to the response in its
// errors.
func statusRequest() *http.Request {
	return httptest.NewRequest(http.MethodPost, "https://api.github.com/repos/o/r/statuses/sha", nil)
}

func secondaryRateLimit(retryAfter *time.Duration) error {
	return &github.AbuseRateLimitError{
		Response:   &http.Response{StatusCode: http.StatusForbidden, Request: statusRequest()},
		Message:    "You have exceeded a secondary rate limit.",
		RetryAfter: retryAfter,
	}
}

func responseError(code int) error {
	return &github.ErrorResponse{
		Response: &http.Response{StatusCode: code, Request: statusRequest()},
		Message:  http.StatusText(code),
	}
}

// failing returns a result func that fails the first n sends with err.
func failing(n int, err error) func() error {
	var mu sync.Mutex
	return func() error {
		mu.Lock()
		defer mu.Unlock()
		if n > 0 {
			n--
			return err
		}
		return nil
	}
}

func TestStatusLaneSendsOnlyTheLatestState(t *testing.T) {
	log := &sentLog{}
	l, release := blockedLane(t, fastStatusTimings, log)

	l.enqueue(status(log, "a", "pending", nil))
	l.enqueue(status(log, "b", "pending", nil))
	l.enqueue(status(log, "a", "running", nil))
	l.enqueue(status(log, "a", "success", nil))
	release()
	waitIdle(t, l)

	// a's final state goes first, and its older states are never sent
	assert.Equal(t, []string{"first=success", "a=success", "b=pending"}, log.list())
}

func TestStatusLaneSendsFinalStatesFirst(t *testing.T) {
	log := &sentLog{}
	l, release := blockedLane(t, fastStatusTimings, log)

	l.enqueue(status(log, "a", "pending", nil))
	l.enqueue(status(log, "b", "running", nil))
	l.enqueue(status(log, "c", "failure", nil))
	l.enqueue(status(log, "d", "pending", nil))
	l.enqueue(status(log, "e", "success", nil))
	release()
	waitIdle(t, l)

	assert.Equal(t, []string{"first=success", "c=failure", "e=success", "a=pending", "b=running", "d=pending"}, log.list())
}

func TestStatusLaneKeepsItsPace(t *testing.T) {
	timings := fastStatusTimings
	timings.interval = 30 * time.Millisecond
	log := &sentLog{}
	l := newStatusLaneRegistry(timings).lane(t.Name())

	for i := range 4 {
		l.enqueue(status(log, fmt.Sprint(i), "success", nil))
	}
	waitIdle(t, l)

	at := log.times()
	require.Len(t, at, 4)
	for i := 1; i < len(at); i++ {
		assert.GreaterOrEqual(t, at[i].Sub(at[i-1]), timings.interval)
	}
}

func TestStatusLaneWaitsOutARateLimit(t *testing.T) {
	t.Run("as long as github asks", func(t *testing.T) {
		timings := fastStatusTimings
		timings.rateLimitWait = time.Millisecond
		log := &sentLog{}
		l := newStatusLaneRegistry(timings).lane(t.Name())

		retryAfter := 150 * time.Millisecond
		limited := time.Now()
		l.enqueue(status(log, "a", "success", failing(1, secondaryRateLimit(&retryAfter))))
		l.enqueue(status(log, "b", "success", nil))
		waitIdle(t, l)

		// the refused status is sent again, and the whole lane waited
		assert.ElementsMatch(t, []string{"a=success", "b=success"}, log.list())
		for _, at := range log.times() {
			assert.GreaterOrEqual(t, at.Sub(limited), retryAfter)
		}
	})

	t.Run("longer each time without a retry-after", func(t *testing.T) {
		timings := fastStatusTimings
		timings.rateLimitWait = 40 * time.Millisecond
		timings.maxPause = time.Second
		log := &sentLog{}
		l := newStatusLaneRegistry(timings).lane(t.Name())

		start := time.Now()
		l.enqueue(status(log, "a", "success", failing(2, secondaryRateLimit(nil))))
		waitIdle(t, l)

		assert.Equal(t, []string{"a=success"}, log.list())
		// 40ms, then 80ms
		assert.GreaterOrEqual(t, log.times()[0].Sub(start), 120*time.Millisecond)
	})

	t.Run("until the primary limit resets", func(t *testing.T) {
		log := &sentLog{}
		l := newStatusLaneRegistry(fastStatusTimings).lane(t.Name())

		reset := time.Now().Add(200 * time.Millisecond)
		l.enqueue(status(log, "a", "success", failing(1, &github.RateLimitError{
			Rate:     github.Rate{Reset: github.Timestamp{Time: reset}},
			Response: &http.Response{StatusCode: http.StatusForbidden, Request: statusRequest()},
		})))
		waitIdle(t, l)

		assert.Equal(t, []string{"a=success"}, log.list())
		assert.True(t, log.times()[0].After(reset))
	})

	t.Run("on a 429 or a rate limit message go-github does not recognize", func(t *testing.T) {
		log := &sentLog{}
		l := newStatusLaneRegistry(fastStatusTimings).lane(t.Name())

		l.enqueue(status(log, "a", "success", failing(1, responseError(http.StatusTooManyRequests))))
		l.enqueue(status(log, "b", "success", failing(1, &github.ErrorResponse{
			Response: &http.Response{StatusCode: http.StatusForbidden, Request: statusRequest()},
			Message:  "You have exceeded a secondary rate limit",
		})))
		waitIdle(t, l)

		assert.ElementsMatch(t, []string{"a=success", "b=success"}, log.list())
	})
}

func TestStatusLaneRetriesServerAndNetworkErrors(t *testing.T) {
	log := &sentLog{}
	l := newStatusLaneRegistry(fastStatusTimings).lane(t.Name())

	l.enqueue(status(log, "a", "success", failing(3, responseError(http.StatusBadGateway))))
	l.enqueue(status(log, "b", "success", failing(2, &url.Error{
		Op: http.MethodPost, URL: "https://api.github.com/repos/o/r/statuses/sha", Err: errors.New("connection reset by peer"),
	})))
	l.enqueue(status(log, "c", "success", nil))
	// go-github returns the context's error for a request that hung
	l.enqueue(status(log, "d", "success", failing(1, context.DeadlineExceeded)))
	waitIdle(t, l)

	assert.ElementsMatch(t, []string{"a=success", "b=success", "c=success", "d=success"}, log.list())
	// a failing status does not hold up the others
	assert.Equal(t, "c=success", log.list()[0])
}

func TestStatusLaneDropsWhatSendingAgainCannotFix(t *testing.T) {
	log := &sentLog{}
	l := newStatusLaneRegistry(fastStatusTimings).lane(t.Name())

	calls := 0
	l.enqueue(status(log, "a", "success", func() error {
		calls++
		return responseError(http.StatusUnprocessableEntity)
	}))
	l.enqueue(status(log, "b", "success", nil))
	waitIdle(t, l)

	assert.Equal(t, []string{"b=success"}, log.list())
	assert.Equal(t, 1, calls)
}

func TestStatusLaneSendsANewerStateInsteadOfRetrying(t *testing.T) {
	log := &sentLog{}
	l := newStatusLaneRegistry(fastStatusTimings).lane(t.Name())

	failed := make(chan struct{})
	retry := make(chan struct{})
	l.enqueue(status(log, "a", "running", func() error {
		select {
		case <-failed:
		default:
			close(failed)
			<-retry // the newer state is queued while this send fails
		}
		return responseError(http.StatusBadGateway)
	}))
	<-failed
	l.enqueue(status(log, "a", "success", nil))
	close(retry)
	waitIdle(t, l)

	assert.Equal(t, []string{"a=success"}, log.list())
}

func TestStatusLaneGivesUpEventually(t *testing.T) {
	timings := fastStatusTimings
	// retries far closer together than the window, even on a busy machine
	timings.retryDelay = time.Millisecond
	timings.maxRetryDelay = 2 * time.Millisecond
	timings.retryWindow = 300 * time.Millisecond
	log := &sentLog{}
	l := newStatusLaneRegistry(timings).lane(t.Name())

	l.enqueue(status(log, "a", "success", func() error { return responseError(http.StatusBadGateway) }))
	waitIdle(t, l)

	assert.Empty(t, log.list())
}

func TestStatusLanesAreKeyedByTheRepositorysUser(t *testing.T) {
	c := &client{API: "https://api.github.com/"}
	assert.Equal(t, c.statusLaneName(&model.Repo{Owner: "a", UserID: 1}), c.statusLaneName(&model.Repo{Owner: "b", UserID: 1}),
		"a user's token posts for every repository the user activated")
	assert.NotEqual(t, c.statusLaneName(&model.Repo{Owner: "a", UserID: 1}), c.statusLaneName(&model.Repo{Owner: "a", UserID: 2}))
	assert.NotEqual(t, c.statusLaneName(&model.Repo{UserID: 1}),
		(&client{API: "https://ghe.example.com/api/v3/"}).statusLaneName(&model.Repo{UserID: 1}))

	// a forge client replaced by the forge manager keeps the lanes of the old one
	assert.Same(t, (&client{}).statusLanes().lane("x"), (&client{}).statusLanes().lane("x"))
}

// useStatusContexts sets the server's default status context, which gives
// each workflow a status of its own.
func useStatusContexts(t *testing.T) {
	t.Helper()
	context, format := server.Config.Server.StatusContext, server.Config.Server.StatusContextFormat
	t.Cleanup(func() {
		server.Config.Server.StatusContext, server.Config.Server.StatusContextFormat = context, format
	})
	server.Config.Server.StatusContext = "ci/woodpecker"
	server.Config.Server.StatusContextFormat = "{{ .context }}/{{ .event }}/{{ .workflow }}{{if not (eq .axis_id 0)}}/{{.axis_id}}{{end}}"
}

// fakeStatusAPI answers status posts like GitHub does under load: after each
// limit posts it refuses posts with a secondary rate limit for penalty, and it
// fails some posts with a 502 first.
type fakeStatusAPI struct {
	limit      int
	penalty    time.Duration
	retryAfter string
	fail502    map[string]int // "context=state" -> 502s to answer first

	mu            sync.Mutex
	latest        map[string]string
	accepted      int
	refused       int
	sinceLimited  int
	blockedUntil  time.Time
	inFlight      int
	maxConcurrent int
}

func (f *fakeStatusAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || !strings.Contains(r.URL.Path, "/statuses/") {
		http.NotFound(w, r)
		return
	}
	var body struct {
		State   string `json:"state"`
		Context string `json:"context"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	f.mu.Lock()
	f.inFlight++
	f.maxConcurrent = max(f.maxConcurrent, f.inFlight)
	f.mu.Unlock()
	time.Sleep(time.Millisecond) // overlapping posts must overlap here
	f.mu.Lock()
	defer f.mu.Unlock()
	f.inFlight--

	now := time.Now()
	limited := now.Before(f.blockedUntil)
	if !limited {
		f.sinceLimited++
		if f.sinceLimited > f.limit {
			f.sinceLimited = 0
			f.blockedUntil = now.Add(f.penalty)
			limited = true
		}
	}
	if limited {
		f.refused++
		if f.retryAfter != "" {
			w.Header().Set("Retry-After", f.retryAfter)
		}
		writeSecondaryRateLimit(w)
		return
	}
	if key := body.Context + "=" + body.State; f.fail502[key] > 0 {
		f.fail502[key]--
		http.Error(w, "Server Error", http.StatusBadGateway)
		return
	}
	if f.latest == nil {
		f.latest = make(map[string]string)
	}
	f.latest[body.Context] = body.State
	f.accepted++
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_, _ = w.Write([]byte(`{"id":1}`))
}

// A pipeline with many workflows posts a status per workflow when it starts,
// when each workflow runs and when it ends, faster than GitHub accepts. Every
// check must still end with its workflow's result.
func TestStatusBurstOfABigPipelineEndsWithEveryResult(t *testing.T) {
	const workflows = 146
	useStatusContexts(t)
	api := &fakeStatusAPI{
		limit:   40,
		penalty: 100 * time.Millisecond,
		fail502: map[string]int{"ci/woodpecker/pr/wf-7=success": 2, "ci/woodpecker/pr/wf-99=failure": 1},
	}
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)

	f, err := New(1, Opts{URL: srv.URL})
	require.NoError(t, err)
	c, _ := f.(*client)
	c.statuses = newStatusLaneRegistry(fastStatusTimings)

	user := &model.User{ID: 1, Login: "octocat", AccessToken: "token"}
	repo := &model.Repo{ID: 1, Owner: "octocat", Name: "hello", FullName: "octocat/hello"}
	pipeline := &model.Pipeline{Number: 5, Event: model.EventPull, Commit: "6dcb09b5b57875f334f61aebed695e2e4193db5e"}
	result := func(i int) model.StatusValue {
		if i%10 == 9 {
			return model.StatusFailure
		}
		return model.StatusSuccess
	}

	post := func(i int, state model.StatusValue) {
		assert.NoError(t, c.Status(t.Context(), user, repo, pipeline, &model.Workflow{ID: int64(i), Name: fmt.Sprintf("wf-%d", i), State: state}))
	}
	for i := range workflows {
		post(i, model.StatusPending)
	}
	for i := range workflows {
		post(i, model.StatusRunning)
	}
	for i := range workflows {
		post(i, result(i))
	}
	waitForStatuses(t, c.statuses)

	api.mu.Lock()
	defer api.mu.Unlock()
	for i := range workflows {
		assert.Equal(t, convertStatus(result(i)), api.latest[fmt.Sprintf("ci/woodpecker/pr/wf-%d", i)], "workflow %d", i)
	}
	assert.Positive(t, api.refused, "the test must hit the rate limit")
	assert.Equal(t, 1, api.maxConcurrent, "statuses are posted one at a time")
	assert.Less(t, api.accepted, 3*workflows, "superseded states are not posted")
}

func TestStatusKeepsTheUserItWasGiven(t *testing.T) {
	api := &fakeStatusAPI{limit: 1000}
	var tokens []string
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		tokens = append(tokens, r.Header.Get("Authorization"))
		mu.Unlock()
		api.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)

	f, err := New(1, Opts{URL: srv.URL})
	require.NoError(t, err)
	c, _ := f.(*client)
	c.statuses = newStatusLaneRegistry(fastStatusTimings)

	user := &model.User{ID: 1, AccessToken: "first"}
	repo := &model.Repo{Owner: "octocat", Name: "hello", FullName: "octocat/hello"}
	require.NoError(t, c.Status(t.Context(), user, repo, &model.Pipeline{Commit: "abc", Event: model.EventPush}, &model.Workflow{Name: "a", State: model.StatusSuccess}))
	// the caller is done with its user once Status returns
	user.AccessToken = "changed later"
	waitForStatuses(t, c.statuses)

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []string{"Bearer first"}, tokens)
}

// writeSecondaryRateLimit answers like GitHub does when it refuses a request
// for its secondary rate limit.
func writeSecondaryRateLimit(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusForbidden)
	_, _ = w.Write([]byte(`{"message":"You have exceeded a secondary rate limit. Please wait a few minutes before you try again.",` +
		`"documentation_url":"https://docs.github.com/rest/overview/rate-limits-for-the-rest-api#about-secondary-rate-limits"}`))
}

func TestStatusLaneKeepsTheQueuePlaceOfAReplacedState(t *testing.T) {
	log := &sentLog{}
	l, release := blockedLane(t, fastStatusTimings, log)

	l.enqueue(status(log, "a", "pending", nil))
	l.enqueue(status(log, "b", "pending", nil))
	l.enqueue(status(log, "a", "running", nil))
	release()
	waitIdle(t, l)

	assert.Equal(t, []string{"first=success", "a=running", "b=pending"}, log.list())
}

func TestStatusLaneRetriesLaterEachTime(t *testing.T) {
	timings := fastStatusTimings
	timings.retryDelay = 20 * time.Millisecond
	timings.maxRetryDelay = time.Second
	log := &sentLog{}
	l := newStatusLaneRegistry(timings).lane(t.Name())

	start := time.Now()
	l.enqueue(status(log, "a", "success", failing(3, responseError(http.StatusBadGateway))))
	waitIdle(t, l)

	// 20ms, 40ms, then 80ms
	assert.GreaterOrEqual(t, log.times()[0].Sub(start), 140*time.Millisecond)
}

func TestStatusLaneForgetsPastRateLimitsOnceASendWorks(t *testing.T) {
	timings := fastStatusTimings
	timings.rateLimitWait = 40 * time.Millisecond
	timings.maxPause = time.Second
	log := &sentLog{}
	l := newStatusLaneRegistry(timings).lane(t.Name())

	l.enqueue(status(log, "a", "success", failing(2, secondaryRateLimit(nil))))
	waitIdle(t, l)
	queued := time.Now()
	l.enqueue(status(log, "b", "success", failing(1, secondaryRateLimit(nil))))
	waitIdle(t, l)

	// b waits 40ms like a's first refusal did, not 160ms after a's two
	assert.Less(t, log.times()[1].Sub(queued), 120*time.Millisecond)
}

func TestStatusLaneSendsANewStatusWhileOthersWaitToRetry(t *testing.T) {
	timings := fastStatusTimings
	timings.retryDelay = time.Second
	timings.maxRetryDelay = time.Second
	log := &sentLog{}
	l := newStatusLaneRegistry(timings).lane(t.Name())

	failed := make(chan struct{})
	var once sync.Once
	l.enqueue(status(log, "a", "success", func() error {
		once.Do(func() { close(failed) })
		return responseError(http.StatusBadGateway)
	}))
	<-failed
	// a is back in the queue, waiting for its retry, and the lane sleeps
	require.Eventually(t, func() bool {
		l.mu.Lock()
		defer l.mu.Unlock()
		return len(l.queue) == 1
	}, 5*time.Second, time.Millisecond)
	time.Sleep(50 * time.Millisecond)
	queued := time.Now()
	l.enqueue(status(log, "b", "success", nil))
	require.Eventually(t, func() bool { return len(log.list()) == 1 }, 5*time.Second, time.Millisecond)

	assert.Equal(t, []string{"b=success"}, log.list())
	assert.Less(t, log.times()[0].Sub(queued), 500*time.Millisecond, "b waited for a's retry")
}

func TestStatusLaneDropsErrorsThatAreNotAboutTheConnection(t *testing.T) {
	log := &sentLog{}
	l := newStatusLaneRegistry(fastStatusTimings).lane(t.Name())

	calls := 0
	l.enqueue(status(log, "a", "success", func() error {
		calls++
		return errors.New("cannot build the client")
	}))
	waitIdle(t, l)

	assert.Equal(t, 1, calls)
	assert.Empty(t, log.list())
}

// statusRequests records the status posts a fake GitHub got, in order.
type statusRequests struct {
	mu    sync.Mutex
	posts []string
}

func (s *statusRequests) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body struct {
		State   string `json:"state"`
		Context string `json:"context"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	s.mu.Lock()
	s.posts = append(s.posts, strings.TrimPrefix(r.URL.Path, "/api/v3/repos/")+" "+body.Context+" "+body.State)
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_, _ = w.Write([]byte(`{"id":1}`))
}

func (s *statusRequests) list() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.posts...)
}

// Statuses of different repositories, commits or deployments are different
// statuses, and a deployment's final state is sent before pending commit
// statuses.
func TestStatusKeepsDifferentStatusesApart(t *testing.T) {
	useStatusContexts(t)
	got := &statusRequests{}
	srv := httptest.NewServer(got)
	t.Cleanup(srv.Close)
	f, err := New(1, Opts{URL: srv.URL})
	require.NoError(t, err)
	c, _ := f.(*client)
	c.statuses = newStatusLaneRegistry(fastStatusTimings)

	user := &model.User{ID: 1, AccessToken: "token"}
	repo := &model.Repo{ID: 1, Owner: "octocat", Name: "hello", FullName: "octocat/hello"}
	// hold the lane, so everything below is queued together
	_, release := blockedLaneOf(t, c.statuses.lane(c.statusLaneName(repo)))
	for _, sha := range []string{"c1", "c2"} {
		require.NoError(t, c.Status(t.Context(), user, repo, &model.Pipeline{Commit: sha, Event: model.EventPush},
			&model.Workflow{Name: "test", State: model.StatusPending}))
	}
	other := &model.Repo{ID: 2, Owner: "octocat", Name: "other", FullName: "octocat/other"}
	require.NoError(t, c.Status(t.Context(), user, other, &model.Pipeline{Commit: "c1", Event: model.EventPush},
		&model.Workflow{Name: "test", State: model.StatusPending}))
	for _, id := range []string{"42", "43"} {
		require.NoError(t, c.Status(t.Context(), user, repo, &model.Pipeline{
			Number: 1, Event: model.EventDeploy, Status: model.StatusSuccess,
			ForgeURL: "https://api.github.com/repos/octocat/hello/deployments/" + id,
		}, nil))
	}
	release()
	waitForStatuses(t, c.statuses)

	assert.Equal(t, []string{
		"octocat/hello/deployments/42/statuses  success", "octocat/hello/deployments/43/statuses  success",
		"octocat/hello/statuses/c1 ci/woodpecker/push/test pending", "octocat/hello/statuses/c2 ci/woodpecker/push/test pending",
		"octocat/other/statuses/c1 ci/woodpecker/push/test pending",
	}, got.list())
}

// Approving, declining, canceling and restarting a pipeline post with the
// token of the user who did it, everything else with the repository's user.
// A status posted both ways must still end with the state posted last.
func TestStatusPostsWithDifferentUsersStayInOrder(t *testing.T) {
	useStatusContexts(t)
	var mu sync.Mutex
	refused := false
	var states []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			State string `json:"state"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		defer mu.Unlock()
		if !refused {
			refused = true
			writeSecondaryRateLimit(w)
			return
		}
		states = append(states, body.State)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":1}`))
	}))
	t.Cleanup(srv.Close)
	f, err := New(1, Opts{URL: srv.URL})
	require.NoError(t, err)
	c, _ := f.(*client)
	c.statuses = newStatusLaneRegistry(fastStatusTimings)

	repo := &model.Repo{ID: 1, UserID: 1, Owner: "octocat", Name: "hello", FullName: "octocat/hello"}
	pipeline := &model.Pipeline{Number: 3, Commit: "c1", Event: model.EventPull}
	approver := &model.User{ID: 2, AccessToken: "approver"}
	owner := &model.User{ID: 1, AccessToken: "owner"}

	// the approver's post is refused, and waits out the rate limit
	require.NoError(t, c.Status(t.Context(), approver, repo, pipeline, &model.Workflow{Name: "test", State: model.StatusPending}))
	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return refused
	}, 5*time.Second, time.Millisecond)
	// meanwhile the workflow ends, and the agent's report posts its result
	require.NoError(t, c.Status(t.Context(), owner, repo, pipeline, &model.Workflow{Name: "test", State: model.StatusSuccess}))
	waitForStatuses(t, c.statuses)

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []string{"success"}, states)
}

// blockedLaneOf holds l with a send that waits for release.
func blockedLaneOf(t *testing.T, l *statusLane) (*statusLane, func()) {
	t.Helper()
	gate := make(chan struct{})
	l.enqueue(&queuedStatus{
		key:    statusKey{repo: "blocker"},
		queued: time.Now(),
		send: func(context.Context) error {
			<-gate
			return nil
		},
	})
	require.Eventually(t, func() bool {
		l.mu.Lock()
		defer l.mu.Unlock()
		return len(l.queue) == 0
	}, 5*time.Second, time.Millisecond)
	var once sync.Once
	return l, func() { once.Do(func() { close(gate) }) }
}
