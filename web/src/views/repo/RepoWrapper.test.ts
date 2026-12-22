import { flushPromises, mount } from '@vue/test-utils';
import { createPinia, setActivePinia } from 'pinia';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { nextTick } from 'vue';
import { createI18n } from 'vue-i18n';

import en from '~/assets/locales/en.json';
import type { Repo, RepoPermissions, User } from '~/lib/api/types';
import { useRepoStore } from '~/store/repos';

import RepoWrapper from './RepoWrapper.vue';

const permSyncInterval = 3600;
const now = new Date('2026-01-01T12:00:00Z');
const nowSeconds = now.getTime() / 1000;

const repo = { id: 1, forge_id: 1, org_id: 1, owner: 'org', name: 'repo', forge_url: '' } as Repo;
const user = { id: 1, forge_id: 1, admin: false } as User;

const getRepoPermissions = vi.fn<(repoId: number) => Promise<RepoPermissions>>();

vi.mock('~/compositions/useApiClient', () => ({
  default: () => ({
    getRepoPermissions,
    getRepo: vi.fn(async () => repo),
    getPipelineList: vi.fn(async () => []),
    getForge: vi.fn(async () => ({ id: 1, type: 'github', url: '' })),
  }),
}));

vi.mock('~/compositions/useConfig', () => ({
  default: () => ({ user, rootPath: '', permSyncInterval }),
}));

vi.mock('~/compositions/useNotifications', () => ({
  default: () => ({ notify: vi.fn(), notifyError: vi.fn() }),
}));

vi.mock('vue-router', () => ({
  useRoute: () => ({ meta: { repoHeader: true }, name: 'repo', fullPath: '/repos/1' }),
  useRouter: () => ({ replace: vi.fn() }),
}));

const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } });

const warning = i18n.global.t('repo.perm_sync_failed');

const global = {
  plugins: [i18n],
  stubs: {
    Scaffold: { template: '<div><slot /></div>' },
    Tab: true,
    Button: true,
    IconButton: true,
    RouterView: true,
    RouterLink: true,
  },
};

async function mountRepoWrapper(synced: number) {
  getRepoPermissions.mockResolvedValue({ pull: true, push: false, admin: false, synced });
  const wrapper = mount(RepoWrapper, { props: { repoId: '1' }, global });
  await flushPromises();
  return wrapper;
}

describe('repoWrapper perm sync warning', () => {
  beforeEach(() => {
    setActivePinia(createPinia());
    vi.useFakeTimers({ toFake: ['Date'] });
    vi.setSystemTime(now);
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it('warns when the server returns permissions older than the sync interval', async () => {
    const wrapper = await mountRepoWrapper(nowSeconds - permSyncInterval - 60);

    expect(wrapper.text()).toContain(warning);
  });

  it('does not warn when the page stays open past the sync interval', async () => {
    const wrapper = await mountRepoWrapper(nowSeconds - permSyncInterval / 2);
    expect(wrapper.text()).not.toContain(warning);

    // a pipeline event updates the repo long after the permissions were loaded
    vi.setSystemTime(now.getTime() + permSyncInterval * 1000);
    useRepoStore().setRepo({ ...repo });
    await nextTick();

    expect(wrapper.text()).not.toContain(warning);
  });
});
