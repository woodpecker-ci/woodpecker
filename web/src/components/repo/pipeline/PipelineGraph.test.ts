import { mount, RouterLinkStub } from '@vue/test-utils';
import { describe, expect, it } from 'vitest';
import { createI18n } from 'vue-i18n';

import PipelineGraph from '~/components/repo/pipeline/PipelineGraph.vue';
import type { PipelineWorkflow } from '~/lib/api/types';

const i18n = createI18n({ legacy: false, locale: 'en', missingWarn: false, fallbackWarn: false, messages: { en: {} } });

function makeWorkflow(id: number, withStep = true): PipelineWorkflow {
  return {
    id,
    pipeline_id: 1,
    pid: id,
    name: `workflow-${id}`,
    state: 'success',
    children: withStep
      ? [
          {
            id: id * 10,
            uuid: `${id}`,
            pipeline_id: 1,
            pid: id * 10 + 1,
            ppid: id,
            name: `step-${id}`,
            state: 'success',
            exit_code: 0,
          },
        ]
      : undefined,
  };
}

function mountGraph(workflows: PipelineWorkflow[]) {
  return mount(PipelineGraph, {
    props: { workflows },
    global: { plugins: [i18n], stubs: { RouterLink: RouterLinkStub } },
  });
}

describe('pipelineGraph', () => {
  it('shows the steps of a single workflow and links them to their logs', () => {
    const wrapper = mountGraph([makeWorkflow(1)]);

    expect(wrapper.findComponent(RouterLinkStub).props('to')).toEqual({
      name: 'repo-pipeline',
      params: { stepId: 11 },
    });
  });

  it('expands and collapses a workflow on click', async () => {
    const wrapper = mountGraph([makeWorkflow(1), makeWorkflow(2)]);
    const button = wrapper.find('button[title="workflow-2"]');
    expect(button.attributes('aria-expanded')).toBe('false');
    expect(wrapper.text()).not.toContain('step-2');

    await button.trigger('click');
    expect(button.attributes('aria-expanded')).toBe('true');
    expect(wrapper.text()).toContain('step-2');
    expect(wrapper.text()).not.toContain('step-1');

    await button.trigger('click');
    expect(wrapper.text()).not.toContain('step-2');
  });

  it('renders a workflow without steps', () => {
    const wrapper = mountGraph([makeWorkflow(1, false)]);

    expect(wrapper.text()).toContain('workflow-1');
    expect(wrapper.find('button[aria-expanded]').exists()).toBe(false);
  });
});
