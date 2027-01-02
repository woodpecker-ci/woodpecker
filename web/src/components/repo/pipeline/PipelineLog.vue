<template>
  <div
    v-if="pipeline"
    class="fixed top-0 left-0 flex h-full w-full flex-col"
    :class="{
      'md:absolute': !fullscreen,
    }"
  >
    <div
      ref="viewer"
      class="code-box-log flex grow flex-col overflow-hidden p-0! md:mt-0"
      :class="{
        'md:rounded-md!': !fullscreen,
      }"
      @mouseenter="hovered = true"
      @mouseleave="hovered = false"
    >
      <div class="bg-wp-code-100 relative flex w-full shrink-0 items-center px-4 py-2">
        <span class="text-wp-code-text-100 truncate text-base font-bold">
          <span class="md:display-unset hidden">{{ $t('repo.pipeline.log_title') }}</span>
          <span class="md:hidden">{{ step?.name }}</span>
        </span>

        <div class="ml-auto flex flex-row items-center gap-x-2">
          <PipelineWorkflowAgent :workflow="workflow" :pipeline-number="pipeline.number" />
          <IconButton
            v-if="log?.length"
            :title="$t('repo.pipeline.actions.log_search')"
            class="hover:bg-white/10!"
            icon="search"
            @click="openSearch"
          />
          <IconButton
            :title="fullscreen ? $t('exit_fullscreen') : $t('fullscreen')"
            class="hidden! hover:bg-white/10! md:flex!"
            :icon="fullscreen ? 'exit-fullscreen' : 'fullscreen'"
            @click="fullscreen = !fullscreen"
          />
          <IconButton
            v-if="step?.finished !== undefined && hasLogs"
            :title="$t('repo.pipeline.actions.log_download')"
            class="hover:bg-white/10!"
            icon="download"
            :href="logDownloadUrl"
          />
          <IconButton
            v-if="step?.finished !== undefined && hasLogs && hasPushPermission"
            :title="$t('repo.pipeline.actions.log_delete')"
            class="hover:bg-white/10!"
            icon="trash"
            @click="deleteLogs"
          />
          <IconButton
            v-if="step?.finished === undefined"
            :title="
              autoScroll ? $t('repo.pipeline.actions.log_auto_scroll_off') : $t('repo.pipeline.actions.log_auto_scroll')
            "
            class="hover:bg-white/10!"
            :icon="autoScroll ? 'auto-scroll' : 'auto-scroll-off'"
            @click="autoScroll = !autoScroll"
          />
          <template v-if="hasGroupedLogs">
            <div class="border-wp-background-400 dark:border-wp-background-100 mx-1 h-5 border-l" />
            <IconButton
              :title="$t('repo.pipeline.actions.expand_all')"
              class="hover:bg-white/10!"
              icon="expand-all"
              @click="expandAll"
            />
            <IconButton
              :title="$t('repo.pipeline.actions.collapse_all')"
              class="hover:bg-white/10!"
              icon="collapse-all"
              @click="collapseAll"
            />
          </template>
          <IconButton class="hover:bg-white/10! md:hidden!" icon="close" @click="$emit('update:stepId', null)" />
        </div>
      </div>

      <div
        v-if="searchOpen"
        role="search"
        class="bg-wp-code-100 text-wp-code-text-100 flex shrink-0 items-center gap-1 px-4 pb-2 text-sm"
      >
        <input
          ref="searchInput"
          v-model="query"
          type="search"
          class="min-w-0 grow rounded border border-white/30 px-2 py-1"
          :aria-label="$t('repo.pipeline.actions.log_search')"
          :placeholder="$t('repo.pipeline.actions.log_search')"
          @keydown.enter.prevent="selectMatch($event.shiftKey ? -1 : 1)"
        />
        <span role="status" class="px-1 whitespace-nowrap tabular-nums">{{
          `${matchIndex + 1} / ${matches.length}`
        }}</span>
        <IconButton
          :title="$t('repo.pipeline.actions.log_previous')"
          :disabled="!matches.length"
          @click="selectMatch(-1)"
        >
          <Icon name="chevron-right" class="-rotate-90" />
        </IconButton>
        <IconButton :title="$t('repo.pipeline.actions.log_next')" :disabled="!matches.length" @click="selectMatch(1)">
          <Icon name="chevron-right" class="rotate-90" />
        </IconButton>
        <IconButton :title="$t('repo.pipeline.actions.log_close_search')" icon="close" @click="closeSearch" />
      </div>

      <div
        v-show="hasLogs && loadedLogs && (log?.length || 0) > 0"
        ref="consoleElement"
        tabindex="0"
        role="region"
        :aria-label="$t('repo.pipeline.log_title')"
        class="min-h-0 w-full grow overflow-x-hidden overflow-y-auto text-xs [overflow-anchor:none] md:text-sm"
      >
        <div class="relative" :style="{ height: `${height}px` }">
          <div
            v-for="{ group, header, start, lines, gap } in visibleBlocks"
            :key="group.id"
            class="absolute inset-x-4 grid grid-cols-[min-content_minmax(0,1fr)_min-content] font-mono"
            :style="{ top: `${start}px` }"
          >
            <div
              v-if="header && group.command"
              :ref="measure"
              :data-index="header.index"
              class="sticky top-0 z-10 col-span-3 grid cursor-pointer grid-cols-subgrid items-center rounded-sm py-1 shadow-xs"
              :class="[isSelected(group.command) ? 'bg-blue-900 dark:bg-blue-800' : 'bg-wp-code-100']"
              @click="toggleGroup(group.id)"
            >
              <a
                :id="`L${group.id}`"
                :href="`#L${group.id}`"
                class="text-wp-code-text-alt-100 pr-4 pl-2 text-right whitespace-nowrap select-none"
                :class="{ underline: isSelected(group.command) }"
                :style="{ minWidth: lineNumberMinWidth }"
                @click.stop
              >
                {{ group.id }}
              </a>
              <div class="flex min-w-0 items-center">
                <Icon
                  name="chevron-right"
                  class="mr-1 h-4 w-4 shrink-0 transition-transform"
                  :class="{ 'rotate-90': !collapsedCommands.has(group.id), invisible: group.lines.length === 0 }"
                />
                <span class="flex-1 truncate" :title="group.command.rawText.trim().slice(commandMarker.length).trim()">
                  <span class="text-[0px] whitespace-pre" aria-hidden="true" v-text="commandMarker" />
                  <!-- eslint-disable-next-line vue/no-v-html -->
                  <span v-html="group.command.text" />
                </span>
              </div>
              <span class="text-wp-code-text-alt-100 pr-1 text-right whitespace-nowrap select-none">
                {{ formatTime(group.command.time) }}
              </span>
            </div>
            <div v-if="gap" class="col-span-3" :style="{ height: `${gap}px` }" />
            <div
              v-for="{ index, line } in lines"
              :key="line.number"
              :ref="measure"
              :data-index="index"
              class="col-span-3 grid grid-cols-subgrid"
              :class="{
                'bg-red-600/40 dark:bg-red-500/40': line.type === 'error',
                'bg-yellow-600/40 dark:bg-yellow-500/40': line.type === 'warning',
                'bg-blue-600/30 dark:bg-blue-500/40': isSelected(line),
              }"
            >
              <a
                :id="`L${line.number}`"
                :href="`#L${line.number}`"
                class="text-wp-code-text-alt-100 pr-4 pl-2 text-right whitespace-nowrap select-none"
                :class="{ underline: isSelected(line) }"
                :style="{ minWidth: lineNumberMinWidth }"
              >
                {{ line.number }}
              </a>
              <!-- eslint-disable vue/no-v-html -->
              <span
                class="wrap-break-words whitespace-pre-wrap"
                :class="{ 'pl-5': group.command }"
                v-html="line.text"
              />
              <!-- eslint-enable vue/no-v-html -->
              <span class="text-wp-code-text-alt-100 pr-1 text-right whitespace-nowrap select-none">
                {{ formatTime(line.time) }}
              </span>
            </div>
          </div>
        </div>
      </div>

      <div class="text-wp-text-alt-100 m-auto text-xl">
        <span v-if="step?.state === 'canceled'">{{ $t('repo.pipeline.actions.canceled') }}</span>
        <span v-else-if="step?.state === 'skipped'">{{ $t('repo.pipeline.actions.skipped') }}</span>
        <span v-else-if="!step?.started">{{ $t('repo.pipeline.step_not_started') }}</span>
        <div v-else-if="!loadedLogs">{{ $t('repo.pipeline.loading') }}</div>
        <div v-else-if="log?.length === 0">{{ $t('repo.pipeline.no_logs') }}</div>
      </div>

      <div
        v-if="step?.finished !== undefined"
        class="text-md bg-wp-code-100 text-wp-code-text-100 flex w-full items-center gap-2 p-4 font-bold"
      >
        <PipelineStatusIcon :status="step.state" class="shrink-0 [&_svg]:h-6 [&_svg]:w-6" />
        <span v-if="step?.error">{{ step.error }}</span>
        <span v-else>{{ $t('repo.pipeline.exit_code', { exitCode: step.exit_code }) }}</span>
      </div>
    </div>
  </div>
</template>

<script lang="ts" setup>
import '~/style/console.css';

import { useEventListener, useStorage } from '@vueuse/core';
import { AnsiUp } from 'ansi_up';
import { decode } from 'js-base64';
import stripAnsi from 'strip-ansi';
import { computed, nextTick, onBeforeUnmount, onMounted, ref, shallowRef, toRef, watch } from 'vue';
import { useI18n } from 'vue-i18n';
import { useRoute } from 'vue-router';

import Icon from '~/components/atomic/Icon.vue';
import IconButton from '~/components/atomic/IconButton.vue';
import PipelineStatusIcon from '~/components/repo/pipeline/PipelineStatusIcon.vue';
import PipelineWorkflowAgent from '~/components/repo/pipeline/PipelineWorkflowAgent.vue';
import useApiClient from '~/compositions/useApiClient';
import useConfig from '~/compositions/useConfig';
import { requiredInject } from '~/compositions/useInjectProvide';
import useNotifications from '~/compositions/useNotifications';
import useUserConfig from '~/compositions/useUserConfig';
import type { Pipeline, PipelineLog, PipelineStep, PipelineWorkflow } from '~/lib/api/types';
import useVirtualLog from './useVirtualLog';
import type { LogBlock, LogLine } from './useVirtualLog';

const props = defineProps<{
  pipeline: Pipeline;
  stepId: number;
}>();

defineEmits<{
  (event: 'update:stepId', stepId: number | null): true;
}>();

const notifications = useNotifications();
const i18n = useI18n();
const { userConfig } = useUserConfig();
const pipeline = toRef(props, 'pipeline');
const stepId = toRef(props, 'stepId');
const repo = requiredInject('repo');
const repoPermissions = requiredInject('repo-permissions');
const apiClient = useApiClient();
const route = useRoute();

const config = useConfig();

let activeLoad: { slug: string } | undefined;
const stepSlug = computed(() => `${repo?.value.owner} - ${repo?.value.name} - ${pipeline.value.id} - ${stepId.value}`);
const step = computed(() => pipeline.value && findStep(pipeline.value.workflows || [], stepId.value));
const workflow = computed(() =>
  pipeline.value.workflows?.find((wf) => (wf.children ?? []).some((child) => child.pid === stepId.value)),
);
const stream = ref<EventSource>();
const log = shallowRef<LogLine[]>();
const consoleElement = ref<HTMLElement>();
const viewer = ref<HTMLElement>();
const hovered = ref(false);
const fullscreen = ref(false);
const logDownloadUrl = computed(
  () => `${config.rootPath}/api/repos/${repo.value.id}/logs/${pipeline.value.number}/${step.value?.id}/download`,
);

const loadedLogs = computed(() => !!log.value);
const hasLogs = computed(
  () =>
    // we do not have logs for skipped/canceled steps
    repo?.value && pipeline.value && step.value && step.value.state !== 'skipped' && step.value.state !== 'canceled',
);
const autoScroll = useStorage('woodpecker:log-auto-scroll', true);
const maxLineCount = config.maxPipelineLogLineCount;
let ansiUp = new AnsiUp();
let logBuffer: LogLine[] = [];
let flushTimer: ReturnType<typeof setTimeout> | undefined;
let lastTime: number | undefined;
const hasPushPermission = computed(() => repoPermissions?.value?.push);

const collapsedCommands = ref(new Set<number>());

const commandMarker = '▶  ';

const lineNumberMinWidth = computed(() => {
  const maxNumber = log.value?.at(-1)?.number ?? 0;
  return `calc(${String(maxNumber).length}ch + 2rem)`;
});

const groupedLogs = computed(() => {
  if (!log.value) return [];

  const blocks: LogBlock[] = [];
  let currentBlock: LogBlock | null = null;

  log.value.forEach((line) => {
    if (line.isCommand) {
      currentBlock = {
        command: line,
        lines: [],
        id: line.number,
      };
      blocks.push(currentBlock);
    } else {
      if (!currentBlock) {
        currentBlock = {
          lines: [],
          id: 0,
        };
        blocks.push(currentBlock);
      }
      currentBlock.lines.push(line);
    }
  });

  return blocks;
});

const hasGroupedLogs = computed(() => groupedLogs.value.some((group) => group.command));
const { visibleBlocks, height, measure, reveal, collapse, scrollToEnd } = useVirtualLog(
  consoleElement,
  groupedLogs,
  collapsedCommands,
  computed(() => autoScroll.value && step.value?.finished === undefined),
);

const searchInput = ref<HTMLInputElement>();
const searchOpen = ref(false);
const query = ref('');
const selectedMatch = ref<number>();
const matches = computed(() => {
  const needle = query.value.toLowerCase();
  return needle ? (log.value?.filter((line) => line.rawText.toLowerCase().includes(needle)) ?? []) : [];
});
const matchIndex = computed(() => matches.value.findIndex((line) => line.number === selectedMatch.value));

async function openSearch() {
  searchOpen.value = true;
  await nextTick();
  searchInput.value?.focus({ preventScroll: true });
  searchInput.value?.select();
}

function closeSearch() {
  searchOpen.value = false;
  query.value = '';
  consoleElement.value?.focus({ preventScroll: true });
}

function selectMatch(direction: number) {
  const count = matches.value.length;
  if (!count) return;
  selectedMatch.value = matches.value[(matchIndex.value + direction + count) % count].number;
  reveal(selectedMatch.value);
}

watch([query, matches], ([text, results], [previous]) => {
  if (text === previous && matchIndex.value !== -1) return;
  selectedMatch.value = results[0]?.number;
  if (selectedMatch.value !== undefined) reveal(selectedMatch.value);
});

useEventListener('keydown', (event) => {
  const inside = event.target instanceof Node && viewer.value?.contains(event.target);
  if (!inside && !(hovered.value && event.target === document.body)) return;
  if (
    (event.ctrlKey || event.metaKey) &&
    !event.altKey &&
    !event.shiftKey &&
    event.key.toLowerCase() === 'f' &&
    log.value?.length
  ) {
    event.preventDefault();
    openSearch();
  } else if (event.key === 'Escape' && searchOpen.value) {
    event.preventDefault();
    closeSearch();
  }
});

// Stop a URL at a '<' so that if we are also converting ansi escapes at the end of a URL
// we don't include their closing </span> in the URL match.
const urlRegex = /https?:\/\/[^\s<]+/g;

function isScrolledToBottom(): boolean {
  if (!consoleElement.value) {
    return false;
  }
  // we use 5 as threshold
  return consoleElement.value.scrollHeight - consoleElement.value.scrollTop - consoleElement.value.clientHeight < 5;
}

function isSelected(line: LogLine): boolean {
  return selectedMatch.value === undefined ? route.hash === `#L${line.number}` : selectedMatch.value === line.number;
}

function formatTime(time?: number): string {
  return time === undefined ? '' : `${time}s`;
}

function toggleGroup(id: number) {
  if (!collapsedCommands.value.delete(id)) collapse([id]);
}

function expandAll() {
  collapsedCommands.value.clear();
}

function collapseAll() {
  collapse(groupedLogs.value.filter((group) => group.command).map((group) => group.id));
}

function processText(text: string): string {
  let txt = ansiUp.ansi_to_html(`${text}\n`);
  txt = txt.replace(
    urlRegex,
    (url) => `<a href="${url}" target="_blank" rel="noopener noreferrer" class="underline">${url}</a>`,
  );
  return txt;
}

function writeLog(line: PipelineLog) {
  const text = decode(line.data);
  const rawText = stripAnsi(text);
  const trimmed = rawText.trim();
  const isCommand = trimmed.startsWith(commandMarker) && trimmed.slice(commandMarker.length).trim().length > 0;
  logBuffer.push({
    number: line.line + 1,
    text: processText(isCommand ? text.replace(commandMarker, '') : text),
    rawText,
    isCommand,
    time: line.time === lastTime ? undefined : line.time,
    type: null, // TODO: implement way to detect errors and warnings
  });
  lastTime = line.time;
}

function flushLogs() {
  flushTimer = undefined;
  log.value = (log.value ?? []).concat(logBuffer).slice(-maxLineCount);
  logBuffer = [];
}

async function loadLogs() {
  if (activeLoad?.slug === stepSlug.value) {
    return;
  }

  activeLoad = undefined;
  stream.value?.close();
  clearTimeout(flushTimer);
  flushTimer = undefined;
  log.value = undefined;
  logBuffer = [];
  lastTime = undefined;
  selectedMatch.value = undefined;
  searchOpen.value = false;
  query.value = '';
  collapsedCommands.value.clear();
  ansiUp = new AnsiUp();
  ansiUp.use_classes = true;

  if (!hasLogs.value || !step.value) {
    return;
  }

  // A response for an earlier visit to the same step must not enter the new log.
  const current = { slug: stepSlug.value };
  activeLoad = current;
  if (step.value.state !== 'running' && step.value.state !== 'pending') {
    const logs = await apiClient.getLogs(repo.value.id, pipeline.value.number, step.value.id);
    if (activeLoad !== current) return;
    logs?.forEach(writeLog);
    flushLogs();
  } else {
    stream.value = apiClient.streamLogs(repo.value.id, pipeline.value.number, step.value.id, (line) => {
      if (activeLoad !== current) return;
      writeLog(line);
      // Flush at most twice a second, even if a busy stream never pauses.
      flushTimer ??= setTimeout(flushLogs, 500);
    });
  }
}

async function deleteLogs() {
  if (!repo?.value || !pipeline.value || !step.value) {
    throw new Error('The repository, pipeline or step was undefined');
  }

  // TODO: use proper dialog (copy-pasted from web/src/components/secrets/SecretList.vue:deleteSecret)
  // eslint-disable-next-line no-alert
  if (!confirm(i18n.t('repo.pipeline.log_delete_confirm'))) {
    return;
  }

  try {
    await apiClient.deleteLogs(repo.value.id, pipeline.value.number, step.value.id);
    log.value = [];
  } catch (e) {
    notifications.notifyError(e as Error, i18n.t('repo.pipeline.log_delete_error'));
  }
}

// A stepless workflow has no `children`, so the deref is guarded.
function findStep(workflows: PipelineWorkflow[], pid: number): PipelineStep | undefined {
  return workflows.reduce(
    (prev, workflow) => {
      const result = (workflow.children ?? []).reduce(
        (prevChild, step) => {
          if (step.pid === pid) {
            return step;
          }

          return prevChild;
        },
        undefined as PipelineStep | undefined,
      );
      if (result) {
        return result;
      }

      return prev;
    },
    undefined as PipelineStep | undefined,
  );
}

onMounted(async () => {
  await loadLogs();
});

onBeforeUnmount(() => {
  activeLoad = undefined;
  clearTimeout(flushTimer);
  stream.value?.close();
});

watch(stepSlug, async () => {
  await loadLogs();
});

watch(step, async (newStep, oldStep) => {
  if (oldStep?.name === newStep?.name) {
    if (oldStep?.finished !== newStep?.finished && autoScroll.value && isScrolledToBottom()) {
      await nextTick();
      scrollToEnd();
    }

    if (oldStep?.state !== newStep?.state) {
      await loadLogs();
    }
  }
});

// Collapse finished logs before revealing a linked line, including one inside a collapsed command.
watch(loadedLogs, (loaded) => {
  if (
    loaded &&
    step.value &&
    !['running', 'pending', 'started'].includes(step.value.state) &&
    userConfig.value.collapseLogGroupsByDefault
  ) {
    collapseAll();
  }
});

// A live link can arrive before its line. Don't jump back to it on each subsequent update.
watch(
  () => {
    if (!/^#L\d+$/.test(route.hash)) return;
    const number = Number(route.hash.slice(2));
    return log.value?.some((line) => line.number === number) ? number : undefined;
  },
  (number) => {
    if (number !== undefined) {
      query.value = '';
      reveal(number);
    }
  },
);
</script>
