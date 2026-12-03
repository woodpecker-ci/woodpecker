import { flushPromises, mount } from '@vue/test-utils';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { ref } from 'vue';
import { createI18n } from 'vue-i18n';

import en from '~/assets/locales/en.json';
import type { Pipeline, Repo, RepoPermissions, WorkflowInfo } from '~/lib/api/types';
import { WebhookEvents } from '~/lib/api/types';

import RepoManualPipeline from './RepoManualPipeline.vue';

const getRepoBranches = vi.fn<(repoId: number, opts: { page: number }) => Promise<string[]>>();
const getRepoWorkflows = vi.fn<(repoId: number, branch: string) => Promise<WorkflowInfo[]>>();
const getPipeline = vi.fn<(repoId: number, pipelineNumber: number) => Promise<Pipeline>>();

vi.mock('~/compositions/useApiClient', () => ({
  default: () => ({ getRepoBranches, getRepoWorkflows, getPipeline, createPipeline: vi.fn() }),
}));

const notify = vi.fn();
vi.mock('@kyvg/vue3-notification', () => ({
  useNotification: () => ({ notify }),
}));

const route = { query: {} as Record<string, string> };
vi.mock('vue-router', () => ({
  useRoute: () => route,
  useRouter: () => ({ push: vi.fn(), replace: vi.fn() }),
}));

const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } });

const pastRunFields: Partial<Pipeline> = {
  number: 42,
  event: WebhookEvents.Manual,
  branch: 'feature/x',
  message: 'MANUAL: deploy @ feature/x',
  variables: { ENV: 'staging' },
  selected_workflow: 'build',
};
const pastRun = pastRunFields as Pipeline;

async function mountForm() {
  const wrapper = mount(RepoManualPipeline, {
    props: { open: true },
    global: {
      plugins: [i18n],
      provide: {
        repo: ref({ id: 1, default_branch: 'main', full_name: 'org/repo' } as Repo),
        'repo-permissions': ref({ push: true } as RepoPermissions),
      },
    },
  });
  await flushPromises();
  return wrapper;
}

function selects(wrapper: Awaited<ReturnType<typeof mountForm>>) {
  const [branch, workflow] = wrapper.findAll('select');
  return { branch: branch.element.value, workflow: workflow.element.value };
}

function inputValues(wrapper: Awaited<ReturnType<typeof mountForm>>) {
  return wrapper.findAll('input').map((input) => input.element.value);
}

describe('repoManualPipeline', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    route.query = {};
    getRepoBranches.mockResolvedValue(['main', 'feature/x']);
    getRepoWorkflows.mockResolvedValue([{ name: 'build' }, { name: 'deploy' }]);
    getPipeline.mockResolvedValue(pastRun);
  });

  it('opens a blank form without a run to start from', async () => {
    const wrapper = await mountForm();

    expect(getPipeline).not.toHaveBeenCalled();
    expect(selects(wrapper)).toEqual({ branch: 'main', workflow: '' });
  });

  it('fills the form from the run named in ?from=', async () => {
    route.query = { from: '42' };
    const wrapper = await mountForm();

    expect(getPipeline).toHaveBeenCalledWith(1, 42);
    expect(selects(wrapper)).toEqual({ branch: 'feature/x', workflow: 'build' });
    expect(inputValues(wrapper)).toEqual(['deploy', 'ENV', 'staging', '', '']);
  });

  it('keeps the saved workflow when the run was on the default branch', async () => {
    route.query = { from: '42' };
    getPipeline.mockResolvedValue({ ...pastRun, branch: 'main', message: 'MANUAL: deploy @ main' });
    const wrapper = await mountForm();

    expect(selects(wrapper)).toEqual({ branch: 'main', workflow: 'build' });
  });

  it('falls back to all workflows when the saved one no longer exists', async () => {
    route.query = { from: '42' };
    getRepoWorkflows.mockResolvedValue([{ name: 'deploy' }]);
    const wrapper = await mountForm();

    expect(selects(wrapper)).toEqual({ branch: 'feature/x', workflow: '' });
  });

  it('shows a blank form and an error when the run cannot be loaded', async () => {
    route.query = { from: '42' };
    getPipeline.mockRejectedValue(new Error('not found'));
    const wrapper = await mountForm();

    expect(selects(wrapper)).toEqual({ branch: 'main', workflow: '' });
    expect(notify).toHaveBeenCalledWith(expect.objectContaining({ type: 'error' }));
  });

  it("keeps the default branch and warns when the run's branch no longer exists", async () => {
    route.query = { from: '42' };
    getPipeline.mockResolvedValue({ ...pastRun, branch: 'deleted', message: 'MANUAL: deploy @ deleted' });
    const wrapper = await mountForm();

    expect(selects(wrapper)).toEqual({ branch: 'main', workflow: '' });
    expect(inputValues(wrapper)).toEqual(['deploy', 'ENV', 'staging', '', '']);
    expect(notify).toHaveBeenCalledWith(expect.objectContaining({ type: 'warn' }));
  });

  it("does not carry the saved workflow to a branch picked before the run's branch loaded", async () => {
    route.query = { from: '42' };
    getRepoWorkflows.mockImplementation(async (_repoId, branch) =>
      branch === 'feature/x' ? new Promise(() => {}) : Promise.resolve([{ name: 'build' }]),
    );
    const wrapper = await mountForm();

    await wrapper.findAll('select')[0].setValue('main');
    await flushPromises();

    expect(selects(wrapper)).toEqual({ branch: 'main', workflow: '' });
  });

  it('does not carry the saved workflow to another branch after its own list failed to load', async () => {
    route.query = { from: '42' };
    getRepoWorkflows.mockImplementation(async (_repoId, branch) =>
      branch === 'feature/x' ? Promise.reject(new Error('invalid config')) : Promise.resolve([{ name: 'build' }]),
    );
    const wrapper = await mountForm();

    await wrapper.findAll('select')[0].setValue('main');
    await flushPromises();

    expect(selects(wrapper)).toEqual({ branch: 'main', workflow: '' });
  });

  it('ignores a ?from= that is not a run number', async () => {
    route.query = { from: 'abc' };
    const wrapper = await mountForm();

    expect(getPipeline).not.toHaveBeenCalled();
    expect(selects(wrapper)).toEqual({ branch: 'main', workflow: '' });
  });
});
