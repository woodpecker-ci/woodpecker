<template>
  <div class="text-wp-text-100 flex w-full flex-col gap-2 pb-2 md:w-3/12 md:max-w-md md:min-w-xs md:pb-0">
    <div
      class="border-wp-background-400 dark:border-wp-background-100 bg-wp-background-200 flex shrink-0 flex-wrap justify-between gap-1 rounded-md border p-4"
    >
      <div class="flex shrink-0 items-center space-x-1">
        <div class="flex items-center">
          <Icon v-if="pipeline.event === 'cron'" name="stopwatch" />
          <img v-else class="w-6 rounded-md" :src="pipeline.author_avatar" />
        </div>
        <span>{{ pipeline.author }}</span>
      </div>
      <a
        v-if="
          // eslint-disable vue/html-indent
          pipeline.event === 'pull_request' ||
          pipeline.event === 'pull_request_closed' ||
          pipeline.event === 'pull_request_metadata'
          // eslint-enable vue/html-indent
        "
        class="text-wp-link-100 hover:text-wp-link-200 flex min-w-0 items-center space-x-1"
        :href="httpUrl(pipeline.forge_url)"
      >
        <Icon name="pull-request" />
        <span class="truncate">{{ prettyRef }}</span>
      </a>
      <router-link
        v-else-if="
          pipeline.branch &&
          (pipeline.event === 'push' || pipeline.event === 'manual' || pipeline.event === 'deployment')
        "
        class="text-wp-link-100 hover:text-wp-link-200 flex min-w-0 items-center space-x-1"
        :to="{ name: 'repo-branch', params: { branch: pipeline.branch } }"
      >
        <Icon v-if="pipeline.event === 'manual'" name="manual-pipeline" />
        <Icon v-else-if="pipeline.event === 'push'" name="branch" />
        <Icon v-else-if="pipeline.event === 'deployment'" name="deployment" />
        <span class="truncate">{{ prettyRef }}</span>
      </router-link>
      <div v-else class="flex min-w-0 items-center space-x-1">
        <Icon v-if="pipeline.event === 'tag' || pipeline.event === 'release'" name="tag" />
        <Icon v-else-if="pipeline.event === 'manual'" name="manual-pipeline" />

        <span class="truncate">{{ prettyRef }}</span>
      </div>
      <div class="flex shrink-0 items-center">
        <template v-if="pipeline.event === 'pull_request'">
          <Icon name="commit" />
          <span>{{ pipeline.commit.slice(0, 10) }}</span>
        </template>
        <a
          v-else
          class="text-wp-link-100 hover:text-wp-link-200 flex items-center"
          :href="httpUrl(pipeline.forge_url)"
          target="_blank"
        >
          <Icon name="commit" />
          <span>{{ pipeline.commit.slice(0, 10) }}</span>
        </a>
      </div>
    </div>

    <Panel v-if="pipeline.workflows === undefined || pipeline.workflows.length === 0">
      <span>{{ $t('repo.pipeline.no_pipeline_steps') }}</span>
    </Panel>

    <div class="relative min-h-0 w-full grow">
      <div class="absolute top-0 right-0 left-0 flex h-full flex-col gap-y-2 overflow-y-auto">
        <div
          v-for="workflow in sortedWorkflows"
          :key="workflow.id"
          class="border-wp-background-400 dark:border-wp-background-100 bg-wp-background-200 rounded-md border p-2"
        >
          <div class="flex flex-col gap-2">
            <div v-if="workflow.environ" class="flex flex-wrap justify-end gap-x-1 gap-y-2 pt-1 pr-1 text-xs">
              <div v-for="(value, key) in workflow.environ" :key="key">
                <Badge :label="key" :value="value" />
              </div>
            </div>
            <button
              v-if="!singleWorkflow"
              type="button"
              :title="workflow.name"
              class="hover:bg-wp-control-neutral-200 flex cursor-pointer items-center gap-2 rounded-md px-1 py-2"
              @click="workflowsCollapsed[workflow.id] = !workflowsCollapsed[workflow.id]"
            >
              <Icon
                name="chevron-right"
                class="h-6 min-w-6 transition-transform duration-150"
                :class="{ 'rotate-90 transform': !workflowsCollapsed[workflow.id] }"
              />
              <PipelineStatusIcon :status="workflow.state" class="h-4! w-4!" />
              <span class="truncate">{{ workflow.name }}</span>
              <PipelineStepDuration
                v-if="workflow.started !== workflow.finished"
                :workflow="workflow"
                class="pr-2px mr-1"
              />
            </button>
          </div>
          <div
            class="transition-height overflow-hidden duration-150"
            :class="{ 'max-h-0': workflowsCollapsed[workflow.id], 'ml-[1.6rem]': !singleWorkflow }"
          >
            <button
              v-for="(step, index) in sortedChildren(workflow)"
              ref="steps"
              :key="step.pid"
              :data-step-id="step.pid"
              type="button"
              :title="step.name"
              class="hover:bg-wp-control-neutral-200 flex w-full cursor-pointer items-center gap-2 rounded-md border-2 border-transparent p-2"
              :class="{
                'bg-wp-control-neutral-200': selectedStepId && selectedStepId === step.pid,
                'mt-1': !singleWorkflow || index !== 0,
              }"
              @click="$emit('update:selectedStepId', step.pid)"
            >
              <PipelineStatusIcon :service="step.type === StepType.Service" :status="step.state" class="h-4! w-4!" />
              <span class="truncate">{{ step.name }}</span>
              <PipelineStepDuration :step="step" />
            </button>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>

<script lang="ts" setup>
import { computed, nextTick, ref, toRef, useTemplateRef, watch } from 'vue';

import Badge from '~/components/atomic/Badge.vue';
import Icon from '~/components/atomic/Icon.vue';
import Panel from '~/components/layout/Panel.vue';
import PipelineStatusIcon from '~/components/repo/pipeline/PipelineStatusIcon.vue';
import PipelineStepDuration from '~/components/repo/pipeline/PipelineStepDuration.vue';
import { requiredInject } from '~/compositions/useInjectProvide';
import usePipeline from '~/compositions/usePipeline';
import { StepType } from '~/lib/api/types';
import type { Pipeline, PipelineStep, PipelineWorkflow } from '~/lib/api/types';
import { httpUrl } from '~/lib/utils';

const props = defineProps<{
  pipeline: Pipeline;
  selectedStepId?: number | null;
}>();

defineEmits<{
  (event: 'update:selectedStepId', selectedStepId: number): void;
}>();

const pipeline = toRef(props, 'pipeline');
const selectedStepId = toRef(props, 'selectedStepId');
const pipelineConfigs = requiredInject('pipeline-configs');
const { prettyRef } = usePipeline(pipeline);

const workflowsCollapsed = ref<Record<PipelineStep['id'], boolean>>(
  pipeline.value.workflows && pipeline.value.workflows.length > 1
    ? (pipeline.value.workflows || []).reduce(
        (collapsed, workflow) => ({
          ...collapsed,
          [workflow.id]:
            ['success', 'skipped', 'blocked'].includes(workflow.state) &&
            !(workflow.children ?? []).some((child) => child.pid === selectedStepId.value),
        }),
        {},
      )
    : {},
);

const singleWorkflow = computed(
  () => pipeline.value.workflows?.length === 1 && (pipelineConfigs.value?.length ?? 0) <= 1,
);

function compareWorkflows(a: PipelineWorkflow, b: PipelineWorkflow): number {
  const aStarted = a.started ?? 0;
  const bStarted = b.started ?? 0;
  if (aStarted && bStarted) return aStarted - bStarted;
  if (aStarted) return -1;
  if (bStarted) return 1;
  return a.pid - b.pid;
}

const sortedWorkflows = computed(() => {
  const workflows = pipeline.value.workflows ?? [];
  const workflowByName = new Map(workflows.map((workflow) => [workflow.name, workflow]));

  const sorted: PipelineWorkflow[] = [];
  const visited = new Set<string>();

  const visit = (workflow: PipelineWorkflow) => {
    if (visited.has(workflow.name)) {
      return;
    }
    visited.add(workflow.name);
    for (const dependency of workflow.depends_on ?? []) {
      const dependencyWorkflow = workflowByName.get(dependency);
      if (dependencyWorkflow) {
        visit(dependencyWorkflow);
      }
    }
    sorted.push(workflow);
  };

  [...workflows].toSorted(compareWorkflows).forEach(visit);

  return sorted;
});

function sortedChildren(workflow: PipelineWorkflow): PipelineStep[] {
  return [...(workflow.children ?? [])].toSorted((a, b) => a.pid - b.pid);
}

const steps = useTemplateRef('steps');
watch(selectedStepId, async (newSelectedStepId, oldSelectedStepId) => {
  if (!oldSelectedStepId && newSelectedStepId) {
    await nextTick();
    const step = steps.value?.find((s) => s.dataset.stepId === newSelectedStepId.toString());
    if (step) {
      step.scrollIntoView({
        behavior: 'auto',
        block: 'start',
      });
    }
  }
});
</script>
