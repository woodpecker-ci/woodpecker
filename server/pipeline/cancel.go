// Copyright 2022 Woodpecker Authors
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

package pipeline

import (
	"context"
	"fmt"
	"slices"

	"github.com/rs/zerolog/log"

	"go.woodpecker-ci.org/woodpecker/v3/server"
	"go.woodpecker-ci.org/woodpecker/v3/server/forge"
	"go.woodpecker-ci.org/woodpecker/v3/server/model"
	"go.woodpecker-ci.org/woodpecker/v3/server/store"
)

// Cancel the pipeline and returns the status.
func Cancel(ctx context.Context, _forge forge.Forge, store store.Store, repo *model.Repo, user *model.User, pipeline *model.Pipeline, cancelInfo *model.CancelInfo) error {
	if pipeline.Status != model.StatusRunning && pipeline.Status != model.StatusPending && pipeline.Status != model.StatusBlocked {
		return &ErrBadRequest{Msg: "Cannot cancel a non-running or non-pending or non-blocked pipeline"}
	}

	workflows, err := store.WorkflowGetTree(pipeline)
	if err != nil {
		return &ErrNotFound{Msg: err.Error()}
	}

	// Mark pending steps canceled before evicting their workflows: eviction
	// signals the agents, and an agent reporting its workflow done kills every
	// step still pending. Writing them afterwards from this stale tree races
	// with that and can leave them killed.
	for _, workflow := range workflows {
		for _, step := range workflow.Children {
			switch step.State {
			case model.StatusPending:
				_, err = UpdateStepToStatusSkipped(store, *step, 0, model.StatusCanceled)
			case model.StatusBlocked:
				_, err = UpdateStepToStatusSkipped(store, *step, 0, model.StatusSkipped)
			default:
				continue
			}
			if err != nil {
				log.Error().Err(err).Msgf("cannot update workflow with id %d state", workflow.ID)
			}
		}
	}

	// Then cancel/evict the running and pending workflows from the queue
	var workflowsToCancel []string
	for _, w := range workflows {
		if w.State == model.StatusRunning || w.State == model.StatusPending {
			workflowsToCancel = append(workflowsToCancel, fmt.Sprint(w.ID))
		}
	}

	if err := server.Config.Services.Scheduler.CancelWorkflows(ctx, workflowsToCancel); err != nil {
		log.Error().Err(err).Msgf("cancel workflows: %v", workflowsToCancel)
	}

	hasPendingOnly := true

	// Then update the DB status for workflows that did not start
	// Running ones will be set when the agents stop on the cancel signal
	var notStarted []*model.Workflow
	for _, workflow := range workflows {
		if workflow.State != model.StatusPending && workflow.State != model.StatusBlocked {
			hasPendingOnly = false
			continue
		}
		skipped, err := UpdateWorkflowToStatusSkipped(store, *workflow)
		if err != nil {
			log.Error().Err(err).Msgf("cannot update workflow with id %d state", workflow.ID)
			continue
		}
		notStarted = append(notStarted, skipped)
	}

	plState := model.StatusKilled
	if hasPendingOnly {
		plState = model.StatusCanceled
	}
	killedPipeline, err := UpdateToStatusKilled(store, *pipeline, cancelInfo, plState)
	if err != nil {
		log.Error().Err(err).Msgf("UpdateToStatusKilled: %v", pipeline)
		return err
	}

	// Only send the workflows that never started. Running ones still show
	// running in the store, their agent sends the final status itself.
	killedPipeline.Workflows = notStarted
	updatePipelineStatusOnForge(ctx, _forge, killedPipeline, repo, user)

	if killedPipeline.Workflows, err = store.WorkflowGetTree(killedPipeline); err != nil {
		return err
	}

	if err := server.Config.Services.Scheduler.PublishPipelineEvent(ctx, repo, killedPipeline); err != nil {
		log.Error().Err(err).Msg("could not push pipeline status change to pubsub provider")
	}

	return nil
}

func cancelPreviousPipelines(
	ctx context.Context,
	_forge forge.Forge,
	_store store.Store,
	pipeline *model.Pipeline,
	repo *model.Repo,
	user *model.User,
) error {
	// check this event should cancel previous pipelines
	eventIncluded := slices.Contains(repo.CancelPreviousPipelineEvents, pipeline.Event)
	if !eventIncluded {
		return nil
	}

	// get all active activeBuilds
	activeBuilds, err := _store.GetActivePipelineList(repo)
	if err != nil {
		return err
	}

	pipelineNeedsCancel := func(active *model.Pipeline) bool {
		// always filter on same event
		if active.Event != pipeline.Event {
			return false
		}

		// Opening and synchronizing a PR can trigger separate runs for the same revision.
		if pipeline.Event == model.EventPull && pipeline.Ref != "" && pipeline.Commit != "" &&
			active.Ref == pipeline.Ref && active.Commit == pipeline.Commit {
			return false
		}

		// find events for the same context
		switch pipeline.Event {
		case model.EventPush:
			return pipeline.Branch == active.Branch
		default:
			return pipeline.Refspec == active.Refspec
		}
	}

	for _, active := range activeBuilds {
		if active.Number >= pipeline.Number {
			// Concurrent starts can see each other as active. Only cancel older pipelines.
			continue
		}

		cancel := pipelineNeedsCancel(active)

		if !cancel {
			continue
		}

		if err = Cancel(ctx, _forge, _store, repo, user, active, &model.CancelInfo{
			SupersededBy: pipeline.Number,
		}); err != nil {
			log.Error().
				Err(err).
				Str("ref", active.Ref).
				Int64("id", active.ID).
				Msg("failed to cancel pipeline")
		}
	}

	return nil
}
