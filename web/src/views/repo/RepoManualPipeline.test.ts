import { flushPromises, mount } from '@vue/test-utils';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { ref } from 'vue';
import { createI18n } from 'vue-i18n';

import en from '~/assets/locales/en.json';
import { ApiRequestError } from '~/lib/api/client';
import type { Repo, RepoPermissions } from '~/lib/api/types';

import RepoManualPipeline from './RepoManualPipeline.vue';

const repo = { id: 1, default_branch: 'main', full_name: 'org/repo' } as Repo;

const api = {
  getRepoBranches: vi.fn(async () => ['develop', 'main']),
  getRepoTags: vi.fn(async () => ['v1.1', 'v1.0']),
  getRepoWorkflows: vi.fn(async () => [{ name: 'build' }]),
  createPipeline: vi.fn(async () => ({ number: 7 })),
};

const notify = vi.fn();

vi.mock('~/compositions/useApiClient', () => ({ default: () => api }));
vi.mock('@kyvg/vue3-notification', () => ({ useNotification: () => ({ notify }) }));
vi.mock('vue-router', () => ({ useRouter: () => ({ push: vi.fn(), replace: vi.fn() }) }));

async function mountForm() {
  const wrapper = mount(RepoManualPipeline, {
    props: { open: true },
    global: {
      plugins: [createI18n({ legacy: false, locale: 'en', messages: { en } })],
      provide: { repo: ref(repo), 'repo-permissions': ref({ push: true } as RepoPermissions) },
      stubs: { teleport: true },
    },
  });
  await flushPromises();
  return {
    wrapper,
    selectSource: async (source: 'branch' | 'tag' | 'commit') => {
      await wrapper.get(`input[type="radio"][value="${source}"]`).trigger('click');
      await flushPromises();
    },
  };
}

describe('manual pipeline form', () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it('loads the tags once and only for the tag source', async () => {
    const { selectSource } = await mountForm();
    await selectSource('commit');
    expect(api.getRepoBranches).toHaveBeenCalledOnce();
    expect(api.getRepoTags).not.toHaveBeenCalled();

    await selectSource('tag');
    await selectSource('branch');
    await selectSource('tag');
    expect(api.getRepoTags).toHaveBeenCalledOnce();
  });

  it('starts a pipeline from the default branch', async () => {
    const { wrapper } = await mountForm();

    await wrapper.get('form').trigger('submit');

    expect(api.createPipeline).toHaveBeenCalledWith(1, { branch: 'main', message: '', variables: {}, workflow: '' });
  });

  it.each([
    // the global handler of the api client already shows the reason
    { name: 'is silent if the server answered', error: new ApiRequestError('Bad Request', 400), notifications: 0 },
    { name: 'notifies if there was no answer', error: new TypeError('Failed to fetch'), notifications: 1 },
  ])('$name', async ({ error, notifications }) => {
    vi.spyOn(console, 'error').mockImplementation(() => {});
    api.createPipeline.mockRejectedValueOnce(error);
    const { wrapper } = await mountForm();

    await wrapper.get('form').trigger('submit');
    await flushPromises();

    expect(notify).toHaveBeenCalledTimes(notifications);
    expect(wrapper.get('button[type="submit"]').attributes('disabled')).toBeUndefined();
  });

  it('starts a pipeline from a tag', async () => {
    const { wrapper, selectSource } = await mountForm();

    await selectSource('tag');
    await wrapper.get('button[aria-haspopup="listbox"]').trigger('click');
    await wrapper.get('[role="option"]').trigger('mousedown');
    await wrapper.get('form').trigger('submit');

    expect(api.createPipeline).toHaveBeenCalledWith(1, { tag: 'v1.1', message: '', variables: {}, workflow: '' });
  });
});
