<template>
  <PipelineGraphViewport ref="viewport" :content="graph.layout">
    <PipelineGraphCanvas v-slot="{ id }" :nodes="graph.nodes" :layout="graph.layout">
      <div
        class="bg-wp-background-200 text-wp-text-100 h-full overflow-hidden rounded-md border"
        :class="borderClass(cards.get(id)!.workflow.state)"
      >
        <component
          :is="cards.get(id)!.steps.size > 0 ? 'button' : 'div'"
          :type="cards.get(id)!.steps.size > 0 ? 'button' : undefined"
          :title="cards.get(id)!.workflow.name"
          :aria-expanded="cards.get(id)!.steps.size > 0 ? cards.get(id)!.stepGraph !== undefined : undefined"
          class="flex w-full items-center gap-2 px-3 text-left"
          :class="{ 'hover:bg-wp-control-neutral-200 cursor-pointer': cards.get(id)!.steps.size > 0 }"
          :style="{ height: `${cards.get(id)!.headerHeight}px` }"
          @click="toggle(id)"
        >
          <PipelineStatusIcon :status="cards.get(id)!.workflow.state" class="h-4! w-4! shrink-0" />
          <span class="flex min-w-0 flex-col">
            <span class="truncate">{{ cards.get(id)!.workflow.name }}</span>
            <span
              v-if="cards.get(id)!.matrix"
              class="text-wp-text-alt-100 truncate text-xs"
              :title="cards.get(id)!.matrix"
            >
              {{ cards.get(id)!.matrix }}
            </span>
          </span>
          <PipelineStepDuration :workflow="cards.get(id)!.workflow" class="shrink-0" />
          <Icon
            v-if="cards.get(id)!.steps.size > 0"
            name="chevron-right"
            class="h-6 min-w-6 transition-transform duration-150"
            :class="{ 'rotate-90 transform': cards.get(id)!.stepGraph, 'ml-auto': !cards.get(id)!.workflow.started }"
          />
        </component>

        <PipelineGraphCanvas
          v-if="cards.get(id)!.stepGraph"
          v-slot="{ id: stepId }"
          :nodes="cards.get(id)!.stepGraph!.nodes"
          :layout="cards.get(id)!.stepGraph!.layout"
          :style="{ margin: `${CARD_PADDING}px` }"
        >
          <router-link
            :to="{ name: 'repo-pipeline', params: { stepId: cards.get(id)!.steps.get(stepId)!.pid } }"
            :title="cards.get(id)!.steps.get(stepId)!.name"
            class="bg-wp-background-100 hover:bg-wp-control-neutral-200 flex h-full items-center gap-2 rounded-md border px-2"
            :class="borderClass(cards.get(id)!.steps.get(stepId)!.state)"
          >
            <PipelineStatusIcon
              :service="cards.get(id)!.steps.get(stepId)!.type === StepType.Service"
              :status="cards.get(id)!.steps.get(stepId)!.state"
              class="h-4! w-4! shrink-0"
            />
            <span class="truncate">{{ cards.get(id)!.steps.get(stepId)!.name }}</span>
            <PipelineStepDuration :step="cards.get(id)!.steps.get(stepId)!" class="shrink-0" />
          </router-link>
        </PipelineGraphCanvas>
      </div>
    </PipelineGraphCanvas>
  </PipelineGraphViewport>
</template>

<script lang="ts" setup>
import { computed, ref, useTemplateRef } from 'vue';

import Icon from '~/components/atomic/Icon.vue';
import PipelineGraphCanvas from '~/components/repo/pipeline/PipelineGraphCanvas.vue';
import PipelineGraphViewport from '~/components/repo/pipeline/PipelineGraphViewport.vue';
import PipelineStatusIcon from '~/components/repo/pipeline/PipelineStatusIcon.vue';
import PipelineStepDuration from '~/components/repo/pipeline/PipelineStepDuration.vue';
import { StepType } from '~/lib/api/types';
import type { PipelineStatus, PipelineStep, PipelineWorkflow } from '~/lib/api/types';
import { layoutGraph, stepDependencies, workflowDependencies } from '~/lib/pipeline-graph';
import type { GraphLayout, GraphNode } from '~/lib/pipeline-graph';

import { pipelineStatusColors } from './pipeline-status';

const props = defineProps<{
  workflows: PipelineWorkflow[];
}>();

// Sizes in px. They are fixed, so the layout does not need to measure the DOM.
const WORKFLOW_WIDTH = 260;
const HEADER_HEIGHT = 44;
const MATRIX_HEADER_HEIGHT = 56;
const STEP_WIDTH = 200;
const STEP_HEIGHT = 36;
const CARD_PADDING = 12;
const CARD_BORDER = 1;

interface Graph {
  nodes: GraphNode[];
  layout: GraphLayout;
}

interface WorkflowCard {
  workflow: PipelineWorkflow;
  steps: Map<number, PipelineStep>;
  matrix: string;
  headerHeight: number;
  stepGraph?: Graph;
}

// only holds what the user toggled, a single workflow is expanded by default
const toggled = ref<Record<PipelineWorkflow['id'], boolean>>({});

function isExpanded(id: PipelineWorkflow['id']): boolean {
  return toggled.value[id] ?? props.workflows.length === 1;
}

function createStepGraph(steps: PipelineStep[]): Graph {
  const dependencies = stepDependencies(steps);
  const nodes = steps
    .toSorted((a, b) => a.pid - b.pid)
    .map((step) => ({
      id: step.id,
      width: STEP_WIDTH,
      height: STEP_HEIGHT,
      anchor: STEP_HEIGHT / 2,
      dependsOn: dependencies.get(step.id) ?? [],
    }));
  return { nodes, layout: layoutGraph(nodes, 32, 12) };
}

const cards = computed(
  () =>
    new Map<number, WorkflowCard>(
      props.workflows.map((workflow) => {
        const steps = workflow.children ?? [];
        const matrix = Object.entries(workflow.environ ?? {})
          .map(([key, value]) => `${key}: ${value}`)
          .join(', ');
        return [
          workflow.id,
          {
            workflow,
            steps: new Map(steps.map((step) => [step.id, step])),
            matrix,
            headerHeight: matrix ? MATRIX_HEADER_HEIGHT : HEADER_HEIGHT,
            stepGraph: steps.length > 0 && isExpanded(workflow.id) ? createStepGraph(steps) : undefined,
          },
        ];
      }),
    ),
);

const graph = computed<Graph>(() => {
  const dependencies = workflowDependencies(props.workflows);
  const nodes = props.workflows
    .toSorted((a, b) => a.pid - b.pid)
    .map(({ id }) => {
      const { headerHeight, stepGraph } = cards.value.get(id)!;
      const chrome = 2 * (CARD_PADDING + CARD_BORDER);
      return {
        id,
        width: Math.max(WORKFLOW_WIDTH, stepGraph ? stepGraph.layout.width + chrome : 0),
        height: headerHeight + (stepGraph ? stepGraph.layout.height + chrome : 2 * CARD_BORDER),
        anchor: headerHeight / 2 + CARD_BORDER,
        dependsOn: dependencies.get(id) ?? [],
      };
    });
  return { nodes, layout: layoutGraph(nodes, 56, 16) };
});

const viewport = useTemplateRef('viewport');

function toggle(id: PipelineWorkflow['id']) {
  const before = graph.value.layout.positions.get(id)!;
  toggled.value[id] = !isExpanded(id);
  const after = graph.value.layout.positions.get(id)!;
  // the layout changes, but the clicked card should stay below the pointer
  viewport.value?.panContent({ x: before.x - after.x, y: before.y - after.y });
}

function borderClass(status: PipelineStatus): string {
  switch (pipelineStatusColors[status]) {
    case 'blue':
      return 'border-wp-state-info-100';
    case 'red':
      return 'border-wp-error-100';
    default:
      return 'border-wp-background-400 dark:border-wp-background-100';
  }
}
</script>
