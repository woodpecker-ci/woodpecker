<template>
  <div ref="root">
    <input
      v-if="required"
      type="text"
      class="sr-only"
      :value="modelValue"
      required
      tabindex="-1"
      readonly
      aria-hidden="true"
    />
    <button
      :id="id"
      ref="button"
      type="button"
      class="border-wp-control-neutral-200 focus-visible:border-wp-control-neutral-300 bg-wp-control-neutral-100 text-wp-text-100 flex w-full items-center justify-between gap-2 rounded-md border px-2 py-1 text-left focus-visible:outline-hidden"
      :aria-expanded="open"
      aria-haspopup="listbox"
      @click="toggle"
      @keydown.down.prevent="openDropdown"
      @keydown.enter.prevent="toggle"
      @keydown.space.prevent="toggle"
    >
      <span class="flex min-w-0 flex-1 items-center gap-2">
        <span class="truncate" :class="{ 'text-wp-text-alt-100': !selectedOption && !modelValue }">
          {{ selectedLabel }}
        </span>
        <Badge v-if="selectedOption?.badge" :value="selectedOption.badge" class="shrink-0" />
      </span>
      <Icon name="expand-all" class="text-wp-text-alt-100 shrink-0" />
    </button>

    <!-- teleported and fixed: the surrounding panel clips its content -->
    <Teleport to="body">
      <div
        v-if="open"
        ref="dropdown"
        class="border-wp-control-neutral-200 bg-wp-control-neutral-100 fixed z-30 flex flex-col overflow-hidden rounded-md border"
        :style="position"
      >
        <div class="border-wp-control-neutral-200 border-b p-1">
          <input
            ref="searchInput"
            v-model="query"
            type="text"
            class="border-wp-control-neutral-200 focus-visible:border-wp-control-neutral-300 bg-wp-control-neutral-100 text-wp-text-100 w-full rounded-md border px-2 py-1 focus-visible:outline-hidden"
            :placeholder="searchPlaceholder || $t('search')"
            role="combobox"
            aria-expanded="true"
            :aria-controls="listboxId"
            :aria-activedescendant="filteredOptions.length > 0 ? optionId(activeIndex) : undefined"
            @keydown.down.prevent="moveActive(1)"
            @keydown.up.prevent="moveActive(-1)"
            @keydown.enter.prevent="selectActiveOption"
            @keydown.esc.prevent="closeAndFocusButton"
            @keydown.tab="closeAndFocusButton"
          />
        </div>
        <span v-if="filteredOptions.length === 0" class="text-wp-text-alt-100 px-2 py-2">{{ $t('no_results') }}</span>
        <ul v-else :id="listboxId" class="max-h-60 overflow-auto overscroll-contain py-1" role="listbox">
          <li
            v-for="(option, index) in filteredOptions"
            :id="optionId(index)"
            :key="option.value"
            class="text-wp-text-100 hover:bg-wp-control-neutral-200 flex cursor-pointer items-center gap-2 px-2 py-1"
            :class="{ 'bg-wp-control-neutral-200': index === activeIndex }"
            role="option"
            :aria-selected="option.value === modelValue"
            @mousedown.prevent="selectOption(option)"
          >
            <span class="min-w-0 flex-1 truncate">{{ option.text }}</span>
            <Badge v-if="option.badge" :value="option.badge" class="shrink-0" />
          </li>
        </ul>
      </div>
    </Teleport>
  </div>
</template>

<script lang="ts" setup>
import { onClickOutside, useEventListener } from '@vueuse/core';
import { computed, nextTick, ref, useId, watch } from 'vue';

import Badge from '~/components/atomic/Badge.vue';
import Icon from '~/components/atomic/Icon.vue';

import type { SelectOption } from './form.types';

const props = withDefaults(
  defineProps<{
    modelValue: string;
    options: SelectOption[];
    placeholder?: string;
    searchPlaceholder?: string;
    id?: string;
    required?: boolean;
  }>(),
  {
    placeholder: '',
    searchPlaceholder: '',
    id: undefined,
    required: false,
  },
);

const emit = defineEmits<{
  (event: 'update:modelValue', value: string): void;
}>();

// px between field and dropdown, and kept free to the viewport edge
const DROPDOWN_GAP = 4;
const VIEWPORT_MARGIN = 16;
// px, with less space below the field the dropdown opens above it if there is more
const MIN_DROPDOWN_HEIGHT = 200;

const listboxId = useId();
const optionId = (index: number) => `${listboxId}-${index}`;

const root = ref<HTMLElement | null>(null);
const button = ref<HTMLElement | null>(null);
const dropdown = ref<HTMLElement | null>(null);
const searchInput = ref<HTMLInputElement | null>(null);
const open = ref(false);
const query = ref('');
const activeIndex = ref(0);
const position = ref<Partial<Record<'top' | 'bottom' | 'left' | 'width' | 'maxHeight', string>>>({});

const selectedOption = computed(() => props.options.find((option) => option.value === props.modelValue));

const selectedLabel = computed(() => {
  if (selectedOption.value) {
    return selectedOption.value.text;
  }
  if (props.modelValue) {
    return props.modelValue;
  }
  return props.placeholder;
});

const filteredOptions = computed(() => {
  const normalizedQuery = query.value.trim().toLocaleLowerCase();
  if (!normalizedQuery) {
    return props.options;
  }
  return props.options.filter((option) => option.text.toLocaleLowerCase().includes(normalizedQuery));
});

onClickOutside(
  root,
  () => {
    closeDropdown();
  },
  { ignore: [dropdown] },
);

useEventListener(window, 'resize', () => open.value && updatePosition(), { passive: true });
useEventListener(window, 'scroll', () => open.value && updatePosition(), { capture: true, passive: true });

watch(open, async (isOpen) => {
  if (!isOpen) {
    return;
  }
  await nextTick();
  searchInput.value?.focus();
  scrollToActive();
});

// Enter has to pick what the user typed or already selected, not just the first match
watch(filteredOptions, resetActive);

function updatePosition() {
  if (!root.value) {
    return;
  }
  const rect = root.value.getBoundingClientRect();
  const spaceBelow = window.innerHeight - rect.bottom - DROPDOWN_GAP - VIEWPORT_MARGIN;
  const spaceAbove = rect.top - DROPDOWN_GAP - VIEWPORT_MARGIN;
  const above = spaceBelow < MIN_DROPDOWN_HEIGHT && spaceAbove > spaceBelow;
  position.value = {
    ...(above
      ? { bottom: `${window.innerHeight - rect.top + DROPDOWN_GAP}px` }
      : { top: `${rect.bottom + DROPDOWN_GAP}px` }),
    left: `${rect.left}px`,
    width: `${rect.width}px`,
    // the options scroll instead of leaving the viewport on short screens
    maxHeight: `${Math.max(0, above ? spaceAbove : spaceBelow)}px`,
  };
}

function resetActive() {
  const target = query.value.trim() || props.modelValue;
  activeIndex.value = Math.max(
    0,
    filteredOptions.value.findIndex((option) => option.text === target || option.value === target),
  );
}

function scrollToActive() {
  document.getElementById(optionId(activeIndex.value))?.scrollIntoView?.({ block: 'nearest' });
}

async function moveActive(step: 1 | -1) {
  const index = activeIndex.value + step;
  if (index < 0 || index >= filteredOptions.value.length) {
    return;
  }
  activeIndex.value = index;
  await nextTick();
  scrollToActive();
}

function toggle() {
  if (open.value) {
    closeDropdown();
  } else {
    openDropdown();
  }
}

function openDropdown() {
  query.value = '';
  resetActive();
  updatePosition();
  open.value = true;
}

function closeDropdown() {
  open.value = false;
  query.value = '';
}

function closeAndFocusButton() {
  closeDropdown();
  button.value?.focus();
}

function selectOption(option: SelectOption) {
  emit('update:modelValue', option.value);
  closeAndFocusButton();
}

function selectActiveOption() {
  const option = filteredOptions.value.at(activeIndex.value);
  if (option) {
    selectOption(option);
  }
}
</script>
