// Copyright 2024 Woodpecker Authors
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

package bitbucketdatacenter

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/neticdk/go-bitbucket/bitbucket"
	"github.com/rs/zerolog/log"
	"golang.org/x/oauth2"

	"go.woodpecker-ci.org/woodpecker/v3/pipeline/frontend/metadata"
	"go.woodpecker-ci.org/woodpecker/v3/server"
	"go.woodpecker-ci.org/woodpecker/v3/server/forge"
	"go.woodpecker-ci.org/woodpecker/v3/server/forge/bitbucketdatacenter/internal"
	"go.woodpecker-ci.org/woodpecker/v3/server/forge/common"
	forge_types "go.woodpecker-ci.org/woodpecker/v3/server/forge/types"
	"go.woodpecker-ci.org/woodpecker/v3/server/model"
	"go.woodpecker-ci.org/woodpecker/v3/server/store"
	"go.woodpecker-ci.org/woodpecker/v3/shared/httputil"
)

const (
	listLimit            = 250
	millisecondsInSecond = 1000
)

// Opts defines configuration options.
type Opts struct {
	URL                          string // Bitbucket server url for API access.
	Username                     string // Git machine account username.
	Password                     string // Git machine account password.
	OAuthClientID                string // OAuth 2.0 client id
	OAuthClientSecret            string // OAuth 2.0 client secret
	OAuthHost                    string // OAuth 2.0 host
	OAuthEnableProjectAdminScope bool   // Whether to enable project admin scope. Should be set as default in the next major version.
	SkipVerify                   bool   // Skip ssl verification.
}

type client struct {
	forgeID                      int64
	url                          string
	urlAPI                       string
	clientID                     string
	clientSecret                 string
	oauthHost                    string
	username                     string
	password                     string
	oauthEnableProjectAdminScope bool
	skipVerify                   bool
}

// New returns a Forge implementation that integrates with Bitbucket DataCenter/Server,
// the on-premise edition of Bitbucket Cloud, formerly known as Stash.
func New(id int64, opts Opts) (forge.Forge, error) {
	config := &client{
		forgeID:                      id,
		url:                          opts.URL,
		urlAPI:                       fmt.Sprintf("%s/rest", opts.URL),
		clientID:                     opts.OAuthClientID,
		clientSecret:                 opts.OAuthClientSecret,
		oauthHost:                    opts.OAuthHost,
		username:                     opts.Username,
		password:                     opts.Password,
		oauthEnableProjectAdminScope: opts.OAuthEnableProjectAdminScope,
		skipVerify:                   opts.SkipVerify,
	}

	switch {
	case opts.Username == "":
		return nil, fmt.Errorf("must have a git machine account username")
	case opts.Password == "":
		return nil, fmt.Errorf("must have a git machine account password")
	case opts.OAuthClientID == "":
		return nil, fmt.Errorf("must have an oauth 2.0 client id")
	case opts.OAuthClientSecret == "":
		return nil, fmt.Errorf("must have an oauth 2.0 client secret")
	}

	return config, nil
}

// Name returns the string name of this driver.
func (c *client) Name() string {
	return "bitbucket_dc"
}

func (c *client) Close() error { return nil }

// Config returns the metadata of the configured forge.
func (c *client) Config() metadata.Forge {
	return metadata.Forge{Type: c.Name(), URL: c.url, Host: common.HostFromURL(c.url)}
}

func (c *client) Login(ctx context.Context, req *forge_types.OAuthRequest) (*model.User, string, error) {
	ctx = c.withHTTPClient(ctx)
	config := c.newOAuth2Config()

	// TODO: Use pkce flow (https://oauth.net/2/pkce/) ...
	redirectURL := config.AuthCodeURL(req.State)

	if len(req.Code) == 0 {
		return nil, redirectURL, nil
	}

	token, err := config.Exchange(ctx, req.Code)
	if err != nil {
		return nil, redirectURL, err
	}

	client := internal.NewClientWithToken(ctx, config.TokenSource(ctx, &oauth2.Token{
		AccessToken: token.AccessToken,
	}), c.url)
	userSlug, err := client.FindCurrentUser(ctx)
	if err != nil {
		return nil, "", err
	}

	bc, err := c.newClient(ctx, &model.User{AccessToken: token.AccessToken})
	if err != nil {
		return nil, "", fmt.Errorf("unable to create bitbucket client: %w", err)
	}

	user, _, err := bc.Users.GetUser(ctx, userSlug)
	if err != nil {
		return nil, "", fmt.Errorf("unable to query for user: %w", err)
	}

	u := convertUser(user, c.url)
	updateUserCredentials(u, token)
	return u, "", nil
}

func (c *client) Refresh(ctx context.Context, u *model.User) (bool, error) {
	ctx = c.withHTTPClient(ctx)
	config := c.newOAuth2Config()
	t := &oauth2.Token{
		RefreshToken: u.RefreshToken,
	}
	ts := config.TokenSource(ctx, t)

	tok, err := ts.Token()
	if err != nil {
		return false, fmt.Errorf("unable to refresh OAuth 2.0 token from bitbucket datacenter: %w", err)
	}
	updateUserCredentials(u, tok)
	return true, nil
}

func (c *client) Repo(ctx context.Context, u *model.User, rID model.ForgeRemoteID, owner, name string) (*model.Repo, error) {
	bc, err := c.newClient(ctx, u)
	if err != nil {
		return nil, fmt.Errorf("unable to create bitbucket client: %w", err)
	}

	var repo *bitbucket.Repository
	if rID.IsValid() {
		// Note: do not filter the search by name here. Bitbucket matches the
		// name filter against the repository display name, while the name we
		// have at hand is the repository slug (see convertRepo). Display names
		// containing e.g. spaces have a slug that differs from the name, so
		// filtering by it would exclude the repository from the results.
		opts := &bitbucket.RepositorySearchOptions{ProjectKey: owner, Permission: bitbucket.PermissionRepoWrite, Limit: listLimit}
		for {
			repos, resp, err := bc.Projects.SearchRepositories(ctx, opts)
			if err != nil {
				return nil, fmt.Errorf("unable to search repositories: %w", err)
			}
			for _, r := range repos {
				if rID == convertID(r.ID) {
					repo = r
					break
				}
			}
			// if repo was found or last page reached we give up
			if repo != nil || resp.LastPage {
				break
			}
			opts.Start = resp.NextPageStart
		}
		if repo == nil {
			return nil, fmt.Errorf("%w: unable to find repository with id: %s", forge_types.ErrRepoNotFound, rID)
		}
	} else {
		repo, _, err = bc.Projects.GetRepository(ctx, owner, name)
		if err != nil {
			return nil, fmt.Errorf("%w: unable to get repository: %w", forge_types.ErrRepoNotFound, err)
		}
	}

	b, _, err := bc.Projects.GetDefaultBranch(ctx, repo.Project.Key, repo.Slug)
	if err != nil {
		return nil, fmt.Errorf("unable to fetch default branch: %w", err)
	}

	if b.DisplayID == "" {
		return nil, errors.New("default branch setting does not exist")
	}

	perms := &model.Perm{Pull: true, Push: true}
	_, _, err = bc.Projects.ListWebhooks(ctx, repo.Project.Key, repo.Slug, &bitbucket.ListOptions{})
	if err == nil {
		perms.Admin = true
	}

	return convertRepo(repo, perms, b.DisplayID), nil
}

func (c *client) Repos(ctx context.Context, u *model.User, p *model.ListOptions) ([]*model.Repo, error) {
	// we do not support pagination as we merge different responses together
	// so first page returns all and we paginate here
	if p.Page != 1 {
		return nil, nil
	}

	bc, err := c.newClient(ctx, u)
	if err != nil {
		return nil, fmt.Errorf("unable to create bitbucket client: %w", err)
	}

	opts := &bitbucket.RepositorySearchOptions{
		Permission: bitbucket.PermissionRepoWrite,
		Limit:      listLimit,
	}
	all := make([]*model.Repo, 0)
	for {
		repos, resp, err := bc.Projects.SearchRepositories(ctx, opts)
		if err != nil {
			return nil, fmt.Errorf("unable to search repositories: %w", err)
		}
		for _, r := range repos {
			perms := &model.Perm{Pull: true, Push: true, Admin: false}
			all = append(all, convertRepo(r, perms, ""))
		}
		if resp.LastPage {
			break
		}
		opts.Start = resp.NextPageStart
	}

	// Add admin permissions to relevant repositories
	opts = &bitbucket.RepositorySearchOptions{Permission: bitbucket.PermissionRepoAdmin, Limit: listLimit}
	for {
		repos, resp, err := bc.Projects.SearchRepositories(ctx, opts)
		if err != nil {
			return nil, fmt.Errorf("unable to search repositories: %w", err)
		}
		for _, r := range repos {
			for i, c := range all {
				if c.ForgeRemoteID == convertID(r.ID) {
					all[i].Perm = &model.Perm{Pull: true, Push: true, Admin: true}
					break
				}
			}
		}
		if resp.LastPage {
			break
		}
		opts.Start = resp.NextPageStart
	}

	return all, nil
}

func (c *client) File(ctx context.Context, u *model.User, r *model.Repo, p *model.Pipeline, f string) ([]byte, error) {
	bc, err := c.newClient(ctx, u)
	if err != nil {
		return nil, fmt.Errorf("unable to create bitbucket client: %w", err)
	}

	b, resp, err := bc.Projects.GetTextFileContent(ctx, r.Owner, r.Name, f, p.Commit)
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusNotFound {
			// requested directory might not exist
			return nil, &forge_types.ErrConfigNotFound{
				Configs: []string{f},
			}
		}
		return nil, err
	}
	return b, nil
}

func (c *client) Dir(ctx context.Context, u *model.User, r *model.Repo, p *model.Pipeline, path string) ([]*forge_types.FileMeta, error) {
	bc, err := c.newClient(ctx, u)
	if err != nil {
		return nil, fmt.Errorf("unable to create bitbucket client: %w", err)
	}

	opts := &bitbucket.FilesListOptions{At: p.Commit}
	all := make([]*forge_types.FileMeta, 0)
	for {
		list, resp, err := bc.Projects.ListFiles(ctx, r.Owner, r.Name, path, opts)
		if err != nil {
			if resp != nil && resp.StatusCode == http.StatusNotFound {
				// requested directory might not exist
				return nil, &forge_types.ErrConfigNotFound{
					Configs: []string{path},
				}
			}
			return nil, err
		}
		for _, f := range list {
			fullPath := fmt.Sprintf("%s/%s", path, f)
			data, err := c.File(ctx, u, r, p, fullPath)
			if err != nil {
				return nil, err
			}
			all = append(all, &forge_types.FileMeta{Name: fullPath, Data: data})
		}
		if resp.LastPage {
			break
		}
		opts.Start = resp.NextPageStart
	}
	return all, nil
}

func (c *client) Status(ctx context.Context, u *model.User, repo *model.Repo, pipeline *model.Pipeline, workflow *model.Workflow) error {
	bc, err := c.newClient(ctx, u)
	if err != nil {
		return fmt.Errorf("unable to create bitbucket client: %w", err)
	}
	status := &bitbucket.BuildStatus{
		State:       convertStatus(workflow.State),
		URL:         common.GetPipelineStatusURL(repo, pipeline, workflow),
		Key:         common.GetPipelineStatusContext(repo, pipeline, workflow),
		Description: common.GetPipelineStatusDescription(workflow.State),
		Duration:    uint64((pipeline.Finished - pipeline.Started) * millisecondsInSecond),
		Parent:      common.GetPipelineStatusContext(repo, pipeline, workflow),
		DateAdded:   bitbucket.DateTime(time.Unix(pipeline.Started, 0)),
	}
	// manual pipelines of a tag or commit have no branch
	if pipeline.Branch != "" {
		status.Ref = fmt.Sprintf("refs/heads/%s", pipeline.Branch)
	}
	_, err = bc.Projects.CreateBuildStatus(ctx, repo.Owner, repo.Name, pipeline.Commit, status)
	return err
}

func (c *client) Netrc(_ *model.User, r *model.Repo) (*model.Netrc, error) {
	host, err := common.ExtractHostFromCloneURL(r.Clone)
	if err != nil {
		return nil, fmt.Errorf("unable to create bitbucket client: %w", err)
	}

	return &model.Netrc{
		Login:    c.username,
		Password: c.password,
		Machine:  host,
		Type:     model.ForgeTypeBitbucketDatacenter,
	}, nil
}

// Branches returns the names of all branches for the named repository.
func (c *client) Branches(ctx context.Context, u *model.User, r *model.Repo, p *model.ListOptions) ([]string, error) {
	bc, err := c.newClient(ctx, u)
	if err != nil {
		return nil, fmt.Errorf("unable to create bitbucket client: %w", err)
	}

	opts := &bitbucket.BranchSearchOptions{ListOptions: convertListOptions(p)}
	all := make([]string, 0, p.PerPage)
	branches, _, err := bc.Projects.SearchBranches(ctx, r.Owner, r.Name, opts)
	if err != nil {
		return nil, fmt.Errorf("unable to list branches: %w", err)
	}
	for _, b := range branches {
		all = append(all, b.DisplayID)
	}

	return all, nil
}

func (c *client) BranchHead(ctx context.Context, u *model.User, r *model.Repo, b string) (*model.Commit, error) {
	bc, err := c.newClient(ctx, u)
	if err != nil {
		return nil, fmt.Errorf("unable to create bitbucket client: %w", err)
	}
	branches, _, err := bc.Projects.SearchBranches(ctx, r.Owner, r.Name, &bitbucket.BranchSearchOptions{Filter: b})
	if err != nil {
		return nil, err
	}
	if len(branches) == 0 {
		return nil, fmt.Errorf("no matching branches returned")
	}
	for _, branch := range branches {
		if branch.DisplayID == b {
			return &model.Commit{
				SHA:      branch.LatestCommit,
				ForgeURL: fmt.Sprintf("%s/commits/%s", strings.TrimSuffix(r.ForgeURL, "/browse"), branch.LatestCommit),
			}, nil
		}
	}
	return nil, fmt.Errorf("no matching branches found")
}

// Tags returns the names of all tags for the named repository.
func (c *client) Tags(ctx context.Context, u *model.User, r *model.Repo, p *model.ListOptions) ([]string, error) {
	bc, err := c.newClient(ctx, u)
	if err != nil {
		return nil, fmt.Errorf("unable to create bitbucket client: %w", err)
	}

	opts := convertListOptions(p)
	var tags bitbucketTagList
	_, err = bc.GetPaged(ctx, "api", fmt.Sprintf("projects/%s/repos/%s/tags", r.Owner, r.Name), &tags, &opts)
	if err != nil {
		return nil, fmt.Errorf("unable to list tags: %w", err)
	}

	result := make([]string, 0, len(tags.Values))
	for _, tag := range tags.Values {
		result = append(result, tag.DisplayID)
	}
	return result, nil
}

// TagHead returns the commit for the specified tag.
func (c *client) TagHead(ctx context.Context, u *model.User, r *model.Repo, tagName string) (*model.Commit, error) {
	bc, err := c.newClient(ctx, u)
	if err != nil {
		return nil, fmt.Errorf("unable to create bitbucket client: %w", err)
	}

	// the filter matches parts of a name, so the tag can be on a later page
	opts := &bitbucket.BranchSearchOptions{Filter: tagName}
	for {
		var tags bitbucketTagList
		_, err := bc.GetPaged(ctx, "api", fmt.Sprintf("projects/%s/repos/%s/tags", r.Owner, r.Name), &tags, opts)
		if err != nil {
			return nil, fmt.Errorf("unable to get tag: %w", err)
		}
		for _, tag := range tags.Values {
			if tag.DisplayID == tagName {
				return c.commit(ctx, u, r, tag.LatestCommit)
			}
		}
		if tags.LastPage {
			return nil, fmt.Errorf("no matching tag found")
		}
		opts.Start = tags.NextPageStart
	}
}

// Commit returns the commit for the specified SHA.
func (c *client) Commit(ctx context.Context, u *model.User, r *model.Repo, sha string) (*model.Commit, error) {
	return c.commit(ctx, u, r, sha)
}

func (c *client) commit(ctx context.Context, u *model.User, r *model.Repo, sha string) (*model.Commit, error) {
	bc, err := c.newClient(ctx, u)
	if err != nil {
		return nil, fmt.Errorf("unable to create bitbucket client: %w", err)
	}

	commit, _, err := bc.Projects.GetCommit(ctx, r.Owner, r.Name, sha)
	if err != nil {
		return nil, err
	}
	return &model.Commit{
		SHA:      commit.ID,
		ForgeURL: fmt.Sprintf("%s/commits/%s", strings.TrimSuffix(r.ForgeURL, "/browse"), commit.ID),
	}, nil
}

type bitbucketTagList struct {
	bitbucket.ListResponse
	Values []*bitbucket.Branch `json:"values"`
}

func (c *client) PullRequests(ctx context.Context, u *model.User, r *model.Repo, p *model.ListOptions) ([]*model.PullRequest, error) {
	bc, err := c.newClient(ctx, u)
	if err != nil {
		return nil, fmt.Errorf("unable to create bitbucket client: %w", err)
	}

	opts := &bitbucket.PullRequestSearchOptions{ListOptions: convertListOptions(p)}
	all := make([]*model.PullRequest, 0)
	prs, _, err := bc.Projects.SearchPullRequests(ctx, r.Owner, r.Name, opts)
	if err != nil {
		return nil, fmt.Errorf("unable to list pull-requests: %w", err)
	}
	for _, pr := range prs {
		all = append(all, &model.PullRequest{Index: convertID(pr.ID), Title: pr.Title})
	}

	return all, nil
}

func (c *client) Activate(ctx context.Context, u *model.User, r *model.Repo, link string) error {
	bc, err := c.newClient(ctx, u)
	if err != nil {
		return fmt.Errorf("unable to create bitbucket client: %w", err)
	}

	err = c.Deactivate(ctx, u, r, link)
	if err != nil {
		return fmt.Errorf("unable to deactivate old webhooks: %w", err)
	}

	webhook := &bitbucket.Webhook{
		Name:   "Woodpecker",
		URL:    link,
		Events: []bitbucket.EventKey{bitbucket.EventKeyRepoRefsChanged, bitbucket.EventKeyPullRequestFrom, bitbucket.EventKeyPullRequestMerged, bitbucket.EventKeyPullRequestDeclined, bitbucket.EventKeyPullRequestDeleted, bitbucket.EventKeyPullRequestOpened},
		Active: true,
		Config: &bitbucket.WebhookConfiguration{
			Secret: r.WebhookSecret,
		},
	}
	_, _, err = bc.Projects.CreateWebhook(ctx, r.Owner, r.Name, webhook)
	return err
}

func (c *client) Deactivate(ctx context.Context, u *model.User, r *model.Repo, link string) error {
	bc, err := c.newClient(ctx, u)
	if err != nil {
		return fmt.Errorf("unable to create bitbucket client: %w", err)
	}

	// check repo exists
	if _, err := c.Repo(ctx, u, r.ForgeRemoteID, r.Owner, r.Name); err != nil {
		return fmt.Errorf("repo online check failed: %w", err)
	}

	lu, err := url.Parse(link)
	if err != nil {
		return err
	}

	opts := &bitbucket.ListOptions{}
	var ids []uint64
	for {
		hooks, resp, err := bc.Projects.ListWebhooks(ctx, r.Owner, r.Name, opts)
		if err != nil {
			return err
		}
		for _, h := range hooks {
			hu, err := url.Parse(h.URL)
			if err == nil && hu.Host == lu.Host {
				ids = append(ids, h.ID)
			}
		}
		if resp.LastPage {
			break
		}
		opts.Start = resp.NextPageStart
	}

	for _, id := range ids {
		_, err = bc.Projects.DeleteWebhook(ctx, r.Owner, r.Name, id)
		if err != nil {
			return err
		}
	}

	return nil
}

func (c *client) Hook(ctx context.Context, r *http.Request, secret string) (*model.Repo, *model.Pipeline, error) {
	hook, currCommit, prevCommit, err := parseHook(r, c.url)
	if err != nil {
		return nil, nil, fmt.Errorf("unable to parse hook: %w", err)
	}

	if err := bitbucket.ValidateSignature(r, hook.Payload, []byte(secret)); err != nil {
		return nil, nil, forge_types.ErrInvalidWebhookSignature
	}

	user, repo, err := c.getUserAndRepo(ctx, hook.Repo)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to get user and repo: %w", err)
	}

	var pipe *model.Pipeline

	switch e := hook.Event.(type) {
	case *bitbucket.RepositoryPushEvent:
		pipe, err = c.updatePipelineFromCommits(ctx, user, repo, hook.Pipeline, currCommit, prevCommit)
	case *bitbucket.PullRequestEvent:
		pipe, err = c.updatePipelineFromPullRequest(ctx, user, repo, hook.Pipeline, e.PullRequest.ID)
	}

	if err != nil {
		return nil, nil, fmt.Errorf("failed to update pipeline: %w", err)
	}

	if pipe == nil {
		return nil, nil, nil
	}

	return repo, pipe, nil
}

func (c *client) getUserAndRepo(ctx context.Context, r *model.Repo) (*model.User, *model.Repo, error) {
	_store, ok := store.TryFromContext(ctx)
	if !ok {
		log.Error().Msg("could not get store from context")
		return nil, nil, fmt.Errorf("unable to get store from context")
	}

	repo, err := _store.GetRepoForgeID(c.forgeID, r.ForgeRemoteID)
	if err != nil {
		return nil, nil, fmt.Errorf("unable to get repo: %w", err)
	}
	log.Trace().Any("repo", repo).Msg("got repo")

	user, err := _store.GetUser(repo.UserID)
	if err != nil {
		return nil, nil, fmt.Errorf("unable to get user: %w", err)
	}
	log.Trace().Any("user", user).Msg("got user")

	forge.Refresh(ctx, c, _store, user)

	return user, repo, nil
}

func (c *client) updatePipelineFromCommits(ctx context.Context, u *model.User, r *model.Repo, p *model.Pipeline, currCommit, prevCommit string) (*model.Pipeline, error) {
	if p == nil {
		return nil, nil
	}

	bc, err := c.newClient(ctx, u)
	if err != nil {
		return nil, fmt.Errorf("unable to create bitbucket client: %w", err)
	}

	commit, _, err := bc.Projects.GetCommit(ctx, r.Owner, r.Name, p.Commit)
	if err != nil {
		return nil, fmt.Errorf("unable to read commit: %w", err)
	}

	// In Bitbucket Data Center, when using annotated tags, the webhook's ToHash is the tag object SHA, not the actual commit SHA.
	// Update p.Commit so that build statuses are posted to the correct commit SHA.
	if p.Event == model.EventTag && commit.ID != "" && commit.ID != p.Commit {
		p.Commit = commit.ID
		p.ForgeURL = fmt.Sprintf("%s/projects/%s/repos/%s/commits/%s", c.url, r.Owner, r.Name, commit.ID)
	}

	p.Message = commit.Message

	opts := &bitbucket.CompareChangesOptions{}
	if currCommit != "" {
		opts.From = currCommit
	}
	if prevCommit != "" {
		opts.To = prevCommit
	}
	for {
		changes, resp, err := bc.Projects.CompareChanges(ctx, r.Owner, r.Name, opts)
		if err != nil {
			return nil, fmt.Errorf("unable to list commit changes: %w", err)
		}
		for _, ch := range changes {
			p.ChangedFiles = append(p.ChangedFiles, ch.Path.Title)
		}
		if resp.LastPage {
			break
		}
		opts.Start = resp.NextPageStart
	}

	return p, nil
}

func (c *client) updatePipelineFromPullRequest(ctx context.Context, u *model.User, r *model.Repo, p *model.Pipeline, pullRequestID uint64) (*model.Pipeline, error) {
	bc, err := c.newClient(ctx, u)
	if err != nil {
		return nil, fmt.Errorf("unable to create bitbucket client: %w", err)
	}

	opts := &bitbucket.ListOptions{}
	for {
		changes, resp, err := bc.Projects.ListPullRequestChanges(ctx, r.Owner, r.Name, pullRequestID, opts)
		if err != nil {
			return nil, fmt.Errorf("unable to list changes in pull request: %w", err)
		}
		for _, ch := range changes {
			p.ChangedFiles = append(p.ChangedFiles, ch.Path.Title)
		}
		if resp.LastPage {
			break
		}
		opts.Start = resp.NextPageStart
	}

	return p, nil
}

// Teams fetches all the projects for a given user and converts them into teams.
func (c *client) Teams(ctx context.Context, u *model.User, p *model.ListOptions) ([]*model.Team, error) {
	if p.Page != 1 {
		return make([]*model.Team, 0), nil
	}

	opts := convertListOptions(p)
	allProjects := make([]*bitbucket.Project, 0)

	bc, err := c.newClient(ctx, u)
	if err != nil {
		return nil, fmt.Errorf("unable to create client: %w", err)
	}

	for {
		projects, resp, err := bc.Projects.ListProjects(ctx, &opts)
		if err != nil {
			return nil, fmt.Errorf("unable to fetch projects: %w", err)
		}

		allProjects = append(allProjects, projects...)

		if resp.LastPage {
			break
		}

		opts.Start = resp.NextPageStart
	}

	return convertProjectsToTeams(allProjects, bc), nil
}

// TeamPerm is not supported.
func (*client) TeamPerm(_ *model.User, _ string) (*model.Perm, error) {
	return nil, nil
}

// OrgMembership returns if user is member of organization and if user
// is admin/owner in this organization.
func (c *client) OrgMembership(ctx context.Context, u *model.User, org string) (*model.OrgPerm, error) {
	if !c.oauthEnableProjectAdminScope {
		// This method cannot be implemented without the PROJECT_ADMIN scope included in the OAuth2 configuration
		return nil, nil
	}
	bc, err := c.newClient(ctx, u)
	if err != nil {
		return nil, fmt.Errorf("unable to create bitbucket client: %w", err)
	}

	// Check if the user is Bitbucket project admin
	if c.hasProjectAdminAccess(ctx, bc, org) {
		return &model.OrgPerm{Member: true, Admin: true}, nil
	}

	// User is not Bitbucket project admin, check if they have write access to any repositories in the Bitbucket project.
	// If they have, they are considered to be an organization member.
	hasMembership, err := c.hasRepositoryWriteAccess(ctx, org, bc)
	if err != nil {
		return nil, fmt.Errorf("failed to check repository access: %w", err)
	}

	if hasMembership {
		return &model.OrgPerm{Member: true, Admin: false}, nil
	}

	return &model.OrgPerm{Member: false, Admin: false}, nil
}

func (c *client) hasProjectAdminAccess(ctx context.Context, client *bitbucket.Client, org string) bool {
	// If the user can access project permissions, the user has project admin access in the Bitbucket
	perms, _, err := client.Projects.SearchProjectPermissions(ctx, org, &bitbucket.ProjectPermissionSearchOptions{})
	if err == nil && len(perms) > 0 {
		return true
	}
	return false
}

func (c *client) hasRepositoryWriteAccess(ctx context.Context, org string, client *bitbucket.Client) (bool, error) {
	opts := &bitbucket.RepositorySearchOptions{
		Archived:   "ACTIVE",
		ProjectKey: org,
		Permission: bitbucket.PermissionRepoWrite,
	}

	for {
		repos, resp, err := client.Projects.SearchRepositories(ctx, opts)
		if err != nil {
			return false, fmt.Errorf("failed to search repositories: %w", err)
		}

		// If we find any repositories with write access, user has membership
		if len(repos) > 0 {
			return true, nil
		}

		if resp.LastPage {
			break
		}
		opts.Start = resp.NextPageStart
	}

	return false, nil
}

// Org fetches the organization from the forge by name. If the name is a user an org with type user is returned.
func (c *client) Org(_ context.Context, _ *model.User, owner string) (*model.Org, error) {
	if strings.HasPrefix(owner, "~") {
		return &model.Org{
			Name:   owner,
			IsUser: true,
		}, nil
	}
	return &model.Org{
		Name:   owner,
		IsUser: false,
	}, nil
}

func (c *client) newOAuth2Config() *oauth2.Config {
	publicOAuthURL := c.oauthHost
	if publicOAuthURL == "" {
		publicOAuthURL = c.urlAPI
	}

	scopes := []string{
		string(bitbucket.PermissionRepoRead),
		string(bitbucket.PermissionRepoWrite),
		string(bitbucket.PermissionRepoAdmin),
	}

	// TODO: Remove this feature flag in the next major version and always include project admin scope
	if c.oauthEnableProjectAdminScope {
		scopes = append(scopes, string(bitbucket.PermissionProjectAdmin))
	}

	return &oauth2.Config{
		ClientID:     c.clientID,
		ClientSecret: c.clientSecret,
		Endpoint: oauth2.Endpoint{
			AuthURL:  fmt.Sprintf("%s/oauth2/latest/authorize", publicOAuthURL),
			TokenURL: fmt.Sprintf("%s/oauth2/latest/token", c.urlAPI),
		},
		Scopes:      scopes,
		RedirectURL: fmt.Sprintf("%s/authorize", server.Config.Server.OAuthHost),
	}
}

// withHTTPClient makes oauth2 use an HTTP client honoring the skip-verify setting.
func (c *client) withHTTPClient(ctx context.Context) context.Context {
	if !c.skipVerify {
		return ctx
	}
	transport := &http.Transport{Proxy: http.ProxyFromEnvironment}
	if defaultTransport, ok := http.DefaultTransport.(*http.Transport); ok {
		transport = defaultTransport.Clone()
	}
	if transport.TLSClientConfig == nil {
		transport.TLSClientConfig = &tls.Config{}
	}
	transport.TLSClientConfig.InsecureSkipVerify = true
	return context.WithValue(ctx, oauth2.HTTPClient, &http.Client{Transport: transport})
}

func (c *client) newClient(ctx context.Context, u *model.User) (*bitbucket.Client, error) {
	ctx = c.withHTTPClient(ctx)
	config := c.newOAuth2Config()
	t := &oauth2.Token{
		AccessToken: u.AccessToken,
	}
	client := config.Client(ctx, t)
	client = httputil.WrapClient(client, "forge-bitbucketdatacenter")
	return bitbucket.NewClient(c.urlAPI, client)
}
