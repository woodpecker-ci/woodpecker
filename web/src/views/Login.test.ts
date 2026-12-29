import { enableAutoUnmount, flushPromises, shallowMount } from '@vue/test-utils';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { reactive } from 'vue';
import { createI18n } from 'vue-i18n';

import useUserConfig from '~/compositions/useUserConfig';

import Login from './Login.vue';

const route = reactive<{ query: Record<string, string> }>({ query: {} });

vi.mock('vue-router', () => ({
  useRoute: () => route,
}));

vi.mock('~/compositions/useApiClient', () => ({
  default: () => ({
    getForges: vi.fn().mockResolvedValue([]),
  }),
}));

const i18n = createI18n({
  legacy: false,
  locale: 'en',
  missingWarn: false,
  fallbackWarn: false,
  messages: { en: {} },
});

enableAutoUnmount(afterEach);

beforeEach(() => {
  route.query = {};
  useUserConfig().setUserConfig('redirectUrl', '');
});

async function mountLogin(query: Record<string, string>) {
  route.query = query;
  shallowMount(Login, { global: { plugins: [i18n] } });
  await flushPromises();
  return useUserConfig().userConfig.value.redirectUrl;
}

describe('login', () => {
  it('saves the url query as the post-login redirect', async () => {
    expect(await mountLogin({ url: '/repos/1/pipeline/2' })).toBe('/repos/1/pipeline/2');
  });

  it('keeps the existing redirect without a url query', async () => {
    useUserConfig().setUserConfig('redirectUrl', '/repos/3');
    expect(await mountLogin({})).toBe('/repos/3');
  });

  it.each(['https://evil.example/x', '//evil.example/x', '/\\evil.example/x', 'repos/1'])(
    'ignores non app-relative url %s',
    async (url) => {
      expect(await mountLogin({ url })).toBe('');
    },
  );
});
