<template>
  <div class="relative" :style="{ width: `${layout.width}px`, height: `${layout.height}px` }">
    <svg
      class="text-wp-control-neutral-300 pointer-events-none absolute inset-0 overflow-visible"
      :width="layout.width"
      :height="layout.height"
      aria-hidden="true"
    >
      <path
        v-for="edge in layout.edges"
        :key="`${edge.from}-${edge.to}`"
        :d="edge.path"
        fill="none"
        stroke="currentColor"
        stroke-width="2"
      />
    </svg>
    <div
      v-for="node in nodes"
      :key="node.id"
      class="absolute"
      :style="{
        left: `${layout.positions.get(node.id)!.x}px`,
        top: `${layout.positions.get(node.id)!.y}px`,
        width: `${node.width}px`,
        height: `${node.height}px`,
      }"
    >
      <slot :id="node.id" />
    </div>
  </div>
</template>

<script lang="ts" setup>
import type { GraphLayout, GraphNode } from '~/lib/pipeline-graph';

defineProps<{
  nodes: GraphNode[];
  layout: GraphLayout;
}>();
</script>
