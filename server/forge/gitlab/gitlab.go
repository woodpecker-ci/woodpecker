// Copyright 2022 Woodpecker Authors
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

package gitlab

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/rs/zerolog/log"
	gitlab "gitlab.com/gitlab-org/api/client-go/v3"
	"golang.org/x/oauth2"

	"go.woodpecker-ci.org/woodpecker/v3/pipeline/frontend/metadata"
	"go.woodpecker-ci.org/woodpecker/v3/server"
	"go.woodpecker-ci.org/woodpecker/v3/server/forge"
	"go.woodpecker-ci.org/woodpecker/v3/server/forge/common"
	forge_types "go.woodpecker-ci.org/woodpecker/v3/server/forge/types"
	"go.woodpecker-ci.org/woodpecker/v3/server/model"
	"go.woodpecker-ci.org/woodpecker/v3/server/store"
	"go.woodpecker-ci.org/woodpecker/v3/shared/utils"
)

const (
	defaultScope   = "api"
	defaultPerPage = 100
	cloneTokenName = "woodpecker-clone"
)

// Opts defines configuration options.
type Opts struct {
	URL               string // Gitlab server url.
	OAuthClientID     string // Oauth2 client id.
	OAuthClientSecret string // Oauth2 client secret.
	SkipVerify        bool   // Skip ssl verification.
	OAuthHost         string // Public url for oauth if different from url.
}

// Gitlab implements "Forge" interface.
type GitLab struct {
	id                int64
	url               string
	oAuthClientID     string
	oAuthClientSecret string
	skipVerify        bool
	hideArchives      bool
	search            bool
	oAuthHost         string
}

// New returns a Forge implementation that integrates with Gitlab, an open
// source Git service. See https://gitlab.com
func New(id int64, opts Opts) (forge.Forge, error) {
	return &GitLab{
		id:                id,
		url:               opts.URL,
		oAuthClientID:     opts.OAuthClientID,
		oAuthClientSecret: opts.OAuthClientSecret,
		oAuthHost:         opts.OAuthHost,
		skipVerify:        opts.SkipVerify,
		hideArchives:      true,
	}, nil
}

// Name returns the string name of this driver.
func (g *GitLab) Name() string {
	return "gitlab"
}

func (g *GitLab) Close() error { return nil }

// Config returns the metadata of the configured forge.
func (g *GitLab) Config() metadata.Forge {
	return metadata.Forge{Type: g.Name(), URL: g.url, Host: common.HostFromURL(g.url)}
}

func (g *GitLab) oauth2Config(ctx context.Context) (*oauth2.Config, context.Context) {
	publicOAuthURL := g.oAuthHost
	if publicOAuthURL == "" {
		publicOAuthURL = g.url
	}

	return &oauth2.Config{
			ClientID:     g.oAuthClientID,
			ClientSecret: g.oAuthClientSecret,
			Endpoint: oauth2.Endpoint{
				AuthURL:  fmt.Sprintf("%s/oauth/authorize", publicOAuthURL),
				TokenURL: fmt.Sprintf("%s/oauth/token", g.url),
			},
			Scopes:      []string{defaultScope},
			RedirectURL: fmt.Sprintf("%s/authorize", server.Config.Server.OAuthHost),
		},

		context.WithValue(ctx, oauth2.HTTPClient, &http.Client{Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: g.skipVerify},
			Proxy:           http.ProxyFromEnvironment,
		}})
}

// Login authenticates the session and returns the
// forge user details.
func (g *GitLab) Login(ctx context.Context, req *forge_types.OAuthRequest) (*model.User, string, error) {
	config, oauth2Ctx := g.oauth2Config(ctx)
	redirectURL := config.AuthCodeURL(req.State)

	// check the OAuth code
	if len(req.Code) == 0 {
		return nil, redirectURL, nil
	}

	token, err := config.Exchange(oauth2Ctx, req.Code)
	if err != nil {
		return nil, redirectURL, fmt.Errorf("error exchanging token: %w", err)
	}

	client, err := newClient(g.url, token.AccessToken, g.skipVerify)
	if err != nil {
		return nil, redirectURL, err
	}

	login, _, err := client.Users.CurrentUser(gitlab.WithContext(ctx))
	if err != nil {
		return nil, redirectURL, err
	}

	user := &model.User{
		Login:         login.Username,
		Email:         login.Email,
		Avatar:        login.AvatarURL,
		ForgeRemoteID: model.ForgeRemoteID(fmt.Sprint(login.ID)),
		AccessToken:   token.AccessToken,
		RefreshToken:  token.RefreshToken,
		Expiry:        token.Expiry.UTC().Unix(),
	}
	if !strings.HasPrefix(user.Avatar, "http") {
		user.Avatar = g.url + "/" + login.AvatarURL
	}

	return user, redirectURL, nil
}

// Refresh refreshes the Gitlab oauth2 access token. If the token is
// refreshed the user is updated and a true value is returned.
func (g *GitLab) Refresh(ctx context.Context, user *model.User) (bool, error) {
	// Some forges issue non-expiring tokens, e.g. GitLab < 15.0 OAuth
	// applications with "Expire access tokens" disabled: the token response
	// then omits expires_in, so the stored expiry stays at or below zero.
	// For such tokens every refresh_token exchange invalidates the previous
	// access_token and refresh_token —
	// https://docs.gitlab.com/api/oauth2/#authorization-code-flow — so
	// forcing the exchange on every refresh would rotate the token and
	// invalidate the clone credentials already baked into running pipelines.
	// Keep the stored token whenever the forge reports no expiry for it.
	if user.Expiry <= 0 {
		return false, nil
	}

	config, oauth2Ctx := g.oauth2Config(ctx)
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

// Teams fetches a list of team memberships from the forge.
func (g *GitLab) Teams(ctx context.Context, user *model.User, p *model.ListOptions) ([]*model.Team, error) {
	client, err := newClient(g.url, user.AccessToken, g.skipVerify)
	if err != nil {
		return nil, err
	}

	perPage := min(p.PerPage, defaultPerPage)

	groups, _, err := client.Groups.ListGroups(&gitlab.ListGroupsOptions{
		Page:           int64(p.Page),
		PerPage:        int64(perPage),
		AllAvailable:   new(false),
		MinAccessLevel: new(gitlab.DeveloperPermissions), // TODO: check what's best here
	}, gitlab.WithContext(ctx))
	if err != nil {
		return nil, err
	}

	teams := make([]*model.Team, 0, len(groups))
	for i := range groups {
		teams = append(
			teams, &model.Team{
				Login:  groups[i].FullPath,
				Avatar: groups[i].AvatarURL,
			},
		)
	}

	return teams, nil
}

// getProject fetches the named repository from the forge.
func (g *GitLab) getProject(ctx context.Context, client *gitlab.Client, forgeRemoteID model.ForgeRemoteID, owner, name string) (*gitlab.Project, error) {
	var (
		repo *gitlab.Project
		err  error
	)

	if forgeRemoteID.IsValid() {
		intID, err := strconv.Atoi(string(forgeRemoteID))
		if err != nil {
			return nil, err
		}
		repo, resp, err := client.Projects.GetProject(intID, nil, gitlab.WithContext(ctx))
		if err != nil && resp != nil && resp.StatusCode == http.StatusNotFound {
			return nil, errors.Join(err, forge_types.ErrRepoNotFound)
		}
		return repo, err
	}

	repo, resp, err := client.Projects.GetProject(fmt.Sprintf("%s/%s", owner, name), nil, gitlab.WithContext(ctx))
	if err != nil && resp != nil && resp.StatusCode == http.StatusNotFound {
		return nil, errors.Join(err, forge_types.ErrRepoNotFound)
	}
	return repo, err
}

func (g *GitLab) getInheritedProjectMember(ctx context.Context, client *gitlab.Client, forgeRemoteID model.ForgeRemoteID, owner, name string, userID int64) (*gitlab.ProjectMember, error) {
	if forgeRemoteID.IsValid() {
		intID, err := strconv.Atoi(string(forgeRemoteID))
		if err != nil {
			return nil, err
		}
		projectMember, _, err := client.ProjectMembers.GetInheritedProjectMember(intID, userID, gitlab.WithContext(ctx))
		return projectMember, err
	}

	projectMember, _, err := client.ProjectMembers.GetInheritedProjectMember(fmt.Sprintf("%s/%s", owner, name), userID, gitlab.WithContext(ctx))
	return projectMember, err
}

// Repo fetches the repository from the forge.
func (g *GitLab) Repo(ctx context.Context, user *model.User, remoteID model.ForgeRemoteID, owner, name string) (*model.Repo, error) {
	client, err := newClient(g.url, user.AccessToken, g.skipVerify)
	if err != nil {
		return nil, err
	}

	_repo, err := g.getProject(ctx, client, remoteID, owner, name)
	if err != nil {
		return nil, err
	}

	intUserID, err := strconv.Atoi(string(user.ForgeRemoteID))
	if err != nil {
		return nil, err
	}

	projectMember, err := g.getInheritedProjectMember(ctx, client, remoteID, owner, name, int64(intUserID))
	if err != nil {
		return nil, err
	}

	return g.convertGitLabRepo(_repo, projectMember)
}

// Repos fetches a list of repos from the forge.
func (g *GitLab) Repos(ctx context.Context, user *model.User, p *model.ListOptions) ([]*model.Repo, error) {
	client, err := newClient(g.url, user.AccessToken, g.skipVerify)
	if err != nil {
		return nil, err
	}

	perPage := min(p.PerPage, defaultPerPage)

	opts := &gitlab.ListProjectsOptions{
		Page:           int64(p.Page),
		PerPage:        int64(perPage),
		MinAccessLevel: new(gitlab.DeveloperPermissions), // TODO: check what's best here
	}
	if g.hideArchives {
		opts.Archived = new(false)
	}
	intUserID, err := strconv.Atoi(string(user.ForgeRemoteID))
	if err != nil {
		return nil, err
	}

	projects, _, err := client.Projects.ListProjects(opts, gitlab.WithContext(ctx))
	if err != nil {
		return nil, err
	}

	repos := make([]*model.Repo, 0, len(projects))

	for i := range projects {
		project := projects[i]

		// The projects list API already reports the current user's access level
		var projectMember *gitlab.ProjectMember
		if embeddedAccessLevel(project) == gitlab.NoPermissions {
			var resp *gitlab.Response
			projectMember, resp, err = client.ProjectMembers.GetInheritedProjectMember(project.ID, int64(intUserID), gitlab.WithContext(ctx))
			if err != nil {
				if resp != nil && resp.StatusCode == http.StatusNotFound {
					// User is not directly listed as a member, but may have access
					// via group inheritance (e.g. maintainer of a parent group).
					// The projects list API may not return the effective permissions,
					// so fetch the full project to get the embedded
					// group_access/project_access. If this lookup fails we keep the
					// list data (access level 0) rather than failing the whole page;
					// such a repo will simply be filtered out later for lacking write access.
					if projectDetails, _, getErr := client.Projects.GetProject(project.ID, nil, gitlab.WithContext(ctx)); getErr == nil {
						project = projectDetails
					}
					// projectMember stays nil; permissions come from project.Permissions
				} else {
					return nil, err
				}
			}
		}

		repo, err := g.convertGitLabRepo(project, projectMember)
		if err != nil {
			return nil, err
		}

		repos = append(repos, repo)
	}

	return repos, nil
}

func (g *GitLab) PullRequests(ctx context.Context, u *model.User, r *model.Repo, p *model.ListOptions) ([]*model.PullRequest, error) {
	token := common.UserToken(ctx, r, u)
	client, err := newClient(g.url, token, g.skipVerify)
	if err != nil {
		return nil, err
	}

	_repo, err := g.getProject(ctx, client, r.ForgeRemoteID, r.Owner, r.Name)
	if err != nil {
		return nil, err
	}

	state := "opened"
	pullRequests, _, err := client.MergeRequests.ListProjectMergeRequests(_repo.ID, &gitlab.ListProjectMergeRequestsOptions{
		Page: int64(p.Page), PerPage: int64(p.PerPage),
		State: &state,
	})
	if err != nil {
		return nil, err
	}

	result := make([]*model.PullRequest, len(pullRequests))
	for i := range pullRequests {
		result[i] = &model.PullRequest{
			Index: model.ForgeRemoteID(strconv.Itoa(int(pullRequests[i].IID))),
			Title: pullRequests[i].Title,
		}
	}
	return result, err
}

// File fetches a file from the forge repository and returns in string format.
func (g *GitLab) File(ctx context.Context, user *model.User, repo *model.Repo, pipeline *model.Pipeline, fileName string) ([]byte, error) {
	client, err := newClient(g.url, user.AccessToken, g.skipVerify)
	if err != nil {
		return nil, err
	}
	_repo, err := g.getProject(ctx, client, repo.ForgeRemoteID, repo.Owner, repo.Name)
	if err != nil {
		return nil, err
	}
	file, resp, err := client.RepositoryFiles.GetRawFile(_repo.ID, fileName, &gitlab.GetRawFileOptions{Ref: &pipeline.Commit}, gitlab.WithContext(ctx))
	if resp != nil && resp.StatusCode == http.StatusNotFound {
		return nil, errors.Join(err, &forge_types.ErrConfigNotFound{Configs: []string{fileName}})
	}
	return file, err
}

// Dir fetches a folder from the forge repository.
func (g *GitLab) Dir(ctx context.Context, user *model.User, repo *model.Repo, pipeline *model.Pipeline, path string) ([]*forge_types.FileMeta, error) {
	client, err := newClient(g.url, user.AccessToken, g.skipVerify)
	if err != nil {
		return nil, err
	}

	files := make([]*forge_types.FileMeta, 0, defaultPerPage)
	_repo, err := g.getProject(ctx, client, repo.ForgeRemoteID, repo.Owner, repo.Name)
	if err != nil {
		return nil, err
	}

	opts := &gitlab.ListTreeOptions{
		PerPage:   defaultPerPage,
		Path:      &path,
		Ref:       &pipeline.Commit,
		Recursive: new(false),
	}

	for page := int64(1); ; page++ {
		opts.Page = page
		batch, _, err := client.Repositories.ListTree(_repo.ID, opts, gitlab.WithContext(ctx))
		if err != nil {
			return nil, err
		}

		for i := range batch {
			if batch[i].Type != "blob" { // no file
				continue
			}
			data, err := g.File(ctx, user, repo, pipeline, batch[i].Path)
			if err != nil {
				if errors.Is(err, &forge_types.ErrConfigNotFound{}) {
					return nil, fmt.Errorf("git tree reported existence of file but we got: %s", err.Error())
				}
				return nil, err
			}
			files = append(files, &forge_types.FileMeta{
				Name: batch[i].Path,
				Data: data,
			})
		}

		if len(batch) < defaultPerPage {
			break
		}
	}

	return files, nil
}

// Status sends the commit status back to gitlab.
func (g *GitLab) Status(ctx context.Context, user *model.User, repo *model.Repo, pipeline *model.Pipeline, workflow *model.Workflow) error {
	client, err := newClient(g.url, user.AccessToken, g.skipVerify)
	if err != nil {
		return err
	}

	_repo, err := g.getProject(ctx, client, repo.ForgeRemoteID, repo.Owner, repo.Name)
	if err != nil {
		return err
	}

	_, _, err = client.Commits.SetCommitStatus(_repo.ID, pipeline.Commit, &gitlab.SetCommitStatusOptions{
		State:       getStatus(workflow.State),
		Description: new(common.GetPipelineStatusDescription(workflow.State)),
		TargetURL:   new(common.GetPipelineStatusURL(repo, pipeline, workflow)),
		Context:     new(common.GetPipelineStatusContext(repo, pipeline, workflow)),
	}, gitlab.WithContext(ctx))
	if isRejectedStatusTransition(err) {
		// GitLab refuses to move a pending/running status back to pending; this is
		// harmless, the next update for this context still goes through.
		log.Debug().Err(err).Msgf("gitlab rejected commit status transition for %s", repo.FullName)
		return nil
	}

	return err
}

func isRejectedStatusTransition(err error) bool {
	var errResp *gitlab.ErrorResponse
	return errors.As(err, &errResp) &&
		errResp.StatusCode == http.StatusBadRequest &&
		strings.Contains(errResp.Message, "Cannot transition status")
}

// Netrc returns a netrc file capable of cloning Gitlab repositories.
// It uses the deploy token of the repository and falls back to the token of the user.
func (g *GitLab) Netrc(u *model.User, r *model.Repo) (*model.Netrc, error) {
	host, err := common.ExtractHostFromCloneURL(r.Clone)
	if err != nil {
		return nil, err
	}

	netrc := &model.Netrc{
		Machine: host,
		Type:    model.ForgeTypeGitlab,
	}
	switch {
	case r.CloneSecret != nil:
		netrc.Login = r.CloneSecret.Login
		netrc.Password = r.CloneSecret.Token
	case u != nil:
		netrc.Login = "oauth2"
		netrc.Password = u.AccessToken
	}
	return netrc, nil
}

func (g *GitLab) getTokenAndWebURL(link string) (token, webURL string, err error) {
	uri, err := url.Parse(link)
	if err != nil {
		return "", "", err
	}
	token = uri.Query().Get("access_token")
	webURL = fmt.Sprintf("%s://%s/%s", uri.Scheme, uri.Host, strings.TrimPrefix(uri.Path, "/"))
	return token, webURL, nil
}

// Activate activates a repository by adding a Post-commit hook and
// a read-only deploy token to clone it, if allowed.
func (g *GitLab) Activate(ctx context.Context, user *model.User, repo *model.Repo, link string) error {
	client, err := newClient(g.url, user.AccessToken, g.skipVerify)
	if err != nil {
		return err
	}

	_repo, err := g.getProject(ctx, client, repo.ForgeRemoteID, repo.Owner, repo.Name)
	if err != nil {
		return err
	}

	token, webURL, err := g.getTokenAndWebURL(link)
	if err != nil {
		return err
	}

	if len(token) == 0 {
		return fmt.Errorf("no token found")
	}

	_, _, err = client.Projects.AddProjectHook(_repo.ID, &gitlab.AddProjectHookOptions{
		URL:                   new(webURL),
		Token:                 new(token),
		PushEvents:            new(true),
		TagPushEvents:         new(true),
		MergeRequestsEvents:   new(true),
		DeploymentEvents:      new(true),
		EnableSSLVerification: new(!g.skipVerify),
	}, gitlab.WithContext(ctx))
	if err != nil {
		return err
	}

	cloneToken, _, err := client.DeployTokens.CreateProjectDeployToken(_repo.ID, &gitlab.CreateProjectDeployTokenOptions{
		Name:   new(cloneTokenName),
		Scopes: &[]string{"read_repository"},
	}, gitlab.WithContext(ctx))
	if err != nil {
		log.Warn().Err(err).Msgf("could not create a deploy token for %s, pipelines clone with the user token", repo.FullName)
		repo.CloneSecret = nil
		return nil
	}
	repo.CloneSecret = &model.CloneSecret{
		Login:         cloneToken.Username,
		Token:         cloneToken.Token,
		ForgeRemoteID: model.ForgeRemoteID(strconv.FormatInt(cloneToken.ID, 10)),
	}
	return nil
}

// Deactivate removes a repository by removing all the post-commit hooks
// which are equal to link and the deploy token to clone it.
func (g *GitLab) Deactivate(ctx context.Context, user *model.User, repo *model.Repo, link string) error {
	client, err := newClient(g.url, user.AccessToken, g.skipVerify)
	if err != nil {
		return err
	}

	_repo, err := g.getProject(ctx, client, repo.ForgeRemoteID, repo.Owner, repo.Name)
	if err != nil {
		return err
	}

	_, webURL, err := g.getTokenAndWebURL(link)
	if err != nil {
		return err
	}

	if repo.CloneSecret != nil {
		id, _ := strconv.ParseInt(string(repo.CloneSecret.ForgeRemoteID), 10, 64)
		if _, err := client.DeployTokens.DeleteProjectDeployToken(_repo.ID, id, gitlab.WithContext(ctx)); err != nil {
			log.Warn().Err(err).Msgf("could not delete the deploy token of %s", repo.FullName)
		}
	}

	listProjectHooksOptions := &gitlab.ListProjectHooksOptions{
		PerPage: defaultPerPage,
		Page:    1,
	}
	for {
		hooks, resp, err := client.Projects.ListProjectHooks(_repo.ID, listProjectHooksOptions, gitlab.WithContext(ctx))
		if err != nil {
			return err
		}

		for _, hook := range hooks {
			if strings.Contains(hook.URL, webURL) {
				_, err = client.Projects.DeleteProjectHook(_repo.ID, hook.ID, gitlab.WithContext(ctx))
				log.Info().Msg(fmt.Sprintf("successfully deleted hook with ID %d for repo %s", hook.ID, repo.FullName))
				if err != nil {
					return err
				}
			}
		}

		if resp.CurrentPage >= resp.TotalPages {
			break
		}

		// Update the page number to get the next page
		listProjectHooksOptions.Page = resp.NextPage
	}

	return nil
}

// Branches returns the names of all branches for the named repository.
func (g *GitLab) Branches(ctx context.Context, user *model.User, repo *model.Repo, p *model.ListOptions) ([]string, error) {
	token := common.UserToken(ctx, repo, user)
	client, err := newClient(g.url, token, g.skipVerify)
	if err != nil {
		return nil, err
	}

	_repo, err := g.getProject(ctx, client, repo.ForgeRemoteID, repo.Owner, repo.Name)
	if err != nil {
		return nil, err
	}

	gitlabBranches, _, err := client.Branches.ListBranches(_repo.ID,
		&gitlab.ListBranchesOptions{Page: int64(p.Page), PerPage: int64(p.PerPage)},
		gitlab.WithContext(ctx))
	if err != nil {
		return nil, err
	}

	branches := make([]string, 0)
	for _, branch := range gitlabBranches {
		branches = append(branches, branch.Name)
	}
	return branches, nil
}

// BranchHead returns the sha of the head (latest commit) of the specified branch.
func (g *GitLab) BranchHead(ctx context.Context, u *model.User, r *model.Repo, branch string) (*model.Commit, error) {
	token := common.UserToken(ctx, r, u)
	client, err := newClient(g.url, token, g.skipVerify)
	if err != nil {
		return nil, err
	}

	_repo, err := g.getProject(ctx, client, r.ForgeRemoteID, r.Owner, r.Name)
	if err != nil {
		return nil, err
	}

	b, _, err := client.Branches.GetBranch(_repo.ID, branch, gitlab.WithContext(ctx))
	if err != nil {
		return nil, err
	}

	return &model.Commit{
		SHA:      b.Commit.ID,
		ForgeURL: b.Commit.WebURL,
	}, nil
}

// Tags returns the names of all tags for the named repository.
func (g *GitLab) Tags(ctx context.Context, u *model.User, r *model.Repo, p *model.ListOptions) ([]string, error) {
	token := common.UserToken(ctx, r, u)
	client, err := newClient(g.url, token, g.skipVerify)
	if err != nil {
		return nil, err
	}

	_repo, err := g.getProject(ctx, client, r.ForgeRemoteID, r.Owner, r.Name)
	if err != nil {
		return nil, err
	}

	gitlabTags, _, err := client.Tags.ListTags(_repo.ID, &gitlab.ListTagsOptions{
		Page:    int64(p.Page),
		PerPage: int64(p.PerPage),
		OrderBy: new("updated"),
		Sort:    new("desc"),
	}, gitlab.WithContext(ctx))
	if err != nil {
		return nil, err
	}

	tags := make([]string, 0, len(gitlabTags))
	for _, tag := range gitlabTags {
		tags = append(tags, tag.Name)
	}
	return tags, nil
}

// TagHead returns the commit for the specified tag.
func (g *GitLab) TagHead(ctx context.Context, u *model.User, r *model.Repo, tagName string) (*model.Commit, error) {
	token := common.UserToken(ctx, r, u)
	client, err := newClient(g.url, token, g.skipVerify)
	if err != nil {
		return nil, err
	}

	_repo, err := g.getProject(ctx, client, r.ForgeRemoteID, r.Owner, r.Name)
	if err != nil {
		return nil, err
	}

	tag, _, err := client.Tags.GetTag(_repo.ID, tagName, gitlab.WithContext(ctx))
	if err != nil {
		return nil, err
	}
	if tag.Commit == nil {
		return nil, fmt.Errorf("tag %s has no commit", tagName)
	}
	return &model.Commit{
		SHA:      tag.Commit.ID,
		ForgeURL: tag.Commit.WebURL,
	}, nil
}

// Commit returns the commit for the specified SHA.
func (g *GitLab) Commit(ctx context.Context, u *model.User, r *model.Repo, sha string) (*model.Commit, error) {
	token := common.UserToken(ctx, r, u)
	client, err := newClient(g.url, token, g.skipVerify)
	if err != nil {
		return nil, err
	}

	_repo, err := g.getProject(ctx, client, r.ForgeRemoteID, r.Owner, r.Name)
	if err != nil {
		return nil, err
	}

	commit, _, err := client.Commits.GetCommit(_repo.ID, sha, &gitlab.GetCommitOptions{}, gitlab.WithContext(ctx))
	if err != nil {
		return nil, err
	}
	return &model.Commit{
		SHA:      commit.ID,
		ForgeURL: commit.WebURL,
	}, nil
}

// Hook parses the post-commit hook from the Request body
// and returns the required data in a standard format.
func (g *GitLab) Hook(ctx context.Context, req *http.Request, _ string) (*model.Repo, *model.Pipeline, error) {
	defer req.Body.Close()
	payload, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, nil, err
	}

	eventType := gitlab.WebhookEventType(req)
	parsed, err := gitlab.ParseWebhook(eventType, payload)
	if err != nil {
		return nil, nil, err
	}

	switch event := parsed.(type) {
	case *gitlab.MergeEvent:
		mergeID, milestoneID, repo, pipeline, err := convertMergeRequestHook(event, req)
		if err != nil {
			return nil, nil, err
		}

		if pipeline, err = g.loadMetadataFromMergeRequest(ctx, repo, pipeline, mergeID, milestoneID); err != nil {
			return nil, nil, err
		}

		return repo, pipeline, nil
	case *gitlab.PushEvent:
		if event.TotalCommitsCount == 0 {
			return nil, nil, &forge_types.ErrIgnoreEvent{Event: string(eventType), Reason: "no commits"}
		}
		return convertPushHook(event)
	case *gitlab.TagEvent:
		// GitLab sends tag_push events for tag creation and deletion.
		// A deletion is indicated by a zero after SHA and can never result
		// in a valid pipeline, as the commit is gone.
		if event.After == "0000000000000000000000000000000000000000" {
			return nil, nil, &forge_types.ErrIgnoreEvent{Event: string(eventType), Reason: "tag deleted"}
		}
		repo, pipeline, cmID, err := convertTagHook(event)
		if err != nil || pipeline.Message != "" {
			return repo, pipeline, err
		}

		// we have to fetch the commit message
		pipeline, err = g.loadCommitFromSHA(ctx, repo, pipeline, cmID)
		return repo, pipeline, err
	case *gitlab.ReleaseEvent:
		repo, pipeline, err := convertReleaseHook(event)
		if err != nil {
			return nil, nil, err
		}

		if pipeline, err = g.loadReleaseAuthor(ctx, repo, pipeline); err != nil {
			return nil, nil, err
		}

		return repo, pipeline, nil
	default:
		return nil, nil, &forge_types.ErrIgnoreEvent{Event: string(eventType)}
	}
}

// OrgMembership returns if user is member of organization and if user
// is admin/owner in this organization.
func (g *GitLab) OrgMembership(ctx context.Context, u *model.User, owner string) (*model.OrgPerm, error) {
	client, err := newClient(g.url, u.AccessToken, g.skipVerify)
	if err != nil {
		return nil, err
	}

	// owner is the full path, a search by path also matches subgroups of other groups
	group, resp, err := client.Groups.GetGroup(owner, nil, gitlab.WithContext(ctx))
	if resp != nil && resp.StatusCode == http.StatusNotFound {
		return &model.OrgPerm{}, nil
	}
	if err != nil {
		return nil, err
	}
	if group.FullPath != owner {
		return &model.OrgPerm{}, nil
	}

	opts := &gitlab.ListGroupMembersOptions{
		Page:    1,
		PerPage: defaultPerPage,
	}

	for i := 1; true; i++ {
		opts.Page = int64(i)
		members, _, err := client.Groups.ListAllGroupMembers(group.ID, opts, gitlab.WithContext(ctx))
		if err != nil {
			return nil, err
		}
		for _, member := range members {
			if member.Username == u.Login {
				return &model.OrgPerm{Member: true, Admin: member.AccessLevel >= gitlab.OwnerPermissions}, nil
			}
		}

		if len(members) < int(opts.PerPage) {
			break
		}
	}

	return &model.OrgPerm{}, nil
}

func (g *GitLab) Org(ctx context.Context, u *model.User, owner string) (*model.Org, error) {
	client, err := newClient(g.url, u.AccessToken, g.skipVerify)
	if err != nil {
		return nil, err
	}

	users, _, err := client.Users.ListUsers(&gitlab.ListUsersOptions{
		Page:     1,
		PerPage:  1,
		Username: new(owner),
	})
	if len(users) == 1 && err == nil {
		return &model.Org{
			Name:    users[0].Username,
			IsUser:  true,
			Private: users[0].PrivateProfile,
		}, nil
	}

	groups, _, err := client.Groups.ListGroups(&gitlab.ListGroupsOptions{
		Page:    1,
		PerPage: defaultPerPage,
		Search:  new(owner),
	}, gitlab.WithContext(ctx))
	if err != nil {
		return nil, err
	}

	var matchedGroup *gitlab.Group
	for _, group := range groups {
		if group.FullPath == owner {
			matchedGroup = group
			break
		}
	}

	if matchedGroup == nil {
		return nil, fmt.Errorf("could not find org %s", owner)
	}

	return &model.Org{
		Name:    matchedGroup.FullPath,
		Private: matchedGroup.Visibility != gitlab.PublicVisibility,
	}, nil
}

func (g *GitLab) loadMetadataFromMergeRequest(ctx context.Context, tmpRepo *model.Repo, pipeline *model.Pipeline, mergeID, milestoneID int64) (*model.Pipeline, error) {
	_store, ok := store.TryFromContext(ctx)
	if !ok {
		log.Error().Msg("could not get store from context")
		return pipeline, nil
	}

	repo, err := _store.GetRepoNameFallback(g.id, tmpRepo.ForgeRemoteID, tmpRepo.FullName)
	if err != nil {
		return nil, err
	}

	user, err := _store.GetUser(repo.UserID)
	if err != nil {
		return nil, err
	}

	forge.Refresh(ctx, g, _store, user)

	client, err := newClient(g.url, user.AccessToken, g.skipVerify)
	if err != nil {
		return nil, err
	}

	_repo, err := g.getProject(ctx, client, repo.ForgeRemoteID, repo.Owner, repo.Name)
	if err != nil {
		return nil, err
	}

	files := make([]string, 0, defaultPerPage*2)
	diffOpts := &gitlab.ListMergeRequestDiffsOptions{
		PerPage: defaultPerPage,
	}
	for {
		changes, resp, err := client.MergeRequests.ListMergeRequestDiffs(_repo.ID, mergeID, diffOpts, gitlab.WithContext(ctx))
		if err != nil {
			return nil, err
		}
		for _, file := range changes {
			files = append(files, file.NewPath, file.OldPath)
		}
		if resp == nil || resp.NextPage == 0 {
			break
		}
		diffOpts.Page = resp.NextPage
	}
	pipeline.ChangedFiles = utils.DeduplicateStrings(files)

	if milestoneID != 0 {
		milestone, _, err := client.Milestones.GetMilestone(_repo.ID, milestoneID)
		if err != nil {
			return nil, err
		}
		pipeline.PullRequestMilestone = milestone.Title
	}

	return pipeline, nil
}

func (g *GitLab) loadReleaseAuthor(ctx context.Context, tmpRepo *model.Repo, pipeline *model.Pipeline) (*model.Pipeline, error) {
	_store, ok := store.TryFromContext(ctx)
	if !ok {
		log.Error().Msg("could not get store from context")
		return pipeline, nil
	}

	repo, err := _store.GetRepoNameFallback(g.id, tmpRepo.ForgeRemoteID, tmpRepo.FullName)
	if err != nil {
		return nil, err
	}

	user, err := _store.GetUser(repo.UserID)
	if err != nil {
		return nil, err
	}

	client, err := newClient(g.url, user.AccessToken, g.skipVerify)
	if err != nil {
		return nil, err
	}

	_repo, err := g.getProject(ctx, client, repo.ForgeRemoteID, repo.Owner, repo.Name)
	if err != nil {
		return nil, err
	}

	release, _, err := client.Releases.GetRelease(_repo.ID, pipeline.TagTitle, gitlab.WithContext(ctx))
	if err != nil {
		return nil, err
	}

	pipeline.Author = release.Author.Username
	pipeline.Avatar = release.Author.AvatarURL

	return pipeline, nil
}

func (g *GitLab) loadCommitFromSHA(ctx context.Context, tmpRepo *model.Repo, pipeline *model.Pipeline, sha string) (*model.Pipeline, error) {
	_store, ok := store.TryFromContext(ctx)
	if !ok {
		log.Error().Msg("could not get store from context")
		return pipeline, nil
	}

	repo, err := _store.GetRepoNameFallback(g.id, tmpRepo.ForgeRemoteID, tmpRepo.FullName)
	if err != nil {
		return nil, err
	}

	user, err := _store.GetUser(repo.UserID)
	if err != nil {
		return nil, err
	}

	forge.Refresh(ctx, g, _store, user)

	client, err := newClient(g.url, user.AccessToken, g.skipVerify)
	if err != nil {
		return nil, err
	}

	_repo, err := g.getProject(ctx, client, repo.ForgeRemoteID, repo.Owner, repo.Name)
	if err != nil {
		return nil, err
	}

	cm, _, err := client.Commits.GetCommit(_repo.ID, sha, &gitlab.GetCommitOptions{}, gitlab.WithContext(ctx))
	if err != nil {
		return nil, err
	}

	// For annotated tags `sha` is the tag object's own SHA; the commits
	// endpoint resolves it to the tagged commit. Record that commit so
	// CI_COMMIT_SHA matches the commit GitLab shows on the tag page.
	pipeline.Commit = cm.ID

	// Do not set pipeline.Author from the git commit metadata here: it is
	// controlled by whoever made the commit and would overwrite the author
	// taken from the authenticated webhook (convertTagHook sets it to
	// hook.UserUsername). Trusting it lets a pusher spoof an
	// ApprovalAllowedUsers entry and skip approval (CVE-2026-58370).
	pipeline.Email = cm.AuthorEmail
	pipeline.Message = cm.Message
	pipeline.Timestamp = cm.CommittedDate.Unix()
	if len(pipeline.Email) != 0 {
		pipeline.Avatar = getUserAvatar(pipeline.Email)
	}

	return pipeline, nil
}
