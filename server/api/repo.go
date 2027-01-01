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

package api

import (
	"context"
	"encoding/base32"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog/log"
	"github.com/tink-crypto/tink-go/v2/subtle/random"

	"go.woodpecker-ci.org/woodpecker/v3/server"
	"go.woodpecker-ci.org/woodpecker/v3/server/forge"
	forge_types "go.woodpecker-ci.org/woodpecker/v3/server/forge/types"
	"go.woodpecker-ci.org/woodpecker/v3/server/model"
	"go.woodpecker-ci.org/woodpecker/v3/server/router/middleware/session"
	"go.woodpecker-ci.org/woodpecker/v3/server/store"
	"go.woodpecker-ci.org/woodpecker/v3/server/store/types"
	"go.woodpecker-ci.org/woodpecker/v3/shared/token"
)

// getOrCreateOrg resolves the org named owner on the given forge, creating it
// from forge data if it is not known yet.
func getOrCreateOrg(c *gin.Context, _store store.Store, _forge forge.Forge, user *model.User, forgeID int64, owner string) (*model.Org, error) {
	org, err := _store.OrgFindByName(owner, forgeID)
	if err != nil && !errors.Is(err, types.ErrRecordNotExist) {
		return nil, err
	}

	// create an org if it doesn't exist yet
	if errors.Is(err, types.ErrRecordNotExist) {
		org, err = _forge.Org(c, user, owner)
		if err != nil {
			return nil, fmt.Errorf("failed to fetch organization from forge: %w", err)
		}

		org.ForgeID = forgeID
		err = _store.OrgCreate(org)
		if err != nil {
			return nil, fmt.Errorf("failed to create organization: %w", err)
		}
	}

	return org, nil
}

// PostRepo
//
//	@Summary	Activate a repository
//	@Router		/repos [post]
//	@Produce	json
//	@Success	200	{object}	Repo
//	@Tags		Repositories
//	@Param		Authorization	header	string	true	"Insert your personal access token"	default(Bearer <personal access token>)
//	@Param		forge_remote_id	query	string	true	"the id of a repository at the forge"
func PostRepo(c *gin.Context) {
	_store := store.FromContext(c)
	user := session.User(c)
	_forge, err := server.Config.Services.Manager.ForgeFromUser(user)
	if err != nil {
		log.Error().Err(err).Msg("Cannot get forge from user")
		_ = c.AbortWithError(http.StatusInternalServerError, err)
		return
	}

	forge.Refresh(c, _forge, _store, user)

	forgeRemoteID := model.ForgeRemoteID(c.Query("forge_remote_id"))
	if !forgeRemoteID.IsValid() {
		c.String(http.StatusBadRequest, "No forge_remote_id provided")
		return
	}

	repo, err := _store.GetRepoForgeID(user.ForgeID, forgeRemoteID)
	enabledOnce := err == nil // if there's no error, the repo was found and enabled once already
	if enabledOnce && repo.IsActive {
		c.String(http.StatusConflict, "Repository is already active.")
		return
	} else if err != nil && !errors.Is(err, types.ErrRecordNotExist) {
		msg := "could not get repo by remote id from store."
		log.Error().Err(err).Msg(msg)
		c.String(http.StatusInternalServerError, msg)
		return
	}

	from, err := _forge.Repo(c, user, forgeRemoteID, "", "")
	if err != nil {
		c.String(http.StatusInternalServerError, "Could not fetch repository from forge.")
		return
	}
	if !from.Perm.Admin {
		c.String(http.StatusForbidden, "User has to be a admin of this repository")
		return
	}
	if !server.Config.Permissions.OwnersAllowlist.IsAllowed(from) {
		c.String(http.StatusForbidden, "Repo owner is not allowed")
		return
	}

	from.ForgeID = user.ForgeID
	if enabledOnce {
		repo.Update(from)
	} else {
		repo = from
		repo.VisibilitySync = true
		repo.RequireApproval = server.Config.Pipeline.DefaultApprovalMode
		repo.AllowPull = server.Config.Pipeline.DefaultAllowPullRequests
		repo.AllowDeploy = false
		repo.CancelPreviousPipelineEvents = server.Config.Pipeline.DefaultCancelPreviousPipelineEvents
	}
	repo.IsActive = true
	repo.UserID = user.ID

	if repo.Visibility == "" {
		repo.Visibility = model.VisibilityPublic
		if repo.IsSCMPrivate {
			repo.Visibility = model.VisibilityPrivate
		}
	}

	if repo.Timeout == 0 {
		repo.Timeout = server.Config.Pipeline.DefaultTimeout
	} else if repo.Timeout > server.Config.Pipeline.MaxTimeout {
		repo.Timeout = server.Config.Pipeline.MaxTimeout
	}

	if repo.WebhookSecret == "" {
		repo.WebhookSecret = base32.StdEncoding.EncodeToString(
			random.GetRandomBytes(32),
		)
	}

	// find org of repo
	org, err := getOrCreateOrg(c, _store, _forge, user, user.ForgeID, repo.Owner)
	if err != nil {
		msg := fmt.Sprintf("Could not find or create organization %s.", repo.Owner)
		log.Error().Err(err).Msg(msg)
		c.String(http.StatusInternalServerError, msg)
		return
	}

	repo.OrgID = org.ID

	// creates the jwt token used to verify the repository
	t := token.New(token.HookToken)
	t.Set("repo-forge-remote-id", string(forgeRemoteID))
	t.Set("forge-id", strconv.FormatInt(repo.ForgeID, 10))
	sig, err := t.Sign(repo.WebhookSecret)
	if err != nil {
		msg := "could not generate new jwt token."
		log.Error().Err(err).Msg(msg)
		c.String(http.StatusInternalServerError, msg)
		return
	}

	hookURL := fmt.Sprintf(
		"%s/api/hook?access_token=%s",
		server.Config.Server.WebhookHost,
		sig,
	)

	err = _forge.Activate(c, user, repo, hookURL)
	if err != nil {
		msg := "could not create webhook in forge."
		log.Error().Err(err).Msg(msg)
		c.String(http.StatusInternalServerError, msg)
		return
	}

	if enabledOnce {
		err = _store.UpdateRepo(repo)
	} else {
		err = _store.CreateRepo(repo)
	}
	if err != nil {
		if errors.Is(err, types.ErrInsertDuplicateDetected) {
			c.String(http.StatusConflict, "Repository already exists in Woodpecker. Remove the stale repository entry and try again.")
			return
		}
		msg := "could not create/update repo in store."
		log.Error().Err(err).Msg(msg)
		c.String(http.StatusInternalServerError, msg)
		return
	}

	repo.Perm = from.Perm
	repo.Perm.Synced = time.Now().Unix()
	repo.Perm.UserID = user.ID
	repo.Perm.RepoID = repo.ID
	err = _store.PermUpsert(repo.Perm)
	if err != nil {
		c.String(http.StatusInternalServerError, err.Error())
		return
	}

	c.JSON(http.StatusOK, repo)
}

// PatchRepo
//
//	@Summary	Update a repository
//	@Router		/repos/{repo_id} [patch]
//	@Produce	json
//	@Success	200	{object}	Repo
//	@Tags		Repositories
//	@Param		Authorization	header	string		true	"Insert your personal access token"	default(Bearer <personal access token>)
//	@Param		repo_id			path	int			true	"the repository id"
//	@Param		repo			body	RepoPatch	true	"the repository's information"
func PatchRepo(c *gin.Context) {
	_store := store.FromContext(c)
	repo := session.Repo(c)
	user := session.User(c)

	in := new(model.RepoPatch)
	if err := c.Bind(in); err != nil {
		_ = c.AbortWithError(http.StatusBadRequest, err)
		return
	}

	if in.Timeout != nil && *in.Timeout > server.Config.Pipeline.MaxTimeout && !user.Admin {
		c.String(http.StatusForbidden, fmt.Sprintf("Timeout is not allowed to be higher than max timeout (%d min)", server.Config.Pipeline.MaxTimeout))
		return
	}

	if in.Trusted != nil {
		// if user is not admin
		if !user.Admin &&
			// and some trusted settings got changed
			((in.Trusted.Network != nil && *in.Trusted.Network != repo.Trusted.Network) ||
				(in.Trusted.Volumes != nil && *in.Trusted.Volumes != repo.Trusted.Volumes) ||
				(in.Trusted.Security != nil && *in.Trusted.Security != repo.Trusted.Security)) {
			log.Trace().Msgf("user '%s' wants to change trusted without being an instance admin", user.Login)
			// return error
			c.String(http.StatusForbidden, "Insufficient privileges")
			return
		}

		if in.Trusted.Network != nil {
			repo.Trusted.Network = *in.Trusted.Network
		}
		if in.Trusted.Security != nil {
			repo.Trusted.Security = *in.Trusted.Security
		}
		if in.Trusted.Volumes != nil {
			repo.Trusted.Volumes = *in.Trusted.Volumes
		}
	}

	if in.AllowPull != nil {
		repo.AllowPull = *in.AllowPull
	}
	if in.AllowDeploy != nil {
		repo.AllowDeploy = *in.AllowDeploy
	}

	if in.RequireApproval != nil {
		if mode := model.ApprovalMode(*in.RequireApproval); mode.Valid() {
			repo.RequireApproval = mode
		} else {
			c.String(http.StatusBadRequest, "Invalid require-approval setting")
			return
		}
	}
	if in.ApprovalAllowedUsers != nil {
		repo.ApprovalAllowedUsers = *in.ApprovalAllowedUsers
	}
	if in.Timeout != nil {
		repo.Timeout = *in.Timeout
		if repo.Timeout < 1 {
			c.String(http.StatusBadRequest, "Timeout must be at least 1 minute")
			return
		}
	}
	if in.Config != nil {
		repo.Config = *in.Config
	}
	if in.CancelPreviousPipelineEvents != nil {
		repo.CancelPreviousPipelineEvents = *in.CancelPreviousPipelineEvents
	}
	if in.NetrcTrusted != nil {
		repo.NetrcTrustedPlugins = *in.NetrcTrusted
	}
	if in.VisibilitySync != nil {
		repo.VisibilitySync = *in.VisibilitySync
	}
	if in.Visibility != nil && !repo.VisibilitySync {
		switch *in.Visibility {
		case string(model.VisibilityInternal), string(model.VisibilityPrivate), string(model.VisibilityPublic):
			repo.Visibility = model.RepoVisibility(*in.Visibility)
		default:
			c.String(http.StatusBadRequest, "Invalid visibility type")
			return
		}
	}
	if in.ConfigExtensionEndpoint != nil {
		repo.ConfigExtensionEndpoint = *in.ConfigExtensionEndpoint
	}
	if in.ConfigExtensionExclusive != nil {
		repo.ConfigExtensionExclusive = *in.ConfigExtensionExclusive
	}
	if in.ConfigExtensionNetrc != nil {
		repo.ConfigExtensionNetrc = *in.ConfigExtensionNetrc
	}
	if in.RegistryExtensionEndpoint != nil {
		repo.RegistryExtensionEndpoint = *in.RegistryExtensionEndpoint
	}
	if in.RegistryExtensionNetrc != nil {
		repo.RegistryExtensionNetrc = *in.RegistryExtensionNetrc
	}
	if in.SecretExtensionEndpoint != nil {
		repo.SecretExtensionEndpoint = *in.SecretExtensionEndpoint
	}
	if in.SecretExtensionNetrc != nil {
		repo.SecretExtensionNetrc = *in.SecretExtensionNetrc
	}

	err := _store.UpdateRepo(repo)
	if err != nil {
		_ = c.AbortWithError(http.StatusInternalServerError, err)
		return
	}

	c.JSON(http.StatusOK, repo)
}

// ChownRepo
//
//	@Summary	Change a repository's owner to the currently authenticated user
//	@Router		/repos/{repo_id}/chown [post]
//	@Produce	json
//	@Success	200	{object}	Repo
//	@Tags		Repositories
//	@Param		Authorization	header	string	true	"Insert your personal access token"	default(Bearer <personal access token>)
//	@Param		repo_id			path	int		true	"the repository id"
func ChownRepo(c *gin.Context) {
	_store := store.FromContext(c)
	repo := session.Repo(c)
	user := session.User(c)
	repo.UserID = user.ID

	err := _store.UpdateRepo(repo)
	if err != nil {
		_ = c.AbortWithError(http.StatusInternalServerError, err)
		return
	}
	c.JSON(http.StatusOK, repo)
}

// LookupRepo
//
//	@Summary	Lookup a repository by full name
//	@Router		/repos/lookup/{repo_full_name} [get]
//	@Produce	json
//	@Success	200	{object}	Repo
//	@Tags		Repositories
//	@Param		Authorization	header	string	true	"Insert your personal access token"	default(Bearer <personal access token>)
//	@Param		repo_full_name	path	string	true	"the repository full name / slug"
func LookupRepo(c *gin.Context) {
	c.JSON(http.StatusOK, session.Repo(c))
}

// GetRepo
//
//	@Summary	Get a repository
//	@Router		/repos/{repo_id} [get]
//	@Produce	json
//	@Success	200	{object}	Repo
//	@Tags		Repositories
//	@Param		Authorization	header	string	true	"Insert your personal access token"	default(Bearer <personal access token>)
//	@Param		repo_id			path	int		true	"the repository id"
func GetRepo(c *gin.Context) {
	c.JSON(http.StatusOK, session.Repo(c))
}

// GetRepoPermissions
//
//	@Summary		Check current authenticated users access to the repository
//	@Description	The repository permission, according to the used access token.
//	@Router			/repos/{repo_id}/permissions [get]
//	@Produce		json
//	@Success		200	{object}	Perm
//	@Tags			Repositories
//	@Param			Authorization	header	string	true	"Insert your personal access token"	default(Bearer <personal access token>)
//	@Param			repo_id			path	int		true	"the repository id"
func GetRepoPermissions(c *gin.Context) {
	perm := session.Perm(c)
	c.JSON(http.StatusOK, perm)
}

// GetRepoBranches
//
//	@Summary	Get branches of a repository
//	@Router		/repos/{repo_id}/branches [get]
//	@Produce	json
//	@Success	200	{array}	string
//	@Tags		Repositories
//	@Param		Authorization	header	string	true	"Insert your personal access token"	default(Bearer <personal access token>)
//	@Param		repo_id			path	int		true	"the repository id"
//	@Param		page			query	int		false	"for response pagination, page offset number"	default(1)
//	@Param		perPage			query	int		false	"for response pagination, max items per page"	default(50)
func GetRepoBranches(c *gin.Context) {
	_store := store.FromContext(c)
	repo := session.Repo(c)
	_forge, err := server.Config.Services.Manager.ForgeFromRepo(repo)
	if err != nil {
		log.Error().Err(err).Msg("Cannot get forge from repo")
		_ = c.AbortWithError(http.StatusInternalServerError, err)
		return
	}

	repoUser, err := _store.GetUser(repo.UserID)
	if err != nil {
		handleDBError(c, err)
		return
	}

	forge.Refresh(c, _forge, _store, repoUser)

	branches, err := _forge.Branches(c, repoUser, repo, session.Pagination(c))
	if errors.Is(err, forge_types.ErrNotImplemented) {
		log.Debug().Msg("Could not fetch repo branch list as forge adapter did not implement it")
	} else if err != nil {
		log.Error().Err(err).Msg("failed to load branches")
		c.String(http.StatusInternalServerError, "failed to load branches: %s", err)
		return
	}

	c.JSON(http.StatusOK, branches)
}

// GetRepoTags
//
//	@Summary	Get tags of a repository
//	@Router		/repos/{repo_id}/tags [get]
//	@Produce	json
//	@Success	200	{array}	string
//	@Tags		Repositories
//	@Param		Authorization	header	string	true	"Insert your personal access token"	default(Bearer <personal access token>)
//	@Param		repo_id			path	int		true	"the repository id"
//	@Param		page			query	int		false	"for response pagination, page offset number"	default(1)
//	@Param		perPage			query	int		false	"for response pagination, max items per page"	default(50)
func GetRepoTags(c *gin.Context) {
	_store := store.FromContext(c)
	repo := session.Repo(c)
	_forge, err := server.Config.Services.Manager.ForgeFromRepo(repo)
	if err != nil {
		log.Error().Err(err).Msg("Cannot get forge from repo")
		_ = c.AbortWithError(http.StatusInternalServerError, err)
		return
	}

	repoUser, err := _store.GetUser(repo.UserID)
	if err != nil {
		handleDBError(c, err)
		return
	}

	forge.Refresh(c, _forge, _store, repoUser)

	tags, err := _forge.Tags(c, repoUser, repo, session.Pagination(c))
	if errors.Is(err, forge_types.ErrNotImplemented) {
		log.Debug().Msg("Could not fetch repo tag list as forge adapter did not implement it")
	} else if err != nil {
		log.Error().Err(err).Msg("failed to load tags")
		c.String(http.StatusInternalServerError, "failed to load tags: %s", err)
		return
	}

	c.JSON(http.StatusOK, tags)
}

// GetRepoPullRequests
//
//	@Summary	List active pull requests of a repository
//	@Router		/repos/{repo_id}/pull_requests [get]
//	@Produce	json
//	@Success	200	{array}	PullRequest
//	@Tags		Repositories
//	@Param		Authorization	header	string	true	"Insert your personal access token"	default(Bearer <personal access token>)
//	@Param		repo_id			path	int		true	"the repository id"
//	@Param		page			query	int		false	"for response pagination, page offset number"	default(1)
//	@Param		perPage			query	int		false	"for response pagination, max items per page"	default(50)
func GetRepoPullRequests(c *gin.Context) {
	_store := store.FromContext(c)
	repo := session.Repo(c)
	_forge, err := server.Config.Services.Manager.ForgeFromRepo(repo)
	if err != nil {
		log.Error().Err(err).Msg("Cannot get forge from repo")
		_ = c.AbortWithError(http.StatusInternalServerError, err)
		return
	}

	repoUser, err := _store.GetUser(repo.UserID)
	if err != nil {
		handleDBError(c, err)
		return
	}

	forge.Refresh(c, _forge, _store, repoUser)

	prs, err := _forge.PullRequests(c, repoUser, repo, session.Pagination(c))
	if errors.Is(err, forge_types.ErrNotImplemented) {
		log.Debug().Msg("Could not fetch repo pull-request list as forge adapter did not implement it")
	} else if err != nil {
		_ = c.AbortWithError(http.StatusInternalServerError, err)
		return
	}

	c.JSON(http.StatusOK, prs)
}

// DeleteRepo
//
//	@Summary	Delete a repository
//	@Router		/repos/{repo_id} [delete]
//	@Produce	json
//	@Success	200	{object}	Repo
//	@Tags		Repositories
//	@Param		Authorization	header	string	true	"Insert your personal access token"	default(Bearer <personal access token>)
//	@Param		repo_id			path	int		true	"the repository id"
func DeleteRepo(c *gin.Context) {
	remove, _ := strconv.ParseBool(c.Query("remove"))
	_store := store.FromContext(c)
	repo := session.Repo(c)
	user := session.User(c)
	_forge, err := server.Config.Services.Manager.ForgeFromRepo(repo)
	if err != nil {
		log.Error().Err(err).Msg("Cannot get forge from repo")
		_ = c.AbortWithError(http.StatusInternalServerError, err)
		return
	}

	forge.Refresh(c, _forge, _store, user)

	if err := _forge.Deactivate(c, user, repo, server.Config.Server.WebhookHost); err != nil {
		log.Error().Err(err).Msgf("could not deactivate repo [%d] on forge", repo.ID)

		// in case we want to delete the repo on our side we should not worry to much on the forge side
		// also if we get signalized that the repo on the forge is gone we can just ignore that
		if errors.Is(err, forge_types.ErrRepoNotFound) || remove {
			log.Debug().Msg("ignore deactivating repo on forge")
		} else {
			_ = c.AbortWithError(http.StatusInternalServerError, err)
			return
		}
	}

	if remove {
		if err := deleteStoredRepoLogs(c, _store, repo); err != nil {
			_ = c.AbortWithError(http.StatusInternalServerError, err)
			return
		}

		if err := _store.DeleteRepo(repo); err != nil {
			handleDBError(c, err)
			return
		}
	} else {
		repo.IsActive = false
		repo.UserID = 0
		repo.CloneSecret = nil

		if err := _store.UpdateRepo(repo); err != nil {
			_ = c.AbortWithError(http.StatusInternalServerError, err)
			return
		}
	}

	c.JSON(http.StatusOK, repo)
}

// deleteStoredRepoLogs deletes the logs of every step of a repo from the log store,
// see deleteStoredLogs.
func deleteStoredRepoLogs(ctx context.Context, _store store.Store, repo *model.Repo) error {
	const perPage = 50
	opts := &model.ListOptionsWithAll{ListOptions: &model.ListOptions{Page: 1, PerPage: perPage}}
	for {
		pipelines, err := _store.GetPipelineList(repo, opts, nil)
		if err != nil {
			return err
		}

		for _, pipeline := range pipelines {
			if err := deleteStoredLogs(ctx, _store, pipeline.ID); err != nil {
				return err
			}
		}

		if len(pipelines) < perPage {
			return nil
		}
		opts.Page++
	}
}

// RepairRepo
//
//	@Summary	Repair a repository
//	@Router		/repos/{repo_id}/repair [post]
//	@Produce	plain
//	@Success	204
//	@Tags		Repositories
//	@Param		Authorization	header	string	true	"Insert your personal access token"	default(Bearer <personal access token>)
//	@Param		repo_id			path	int		true	"the repository id"
func RepairRepo(c *gin.Context) {
	repo := session.Repo(c)
	err := repairRepo(c, repo, true)
	if err != nil {
		log.Error().Err(err).Msgf("repair repo '%s' failed", repo.FullName)
		_ = c.AbortWithError(http.StatusInternalServerError, err)
		return
	}

	c.Status(http.StatusNoContent)
}

// MoveRepo
//
//	@Summary	Move a repository to a new owner
//	@Router		/repos/{repo_id}/move [post]
//	@Produce	plain
//	@Success	204
//	@Tags		Repositories
//	@Param		Authorization	header	string	true	"Insert your personal access token"	default(Bearer <personal access token>)
//	@Param		repo_id			path	int		true	"the repository id"
//	@Param		to				query	string	true	"the username to move the repository to"
func MoveRepo(c *gin.Context) {
	_store := store.FromContext(c)
	repo := session.Repo(c)
	user := session.User(c)
	_forge, err := server.Config.Services.Manager.ForgeFromRepo(repo)
	if err != nil {
		log.Error().Err(err).Msg("Cannot get forge from repo")
		_ = c.AbortWithError(http.StatusInternalServerError, err)
		return
	}

	forge.Refresh(c, _forge, _store, user)

	to, exists := c.GetQuery("to")
	if !exists {
		err := fmt.Errorf("missing required to query value")
		_ = c.AbortWithError(http.StatusInternalServerError, err)
		return
	}

	owner, name, errParse := model.ParseRepo(to)
	if errParse != nil {
		_ = c.AbortWithError(http.StatusInternalServerError, errParse)
		return
	}

	from, err := _forge.Repo(c, user, "", owner, name)
	if err != nil {
		_ = c.AbortWithError(http.StatusInternalServerError, err)
		return
	}
	from.ForgeID = repo.ForgeID
	if !from.Perm.Admin {
		c.AbortWithStatus(http.StatusUnauthorized)
		return
	}

	err = _store.CreateRedirection(&model.Redirection{RepoID: repo.ID, FullName: repo.FullName})
	if err != nil {
		_ = c.AbortWithError(http.StatusInternalServerError, err)
		return
	}

	repo.Update(from)

	// the owner changed, so re-resolve the org of the repo: org-level
	// secrets and registries of the old owner must no longer apply
	org, err := getOrCreateOrg(c, _store, _forge, user, repo.ForgeID, repo.Owner)
	if err != nil {
		msg := fmt.Sprintf("Could not find or create organization %s.", repo.Owner)
		log.Error().Err(err).Msg(msg)
		c.String(http.StatusInternalServerError, msg)
		return
	}
	repo.OrgID = org.ID

	errStore := _store.UpdateRepo(repo)
	if errStore != nil {
		_ = c.AbortWithError(http.StatusInternalServerError, errStore)
		return
	}
	repo.Perm = from.Perm
	repo.Perm.Synced = time.Now().Unix()
	repo.Perm.UserID = user.ID
	repo.Perm.RepoID = repo.ID
	errStore = _store.PermUpsert(repo.Perm)
	if errStore != nil {
		_ = c.AbortWithError(http.StatusInternalServerError, errStore)
		return
	}

	// creates the jwt token used to verify the repository
	t := token.New(token.HookToken)
	t.Set("repo-forge-remote-id", string(repo.ForgeRemoteID))
	t.Set("forge-id", strconv.FormatInt(repo.ForgeID, 10))
	sig, err := t.Sign(repo.WebhookSecret)
	if err != nil {
		c.String(http.StatusInternalServerError, err.Error())
		return
	}

	// reconstruct the hook url
	host := server.Config.Server.WebhookHost
	hookURL := fmt.Sprintf(
		"%s/api/hook?access_token=%s",
		host,
		sig,
	)

	if err := _forge.Deactivate(c, user, repo, host); err != nil {
		log.Trace().Err(err).Msgf("deactivate repo '%s' for move to activate later, got an error", strconv.FormatInt(repo.ID, 10))
	}
	if err := _forge.Activate(c, user, repo, hookURL); err != nil {
		c.String(http.StatusInternalServerError, err.Error())
		return
	}
	// keep what the forge wrote on activation, like a new clone secret
	if err := _store.UpdateRepo(repo); err != nil {
		c.String(http.StatusInternalServerError, err.Error())
		return
	}
	c.Status(http.StatusNoContent)
}

// GetAllRepos
//
//	@Summary		List all repositories on the server
//	@Description	Returns a list of all repositories. Requires admin rights.
//	@Router			/repos [get]
//	@Produce		json
//	@Success		200	{array}	Repo
//	@Tags			Repositories
//	@Param			Authorization	header	string	true	"Insert your personal access token"	default(Bearer <personal access token>)
//	@Param			active			query	bool	false	"only list active repos"
//	@Param			page			query	int		false	"for response pagination, page offset number"	default(1)
//	@Param			perPage			query	int		false	"for response pagination, max items per page"	default(50)
func GetAllRepos(c *gin.Context) {
	_store := store.FromContext(c)

	active, _ := strconv.ParseBool(c.Query("active"))

	repos, err := _store.RepoListAll(active, session.Pagination(c).All())
	if err != nil {
		c.String(http.StatusInternalServerError, "Error fetching repository list. %s", err)
		return
	}

	c.JSON(http.StatusOK, repos)
}

// RepairAllRepos
//
//	@Summary		Repair all repositories on the server
//	@Description	Executes a repair process on all repositories. Requires admin rights.
//	@Router			/repos/repair [post]
//	@Produce		plain
//	@Success		204
//	@Tags			Repositories
//	@Param			Authorization	header	string	true	"Insert your personal access token"	default(Bearer <personal access token>)
func RepairAllRepos(c *gin.Context) {
	_store := store.FromContext(c)

	repos, err := _store.RepoListAll(true, &model.ListOptionsWithAll{All: true})
	if err != nil {
		c.String(http.StatusInternalServerError, "Error fetching repository list. %s", err)
		return
	}

	failedRepos := make([]int64, 0)
	for _, r := range repos {
		// updatePermissions is false as RepoListAll does not load permissions
		updatePermissions := false
		err := repairRepo(c, r, updatePermissions)
		if err != nil {
			failedRepos = append(failedRepos, r.ID)
			_ = c.Error(err)
			log.Error().Err(err).Msgf("failed to repair repo '%s'", r.FullName)
		}
	}

	if len(failedRepos) > 0 {
		c.JSON(http.StatusInternalServerError, map[string]any{
			"error":        "failed to repair some repos",
			"failed_repos": failedRepos,
		})
	} else {
		c.Status(http.StatusNoContent)
	}
}

func repairRepo(c *gin.Context, repo *model.Repo, updatePermissions bool) error {
	_store := store.FromContext(c)
	_forge, err := server.Config.Services.Manager.ForgeFromRepo(repo)
	if err != nil {
		log.Error().Err(err).Msg("Cannot get forge from repo")
		return err
	}

	repoUser, err := repairRepoUser(c, repo, _store)
	if err != nil {
		log.Error().Err(err).Msgf("cannot assign user to repo '%s'", repo.FullName)
		return err
	}

	// refresh user token if necessary
	forge.Refresh(c, _forge, _store, repoUser)

	from, err := _forge.Repo(c, repoUser, repo.ForgeRemoteID, repo.Owner, repo.Name)
	if err != nil {
		// If we have valid ForgeRemoteID and can not find the repo,
		// we assume the repo was deleted and try to get a new one if it was re-created.
		if errors.Is(err, forge_types.ErrRepoNotFound) && repo.ForgeRemoteID.IsValid() {
			from, err = _forge.Repo(c, repoUser, "", repo.Owner, repo.Name)
			if err == nil {
				log.Debug().Str("repoFullName", repo.FullName).
					Str("old ForgeRemoteID", string(repo.ForgeRemoteID)).Str("new ForgeRemoteID", string(from.ForgeRemoteID)).
					Msgf("RepoRepair detected remote repo ID change and updated it")
			}
		}
	}
	if err != nil {
		log.Error().Err(err).Msgf("get repo '%s/%s' from forge", repo.Owner, repo.Name)
		return fmt.Errorf("fetching repo from forge: %w", err)
	}

	from.ForgeID = repo.ForgeID

	if repo.FullName != from.FullName {
		// create a redirection
		err = _store.CreateRedirection(&model.Redirection{RepoID: repo.ID, FullName: repo.FullName})
		if err != nil {
			return err
		}
	}

	repo.Update(from)

	if updatePermissions {
		repo.Perm = from.Perm
		repo.Perm.Synced = time.Now().Unix()
		repo.Perm.UserID = repoUser.ID
		repo.Perm.RepoID = repo.ID
		if err := _store.PermUpsert(repo.Perm); err != nil {
			return err
		}
	}

	repo.WebhookSecret = base32.StdEncoding.EncodeToString(random.GetRandomBytes(32))

	// creates a new jwt token used to verify webhook calls
	t := token.New(token.HookToken)
	t.Set("repo-forge-remote-id", string(repo.ForgeRemoteID))
	t.Set("forge-id", strconv.FormatInt(repo.ForgeID, 10))
	sig, err := t.Sign(repo.WebhookSecret)
	if err != nil {
		return err
	}

	// reconstruct the webhook url
	host := server.Config.Server.WebhookHost
	hookURL := fmt.Sprintf(
		"%s/api/hook?access_token=%s",
		host,
		sig,
	)

	// Persist revocation before replacing the remote webhook, even if activation fails.
	if err := _store.UpdateRepo(repo); err != nil {
		return err
	}

	// remove webhook (deactivate) and recreate it (activate)
	if err := _forge.Deactivate(c, repoUser, repo, host); err != nil {
		log.Debug().Err(err).Msgf("deactivate repo '%s' to repair failed", repo.FullName)
	}

	if err := _forge.Activate(c, repoUser, repo, hookURL); err != nil {
		return err
	}
	// keep what the forge wrote on activation, like a new clone secret
	return _store.UpdateRepo(repo)
}

func repairRepoUser(c *gin.Context, repo *model.Repo, _store store.Store) (*model.User, error) {
	repoUser, err := _store.GetUser(repo.UserID)
	if err != nil {
		if errors.Is(err, types.ErrRecordNotExist) {
			oldUserID := repo.UserID
			sessionUser := session.User(c)
			repo.UserID = sessionUser.ID
			err = _store.UpdateRepo(repo)
			if err != nil {
				return nil, err
			}
			log.Debug().Msgf("Could not find repo user with ID %d during repo repair, set to repair request user with ID %d", oldUserID, sessionUser.ID)
			return sessionUser, nil
		}
		return nil, err
	}

	return repoUser, nil
}
