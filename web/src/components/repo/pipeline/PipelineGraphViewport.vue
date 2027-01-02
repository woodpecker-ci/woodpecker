<template>
  <div class="border-wp-background-400 dark:border-wp-background-100 relative overflow-clip rounded-md border">
    <div
      ref="frame"
      class="absolute inset-0 touch-none overflow-clip select-none"
      :class="dragging ? 'cursor-grabbing' : 'cursor-grab'"
      @pointerdown="startDrag"
      @pointermove="drag"
      @pointerup="stopDrag"
      @pointercancel="stopDrag"
      @click.capture="suppressClickAfterDrag"
      @dragstart.prevent
      @wheel.prevent="zoomWithWheel"
      @focusin="revealFocused"
    >
      <div
        class="absolute top-0 left-0 origin-top-left"
        :style="{ transform: `translate(${view.x}px, ${view.y}px) scale(${view.scale})` }"
      >
        <slot />
      </div>
    </div>

    <div
      class="border-wp-background-400 dark:border-wp-background-100 bg-wp-background-200 text-wp-text-100 absolute right-4 bottom-4 flex gap-1 rounded-md border p-1"
    >
      <IconButton icon="zoom-out" :title="$t('repo.pipeline.zoom_out')" @click="zoomFromCenter(1 / BUTTON_ZOOM)" />
      <IconButton icon="zoom-in" :title="$t('repo.pipeline.zoom_in')" @click="zoomFromCenter(BUTTON_ZOOM)" />
      <IconButton icon="fit-to-page" :title="$t('repo.pipeline.zoom_fit')" @click="fit" />
    </div>
  </div>
</template>

<script lang="ts" setup>
import { useElementSize } from '@vueuse/core';
import { ref, useTemplateRef, watch } from 'vue';

import IconButton from '~/components/atomic/IconButton.vue';
import { clampView, fitView, zoomView } from '~/lib/viewport';
import type { Point, Size, View } from '~/lib/viewport';

const props = defineProps<{
  content: Size;
}>();

const BUTTON_ZOOM = 1.25;
const FIT_PADDING = 24;
const MIN_VISIBLE = 48;
// a click with a slightly moving pointer is not a drag
const DRAG_THRESHOLD = 4;

const frame = useTemplateRef('frame');
const { width: frameWidth, height: frameHeight } = useElementSize(frame);
const view = ref<View>({ x: 0, y: 0, scale: 1 });

// the content is kept fitted to the frame until the user moves or zooms it
const adjusted = ref(false);

function frameSize(): Size {
  return { width: frameWidth.value, height: frameHeight.value };
}

function setView(newView: View) {
  view.value = clampView(newView, props.content, frameSize(), MIN_VISIBLE);
  adjusted.value = true;
}

function fit() {
  if (frameWidth.value > 0 && frameHeight.value > 0) {
    view.value = fitView(props.content, frameSize(), FIT_PADDING);
  }
  adjusted.value = false;
}

watch([frameWidth, frameHeight, () => props.content.width, () => props.content.height], () => {
  if (!adjusted.value) {
    fit();
  }
});

/**
 * Moves the view by a distance given in content coordinates.
 */
function panContent(distance: Point) {
  setView({
    x: view.value.x + distance.x * view.value.scale,
    y: view.value.y + distance.y * view.value.scale,
    scale: view.value.scale,
  });
}

defineExpose({ panContent });

function zoomFromCenter(factor: number) {
  setView(zoomView(view.value, factor, { x: frameWidth.value / 2, y: frameHeight.value / 2 }));
}

function zoomWithWheel(event: WheelEvent) {
  const { left, top } = frame.value!.getBoundingClientRect();
  const delta = event.deltaMode === WheelEvent.DOM_DELTA_LINE ? event.deltaY * 16 : event.deltaY;
  // browsers report a pinch on a trackpad as wheel events with small deltas and the ctrl key pressed
  const factor = Math.exp(-delta * (event.ctrlKey ? 0.01 : 0.002));
  setView(
    zoomView(view.value, Math.min(BUTTON_ZOOM, Math.max(1 / BUTTON_ZOOM, factor)), {
      x: event.clientX - left,
      y: event.clientY - top,
    }),
  );
}

const dragging = ref(false);
let dragStart: { pointerId: number; pointer: Point; view: View } | undefined;
let suppressClick = false;

function startDrag(event: PointerEvent) {
  suppressClick = false;
  if (event.button === 0 && dragStart === undefined) {
    dragStart = { pointerId: event.pointerId, pointer: { x: event.clientX, y: event.clientY }, view: view.value };
  }
}

function drag(event: PointerEvent) {
  if (dragStart?.pointerId !== event.pointerId) {
    return;
  }
  // the button was released outside of the frame before the pointer was captured
  if (event.buttons === 0) {
    stopDrag(event);
    return;
  }

  const x = event.clientX - dragStart.pointer.x;
  const y = event.clientY - dragStart.pointer.y;
  if (!dragging.value) {
    if (Math.hypot(x, y) < DRAG_THRESHOLD) {
      return;
    }
    dragging.value = true;
    frame.value!.setPointerCapture(event.pointerId);
  }
  setView({ x: dragStart.view.x + x, y: dragStart.view.y + y, scale: view.value.scale });
}

function stopDrag(event: PointerEvent) {
  if (dragStart?.pointerId === event.pointerId) {
    suppressClick = dragging.value;
    dragging.value = false;
    dragStart = undefined;
  }
}

// dragging may start on a card or a link, which must not be activated on release
function suppressClickAfterDrag(event: MouseEvent) {
  if (suppressClick) {
    event.preventDefault();
    event.stopPropagation();
    suppressClick = false;
  }
}

// bring cards into view that are reached with the keyboard
function revealFocused(event: FocusEvent) {
  const target = event.target as HTMLElement;
  if (!target.matches(':focus-visible')) {
    return;
  }
  const outer = frame.value!.getBoundingClientRect();
  const inner = target.getBoundingClientRect();
  const outside =
    inner.left < outer.left || inner.top < outer.top || inner.right > outer.right || inner.bottom > outer.bottom;
  if (outside) {
    setView({
      x: view.value.x + (outer.left + outer.right - inner.left - inner.right) / 2,
      y: view.value.y + (outer.top + outer.bottom - inner.top - inner.bottom) / 2,
      scale: view.value.scale,
    });
  }
}
</script>
