import { flushPromises, mount } from '@vue/test-utils';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { createI18n } from 'vue-i18n';

import en from '~/assets/locales/en.json';

import Auth from './Auth.vue';

vi.mock('~/compositions/useApiClient', () => ({
  default: () => ({
    getToken: vi.fn().mockResolvedValue('the-token'),
  }),
}));

const query: Record<string, string> = {};
vi.mock('vue-router', () => ({
  useRoute: () => ({ query }),
}));

const i18n = createI18n({
  legacy: false,
  locale: 'en',
  messages: { en },
});

async function signIn(
  routeQuery: Record<string, string>,
  fetch = vi.fn().mockResolvedValue({ json: async () => ({ ok: 'true' }) }),
) {
  Object.keys(query).forEach((key) => delete query[key]);
  Object.assign(query, routeQuery);

  vi.stubGlobal('fetch', fetch);

  const wrapper = mount(Auth, {
    global: { plugins: [i18n], config: { errorHandler: () => {} } },
  });
  const loginButton = wrapper.findAll('button').find((button) => button.text() === 'Sign in to CLI');
  expect(loginButton).toBeDefined();
  await loginButton!.trigger('click');
  await flushPromises();
  return { fetch, wrapper };
}

describe('cli auth', () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it('sends the token to the ip and port of the CLI', async () => {
    const { fetch } = await signIn({ ip: '127.0.0.1', port: '12345' });
    expect(fetch).toHaveBeenCalledWith('http://127.0.0.1:12345/token', expect.anything());
  });

  it('sends the token to an IPv6 loopback address', async () => {
    const { fetch } = await signIn({ ip: '::1', port: '12345' });
    expect(fetch).toHaveBeenCalledWith('http://[::1]:12345/token', expect.anything());
  });

  it('sends the token to localhost for older CLIs without ip', async () => {
    const { fetch } = await signIn({ port: '12345' });
    expect(fetch).toHaveBeenCalledWith('http://localhost:12345/token', expect.anything());
  });

  it('does not send the token to an address that is not loopback', async () => {
    const { fetch } = await signIn({ ip: 'example.com', port: '12345' });
    expect(fetch).not.toHaveBeenCalled();
  });

  it('does not send the token if the port is not a number', async () => {
    const { fetch } = await signIn({ port: '80@example.com' });
    expect(fetch).not.toHaveBeenCalled();
  });

  it('shows the failed state if the CLI cannot be reached', async () => {
    vi.stubGlobal('alert', vi.fn());
    const { wrapper } = await signIn(
      { ip: '127.0.0.1', port: '12345' },
      vi.fn().mockRejectedValue(new TypeError('Load failed')),
    );
    expect(wrapper.text()).toContain('Sign-in to CLI failed');
  });
});
