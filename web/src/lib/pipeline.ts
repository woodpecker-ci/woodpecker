import type { PipelineOptions } from '~/lib/api';
import type { Pipeline, PipelineWorkflow } from '~/lib/api/types';
import { WebhookEvents } from '~/lib/api/types';

// The manual pipeline form can only start a branch, so only runs of a branch can be run again.
const runAgainEvents = new Set<WebhookEvents>([WebhookEvents.Manual, WebhookEvents.Push, WebhookEvents.Cron]);

export function canRunAgain(pipeline: Pipeline): boolean {
  return runAgainEvents.has(pipeline.event);
}

// The server stores a manual pipeline's message as "MANUAL: <message> @ <branch>" (see createTmpPipeline in
// server/api/pipeline.go). Recover what was typed into the form, or nothing if the shape does not match.
function typedManualMessage(pipeline: Pipeline): string {
  const prefix = 'MANUAL: ';
  const suffix = ` @ ${pipeline.branch}`;
  const { message } = pipeline;
  if (!message.startsWith(prefix) || !message.endsWith(suffix)) {
    return '';
  }
  return message.slice(prefix.length, message.length - suffix.length);
}

export function manualPipelineOptionsFrom(pipeline: Pipeline): Required<PipelineOptions> {
  if (pipeline.event !== WebhookEvents.Manual) {
    return { message: '', branch: pipeline.branch, variables: {}, workflow: '' };
  }
  return {
    message: typedManualMessage(pipeline),
    branch: pipeline.branch,
    variables: { ...pipeline.variables },
    workflow: pipeline.selected_workflow ?? '',
  };
}

export function workflowsWithErrors(pipeline?: Pipeline): PipelineWorkflow[] {
  return pipeline?.workflows?.filter((workflow) => workflow.error !== undefined && workflow.error !== '') ?? [];
}

export function anyStepStarted(pipeline?: Pipeline): boolean {
  return (
    pipeline?.workflows?.some((workflow) =>
      workflow.children?.some((step) => step.started !== undefined && step.started > 0),
    ) ?? false
  );
}

export function pipelineHasNonWarningErrors(pipeline?: Pipeline): boolean {
  return pipeline?.errors?.some((e) => !e.is_warning) ?? false;
}

export function pipelineHasErrorsToShow(pipeline?: Pipeline): boolean {
  return pipelineHasNonWarningErrors(pipeline) || workflowsWithErrors(pipeline).length > 0;
}
