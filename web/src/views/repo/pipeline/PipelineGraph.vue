<template>
  <Container full-width class="flex shrink-0 grow flex-col md:px-4">
    <Panel v-if="workflows.length === 0">
      <span>{{ $t('repo.pipeline.no_pipeline_steps') }}</span>
    </Panel>
    <PipelineGraph v-else :key="pipeline.id" :workflows="workflows" class="min-h-96 grow" />
  </Container>
</template>

<script lang="ts" setup>
import { computed } from 'vue';
import { useI18n } from 'vue-i18n';

import Container from '~/components/layout/Container.vue';
import Panel from '~/components/layout/Panel.vue';
import PipelineGraph from '~/components/repo/pipeline/PipelineGraph.vue';
import { requiredInject } from '~/compositions/useInjectProvide';
import { useWPTitle } from '~/compositions/useWPTitle';

const repo = requiredInject('repo');
const pipeline = requiredInject('pipeline');

const workflows = computed(() => pipeline.value.workflows ?? []);

const { t } = useI18n();
useWPTitle(
  computed(() => [
    t('repo.pipeline.graph'),
    t('repo.pipeline.pipeline', { pipelineId: pipeline.value.number }),
    repo.value.full_name,
  ]),
);
</script>
