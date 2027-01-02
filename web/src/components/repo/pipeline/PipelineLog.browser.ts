import '~/tailwind.css';
import '~/style.css';

import { enableAutoUnmount, shallowMount } from '@vue/test-utils';
import { encode } from 'js-base64';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { reactive, ref } from 'vue';
import { createI18n } from 'vue-i18n';

import PipelineLog from '~/components/repo/pipeline/PipelineLog.vue';
import useApiClient from '~/compositions/useApiClient';
import useUserConfig from '~/compositions/useUserConfig';
import type { PipelineLog as ApiLog, Pipeline } from '~/lib/api/types';

const route = reactive({ hash: '' });
vi.mock('vue-router', () => ({ useRoute: () => route }));

enableAutoUnmount(afterEach);
afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  route.hash = '';
});

function line(number: number, text: string): ApiLog {
  return { id: number, step_id: 7, time: number, line: number - 1, data: encode(text), type: 0 };
}

function mountLog(running = false) {
  const step = {
    id: 7,
    pid: 7,
    name: 'build',
    started: 1,
    ...(running ? { state: 'running' } : { state: 'success', finished: 2 }),
  };
  const pipeline = { id: 1, number: 1, workflows: [{ children: [step] }] } as Pipeline;
  const wrapper = shallowMount(PipelineLog, {
    attachTo: document.body,
    props: { pipeline, stepId: 7 },
    global: {
      plugins: [
        createI18n({ legacy: false, locale: 'en', missingWarn: false, fallbackWarn: false, messages: { en: {} } }),
      ],
      provide: { repo: ref({ id: 1, name: 'repo', owner: 'org' }), 'repo-permissions': ref({ pull: true }) },
      stubs: { IconButton: false, 'router-link': true, RouterLink: true },
    },
  });
  const viewport = wrapper.get<HTMLElement>('[role="region"]').element;
  return { wrapper, viewport };
}

function visible(viewport: HTMLElement, number: number) {
  const row = viewport.querySelector(`#L${number}`)?.getBoundingClientRect();
  const bounds = viewport.getBoundingClientRect();
  return !!row && row.height > 0 && row.top < bounds.bottom && row.bottom > bounds.top;
}

function findKey(target: HTMLElement, modifier: 'ctrlKey' | 'metaKey') {
  const event = new KeyboardEvent('keydown', { key: 'f', [modifier]: true, bubbles: true, cancelable: true });
  target.dispatchEvent(event);
  return event.defaultPrevented;
}

describe('pipeline log viewport', () => {
  it('navigates a large wrapped log without overlapping rows or mounting all matches', async () => {
    vi.stubGlobal('WOODPECKER_MAX_PIPELINE_LOG_LINE_COUNT', 50000);
    useUserConfig().setUserConfig('collapseLogGroupsByDefault', true);
    const logs = Array.from({ length: 50000 }, (_, i) =>
      line(i + 1, i % 37 === 0 ? 'long output '.repeat(75) : `output ${i + 1}`),
    );
    logs[3] = line(4, 'Needle');
    logs[9999] = line(10000, '▶  Compile');
    logs[24999] = line(25000, 'N\x1B[31meedle');
    logs[25000] = line(25001, 'still red\x1B[0m');
    logs[45000] = line(45001, '▶  Test');
    logs[49999] = line(50000, 'NEEDLE');
    vi.spyOn(useApiClient(), 'getLogs').mockResolvedValue(logs);
    const { wrapper, viewport } = mountLog();
    const links = () => viewport.querySelectorAll<HTMLAnchorElement>('a[id^="L"]');
    await expect.poll(() => visible(viewport, 1)).toBe(true);
    expect(links().length).toBeLessThan(100);
    expect(findKey(document.body, 'ctrlKey')).toBe(false);
    expect(findKey(viewport, 'ctrlKey')).toBe(true);
    const input = await vi.waitFor(() => wrapper.get('input[type="search"]'));
    await expect.poll(() => document.activeElement === input.element).toBe(true);
    await input.setValue('needle');
    expect(wrapper.get('[role="status"]').text()).toBe('1 / 3');
    await input.trigger('keydown', { key: 'Enter' });
    await expect.poll(() => visible(viewport, 25000)).toBe(true);
    expect(wrapper.find('#L25001 + span .ansi-red-fg').exists()).toBe(true);
    expect(wrapper.get('#L25000').classes()).toContain('underline');
    await input.trigger('keydown', { key: 'Enter' });
    await expect.poll(() => visible(viewport, 50000)).toBe(true);
    await input.trigger('keydown', { key: 'Enter', shiftKey: true });
    await expect.poll(() => visible(viewport, 25000)).toBe(true);
    await input.setValue('output');
    expect(links().length).toBeLessThan(100);
    await input.trigger('keydown', { key: 'Escape' });
    expect(wrapper.find('input').exists()).toBe(false);
    expect(findKey(viewport, 'metaKey')).toBe(true);
    await vi.waitFor(() => wrapper.get('input[type="search"]'));
    await wrapper.get('input').trigger('keydown', { key: 'Escape' });

    await wrapper.get('button[title="repo.pipeline.actions.collapse_all"]').trigger('click');
    route.hash = '#L40000';
    await expect.poll(() => visible(viewport, 40000)).toBe(true);
    expect(wrapper.get('a[title="repo.pipeline.actions.log_download"]').attributes('href')).toBe(
      '/api/repos/1/logs/1/7/download',
    );
    viewport.style.width = '440px';
    await new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve)));
    await vi.waitFor(() => {
      expect(visible(viewport, 40000)).toBe(true);
      const rows = Array.from(links()).filter((a) => !a.closest('.sticky'));
      expect(rows.length).toBeGreaterThan(3);
      expect(rows.length).toBeLessThan(100);
      for (let i = 1; i < rows.length; i++) {
        expect(rows[i].getBoundingClientRect().top).toBeGreaterThanOrEqual(
          rows[i - 1].getBoundingClientRect().bottom - 1,
        );
      }
    });
    await wrapper.get('button[title="repo.pipeline.actions.expand_all"]').trigger('click');
    await expect.poll(() => visible(viewport, 10000)).toBe(true);
    expect(
      Math.abs(
        wrapper.get('#L10000').element.parentElement!.getBoundingClientRect().top -
          viewport.getBoundingClientRect().top,
      ),
    ).toBeLessThan(2);
    await wrapper.get('.sticky').trigger('click');
    await expect.poll(() => visible(viewport, 45001)).toBe(true);
    await expect.poll(() => visible(viewport, 10000)).toBe(true);
    expect(visible(viewport, 40000)).toBe(false);
  });

  it('follows live output only while the reader is at the bottom', async () => {
    let append: (entry: ApiLog) => void;
    vi.spyOn(useApiClient(), 'streamLogs').mockImplementation((_repo, _pipeline, _step, write) => {
      append = write;
      return { close: vi.fn() } as unknown as EventSource;
    });
    vi.stubGlobal('WOODPECKER_MAX_PIPELINE_LOG_LINE_COUNT', 200);
    const { viewport, wrapper } = mountLog(true);
    for (let i = 1; i <= 200; i++) append!(line(i, `line ${i}`));
    await expect.poll(() => visible(viewport, 200)).toBe(true);
    append!(line(201, 'bottom'));
    await expect.poll(() => visible(viewport, 201)).toBe(true);
    viewport.scrollTop = 0;
    await expect.poll(() => visible(viewport, 2)).toBe(true);
    expect(viewport.querySelector('#L1')).toBeNull();
    append!(line(202, '▶  New command'));
    await expect.poll(() => wrapper.find('button[title="repo.pipeline.actions.collapse_all"]').exists()).toBe(true);
    expect(visible(viewport, 3)).toBe(true);
    expect(visible(viewport, 202)).toBe(false);
  });
});
