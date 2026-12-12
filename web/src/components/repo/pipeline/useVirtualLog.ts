import { defaultRangeExtractor, useVirtualizer } from '@tanstack/vue-virtual';
import type { Range, VirtualItem } from '@tanstack/vue-virtual';
import { computed, nextTick } from 'vue';
import type { ComponentPublicInstance, Ref } from 'vue';

export interface LogLine {
  number: number;
  text: string;
  rawText: string;
  isCommand: boolean;
  time?: number;
  type: 'error' | 'warning' | null;
}

export interface LogBlock {
  id: number;
  command?: LogLine;
  lines: LogLine[];
}

interface LogRow {
  line: LogLine;
  group: LogBlock;
  headerIndex: number;
}

interface VisibleBlock {
  group: LogBlock;
  start: number;
  header?: VirtualItem;
  gap: number;
  lines: { index: number; line: LogLine }[];
}

export default function useVirtualLog(
  viewport: Ref<HTMLElement | undefined>,
  groups: Ref<LogBlock[]>,
  collapsed: Ref<Set<number>>,
  follow: Ref<boolean>,
) {
  const rows = computed(() => {
    const result: LogRow[] = [];
    for (const group of groups.value) {
      const headerIndex = group.command ? result.length : -1;
      if (group.command) {
        result.push({ line: group.command, group, headerIndex });
      }
      if (!collapsed.value.has(group.id)) {
        for (const line of group.lines) {
          result.push({ line, group, headerIndex });
        }
      }
    }
    return result;
  });

  const virtualizer = useVirtualizer(
    computed(() => {
      // Keep the keys bound to this revision of the rows so a trimmed live log can be anchored by line number.
      const list = rows.value;
      return {
        count: list.length,
        getScrollElement: () => viewport.value ?? null,
        getItemKey: (index: number) => list[index].line.number,
        estimateSize: (index: number) => (list[index].headerIndex === index ? 28 : 20),
        overscan: 10,
        useAnimationFrameWithResizeObserver: true,
        paddingStart: 16,
        paddingEnd: 16,
        anchorTo: 'end' as const,
        followOnAppend: follow.value,
        scrollEndThreshold: 5,
        rangeExtractor(range: Range) {
          const indexes = defaultRangeExtractor(range);
          // Keep the first command mounted so it can stick above a long block of output.
          const first = indexes[0];
          const header = list[first].headerIndex;
          if (header >= 0 && header < first) indexes.unshift(header);
          return indexes;
        },
      };
    }),
  );

  const height = computed(() => virtualizer.value.getTotalSize());
  const visibleBlocks = computed(() => {
    const blocks: VisibleBlock[] = [];
    let block: VisibleBlock | undefined;
    for (const item of virtualizer.value.getVirtualItems()) {
      const { group, line, headerIndex } = rows.value[item.index];
      if (!block || block.group !== group) {
        block = { group, start: item.start, gap: 0, lines: [] };
        blocks.push(block);
      }
      if (headerIndex === item.index) {
        block.header = item;
      } else {
        if (block.header && !block.lines.length) {
          block.gap = item.start - block.header.end;
        }
        block.lines.push({ index: item.index, line });
      }
    }
    return blocks;
  });

  function measure(element: Element | ComponentPublicInstance | null) {
    virtualizer.value.measureElement(element as HTMLElement | null);
  }

  async function reveal(number: number) {
    const group = groups.value.find(
      (block) => block.id === number || block.lines.some((line) => line.number === number),
    );
    if (!group) return;
    collapsed.value.delete(group.id);
    await nextTick();
    const index = rows.value.findIndex((row) => row.line.number === number);
    if (index >= 0) virtualizer.value.scrollToIndex(index, { align: 'center' });
  }

  async function collapse(ids: number[]) {
    // If the top row disappears, keep its sticky command at the top of the viewport.
    const first = virtualizer.value.getVirtualItemForOffset(viewport.value?.scrollTop ?? 0);
    const group = first && rows.value[first.index]?.group;
    for (const id of ids) collapsed.value.add(id);
    if (!group?.command || !ids.includes(group.id)) return;
    await nextTick();
    const index = rows.value.findIndex((row) => row.line.number === group.id);
    if (index >= 0) virtualizer.value.scrollToIndex(index, { align: 'start' });
  }

  function scrollToEnd() {
    virtualizer.value.scrollToEnd();
  }

  return { visibleBlocks, height, measure, reveal, collapse, scrollToEnd };
}
