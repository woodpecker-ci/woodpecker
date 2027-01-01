// Copyright 2022 Woodpecker Authors
// Copyright 2021 Informatyka Boguslawski sp. z o.o. sp.k., http://www.ib.pl/
// Copyright 2018 Drone.IO Inc.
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

package gitea

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"

	gitea "gitea.dev/sdk"
	"github.com/rs/zerolog/log"
	"golang.org/x/oauth2"

	"go.woodpecker-ci.org/woodpecker/v3/pipeline/frontend/metadata"
	"go.woodpecker-ci.org/woodpecker/v3/server"
	"go.woodpecker-ci.org/woodpecker/v3/server/forge"
	"go.woodpecker-ci.org/woodpecker/v3/server/forge/common"
	forge_types "go.woodpecker-ci.org/woodpecker/v3/server/forge/types"
	"go.woodpecker-ci.org/woodpecker/v3/server/model"
	"go.woodpecker-ci.org/woodpecker/v3/server/store"
	"go.woodpecker-ci.org/woodpecker/v3/shared/httputil"
	shared_utils "go.woodpecker-ci.org/woodpecker/v3/shared/utils"
)

const (
	authorizeTokenURL = "%s/login/oauth/authorize"
	accessTokenURL    = "%s/login/oauth/access_token"
	defaultPageSize   = 50
	cloneTokenName    = "woodpecker-clone"
)

type Gitea struct {
	id                int64
	url               string
	oAuthClientID     string
	oAuthClientSecret string
	oAuthHost         string
	skipVerify        bool
	pageSize          int

	// canSkip tells if the server knows the skipped state, checked once per forge.
	canSkipOnce sync.Once
	canSkip     bool

	// canCloneToken tells if the server knows deploy tokens, checked once per forge.
	canCloneTokenOnce sync.Once
	canCloneToken     bool
}

// Opts defines configuration options.
type Opts struct {
	URL               string // Gitea server url.
	OAuthClientID     string // OAuth2 Client ID
	OAuthClientSecret string // OAuth2 Client Secret
	OAuthHost         string // OAuth2 Host
	SkipVerify        bool   // Skip ssl verification.
}

// New returns a Forge implementation that integrates with Gitea,
// an open source Git service written in Go. See https://gitea.io/
func New(id int64, opts Opts) (forge.Forge, error) {
	return &Gitea{
		id:                id,
		url:               opts.URL,
		oAuthClientID:     opts.OAuthClientID,
		oAuthClientSecret: opts.OAuthClientSecret,
		oAuthHost:         opts.OAuthHost,
		skipVerify:        opts.SkipVerify,
	}, nil
}

// Name returns the string name of this driver.
func (c *Gitea) Name() string {
	return "gitea"
}

func (c *Gitea) Close() error { return nil }

// Config returns the metadata of the configured forge.
func (c *Gitea) Config() metadata.Forge {
	return metadata.Forge{Type: c.Name(), URL: c.url, Host: common.HostFromURL(c.url)}
}

func (c *Gitea) oauth2Config(ctx context.Context) (*oauth2.Config, context.Context) {
	publicOAuthURL := c.oAuthHost
	if publicOAuthURL == "" {
		publicOAuthURL = c.url
	}
	return &oauth2.Config{
			ClientID:     c.oAuthClientID,
			ClientSecret: c.oAuthClientSecret,
			Endpoint: oauth2.Endpoint{
				AuthURL:  fmt.Sprintf(authorizeTokenURL, publicOAuthURL),
				TokenURL: fmt.Sprintf(accessTokenURL, c.url),
			},
			RedirectURL: fmt.Sprintf("%s/authorize", server.Config.Server.OAuthHost),
		},

		context.WithValue(ctx, oauth2.HTTPClient, &http.Client{Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: c.skipVerify},
			Proxy:           http.ProxyFromEnvironment,
		}})
}

// Login authenticates an account with Gitea using basic authentication. The
// Gitea account details are returned when the user is successfully authenticated.
func (c *Gitea) Login(ctx context.Context, req *forge_types.OAuthRequest) (*model.User, string, error) {
	config, oauth2Ctx := c.oauth2Config(ctx)
	redirectURL := config.AuthCodeURL(req.State)

	// check the OAuth code
	if len(req.Code) == 0 {
		return nil, redirectURL, nil
	}

	token, err := config.Exchange(oauth2Ctx, req.Code)
	if err != nil {
		return nil, redirectURL, fmt.Errorf("oauth2 config exchange failed: %w", err)
	}

	client, err := c.newClientToken(token.AccessToken)
	if err != nil {
		return nil, redirectURL, fmt.Errorf("client creation with new access token failed: %w", err)
	}
	account, _, err := client.Users.GetMyUserInfo(ctx)
	if err != nil {
		return nil, redirectURL, fmt.Errorf("fetching user info failed: %w", err)
	}

	return &model.User{
		AccessToken:   token.AccessToken,
		RefreshToken:  token.RefreshToken,
		Expiry:        token.Expiry.UTC().Unix(),
		Login:         account.UserName,
		Email:         account.Email,
		ForgeRemoteID: model.ForgeRemoteID(fmt.Sprint(account.ID)),
		Avatar:        expandAvatar(c.url, account.AvatarURL),
	}, redirectURL, nil
}

// Refresh refreshes the Gitea oauth2 access token. If the token is
// refreshed, the user is updated and a true value is returned.
func (c *Gitea) Refresh(ctx context.Context, user *model.User) (bool, error) {
	config, oauth2Ctx := c.oauth2Config(ctx)
	config.RedirectURL = ""

	// Refresh token only: a stored access token makes oauth2 skip the exchange.
	source := config.TokenSource(oauth2Ctx, &oauth2.Token{
		RefreshToken: user.RefreshToken,
	})

	token, err := source.Token()
	if err != nil || len(token.AccessToken) == 0 {
		return false, err
	}

	user.AccessToken = token.AccessToken
	user.RefreshToken = token.RefreshToken
	user.Expiry = token.Expiry.UTC().Unix()
	return true, nil
}

// Teams is supported by the Gitea driver.
func (c *Gitea) Teams(ctx context.Context, u *model.User, p *model.ListOptions) ([]*model.Team, error) {
	// we paginate internally (https://github.com/woodpecker-ci/woodpecker/issues/5667)
	if p.Page != 1 {
		return nil, nil
	}

	client, err := c.newClientToken(u.AccessToken)
	if err != nil {
		return nil, err
	}

	return shared_utils.Paginate(func(page int) ([]*model.Team, error) {
		orgs, _, err := client.Organizations.ListMyOrgs(ctx,
			gitea.ListOrgsOptions{
				Page:     page,
				PageSize: c.perPage(ctx),
			},
		)
		teams := make([]*model.Team, 0, len(orgs))
		for _, org := range orgs {
			teams = append(teams, toTeam(org, c.url))
		}
		return teams, err
	}, -1)
}

// TeamPerm is not supported by the Gitea driver.
func (c *Gitea) TeamPerm(_ *model.User, _ string) (*model.Perm, error) {
	return nil, nil
}

// Repo returns the Gitea repository.
func (c *Gitea) Repo(ctx context.Context, u *model.User, remoteID model.ForgeRemoteID, owner, name string) (*model.Repo, error) {
	client, err := c.newClientToken(u.AccessToken)
	if err != nil {
		return nil, err
	}

	if remoteID.IsValid() {
		intID, err := strconv.ParseInt(string(remoteID), 10, 64)
		if err != nil {
			return nil, err
		}
		repo, resp, err := client.Repositories.GetRepoByID(ctx, intID)
		if err != nil {
			if resp != nil && resp.StatusCode == http.StatusNotFound {
				return nil, errors.Join(err, forge_types.ErrRepoNotFound)
			}
			return nil, err
		}
		return toRepo(repo), nil
	}

	repo, resp, err := client.Repositories.GetRepo(ctx, owner, name)
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusNotFound {
			return nil, errors.Join(err, forge_types.ErrRepoNotFound)
		}
		return nil, err
	}
	return toRepo(repo), nil
}

// Repos returns a list of all repositories for the Gitea account, including
// organization repositories.
func (c *Gitea) Repos(ctx context.Context, u *model.User, p *model.ListOptions) ([]*model.Repo, error) {
	// we paginate internally (https://github.com/woodpecker-ci/woodpecker/issues/5667)
	if p.Page != 1 {
		return nil, nil
	}

	client, err := c.newClientToken(u.AccessToken)
	if err != nil {
		return nil, err
	}

	repos, err := shared_utils.Paginate(func(page int) ([]*gitea.Repository, error) {
		repos, _, err := client.Repositories.ListMyRepos(ctx,
			gitea.ListReposOptions{
				Page:     page,
				PageSize: c.perPage(ctx),
			},
		)
		return repos, err
	}, -1)

	result := make([]*model.Repo, 0, len(repos))
	for _, repo := range repos {
		if repo.Archived {
			continue
		}
		result = append(result, toRepo(repo))
	}
	return result, err
}

// File fetches the file from the Gitea repository and returns its contents.
func (c *Gitea) File(ctx context.Context, u *model.User, r *model.Repo, b *model.Pipeline, f string) ([]byte, error) {
	client, err := c.newClientToken(u.AccessToken)
	if err != nil {
		return nil, err
	}

	cfg, resp, err := client.Repositories.GetFile(ctx, r.Owner, r.Name, b.Commit, f)
	if err != nil && resp != nil && resp.StatusCode == http.StatusNotFound {
		return nil, errors.Join(err, &forge_types.ErrConfigNotFound{Configs: []string{f}})
	}
	return cfg, err
}

func (c *Gitea) Dir(ctx context.Context, u *model.User, r *model.Repo, b *model.Pipeline, f string) ([]*forge_types.FileMeta, error) {
	var configs []*forge_types.FileMeta

	client, err := c.newClientToken(u.AccessToken)
	if err != nil {
		return nil, err
	}

	// List files in repository
	contents, resp, err := client.Repositories.ListContents(ctx, r.Owner, r.Name, b.Commit, f)
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusNotFound {
			return nil, errors.Join(err, &forge_types.ErrConfigNotFound{Configs: []string{f}})
		}
		return nil, err
	}

	for _, e := range contents {
		if e.Type == "file" {
			data, err := c.File(ctx, u, r, b, e.Path)
			if err != nil {
				return nil, fmt.Errorf("multi-pipeline cannot get %s: %w", e.Path, err)
			}

			configs = append(configs, &forge_types.FileMeta{
				Name: e.Path,
				Data: data,
			})
		}
	}

	return configs, nil
}

// Status is supported by the Gitea driver.
func (c *Gitea) Status(ctx context.Context, user *model.User, repo *model.Repo, pipeline *model.Pipeline, workflow *model.Workflow) error {
	client, err := c.newClientToken(user.AccessToken)
	if err != nil {
		return err
	}

	c.canSkipOnce.Do(func() {
		c.canSkip = client.CheckServerVersionConstraint(ctx, ">= 1.25.0") == nil
	})
	_, _, err = client.Repositories.CreateStatus(ctx,
		repo.Owner,
		repo.Name,
		pipeline.Commit,
		gitea.CreateStatusOption{
			State:       getStatus(workflow.State, c.canSkip),
			TargetURL:   common.GetPipelineStatusURL(repo, pipeline, workflow),
			Description: common.GetPipelineStatusDescription(workflow.State),
			Context:     common.GetPipelineStatusContext(repo, pipeline, workflow),
		},
	)
	return err
}

// Netrc returns a netrc file capable of cloning Gitea repositories.
// It uses the deploy token of the repository and falls back to the token of the user.
func (c *Gitea) Netrc(u *model.User, r *model.Repo) (*model.Netrc, error) {
	host, err := common.ExtractHostFromCloneURL(r.Clone)
	if err != nil {
		return nil, err
	}

	netrc := &model.Netrc{
		Machine: host,
		Type:    model.ForgeTypeGitea,
	}
	switch {
	case r.CloneSecret != nil:
		netrc.Login = r.CloneSecret.Login
		netrc.Password = r.CloneSecret.Token
	case u != nil:
		netrc.Login = u.Login
		netrc.Password = u.AccessToken
	}
	return netrc, nil
}

// Activate activates the repository by registering post-commit hooks with
// the Gitea repository and a read-only deploy token to clone it, if allowed.
func (c *Gitea) Activate(ctx context.Context, u *model.User, r *model.Repo, link string) error {
	config := map[string]string{
		"url":          link,
		"secret":       r.WebhookSecret,
		"content_type": "json",
	}
	hook := gitea.CreateHookOption{
		Type:   gitea.HookTypeGitea,
		Config: config,
		Events: []string{"push", "create", "pull_request", "release"},
		Active: true,
	}

	client, err := c.newClientToken(u.AccessToken)
	if err != nil {
		return err
	}
	_, response, err := client.Hooks.CreateRepoHook(ctx, r.Owner, r.Name, hook)
	if err != nil {
		if response != nil {
			if response.StatusCode == http.StatusNotFound {
				return fmt.Errorf("could not find repository")
			}
			if response.StatusCode == http.StatusOK {
				return fmt.Errorf("could not find repository, repository was probably renamed")
			}
		}
		return err
	}

	c.canCloneTokenOnce.Do(func() {
		// https://github.com/go-gitea/gitea/pull/37306
		c.canCloneToken = client.CheckServerVersionConstraint(ctx, ">= 28.0.0") == nil
	})
	if !c.canCloneToken {
		r.CloneSecret = nil
		return nil
	}

	// the token name must be unique, so drop a token left over from before
	if err := c.deleteCloneTokens(ctx, client, r.Owner, r.Name); err != nil {
		log.Debug().Err(err).Msgf("could not delete old deploy tokens of %s", r.FullName)
	}
	cloneToken, _, err := client.Repositories.CreateDeployToken(ctx, r.Owner, r.Name, gitea.CreateDeployKeyTokenOption{
		Title:    cloneTokenName,
		ReadOnly: true,
	})
	if err != nil {
		log.Warn().Err(err).Msgf("could not create a deploy token for %s, pipelines clone with the user token", r.FullName)
		r.CloneSecret = nil
		return nil
	}
	r.CloneSecret = &model.CloneSecret{
		// https://github.com/go-gitea/gitea/blob/c04f64824b145ec4b7ac5e77b5a3d0212f4cdfa0/services/auth/basic.go#L55-L63
		Login:         cloneTokenName,
		Token:         cloneToken.Token,
		ForgeRemoteID: model.ForgeRemoteID(strconv.FormatInt(cloneToken.ID, 10)),
	}
	return nil
}

// Deactivate deactivates the repository by removing repository push hooks
// and the deploy token from Gitea.
func (c *Gitea) Deactivate(ctx context.Context, u *model.User, r *model.Repo, link string) error {
	client, err := c.newClientToken(u.AccessToken)
	if err != nil {
		return err
	}

	// make sure a repo rename does not trick us
	forgeRepo, err := c.Repo(ctx, u, r.ForgeRemoteID, r.Owner, r.Name)
	if err != nil {
		return err
	}

	if err := c.deleteCloneTokens(ctx, client, forgeRepo.Owner, forgeRepo.Name); err != nil {
		log.Warn().Err(err).Msgf("could not delete the deploy token of %s", r.FullName)
	}

	hooks, err := shared_utils.Paginate(func(page int) ([]*gitea.Hook, error) {
		hooks, _, err := client.Hooks.ListRepoHooks(ctx, forgeRepo.Owner, forgeRepo.Name, gitea.ListHooksOptions{
			Page:     page,
			PageSize: c.perPage(ctx),
		})
		return hooks, err
	}, -1)
	if err != nil {
		return err
	}

	hook := matchingHooks(hooks, link)
	if hook != nil {
		_, err := client.Hooks.DeleteRepoHook(ctx, forgeRepo.Owner, forgeRepo.Name, hook.ID)
		return err
	}

	return nil
}

// deleteCloneTokens deletes the deploy tokens Woodpecker created to clone the repository.
func (c *Gitea) deleteCloneTokens(ctx context.Context, client *gitea.Client, owner, name string) error {
	keys, err := shared_utils.Paginate(func(page int) ([]*gitea.DeployKey, error) {
		keys, _, err := client.Repositories.ListDeployKeys(ctx, owner, name, gitea.ListDeployKeysOptions{
			Page:     page,
			PageSize: c.perPage(ctx),
		})
		return keys, err
	}, -1)
	if err != nil {
		return err
	}
	for _, key := range keys {
		// https://github.com/go-gitea/gitea/blob/c04f64824b145ec4b7ac5e77b5a3d0212f4cdfa0/modules/structs/repo_key.go#L12-L14
		if key.KeyType == "token" && key.Title == cloneTokenName {
			if _, err := client.Repositories.DeleteDeployKey(ctx, owner, name, key.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

// Branches returns the names of all branches for the named repository.
func (c *Gitea) Branches(ctx context.Context, u *model.User, r *model.Repo, p *model.ListOptions) ([]string, error) {
	token := common.UserToken(ctx, r, u)
	client, err := c.newClientToken(token)
	if err != nil {
		return nil, err
	}

	branches, _, err := client.Repositories.ListRepoBranches(ctx, r.Owner, r.Name,
		gitea.ListRepoBranchesOptions{Page: p.Page, PageSize: p.PerPage})
	if err != nil {
		return nil, err
	}
	result := make([]string, len(branches))
	for i := range branches {
		result[i] = branches[i].Name
	}
	return result, err
}

// BranchHead returns the sha of the head (latest commit) of the specified branch.
func (c *Gitea) BranchHead(ctx context.Context, u *model.User, r *model.Repo, branch string) (*model.Commit, error) {
	token := common.UserToken(ctx, r, u)
	client, err := c.newClientToken(token)
	if err != nil {
		return nil, err
	}

	b, _, err := client.Repositories.GetRepoBranch(ctx, r.Owner, r.Name, branch)
	if err != nil {
		return nil, err
	}
	return &model.Commit{
		SHA:      b.Commit.ID,
		ForgeURL: b.Commit.URL,
	}, nil
}

// Tags returns the names of all tags for the named repository.
func (c *Gitea) Tags(ctx context.Context, u *model.User, r *model.Repo, p *model.ListOptions) ([]string, error) {
	token := common.UserToken(ctx, r, u)
	client, err := c.newClientToken(token)
	if err != nil {
		return nil, err
	}

	giteaTags, _, err := client.Repositories.ListRepoTags(ctx, r.Owner, r.Name,
		gitea.ListRepoTagsOptions{Page: p.Page, PageSize: p.PerPage})
	if err != nil {
		return nil, err
	}

	tags := make([]string, len(giteaTags))
	for i := range giteaTags {
		tags[i] = giteaTags[i].Name
	}
	return tags, nil
}

// TagHead returns the commit for the specified tag.
func (c *Gitea) TagHead(ctx context.Context, u *model.User, r *model.Repo, tagName string) (*model.Commit, error) {
	token := common.UserToken(ctx, r, u)
	client, err := c.newClientToken(token)
	if err != nil {
		return nil, err
	}

	tag, _, err := client.Repositories.GetTag(ctx, r.Owner, r.Name, tagName)
	if err != nil {
		return nil, err
	}
	if tag.Commit == nil {
		return nil, fmt.Errorf("tag %s has no commit", tagName)
	}
	return c.commit(ctx, client, r, tag.Commit.SHA)
}

// Commit returns the commit for the specified SHA.
func (c *Gitea) Commit(ctx context.Context, u *model.User, r *model.Repo, sha string) (*model.Commit, error) {
	token := common.UserToken(ctx, r, u)
	client, err := c.newClientToken(token)
	if err != nil {
		return nil, err
	}

	return c.commit(ctx, client, r, sha)
}

func (c *Gitea) commit(ctx context.Context, client *gitea.Client, r *model.Repo, sha string) (*model.Commit, error) {
	commit, _, err := client.Repositories.GetSingleCommit(ctx, r.Owner, r.Name, sha)
	if err != nil {
		return nil, err
	}
	return &model.Commit{
		SHA:      commit.SHA,
		ForgeURL: commit.HTMLURL,
	}, nil
}

func (c *Gitea) PullRequests(ctx context.Context, u *model.User, r *model.Repo, p *model.ListOptions) ([]*model.PullRequest, error) {
	token := common.UserToken(ctx, r, u)
	client, err := c.newClientToken(token)
	if err != nil {
		return nil, err
	}

	pullRequests, resp, err := client.PullRequests.ListRepoPullRequests(ctx, r.Owner, r.Name, gitea.ListPullRequestsOptions{
		Page: p.Page, PageSize: p.PerPage,
		State: gitea.StateOpen,
	})
	if err != nil {
		// Repositories without commits return empty list with status code 404
		if pullRequests != nil && resp != nil && resp.StatusCode == http.StatusNotFound {
			err = nil
		} else {
			return nil, err
		}
	}

	result := make([]*model.PullRequest, len(pullRequests))
	for i := range pullRequests {
		result[i] = &model.PullRequest{
			Index: model.ForgeRemoteID(strconv.Itoa(int(pullRequests[i].Index))),
			Title: pullRequests[i].Title,
		}
	}
	return result, err
}

// Hook parses the incoming Gitea hook and returns the Repository and Pipeline
// details. If the hook is unsupported nil values are returned.
func (c *Gitea) Hook(ctx context.Context, r *http.Request, secret string) (*model.Repo, *model.Pipeline, error) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, nil, err
	}
	if !validSignature(secret, r.Header.Get(hookSignature), body) {
		return nil, nil, forge_types.ErrInvalidWebhookSignature
	}

	repo, pipeline, err := parseHook(r.Header.Get(hookEvent), body)
	if err != nil {
		return nil, nil, err
	}

	if pipeline != nil {
		switch pipeline.Event {
		case model.EventRelease, model.EventTag:
			if pipeline.TagTitle == "" {
				pipeline.TagTitle = strings.Split(pipeline.Ref, "/")[2]
			}
			// the create hook of a pushed annotated tag holds the SHA of the
			// tag object, not of the tagged commit
			sha, err := c.getTagCommitSHA(ctx, repo, pipeline.TagTitle)
			if err != nil {
				return nil, nil, err
			}
			pipeline.Commit = sha

		case model.EventPull, model.EventPullClosed, model.EventPullMetadata:
			if len(pipeline.ChangedFiles) == 0 {
				index, err := strconv.ParseInt(strings.Split(pipeline.Ref, "/")[2], 10, 64)
				if err != nil {
					return nil, nil, err
				}
				pipeline.ChangedFiles, err = c.getChangedFilesForPR(ctx, repo, index)
				if err != nil {
					log.Error().Err(err).Msgf("could not get changed files for PR %s#%d", repo.FullName, index)
				}
			}
		}
	}

	return repo, pipeline, nil
}

// OrgMembership returns if user is member of organization and if user
// is admin/owner in this organization.
func (c *Gitea) OrgMembership(ctx context.Context, u *model.User, owner string) (*model.OrgPerm, error) {
	client, err := c.newClientToken(u.AccessToken)
	if err != nil {
		return nil, err
	}

	member, _, err := client.Organizations.CheckOrgMembership(ctx, owner, u.Login)
	if err != nil {
		return nil, err
	}

	if !member {
		return &model.OrgPerm{}, nil
	}

	perm, _, err := client.Organizations.GetOrgPermissions(ctx, owner, u.Login)
	if err != nil {
		return &model.OrgPerm{Member: member}, err
	}

	return &model.OrgPerm{Member: member, Admin: perm.IsAdmin || perm.IsOwner}, nil
}

func (c *Gitea) Org(ctx context.Context, u *model.User, owner string) (*model.Org, error) {
	client, err := c.newClientToken(u.AccessToken)
	if err != nil {
		return nil, err
	}

	org, _, orgErr := client.Organizations.GetOrg(ctx, owner)
	if orgErr == nil && org != nil {
		return &model.Org{
			Name:    org.Name,
			Private: gitea.VisibleType(org.Visibility) != gitea.VisibleTypePublic,
		}, nil
	}

	user, _, err := client.Users.GetUserInfo(ctx, owner)
	if err != nil {
		if orgErr != nil {
			err = errors.Join(orgErr, err)
		}
		return nil, err
	}
	return &model.Org{
		Name:    user.UserName,
		IsUser:  true,
		Private: user.Visibility != gitea.VisibleTypePublic,
	}, nil
}

// newClientToken returns the Gitea client with Token.
func (c *Gitea) newClientToken(token string) (*gitea.Client, error) {
	httpClient := &http.Client{}
	if c.skipVerify {
		httpClient.Transport = &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		}
	}
	wrappedClient := httputil.WrapClient(httpClient, "forge-gitea")
	return gitea.NewClient(c.url, gitea.SetToken(token), gitea.SetHTTPClient(wrappedClient))
}

// getStatus is a helper function that converts a Woodpecker
// status to a Gitea status.
func getStatus(status model.StatusValue, canSkip bool) gitea.StatusState {
	switch status {
	case model.StatusPending, model.StatusBlocked, model.StatusCreated:
		return gitea.StatusPending
	case model.StatusRunning:
		return gitea.StatusPending
	case model.StatusSuccess:
		return gitea.StatusSuccess
	case model.StatusFailure, model.StatusKilled, model.StatusCanceled:
		return gitea.StatusFailure
	case model.StatusSkipped:
		if canSkip {
			return gitea.StatusSkipped
		}
		return gitea.StatusFailure
	case model.StatusDeclined:
		return gitea.StatusWarning
	case model.StatusError:
		return gitea.StatusError
	default:
		log.Warn().Str("status", string(status)).Msg("unknown pipeline status")
		return gitea.StatusFailure
	}
}

func (c *Gitea) getChangedFilesForPR(ctx context.Context, repo *model.Repo, index int64) ([]string, error) {
	_store, ok := store.TryFromContext(ctx)
	if !ok {
		log.Error().Msg("could not get store from context")
		return []string{}, nil
	}

	repo, err := _store.GetRepoNameFallback(c.id, repo.ForgeRemoteID, repo.FullName)
	if err != nil {
		return nil, err
	}

	user, err := _store.GetUser(repo.UserID)
	if err != nil {
		return nil, err
	}

	forge.Refresh(ctx, c, _store, user)

	client, err := c.newClientToken(user.AccessToken)
	if err != nil {
		return nil, err
	}

	giteaFiles, err := shared_utils.Paginate(func(page int) ([]*gitea.ChangedFile, error) {
		giteaFiles, _, err := client.PullRequests.ListPullRequestFiles(ctx, repo.Owner, repo.Name, index,
			gitea.ListPullRequestFilesOptions{Page: page})
		return giteaFiles, err
	}, -1)
	if err != nil {
		return nil, err
	}

	var files []string
	for _, file := range giteaFiles {
		files = append(files, file.Filename)
		if file.PreviousFilename != "" {
			files = append(files, file.PreviousFilename)
		}
	}
	return shared_utils.DeduplicateStrings(files), nil
}

func (c *Gitea) getTagCommitSHA(ctx context.Context, repo *model.Repo, tagName string) (string, error) {
	_store, ok := store.TryFromContext(ctx)
	if !ok {
		log.Error().Msg("could not get store from context")
		return "", nil
	}

	repo, err := _store.GetRepoNameFallback(c.id, repo.ForgeRemoteID, repo.FullName)
	if err != nil {
		return "", err
	}

	user, err := _store.GetUser(repo.UserID)
	if err != nil {
		return "", err
	}

	forge.Refresh(ctx, c, _store, user)

	client, err := c.newClientToken(user.AccessToken)
	if err != nil {
		return "", err
	}

	tag, _, err := client.Repositories.GetTag(ctx, repo.Owner, repo.Name, tagName)
	if err != nil {
		return "", err
	}

	return tag.Commit.SHA, nil
}

func (c *Gitea) perPage(ctx context.Context) int {
	if c.pageSize == 0 {
		client, err := c.newClientToken("")
		if err != nil {
			return defaultPageSize
		}

		api, _, err := client.Settings.GetGlobalAPISettings(ctx)
		if err != nil {
			return defaultPageSize
		}
		c.pageSize = api.MaxResponseItems
	}
	return c.pageSize
}
