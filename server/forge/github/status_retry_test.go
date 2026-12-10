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
	"slices"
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

// fakeStatusAPI answers status posts like GitHub does under load: after each
// limit posts it refuses posts with a secondary rate limit for penalty. Posts
// counted in fail ("context=state") get a 502 first, the ones in reject a 422.
type fakeStatusAPI struct {
	limit      int
	penalty    time.Duration
	window     time.Duration // with window, refuse beyond limit posts per window instead
	retryAfter string
	fail       map[string]int
	reject     map[string]int
	drop       map[string]int // close the connection without an answer

	mu           sync.Mutex
	posts        []string // "context=state" of every post, in order
	at           []time.Time
	tokens       []string
	latest       map[string]string
	refused      int
	sinceLimited int
	blockedUntil time.Time
}

func (f *fakeStatusAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || !strings.Contains(r.URL.Path+"/", "/statuses/") {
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
	defer f.mu.Unlock()
	post := body.Context + "=" + body.State
	f.posts = append(f.posts, post)
	f.at = append(f.at, time.Now())
	f.tokens = append(f.tokens, r.Header.Get("Authorization"))
	if f.drop[post] > 0 {
		f.drop[post]--
		conn, _, err := http.NewResponseController(w).Hijack()
		if err == nil {
			_ = conn.Close()
		}
		return
	}

	now := time.Now()
	limited := now.Before(f.blockedUntil)
	if f.window > 0 {
		recent := 0
		for _, at := range f.at {
			if now.Sub(at) < f.window {
				recent++
			}
		}
		limited = recent > f.limit
	} else if !limited && f.limit > 0 {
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
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"message":"You have exceeded a secondary rate limit. Please wait a few minutes before you try again.",` +
			`"documentation_url":"https://docs.github.com/rest/overview/rate-limits-for-the-rest-api#about-secondary-rate-limits"}`))
		return
	}
	if f.fail[post] > 0 {
		f.fail[post]--
		http.Error(w, http.StatusText(http.StatusBadGateway), http.StatusBadGateway)
		return
	}
	if f.reject[post] > 0 {
		f.reject[post]--
		http.Error(w, http.StatusText(http.StatusUnprocessableEntity), http.StatusUnprocessableEntity)
		return
	}
	if f.latest == nil {
		f.latest = make(map[string]string)
	}
	f.latest[body.Context] = body.State
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_, _ = w.Write([]byte(`{"id":1}`))
}

func (f *fakeStatusAPI) state(context string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.latest[context]
}

func (f *fakeStatusAPI) count(post string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, p := range f.posts {
		if p == post {
			n++
		}
	}
	return n
}

// statusTestEnv is a GitHub client against api, with the status context
// format of a default server and short retry waits.
func statusTestEnv(t *testing.T, api *fakeStatusAPI) (*client, *model.User, *model.Repo) {
	t.Helper()
	context, format := server.Config.Server.StatusContext, server.Config.Server.StatusContextFormat
	server.Config.Server.StatusContext = "ci/woodpecker"
	server.Config.Server.StatusContextFormat = "{{ .context }}/{{ .event }}/{{ .workflow }}{{if not (eq .axis_id 0)}}/{{.axis_id}}{{end}}"
	statusRetriesMu.Lock()
	wait, spacing := statusRetryWait, statusRetrySpacing
	statusRetryWait, statusRetrySpacing = 20*time.Millisecond, 5*time.Millisecond
	statusRetriesMu.Unlock()
	srv := httptest.NewServer(api)
	t.Cleanup(func() {
		srv.Close()
		server.Config.Server.StatusContext, server.Config.Server.StatusContextFormat = context, format
		statusRetriesMu.Lock()
		statusRetryWait, statusRetrySpacing = wait, spacing
		statusRetriesMu.Unlock()
	})
	f, err := New(1, Opts{URL: srv.URL})
	require.NoError(t, err)
	c, _ := f.(*client)
	// a repo of its own, so retries of other tests don't interfere
	repo := &model.Repo{ID: 1, Owner: "octocat", Name: strings.ToLower(t.Name()), FullName: "octocat/" + strings.ToLower(t.Name())}
	return c, &model.User{ID: 1, AccessToken: "token"}, repo
}

func postWorkflow(t *testing.T, c *client, user *model.User, repo *model.Repo, name string, state model.StatusValue) error {
	t.Helper()
	return c.Status(t.Context(), user, repo, &model.Pipeline{Number: 1, Event: model.EventPull, Commit: "6dcb09b5b57875f334f61aebed695e2e4193db5e"},
		&model.Workflow{Name: name, State: state})
}

func TestStatusSendsARefusedFinalStatusAgain(t *testing.T) {
	api := &fakeStatusAPI{fail: map[string]int{"ci/woodpecker/pr/test=success": 2}}
	c, user, repo := statusTestEnv(t, api)

	assert.Error(t, postWorkflow(t, c, user, repo, "test", model.StatusSuccess))
	assert.Eventually(t, func() bool { return api.state("ci/woodpecker/pr/test") == "success" }, 10*time.Second, 5*time.Millisecond)
	assert.Equal(t, 3, api.count("ci/woodpecker/pr/test=success"))
}

func TestStatusSendsAFinalStatusAgainAfterARateLimit(t *testing.T) {
	api := &fakeStatusAPI{limit: 1, penalty: 50 * time.Millisecond}
	c, user, repo := statusTestEnv(t, api)

	assert.NoError(t, postWorkflow(t, c, user, repo, "a", model.StatusSuccess))
	assert.Error(t, postWorkflow(t, c, user, repo, "b", model.StatusFailure))
	assert.Eventually(t, func() bool { return api.state("ci/woodpecker/pr/b") == "failure" }, 10*time.Second, 5*time.Millisecond)
}

func TestStatusDoesNotSendAgain(t *testing.T) {
	t.Run("a pending status, which a later state replaces", func(t *testing.T) {
		api := &fakeStatusAPI{fail: map[string]int{"ci/woodpecker/pr/test=pending": 1}}
		c, user, repo := statusTestEnv(t, api)

		assert.Error(t, postWorkflow(t, c, user, repo, "test", model.StatusRunning))
		time.Sleep(200 * time.Millisecond)
		assert.Equal(t, 1, api.count("ci/woodpecker/pr/test=pending"))
	})

	t.Run("a status github rejects for what it is", func(t *testing.T) {
		api := &fakeStatusAPI{reject: map[string]int{"ci/woodpecker/pr/test=failure": 1}}
		c, user, repo := statusTestEnv(t, api)

		assert.Error(t, postWorkflow(t, c, user, repo, "test", model.StatusFailure))
		time.Sleep(200 * time.Millisecond)
		assert.Equal(t, 1, api.count("ci/woodpecker/pr/test=failure"))
	})

	t.Run("a status a newer post replaced", func(t *testing.T) {
		api := &fakeStatusAPI{fail: map[string]int{"ci/woodpecker/pr/test=success": 1}}
		c, user, repo := statusTestEnv(t, api)

		assert.Error(t, postWorkflow(t, c, user, repo, "test", model.StatusSuccess))
		// the pipeline is restarted on the same commit before the retry
		assert.NoError(t, postWorkflow(t, c, user, repo, "test", model.StatusPending))
		time.Sleep(200 * time.Millisecond)
		assert.Equal(t, "pending", api.state("ci/woodpecker/pr/test"))
		assert.Equal(t, 1, api.count("ci/woodpecker/pr/test=success"))
	})
}

func TestStatusGivesUpAfterSomeRetries(t *testing.T) {
	api := &fakeStatusAPI{fail: map[string]int{"ci/woodpecker/pr/test=success": 100}}
	c, user, repo := statusTestEnv(t, api)

	assert.Error(t, postWorkflow(t, c, user, repo, "test", model.StatusSuccess))
	assert.Eventually(t, func() bool {
		statusRetriesMu.Lock()
		defer statusRetriesMu.Unlock()
		return len(pendingRetries) == 0 && api.count("ci/woodpecker/pr/test=success") == 1+statusRetries
	}, 10*time.Second, 5*time.Millisecond)
	time.Sleep(100 * time.Millisecond)
	assert.Equal(t, 1+statusRetries, api.count("ci/woodpecker/pr/test=success"))
}

// A pipeline with many workflows posts a status per workflow when it starts,
// when each workflow runs and when it ends, faster than GitHub takes them.
// Every check must still end with its workflow's result.
func TestStatusBurstOfABigPipelineEndsWithEveryResult(t *testing.T) {
	const workflows = 146
	api := &fakeStatusAPI{limit: 40, window: 100 * time.Millisecond, fail: map[string]int{"ci/woodpecker/pr/wf-7=success": 2}}
	c, user, repo := statusTestEnv(t, api)
	result := func(i int) model.StatusValue {
		if i%10 == 9 {
			return model.StatusFailure
		}
		return model.StatusSuccess
	}

	for _, state := range []model.StatusValue{model.StatusPending, model.StatusRunning} {
		for i := range workflows {
			_ = postWorkflow(t, c, user, repo, fmt.Sprintf("wf-%d", i), state)
		}
	}
	for i := range workflows {
		_ = postWorkflow(t, c, user, repo, fmt.Sprintf("wf-%d", i), result(i))
	}

	assert.Eventually(t, func() bool {
		for i := range workflows {
			if api.state(fmt.Sprintf("ci/woodpecker/pr/wf-%d", i)) != convertStatus(result(i)) {
				return false
			}
		}
		return true
	}, 30*time.Second, 10*time.Millisecond, "a check did not end with its workflow's result")
	assert.Positive(t, api.refused, "the test must hit the rate limit")
}

func (f *fakeStatusAPI) times(post string) []time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	var at []time.Time
	for i, p := range f.posts {
		if p == post {
			at = append(at, f.at[i])
		}
	}
	return at
}

func setRetryTimings(t *testing.T, wait, spacing time.Duration) {
	t.Helper()
	statusRetriesMu.Lock()
	statusRetryWait, statusRetrySpacing = wait, spacing
	statusRetriesMu.Unlock()
}

func TestStatusRetryAfterClassifiesErrors(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "https://api.github.com/repos/o/r/statuses/sha", nil)
	ghErr := func(code int, message string) error {
		return &github.ErrorResponse{Response: &http.Response{StatusCode: code, Request: req}, Message: message}
	}
	wait := 3 * time.Second
	tests := []struct {
		name  string
		err   error
		retry bool
		wait  time.Duration
	}{
		{"secondary rate limit with retry-after", &github.AbuseRateLimitError{Response: &http.Response{StatusCode: 403, Request: req}, RetryAfter: &wait}, true, wait},
		{"secondary rate limit", &github.AbuseRateLimitError{Response: &http.Response{StatusCode: 403, Request: req}}, true, 0},
		{"429", ghErr(429, ""), true, 0},
		{"403 about a rate limit", ghErr(403, "You have exceeded a secondary rate limit"), true, 0},
		{"500", ghErr(500, ""), true, 0},
		{"502", ghErr(502, ""), true, 0},
		{"no response", &github.ErrorResponse{}, true, 0},
		{"connection failed", &url.Error{Op: "Post", URL: "https://api.github.com", Err: errors.New("dial tcp: lookup api.github.com: server misbehaving")}, true, 0},
		{"timeout", context.DeadlineExceeded, true, 0},
		{"caller gave up", fmt.Errorf("post: %w", context.Canceled), true, 0},
		{"403 forbidden", ghErr(403, "Resource not accessible by integration"), false, 0},
		{"404", ghErr(404, ""), false, 0},
		{"422", ghErr(422, ""), false, 0},
		{"anything else", errors.New("cannot build the client"), false, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wait, retry := retryAfter(tt.err)
			assert.Equal(t, tt.retry, retry)
			assert.Equal(t, tt.wait, wait)
		})
	}

	t.Run("primary rate limit until its reset", func(t *testing.T) {
		wait, retry := retryAfter(&github.RateLimitError{
			Rate:     github.Rate{Reset: github.Timestamp{Time: time.Now().Add(time.Minute)}},
			Response: &http.Response{StatusCode: 403, Request: req},
		})
		assert.True(t, retry)
		assert.InDelta(t, time.Minute.Seconds(), wait.Seconds(), 5)
	})
}

func TestStatusSendsAFinalStatusAgainAfterAConnectionDrop(t *testing.T) {
	api := &fakeStatusAPI{drop: map[string]int{"ci/woodpecker/pr/test=success": 1}}
	c, user, repo := statusTestEnv(t, api)

	assert.Error(t, postWorkflow(t, c, user, repo, "test", model.StatusSuccess))
	assert.Eventually(t, func() bool { return api.state("ci/woodpecker/pr/test") == "success" }, 10*time.Second, 5*time.Millisecond)
}

func TestStatusSendsARefusedFinalDeploymentStatusAgain(t *testing.T) {
	api := &fakeStatusAPI{fail: map[string]int{"=success": 1}}
	c, user, repo := statusTestEnv(t, api)

	err := c.Status(t.Context(), user, repo, &model.Pipeline{
		Number: 1, Event: model.EventDeploy, Status: model.StatusSuccess,
		ForgeURL: "https://api.github.com/repos/octocat/hello/deployments/42",
	}, nil)
	assert.Error(t, err)
	assert.Eventually(t, func() bool { return api.count("=success") == 2 }, 10*time.Second, 5*time.Millisecond)
}

// A retry is sent with the user the status was first posted with.
func TestStatusRetryKeepsTheUserItWasGiven(t *testing.T) {
	api := &fakeStatusAPI{fail: map[string]int{"ci/woodpecker/pr/test=success": 1}}
	c, user, repo := statusTestEnv(t, api)

	assert.Error(t, postWorkflow(t, c, user, repo, "test", model.StatusSuccess))
	user.AccessToken = "changed by the caller later"
	assert.Eventually(t, func() bool { return api.state("ci/woodpecker/pr/test") == "success" }, 10*time.Second, 5*time.Millisecond)

	api.mu.Lock()
	defer api.mu.Unlock()
	assert.Equal(t, []string{"Bearer token", "Bearer token"}, api.tokens)
}

// Only a post of the same status cancels a retry: another commit, or another
// deployment, is another status.
func TestStatusRetryIsCanceledOnlyByTheSameStatus(t *testing.T) {
	api := &fakeStatusAPI{fail: map[string]int{"ci/woodpecker/pr/test=success": 1, "=failure": 1}}
	c, user, repo := statusTestEnv(t, api)

	pipeline := func(sha string) *model.Pipeline {
		return &model.Pipeline{Number: 1, Event: model.EventPull, Commit: sha}
	}
	assert.Error(t, c.Status(t.Context(), user, repo, pipeline("c1"), &model.Workflow{Name: "test", State: model.StatusSuccess}))
	assert.NoError(t, c.Status(t.Context(), user, repo, pipeline("c2"), &model.Workflow{Name: "test", State: model.StatusPending}))

	deploy := func(id string, state model.StatusValue) *model.Pipeline {
		return &model.Pipeline{Number: 1, Event: model.EventDeploy, Status: state, ForgeURL: "https://api.github.com/repos/octocat/hello/deployments/" + id}
	}
	assert.Error(t, c.Status(t.Context(), user, repo, deploy("1", model.StatusFailure), nil))
	assert.NoError(t, c.Status(t.Context(), user, repo, deploy("2", model.StatusPending), nil))

	assert.Eventually(t, func() bool {
		return api.count("ci/woodpecker/pr/test=success") == 2 && api.count("=failure") == 2
	}, 10*time.Second, 5*time.Millisecond, "a retry was canceled by another status")
}

// A retry whose timer fires while a newer post of the same status is under
// way must not land after it.
func TestStatusRetryNeverLandsAfterANewerPost(t *testing.T) {
	setRetryTimings(t, 20*time.Millisecond, time.Millisecond)
	t.Cleanup(func() { setRetryTimings(t, time.Minute, time.Second) })

	key := statusKey{repo: "o/" + t.Name(), sha: "s", context: "c"}
	var mu sync.Mutex
	var landed []string
	record := func(s string) {
		mu.Lock()
		defer mu.Unlock()
		landed = append(landed, s)
	}
	first := true
	_ = postStatus(t.Context(), key, true, func(context.Context) error {
		if first {
			first = false
			return &github.ErrorResponse{Response: &http.Response{StatusCode: http.StatusBadGateway}}
		}
		record("old")
		return nil
	})

	lock := statusKeyLock(key)
	lock.Lock() // a slow post of another status on the same stripe
	done := make(chan struct{})
	go func() { // the newer post waits for the lock first
		_ = postStatus(t.Context(), key, true, func(context.Context) error { record("new"); return nil })
		close(done)
	}()
	time.Sleep(100 * time.Millisecond) // the retry's timer fires and waits behind it
	lock.Unlock()
	<-done
	time.Sleep(100 * time.Millisecond)

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []string{"new"}, landed)
}

func TestStatusRetriesWaitLongerEachTime(t *testing.T) {
	api := &fakeStatusAPI{fail: map[string]int{"ci/woodpecker/pr/test=success": 3}}
	c, user, repo := statusTestEnv(t, api)
	setRetryTimings(t, 20*time.Millisecond, 0)

	assert.Error(t, postWorkflow(t, c, user, repo, "test", model.StatusSuccess))
	assert.Eventually(t, func() bool { return api.state("ci/woodpecker/pr/test") == "success" }, 10*time.Second, 5*time.Millisecond)

	at := api.times("ci/woodpecker/pr/test=success")
	require.Len(t, at, 4)
	// 20ms, 40ms, 80ms
	assert.GreaterOrEqual(t, at[3].Sub(at[0]), 140*time.Millisecond)
}

func TestStatusRetryWaitsAsLongAsGitHubAsks(t *testing.T) {
	api := &fakeStatusAPI{limit: 1, penalty: time.Hour, retryAfter: "1"}
	c, user, repo := statusTestEnv(t, api)

	assert.NoError(t, postWorkflow(t, c, user, repo, "a", model.StatusSuccess))
	assert.Error(t, postWorkflow(t, c, user, repo, "b", model.StatusSuccess))
	assert.Eventually(t, func() bool { return len(api.times("ci/woodpecker/pr/b=success")) == 2 }, 10*time.Second, 5*time.Millisecond)

	at := api.times("ci/woodpecker/pr/b=success")
	assert.GreaterOrEqual(t, at[1].Sub(at[0]), time.Second)
}

// The finals of a refused burst are sent again spread out, not as a burst.
func TestStatusRetriesOfABurstAreSpreadOut(t *testing.T) {
	const finals = 5
	fail := make(map[string]int)
	for i := range finals {
		fail[fmt.Sprintf("ci/woodpecker/pr/wf-%d=success", i)] = 1
	}
	api := &fakeStatusAPI{fail: fail}
	c, user, repo := statusTestEnv(t, api)
	setRetryTimings(t, 10*time.Millisecond, 50*time.Millisecond)

	for i := range finals {
		assert.Error(t, postWorkflow(t, c, user, repo, fmt.Sprintf("wf-%d", i), model.StatusSuccess))
	}
	var retried []time.Time
	assert.Eventually(t, func() bool {
		retried = nil
		for i := range finals {
			at := api.times(fmt.Sprintf("ci/woodpecker/pr/wf-%d=success", i))
			if len(at) != 2 {
				return false
			}
			retried = append(retried, at[1])
		}
		return true
	}, 10*time.Second, 5*time.Millisecond)

	slices.SortFunc(retried, func(a, b time.Time) int { return a.Compare(b) })
	for i := 1; i < len(retried); i++ {
		assert.GreaterOrEqual(t, retried[i].Sub(retried[i-1]), 40*time.Millisecond, "retries %d and %d", i-1, i)
	}
}
