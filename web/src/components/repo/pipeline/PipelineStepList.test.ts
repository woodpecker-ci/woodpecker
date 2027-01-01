import { shallowMount } from '@vue/test-utils';
import { describe, expect, it } from 'vitest';
import { ref } from 'vue';
import { createI18n } from 'vue-i18n';

import Panel from '~/components/layout/Panel.vue';
import PipelineStepList from '~/components/repo/pipeline/PipelineStepList.vue';
import type { Pipeline, PipelineConfig, PipelineStep, PipelineWorkflow } from '~/lib/api/types';

// usePipeline() calls useI18n(), which must resolve during setup.
const i18n = createI18n({
  legacy: false,
  locale: 'en',
  fallbackLocale: 'en',
  missingWarn: false,
  fallbackWarn: false,
  messages: { en: {} },
});

function mountStepList(pipeline: Pipeline, configs?: PipelineConfig[]) {
  return shallowMount(PipelineStepList, {
    props: { pipeline },
    global: {
      plugins: [i18n],
      provide: { 'pipeline-configs': ref(configs) },
      // router-link resolves globally, so shallowMount does not stub it.
      stubs: { 'router-link': true, RouterLink: true },
    },
  });
}

function makeConfig(name: string): PipelineConfig {
  return {
    hash: `hash-${name}`,
    name,
    data: '',
  };
}

function makeStep(pid: number): PipelineStep {
  return {
    id: pid,
    uuid: `uuid-${pid}`,
    pipeline_id: 1,
    pid,
    ppid: 1,
    name: `step-${pid}`,
    state: 'success',
    exit_code: 0,
  };
}

// The server omits `children` for a stepless workflow; older payloads sent null.
// Both shapes need a cast, since neither matches the declared type.
interface LooseWorkflow extends Omit<PipelineWorkflow, 'children'> {
  children?: PipelineStep[] | null;
}

function makeWorkflow(
  id: number,
  children: PipelineStep[] | null | undefined,
  state: PipelineWorkflow['state'],
  options: { started?: number; depends_on?: string[] } = {},
): LooseWorkflow {
  const workflow: LooseWorkflow = {
    id,
    pipeline_id: 1,
    pid: id,
    name: `workflow-${id}`,
    state,
    finished: 2,
  };
  if (options.started !== undefined) {
    workflow.started = options.started;
  }
  if (options.depends_on !== undefined) {
    workflow.depends_on = options.depends_on;
  }
  if (children !== undefined) {
    workflow.children = children;
  }
  return workflow;
}

function workflowTitles(wrapper: ReturnType<typeof mountStepList>): (string | undefined)[] {
  return wrapper
    .findAll('button[title]')
    .filter((button) => (button.attributes('title') ?? '').startsWith('workflow-'))
    .map((button) => button.attributes('title'));
}

function makePipeline(workflows: LooseWorkflow[]): Pipeline {
  const pipeline = {
    id: 1,
    number: 1,
    parent: 0,
    event: 'push',
    event_reason: [],
    status: 'success',
    created: 1,
    updated: 2,
    started: 1,
    finished: 2,
    deploy_to: '',
    commit: 'abcdef1234567890',
    branch: 'main',
    message: 'msg',
    timestamp: 1,
    ref: 'refs/heads/main',
    refspec: '',
    clone_url: '',
    title: 'title',
    sender: 'sender',
    author: 'author',
    author_avatar: 'avatar.png',
    author_email: 'a@example.com',
    forge_url: 'https://example.com',
    reviewed_by: '',
    reviewed: 0,
    cancel_info: {},
    version: '1',
    workflows,
  };
  return pipeline as unknown as Pipeline;
}

describe('pipelineStepList', () => {
  it.each([
    { name: 'branch', branch: 'feat/a', ref: 'refs/heads/feat/a', text: 'feat/a', links: 1 },
    { name: 'tag', branch: '', ref: 'refs/tags/v1.0', text: 'v1.0', links: 0 },
    { name: 'commit', branch: '', ref: 'abcdef1234567890', text: 'abcdef1234567890', links: 0 },
  ])('links a manual pipeline only to an existing branch: $name', ({ branch, ref, text, links }) => {
    const wrapper = shallowMount(PipelineStepList, {
      props: { pipeline: { ...makePipeline([]), event: 'manual', branch, ref } as Pipeline },
      global: {
        plugins: [i18n],
        provide: { 'pipeline-configs': {} },
        stubs: { 'router-link': { props: ['to'], template: '<a data-branch>{{ to.params.branch }}|<slot /></a>' } },
      },
    });

    expect(wrapper.findAll('span.truncate').map((e) => e.text())).toContain(text);
    expect(wrapper.findAll('a[data-branch]')).toHaveLength(links);
    if (links > 0) {
      expect(wrapper.get('a[data-branch]').text()).toContain(`${branch}|`);
    }
  });

  it('renders a workflow that has no steps without throwing', () => {
    // Two workflows, so the `workflowsCollapsed` reduce in setup runs.
    const pipeline = makePipeline([makeWorkflow(1, null, 'skipped'), makeWorkflow(2, [makeStep(1)], 'success')]);

    expect(() => mountStepList(pipeline)).not.toThrow();

    const wrapper = mountStepList(pipeline);
    expect(wrapper.exists()).toBe(true);
  });

  it('renders a single stepless workflow without throwing', () => {
    const pipeline = makePipeline([makeWorkflow(1, null, 'skipped')]);

    let wrapper!: ReturnType<typeof mountStepList>;
    expect(() => {
      wrapper = mountStepList(pipeline);
    }).not.toThrow();
    expect(wrapper).toBeDefined();
  });

  it('renders a normal workflow with steps', () => {
    const pipeline = makePipeline([makeWorkflow(1, [makeStep(1), makeStep(2)], 'success')]);

    const wrapper = mountStepList(pipeline);
    expect(wrapper.exists()).toBe(true);
    expect(wrapper.findAll('[data-step-id]')).toHaveLength(2);
  });

  it('handles an empty children array', () => {
    // Paired with a second workflow so the reduce in setup runs.
    const pipeline = makePipeline([makeWorkflow(1, [], 'skipped'), makeWorkflow(2, [makeStep(1)], 'success')]);

    expect(() => mountStepList(pipeline)).not.toThrow();
  });

  it('renders a workflow whose children key is absent', () => {
    const pipeline = makePipeline([makeWorkflow(1, undefined, 'skipped'), makeWorkflow(2, [makeStep(1)], 'success')]);

    expect(() => mountStepList(pipeline)).not.toThrow();
  });

  it('renders without crashing and shows no workflow buttons when there are no workflows', () => {
    const pipeline = makePipeline([]);

    expect(() => mountStepList(pipeline)).not.toThrow();
    const wrapper = mountStepList(pipeline);
    expect(
      wrapper.findAll('button[title]').filter((b) => (b.attributes('title') ?? '').startsWith('workflow-')),
    ).toHaveLength(0);
    expect(wrapper.findComponent(Panel).exists()).toBe(true);
    expect(wrapper.text()).not.toContain('workflow-');
  });

  it('hides the collapse button for a single workflow', () => {
    const wrapper = mountStepList(makePipeline([makeWorkflow(1, [makeStep(1)], 'success')]));
    expect(wrapper.find('button[title="workflow-1"]').exists()).toBe(false);
  });

  it('hides the workflow name for a single workflow with one config', () => {
    const wrapper = mountStepList(makePipeline([makeWorkflow(1, [makeStep(1)], 'success')]), [makeConfig('ci')]);
    expect(wrapper.text()).not.toContain('workflow-1');
    expect(wrapper.find('button[title="workflow-1"]').exists()).toBe(false);
  });

  it('shows the workflow collapse button for a single workflow with multiple configs', () => {
    const wrapper = mountStepList(makePipeline([makeWorkflow(1, [makeStep(1)], 'success')]), [
      makeConfig('ci'),
      makeConfig('lint'),
      makeConfig('deploy'),
    ]);
    expect(wrapper.find('button[title="workflow-1"]').exists()).toBe(true);
  });

  it('hides the workflow name for a single workflow when configs are not loaded yet', () => {
    const wrapper = mountStepList(makePipeline([makeWorkflow(1, [makeStep(1)], 'success')]));
    expect(wrapper.text()).not.toContain('workflow-1');
    expect(wrapper.find('button[title="workflow-1"]').exists()).toBe(false);
  });

  it('shows the collapse button for multiple workflows', () => {
    const pipeline = makePipeline([
      makeWorkflow(1, [makeStep(1)], 'success'),
      makeWorkflow(2, [makeStep(2)], 'success'),
    ]);

    const wrapper = mountStepList(pipeline);
    expect(wrapper.find('button[title="workflow-1"]').exists()).toBe(true);
    expect(wrapper.find('button[title="workflow-2"]').exists()).toBe(true);
  });

  it('only links http(s) forge URLs', () => {
    const pipeline = makePipeline([makeWorkflow(1, [makeStep(1)], 'success')]);
    expect(mountStepList(pipeline).find('a[href="https://example.com"]').exists()).toBe(true);

    pipeline.forge_url = 'javascript:void(0)';
    const hrefs = mountStepList(pipeline)
      .findAll('a')
      .map((a) => a.attributes('href'));
    expect(hrefs).not.toContain('javascript:void(0)');
  });

  it('sorts workflows by depends_on before started time', () => {
    const pipeline = makePipeline([
      makeWorkflow(1, [makeStep(1)], 'success', { started: 10, depends_on: ['workflow-2'] }),
      makeWorkflow(2, [makeStep(2)], 'success', { started: 20 }),
    ]);

    const wrapper = mountStepList(pipeline);
    expect(workflowTitles(wrapper)).toEqual(['workflow-2', 'workflow-1']);
  });

  it('sorts independent workflows by started time', () => {
    const pipeline = makePipeline([
      makeWorkflow(1, [makeStep(1)], 'success', { started: 20 }),
      makeWorkflow(2, [makeStep(2)], 'success', { started: 10 }),
    ]);

    const wrapper = mountStepList(pipeline);
    expect(workflowTitles(wrapper)).toEqual(['workflow-2', 'workflow-1']);
  });

  it('sorts workflows by pid when not started', () => {
    const pipeline = makePipeline([
      makeWorkflow(2, [makeStep(2)], 'pending'),
      makeWorkflow(1, [makeStep(1)], 'pending'),
    ]);

    const wrapper = mountStepList(pipeline);
    expect(workflowTitles(wrapper)).toEqual(['workflow-1', 'workflow-2']);
  });
});
