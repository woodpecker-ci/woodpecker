<template>
  <Panel v-if="!loading">
    <form @submit.prevent="triggerManualPipeline">
      <span class="text-wp-text-100 text-xl">{{ $t('repo.manual_pipeline.title') }}</span>

      <InputField v-slot="{ id }" :label="$t('repo.manual_pipeline.message.title')">
        <span class="text-wp-text-alt-100 mb-2 text-sm">{{ $t('repo.manual_pipeline.message.desc') }}</span>
        <TextField :id="id" v-model="message" :placeholder="$t('repo.manual_pipeline.message.title')" />
      </InputField>

      <InputField :label="$t('repo.manual_pipeline.select_source')">
        <RadioField v-model="mode" :options="sourceOptions" />
      </InputField>

      <InputField v-if="mode === 'branch'" v-slot="{ id }" :label="$t('repo.manual_pipeline.select_branch')">
        <ComboboxField
          :id="id"
          v-model="branch"
          :options="branches"
          :placeholder="$t('repo.manual_pipeline.select_branch')"
          required
        />
      </InputField>
      <InputField v-else-if="mode === 'tag'" v-slot="{ id }" :label="$t('repo.manual_pipeline.select_tag')">
        <Icon v-if="tags === undefined" name="spinner" />
        <ComboboxField
          v-else
          :id="id"
          v-model="tag"
          :options="tags"
          :placeholder="$t('repo.manual_pipeline.select_tag')"
          required
        />
      </InputField>
      <InputField v-else v-slot="{ id }" :label="$t('repo.manual_pipeline.enter_commit')">
        <TextField :id="id" v-model="sha" :placeholder="$t('repo.manual_pipeline.enter_commit_placeholder')" />
      </InputField>
      <span v-if="mode !== 'branch'" class="text-wp-text-alt-100 mb-2 text-sm">
        {{ $t('repo.manual_pipeline.event_note') }}
      </span>

      <InputField v-slot="{ id }" :label="$t('repo.manual_pipeline.workflow.title')">
        <span class="text-wp-text-alt-100 mb-2 text-sm">{{ $t('repo.manual_pipeline.workflow.desc') }}</span>
        <SelectField :id="id" v-model="workflow" :options="workflows" />
        <Warning v-if="workflowsWarning" class="mt-2 text-sm" :text="workflowsWarning" />
      </InputField>

      <InputField v-slot="{ id }" :label="$t('repo.manual_pipeline.variables.title')">
        <span class="text-wp-text-alt-100 mb-2 text-sm">{{ $t('repo.manual_pipeline.variables.desc') }}</span>
        <KeyValueEditor
          :id="id"
          v-model="variables"
          :key-placeholder="$t('repo.manual_pipeline.variables.name')"
          :value-placeholder="$t('repo.manual_pipeline.variables.value')"
          :delete-title="$t('repo.manual_pipeline.variables.delete')"
          @update:is-valid="isVariablesValid = $event"
        />
      </InputField>

      <Button type="submit" :text="$t('repo.manual_pipeline.trigger')" :disabled="!isFormValid" />
    </form>
  </Panel>
  <div v-else class="text-wp-text-100 flex justify-center">
    <Icon name="spinner" />
  </div>
</template>

<script lang="ts" setup>
import { useNotification } from '@kyvg/vue3-notification';
import { promiseTimeout } from '@vueuse/core';
import { computed, onMounted, ref, watch } from 'vue';
import { useI18n } from 'vue-i18n';
import { useRouter } from 'vue-router';

import Button from '~/components/atomic/Button.vue';
import Icon from '~/components/atomic/Icon.vue';
import Warning from '~/components/atomic/Warning.vue';
import ComboboxField from '~/components/form/ComboboxField.vue';
import InputField from '~/components/form/InputField.vue';
import KeyValueEditor from '~/components/form/KeyValueEditor.vue';
import RadioField from '~/components/form/RadioField.vue';
import SelectField from '~/components/form/SelectField.vue';
import TextField from '~/components/form/TextField.vue';
import Panel from '~/components/layout/Panel.vue';
import useApiClient from '~/compositions/useApiClient';
import { requiredInject } from '~/compositions/useInjectProvide';
import { usePaginate } from '~/compositions/usePaginate';
import { useWPTitle } from '~/compositions/useWPTitle';
import type { SelectOption } from '~/components/form/form.types';
import type { ManualPipelineSource } from '~/lib/api';
import { ApiRequestError } from '~/lib/api/client';
import type { WorkflowInfo } from '~/lib/api/types';

defineProps<{
  open: boolean;
}>();

const emit = defineEmits<{
  (event: 'close'): void;
}>();

const apiClient = useApiClient();
const notifications = useNotification();
const i18n = useI18n();

const repo = requiredInject('repo');
const repoPermissions = requiredInject('repo-permissions');

const router = useRouter();
type SourceMode = 'branch' | 'tag' | 'commit';

const mode = ref<SourceMode>('branch');
const message = ref('');
const branch = ref(repo.value.default_branch);
const tag = ref('');
const sha = ref('');
const branches = ref<SelectOption[]>([]);
const tags = ref<SelectOption[]>(); // loaded when tag is selected as source
const workflow = ref('');
const workflows = ref<SelectOption[]>([]);
const workflowsWarning = ref<string>();
const variables = ref<Record<string, string>>({});
const isVariablesValid = ref(true);

const sourceOptions = computed(() => [
  { text: i18n.t('repo.manual_pipeline.source_branch'), value: 'branch' },
  { text: i18n.t('repo.manual_pipeline.source_tag'), value: 'tag' },
  { text: i18n.t('repo.manual_pipeline.source_commit'), value: 'commit' },
]);

const source = computed<ManualPipelineSource | undefined>(() => {
  if (mode.value === 'branch') {
    return branch.value !== '' ? { branch: branch.value } : undefined;
  }
  if (mode.value === 'tag') {
    return tag.value !== '' ? { tag: tag.value } : undefined;
  }
  const commit = sha.value.trim();
  return /^[0-9a-f]{7,64}$/i.test(commit) ? { sha: commit } : undefined;
});

const isFormValid = computed(() => source.value !== undefined && isVariablesValid.value);

const pipelineOptions = computed(() => ({
  ...source.value,
  message: message.value,
  variables: variables.value,
  workflow: workflow.value,
}));

const loading = ref(true);
onMounted(async () => {
  if (!repoPermissions.value.push) {
    notifications.notify({ type: 'error', title: i18n.t('repo.settings.not_allowed') });
    await router.replace({ name: 'home' });
    return;
  }

  const branchData = await usePaginate((page) => apiClient.getRepoBranches(repo.value.id, { page }));
  const defaultBranch = repo.value.default_branch;
  branches.value = branchData
    .toSorted((a, b) => {
      if (a === defaultBranch) {
        return -1;
      }
      if (b === defaultBranch) {
        return 1;
      }
      return 0;
    })
    .map((value) => ({
      text: value,
      value,
      badge: value === defaultBranch ? i18n.t('default') : undefined,
    }));
  loading.value = false;
});

watch(
  () => mode.value === 'tag',
  async () => {
    const tagData = await usePaginate((page) => apiClient.getRepoTags(repo.value.id, { page })).catch((error) => {
      console.error('Error fetching tags:', error);
      return [];
    });
    tags.value = tagData.map((value) => ({ text: value, value }));
  },
  { once: true },
);

// a commit SHA is typed, wait for the end of the input before the config is fetched
const COMMIT_INPUT_DELAY = 300;

watch(
  source,
  async (newSource, _, onCleanup) => {
    const allWorkflows = { text: i18n.t('repo.manual_pipeline.workflow.all'), value: '' };
    workflow.value = '';
    workflows.value = [allWorkflows];
    workflowsWarning.value = undefined;
    if (newSource === undefined || !repoPermissions.value.push) {
      return;
    }

    let stale = false;
    onCleanup(() => {
      stale = true;
    });

    if ('sha' in newSource) {
      await promiseTimeout(COMMIT_INPUT_DELAY);
      if (stale) {
        return;
      }
    }

    let data: WorkflowInfo[] | undefined;
    try {
      data = await apiClient.getRepoWorkflows(repo.value.id, newSource);
    } catch (error) {
      console.error('Failed to fetch repo workflows', error);
    }

    if (stale) {
      return;
    }
    if (data === undefined) {
      workflowsWarning.value = i18n.t('repo.manual_pipeline.workflow.load_error');
      return;
    }
    workflows.value = [allWorkflows, ...data.map((e) => ({ text: e.name, value: e.name }))];
    if (data.length === 0) {
      workflowsWarning.value = i18n.t('repo.manual_pipeline.no_manual_workflows');
    }
  },
  { immediate: true },
);

async function triggerManualPipeline() {
  loading.value = true;
  try {
    const pipeline = await apiClient.createPipeline(repo.value.id, pipelineOptions.value);

    emit('close');

    if (typeof pipeline == 'string') {
      // if this is a string (http 204) there is no workflow to run with the 'manual' event

      await router.push({
        name: 'repo',
      });

      notifications.notify({ type: 'warn', title: i18n.t('repo.manual_pipeline.no_manual_workflows') });
    } else {
      await router.push({
        name: 'repo-pipeline',
        params: {
          pipelineId: pipeline.number,
        },
      });
    }
  } catch (error) {
    console.error('Error triggering manual pipeline:', error);
    // errors returned by the server are already shown by the global error handler
    if (!(error instanceof ApiRequestError)) {
      notifications.notify({ type: 'error', title: i18n.t('repo.manual_pipeline.trigger_error') });
    }
  } finally {
    loading.value = false;
  }
}

useWPTitle(computed(() => [i18n.t('repo.manual_pipeline.trigger'), repo.value.full_name]));
</script>
