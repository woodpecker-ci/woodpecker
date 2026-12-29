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

package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog/log"

	"go.woodpecker-ci.org/woodpecker/v3/server"
	"go.woodpecker-ci.org/woodpecker/v3/server/forge"
	"go.woodpecker-ci.org/woodpecker/v3/server/model"
	"go.woodpecker-ci.org/woodpecker/v3/server/pipeline"
	"go.woodpecker-ci.org/woodpecker/v3/server/pipeline/metadata"
	"go.woodpecker-ci.org/woodpecker/v3/server/router/middleware/session"
	"go.woodpecker-ci.org/woodpecker/v3/server/store"
	"go.woodpecker-ci.org/woodpecker/v3/server/store/types"
)

// CreatePipeline
//
//	@Summary	Trigger a manual pipeline
//	@Router		/repos/{repo_id}/pipelines [post]
//	@Produce	json
//	@Success	200	{object}	Pipeline
//	@Tags		Pipelines
//	@Param		Authorization	header	string			true	"Insert your personal access token"	default(Bearer <personal access token>)
//	@Param		repo_id			path	int				true	"the repository id"
//	@Param		pipelineOptions	body	PipelineOptions	true	"the options for the pipeline to run"
func CreatePipeline(c *gin.Context) {
	_store := store.FromContext(c)
	repo := session.Repo(c)
	_forge, err := server.Config.Services.Manager.ForgeFromRepo(repo)
	if err != nil {
		log.Error().Err(err).Msg("Cannot get forge from repo")
		c.AbortWithStatus(http.StatusInternalServerError)
		return
	}

	// parse create options
	var opts model.PipelineOptions
	err = json.NewDecoder(c.Request.Body).Decode(&opts)
	if err != nil {
		_ = c.AbortWithError(http.StatusBadRequest, err)
		return
	}

	if err := opts.Validate(); err != nil {
		c.String(http.StatusBadRequest, err.Error())
		return
	}

	user := session.User(c)

	lastCommit, label, err := resolveManualCommit(c, _forge, user, repo, &opts)
	if err != nil {
		handleResolveErr(c, err)
		return
	}

	tmpPipeline := createTmpPipeline(model.EventManual, lastCommit, user, &opts, label)

	pl, err := pipeline.Create(c, _store, repo, tmpPipeline)
	if err != nil {
		handlePipelineErr(c, err)
		return
	}

	if pl != nil {
		c.JSON(http.StatusOK, pl.ToAPIModel())
	} else {
		c.Status(http.StatusNoContent)
	}
}

// resolveManualCommit returns the commit of the branch, tag or SHA set in the options and the name to show for it.
func resolveManualCommit(ctx context.Context, _forge forge.Forge, user *model.User, repo *model.Repo, opts *model.PipelineOptions) (commit *model.Commit, label string, err error) {
	switch {
	case opts.Branch != "":
		commit, err = _forge.BranchHead(ctx, user, repo, opts.Branch)
		return commit, opts.Branch, err
	case opts.Tag != "":
		commit, err = _forge.TagHead(ctx, user, repo, opts.Tag)
		return commit, opts.Tag, err
	default:
		commit, err = _forge.Commit(ctx, user, repo, opts.SHA)
		return commit, opts.SHA, err
	}
}

// handleResolveErr reports that the branch, tag or commit of a manual pipeline could not be resolved.
func handleResolveErr(c *gin.Context, err error) {
	err = fmt.Errorf("could not resolve ref: %w", err)

	// the forge did not answer, so the ref itself can be fine
	var netErr net.Error
	if errors.As(err, &netErr) {
		_ = c.AbortWithError(http.StatusInternalServerError, err)
		return
	}

	c.String(http.StatusBadRequest, "%s", err)
}

func createTmpPipeline(event model.WebhookEvent, commit *model.Commit, user *model.User, opts *model.PipelineOptions, label string) *model.Pipeline {
	pl := &model.Pipeline{
		Event:     event,
		Commit:    commit.SHA,
		Timestamp: time.Now().UTC().Unix(),

		Avatar:  user.Avatar,
		Message: "MANUAL PIPELINE @ " + label,

		AdditionalVariables: opts.Variables,
		SelectedWorkflow:    opts.Workflow,

		Author: user.Login,
		Email:  user.Email,

		ForgeURL: commit.ForgeURL,
	}
	switch {
	case opts.Tag != "":
		pl.Ref = "refs/tags/" + opts.Tag
		pl.TagTitle = opts.Tag
	case opts.SHA != "":
		pl.Ref = commit.SHA
	default:
		pl.Branch = opts.Branch
		pl.Ref = "refs/heads/" + opts.Branch
	}

	if opts.Message != "" {
		pl.Message = "MANUAL: " + opts.Message + " @ " + label
	}

	return pl
}

// GetRepoWorkflows
//
//	@Summary		List workflows a manual pipeline would run
//	@Description	Fetches the pipeline config of the branch head, tag or commit and lists the workflows that run on the manual event.
//	@Router			/repos/{repo_id}/workflows [get]
//	@Produce		json
//	@Success		200	{array}	WorkflowInfo
//	@Tags			Pipelines
//	@Param			Authorization	header	string	true	"Insert your personal access token"	default(Bearer <personal access token>)
//	@Param			repo_id			path	int		true	"the repository id"
//	@Param			branch			query	string	false	"the branch to load the config from, defaults to the default branch if no tag or sha is set"
//	@Param			tag				query	string	false	"the tag to load the config from"
//	@Param			sha				query	string	false	"the commit SHA to load the config from"
func GetRepoWorkflows(c *gin.Context) {
	_store := store.FromContext(c)
	repo := session.Repo(c)
	_forge, err := server.Config.Services.Manager.ForgeFromRepo(repo)
	if err != nil {
		log.Error().Err(err).Msg("Cannot get forge from repo")
		c.AbortWithStatus(http.StatusInternalServerError)
		return
	}

	user := session.User(c)
	opts := model.PipelineOptions{Branch: c.Query("branch"), Tag: c.Query("tag"), SHA: c.Query("sha")}
	if opts.Branch == "" && opts.Tag == "" && opts.SHA == "" {
		opts.Branch = repo.Branch
	}
	if err := opts.Validate(); err != nil {
		c.String(http.StatusBadRequest, err.Error())
		return
	}

	lastCommit, label, err := resolveManualCommit(c, _forge, user, repo, &opts)
	if err != nil {
		handleResolveErr(c, err)
		return
	}

	workflows, err := pipeline.ListWorkflows(c, _forge, _store, repo, createTmpPipeline(model.EventManual, lastCommit, user, &opts, label))
	if err != nil {
		handlePipelineErr(c, err)
		return
	}

	c.JSON(http.StatusOK, workflows)
}

// GetPipelines
//
//	@Summary		List repository pipelines
//	@Description	Get a list of pipelines for a repository.
//	@Router			/repos/{repo_id}/pipelines [get]
//	@Produce		json
//	@Success		200	{array}	Pipeline
//	@Tags			Pipelines
//	@Param			Authorization	header	string	true	"Insert your personal access token"	default(Bearer <personal access token>)
//	@Param			repo_id			path	int		true	"the repository id"
//	@Param			page			query	int		false	"for response pagination, page offset number"	default(1)
//	@Param			perPage			query	int		false	"for response pagination, max items per page"	default(50)
//	@Param			before			query	string	false	"only return pipelines before this RFC3339 date"
//	@Param			after			query	string	false	"only return pipelines after this RFC3339 date"
//	@Param			branch			query	string	false	"filter pipelines by branch"
//	@Param			event			query	string	false	"filter pipelines by webhook events (comma separated)"
//	@Param			ref				query	string	false	"filter pipelines by strings contained in ref"
//	@Param			status			query	string	false	"filter pipelines by status"
func GetPipelines(c *gin.Context) {
	repo := session.Repo(c)

	filter := &model.PipelineFilter{
		Branch:      c.Query("branch"),
		RefContains: c.Query("ref"),
	}

	if events := c.Query("event"); events != "" {
		eventList := strings.Split(events, ",")
		wel := make(model.WebhookEventList, 0, len(eventList))
		for _, event := range eventList {
			we := model.WebhookEvent(event)
			if err := we.Validate(); err != nil {
				_ = c.AbortWithError(http.StatusBadRequest, err)
				return
			}
			wel = append(wel, we)
		}
		filter.Events = wel
	}

	if status := c.Query("status"); status != "" {
		ps := model.StatusValue(status)
		if err := ps.Validate(); err != nil {
			_ = c.AbortWithError(http.StatusBadRequest, err)
			return
		}
		filter.Status = ps
	}

	if before := c.Query("before"); before != "" {
		beforeDt, err := time.Parse(time.RFC3339, before)
		if err != nil {
			_ = c.AbortWithError(http.StatusBadRequest, err)
			return
		}
		filter.Before = beforeDt.Unix()
	}

	if after := c.Query("after"); after != "" {
		afterDt, err := time.Parse(time.RFC3339, after)
		if err != nil {
			_ = c.AbortWithError(http.StatusBadRequest, err)
			return
		}
		filter.After = afterDt.Unix()
	}

	pipelines, err := store.FromContext(c).GetPipelineList(repo, session.Pagination(c).All(), filter)
	if err != nil {
		_ = c.AbortWithError(http.StatusInternalServerError, err)
		return
	}

	pls := make([]*model.APIPipeline, len(pipelines))
	for i, p := range pipelines {
		pls[i] = p.ToAPIModel()
	}
	c.JSON(http.StatusOK, pls)
}

// DeletePipeline
//
//	@Summary	Delete a pipeline
//	@Router		/repos/{repo_id}/pipelines/{pipeline_number} [delete]
//	@Produce	plain
//	@Success	204
//	@Tags		Pipelines
//	@Param		Authorization	header	string	true	"Insert your personal access token"	default(Bearer <personal access token>)
//	@Param		repo_id			path	int		true	"the repository id"
//	@Param		pipeline_number	path	int		true	"the number of the pipeline"
func DeletePipeline(c *gin.Context) {
	pl := session.Pipeline(c)

	if ok := pipelineDeleteAllowed(pl); !ok {
		c.String(http.StatusUnprocessableEntity, "Cannot delete pipeline with status %s", pl.Status)
		return
	}

	_store := store.FromContext(c)

	if err := deleteStoredLogs(c, _store, pl.ID); err != nil {
		c.String(http.StatusInternalServerError, "Error deleting pipeline logs. %s", err)
		return
	}

	err := _store.DeletePipeline(pl)
	if err != nil {
		c.String(http.StatusInternalServerError, "Error deleting pipeline. %s", err)
		return
	}

	c.Status(http.StatusNoContent)
}

// deleteStoredLogs deletes the logs of every step of a pipeline from the log store.
// Deleting steps from the database only removes logs kept in the database,
// so logs kept by other log stores would stay behind.
func deleteStoredLogs(ctx context.Context, _store store.Store, pipelineID int64) error {
	steps, err := _store.StepList(pipelineID)
	if err != nil {
		return err
	}

	var errs error
	for _, step := range steps {
		errs = errors.Join(errs, server.Config.Services.LogStore.LogDelete(ctx, step))
	}
	return errs
}

// GetPipeline
//
//	@Summary	Get a repositories pipeline
//	@Router		/repos/{repo_id}/pipelines/{pipeline_number} [get]
//	@Produce	json
//	@Success	200	{object}	Pipeline
//	@Tags		Pipelines
//	@Param		Authorization	header	string	true	"Insert your personal access token"	default(Bearer <personal access token>)
//	@Param		repo_id			path	int		true	"the repository id"
//	@Param		pipeline_number	path	int		true	"the number of the pipeline, OR 'latest'"
func GetPipeline(c *gin.Context) {
	_store := store.FromContext(c)
	if c.Param("pipeline_number") == "latest" {
		GetPipelineLastByBranch(c)
		return
	}

	repo := session.Repo(c)
	num, err := strconv.ParseInt(c.Param("pipeline_number"), 10, 64)
	if err != nil {
		_ = c.AbortWithError(http.StatusBadRequest, err)
		return
	}

	pl, err := _store.GetPipelineNumber(repo, num)
	if err != nil {
		handleDBError(c, err)
		return
	}
	if pl.Workflows, err = _store.WorkflowGetTree(pl); err != nil {
		_ = c.AbortWithError(http.StatusInternalServerError, err)
		return
	}

	c.JSON(http.StatusOK, pl.ToAPIModel())
}

func GetPipelineLastByBranch(c *gin.Context) {
	_store := store.FromContext(c)
	repo := session.Repo(c)
	branch := c.DefaultQuery("branch", repo.Branch)

	pl, err := _store.GetPipelineLastByBranch(repo, branch)
	if err != nil {
		handleDBError(c, err)
		return
	}

	if pl.Workflows, err = _store.WorkflowGetTree(pl); err != nil {
		_ = c.AbortWithError(http.StatusInternalServerError, err)
		return
	}
	c.JSON(http.StatusOK, pl.ToAPIModel())
}

// GetStepLogs
//
//	@Summary	Get logs for a pipeline step
//	@Router		/repos/{repo_id}/logs/{pipeline_number}/{step_id} [get]
//	@Produce	json
//	@Success	200	{array}	LogEntry
//	@Tags		Pipeline logs
//	@Param		Authorization	header	string	true	"Insert your personal access token"	default(Bearer <personal access token>)
//	@Param		repo_id			path	int		true	"the repository id"
//	@Param		pipeline_number	path	int		true	"the number of the pipeline"
//	@Param		step_id			path	int		true	"the step id"
func GetStepLogs(c *gin.Context) {
	step := session.Step(c)

	logs, err := server.Config.Services.LogStore.LogFind(c, step)
	if err != nil {
		handleDBError(c, err)
		return
	}

	c.JSON(http.StatusOK, logs)
}

// DownloadStepLogs
//
//	@Summary	Download logs for a pipeline step
//	@Router		/repos/{repo_id}/logs/{pipeline_number}/{step_id}/download [get]
//	@Produce	plain
//	@Success	200	{string}	string
//	@Tags		Pipeline logs
//	@Param		Authorization	header	string	true	"Insert your personal access token"	default(Bearer <personal access token>)
//	@Param		repo_id			path	int		true	"the repository id"
//	@Param		pipeline_number	path	int		true	"the number of the pipeline"
//	@Param		step_id			path	int		true	"the step id"
func DownloadStepLogs(c *gin.Context) {
	step := session.Step(c)

	logs, err := server.Config.Services.LogStore.LogFind(c, step)
	if err != nil {
		handleDBError(c, err)
		return
	}

	repo := session.Repo(c)
	pl := session.Pipeline(c)
	filename := sanitizeDownloadFilename(fmt.Sprintf("%s-%s-%d-%s.log", repo.Owner, repo.Name, pl.Number, step.Name))
	c.Header("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filename}))
	c.Header("Content-Type", "text/plain; charset=utf-8")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Status(http.StatusOK)

	for i, entry := range logs {
		if i > 0 {
			if _, err = io.WriteString(c.Writer, "\n"); err != nil {
				_ = c.Error(err)
				return
			}
		}
		if _, err = c.Writer.Write(entry.Data); err != nil {
			_ = c.Error(err)
			return
		}
	}
}

func sanitizeDownloadFilename(filename string) string {
	filename = strings.Map(func(r rune) rune {
		if r < ' ' || r == '\x7f' || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '-'
		}
		return r
	}, filename)
	filename = strings.TrimRight(filename, ".")
	return strings.TrimSpace(filename)
}

// DeleteStepLogs
//
//	@Summary	Delete step logs of a pipeline
//	@Router		/repos/{repo_id}/logs/{pipeline_number}/{step_id} [delete]
//	@Produce	plain
//	@Success	204
//	@Tags		Pipeline logs
//	@Param		Authorization	header	string	true	"Insert your personal access token"	default(Bearer <personal access token>)
//	@Param		repo_id			path	int		true	"the repository id"
//	@Param		pipeline_number	path	int		true	"the number of the pipeline"
//	@Param		step_id			path	int		true	"the step id"
func DeleteStepLogs(c *gin.Context) {
	_step := session.Step(c)

	switch _step.State {
	case model.StatusRunning, model.StatusPending:
		c.String(http.StatusUnprocessableEntity, "Cannot delete logs for a pending or running step")
		return
	}

	err := server.Config.Services.LogStore.LogDelete(c, _step)
	if err != nil {
		handleDBError(c, err)
		return
	}

	c.Status(http.StatusNoContent)
}

// GetPipelineConfig
//
//	@Summary	Get configuration files for a pipeline
//	@Router		/repos/{repo_id}/pipelines/{pipeline_number}/config [get]
//	@Produce	json
//	@Success	200	{array}	Config
//	@Tags		Pipelines
//	@Param		Authorization	header	string	true	"Insert your personal access token"	default(Bearer <personal access token>)
//	@Param		repo_id			path	int		true	"the repository id"
//	@Param		pipeline_number	path	int		true	"the number of the pipeline"
func GetPipelineConfig(c *gin.Context) {
	_store := store.FromContext(c)
	pl := session.Pipeline(c)

	configs, err := _store.ConfigsForPipeline(pl.ID)
	if err != nil {
		c.String(http.StatusInternalServerError, err.Error())
		return
	}

	c.JSON(http.StatusOK, configs)
}

// GetPipelineMetadata
//
//	@Summary	Get metadata for a pipeline or a specific workflow, including previous pipeline info
//	@Router		/repos/{repo_id}/pipelines/{pipeline_number}/metadata [get]
//	@Produce	json
//	@Success	200	{object}	metadata.Metadata
//	@Tags		Pipelines
//	@Param		Authorization	header	string	true	"Insert your personal access token"	default(Bearer <personal access token>)
//	@Param		repo_id			path	int		true	"the repository id"
//	@Param		pipeline_number	path	int		true	"the number of the pipeline"
func GetPipelineMetadata(c *gin.Context) {
	repo := session.Repo(c)
	_store := store.FromContext(c)
	currentPipeline := session.Pipeline(c)

	forge, err := server.Config.Services.Manager.ForgeFromRepo(repo)
	if err != nil {
		c.AbortWithStatus(http.StatusInternalServerError)
		return
	}

	prevPipeline, err := _store.GetPipelineLastBefore(repo, currentPipeline.Branch, currentPipeline.Number)
	if err != nil && !errors.Is(err, types.ErrRecordNotExist) {
		handleDBError(c, err)
		return
	}

	m := metadata.NewServerMetadata(forge, repo, currentPipeline, prevPipeline, server.Config.Server.Host).GetWorkflowMetadata(nil)
	c.JSON(http.StatusOK, m)
}

// CancelPipeline
//
//	@Summary	Cancel a pipeline
//	@Router		/repos/{repo_id}/pipelines/{pipeline_number}/cancel [post]
//	@Produce	plain
//	@Success	200
//	@Tags		Pipelines
//	@Param		Authorization	header	string	true	"Insert your personal access token"	default(Bearer <personal access token>)
//	@Param		repo_id			path	int		true	"the repository id"
//	@Param		pipeline_number	path	int		true	"the number of the pipeline"
func CancelPipeline(c *gin.Context) {
	_store := store.FromContext(c)
	repo := session.Repo(c)
	user := session.User(c)
	_forge, err := server.Config.Services.Manager.ForgeFromRepo(repo)
	if err != nil {
		log.Error().Err(err).Msg("Cannot get forge from repo")
		c.AbortWithStatus(http.StatusInternalServerError)
		return
	}

	pl := session.Pipeline(c)

	if err := pipeline.Cancel(c, _forge, _store, repo, user, pl, &model.CancelInfo{
		CanceledByUser: user.Login,
	}); err != nil {
		handlePipelineErr(c, err)
	} else {
		c.Status(http.StatusNoContent)
	}
}

// PostApproval
//
//	@Summary	Approve and start a pipeline
//	@Router		/repos/{repo_id}/pipelines/{pipeline_number}/approve [post]
//	@Produce	json
//	@Success	200	{object}	Pipeline
//	@Tags		Pipelines
//	@Param		Authorization	header	string	true	"Insert your personal access token"	default(Bearer <personal access token>)
//	@Param		repo_id			path	int		true	"the repository id"
//	@Param		pipeline_number	path	int		true	"the number of the pipeline"
func PostApproval(c *gin.Context) {
	var (
		_store = store.FromContext(c)
		repo   = session.Repo(c)
		user   = session.User(c)
		pl     = session.Pipeline(c)
	)

	newPipeline, err := pipeline.Approve(c, _store, pl, user, repo)
	if err != nil {
		handlePipelineErr(c, err)
	} else {
		c.JSON(http.StatusOK, newPipeline.ToAPIModel())
	}
}

// PostDecline
//
//	@Summary	Decline a pipeline
//	@Router		/repos/{repo_id}/pipelines/{pipeline_number}/decline [post]
//	@Produce	json
//	@Success	200	{object}	Pipeline
//	@Tags		Pipelines
//	@Param		Authorization	header	string	true	"Insert your personal access token"	default(Bearer <personal access token>)
//	@Param		repo_id			path	int		true	"the repository id"
//	@Param		pipeline_number	path	int		true	"the number of the pipeline"
func PostDecline(c *gin.Context) {
	var (
		_store = store.FromContext(c)
		repo   = session.Repo(c)
		user   = session.User(c)
		pl     = session.Pipeline(c)
	)

	pl, err := pipeline.Decline(c, _store, pl, user, repo)
	if err != nil {
		handlePipelineErr(c, err)
	} else {
		c.JSON(http.StatusOK, pl.ToAPIModel())
	}
}

// GetPipelineQueue
//
//	@Summary	List pipelines in queue
//	@Router		/pipelines [get]
//	@Produce	json
//	@Success	200	{array}	Feed
//	@Tags		Pipeline queues
//	@Param		Authorization	header	string	true	"Insert your personal access token"	default(Bearer <personal access token>)
func GetPipelineQueue(c *gin.Context) {
	out, err := store.FromContext(c).GetPipelineQueue()
	if err != nil {
		c.String(http.StatusInternalServerError, "Error getting pipeline queue. %s", err)
		return
	}
	c.JSON(http.StatusOK, out)
}

// PostPipeline
//
//	@Summary		Restart a pipeline
//	@Description	Restarts a pipeline optional with altered event, deploy or environment
//	@Router			/repos/{repo_id}/pipelines/{pipeline_number} [post]
//	@Produce		json
//	@Success		200	{object}	Pipeline
//	@Tags			Pipelines
//	@Param			Authorization	header	string	true	"Insert your personal access token"	default(Bearer <personal access token>)
//	@Param			repo_id			path	int		true	"the repository id"
//	@Param			pipeline_number	path	int		true	"the number of the pipeline"
//	@Param			event			query	string	false	"override the event type"
//	@Param			deploy_to		query	string	false	"override the target deploy value"
func PostPipeline(c *gin.Context) {
	_store := store.FromContext(c)
	repo := session.Repo(c)
	pl := session.Pipeline(c)

	user, err := _store.GetUser(repo.UserID)
	if err != nil {
		handleDBError(c, err)
		return
	}

	// refresh the token to make sure, pipeline.Restart can still obtain the pipeline config if necessary again
	refreshUserToken(c, user)

	// make Deploy overridable

	// make Event overridable to deploy
	// TODO: refactor to use own proper API for deploy
	if event, ok := c.GetQuery("event"); ok {
		pl.Event = model.WebhookEvent(event)
		if pl.Event != model.EventDeploy {
			_ = c.AbortWithError(http.StatusBadRequest, model.ErrInvalidWebhookEvent)
			return
		}

		// The deployment is attributed to whoever triggered it, not the original pipeline's author.
		deployer := session.User(c)
		if deployer == nil {
			_ = c.AbortWithError(http.StatusUnauthorized, fmt.Errorf("user not found in session"))
			return
		}
		pl.Author = deployer.Login
		pl.Avatar = deployer.Avatar
		pl.Email = deployer.Email
		pl.Sender = deployer.Login

		pl.DeployTo = c.DefaultQuery("deploy_to", pl.DeployTo)
		pl.DeployTask = c.DefaultQuery("deploy_task", pl.DeployTask)
		// a workflow picked for the manual run must not narrow the deployment
		pl.SelectedWorkflow = ""
	}

	if pl.Event == model.EventDeploy && !repo.AllowDeploy {
		_ = c.AbortWithError(http.StatusForbidden, fmt.Errorf("repo does not allow deployments"))
		return
	}

	if pl.AdditionalVariables == nil {
		pl.AdditionalVariables = make(map[string]string)
	}

	// Read query string parameters into pipelineParams, exclude reserved params
	for key, val := range c.Request.URL.Query() {
		switch key {
		// Skip some options of the endpoint
		case "fork", "event", "deploy_to", "deploy_task":
			continue
		default:
			// We only accept string literals, because pipeline parameters will be
			// injected as environment variables
			// TODO: sanitize the value
			pl.AdditionalVariables[key] = val[0]
		}
	}

	newPipeline, err := pipeline.Restart(c, _store, pl, user, repo)
	if err != nil {
		handlePipelineErr(c, err)
	} else {
		c.JSON(http.StatusOK, newPipeline.ToAPIModel())
	}
}

// DeletePipelineLogs
//
//	@Summary	Deletes all logs of a pipeline
//	@Router		/repos/{repo_id}/logs/{pipeline_number} [delete]
//	@Produce	plain
//	@Success	204
//	@Tags		Pipeline logs
//	@Param		Authorization	header	string	true	"Insert your personal access token"	default(Bearer <personal access token>)
//	@Param		repo_id			path	int		true	"the repository id"
//	@Param		pipeline_number	path	int		true	"the number of the pipeline"
func DeletePipelineLogs(c *gin.Context) {
	_store := store.FromContext(c)
	pl := session.Pipeline(c)

	steps, err := _store.StepList(pl.ID)
	if err != nil {
		_ = c.AbortWithError(http.StatusInternalServerError, err)
		return
	}

	if ok := pipelineDeleteAllowed(pl); !ok {
		c.String(http.StatusUnprocessableEntity, "Cannot delete logs for pipeline with status %s", pl.Status)
		return
	}

	for _, step := range steps {
		if lErr := server.Config.Services.LogStore.LogDelete(c, step); lErr != nil {
			err = errors.Join(err, lErr)
		}
	}
	if err != nil {
		c.String(http.StatusInternalServerError, "Error deleting pipeline logs. %s", err)
		return
	}

	c.Status(http.StatusNoContent)
}
