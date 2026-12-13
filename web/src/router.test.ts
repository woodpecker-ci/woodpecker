import { beforeEach, describe, expect, it, vi } from 'vitest';

import useUserConfig from '~/compositions/useUserConfig';

import router from './router';

const auth = vi.hoisted(() => ({ isAuthenticated: false }));

vi.mock('~/compositions/useAuthentication', () => ({
  default: () => auth,
}));

beforeEach(async () => {
  auth.isAuthenticated = false;
  useUserConfig().setUserConfig('redirectUrl', '');
  await router.replace('/login');
});

describe('router', () => {
  it('opens the saved redirect url after the login', async () => {
    useUserConfig().setUserConfig('redirectUrl', '/repos/1/pipeline/2');
    auth.isAuthenticated = true;

    // the server sends users to the root path after the login
    await router.push('/');

    expect(router.currentRoute.value.fullPath).toBe('/repos/1/pipeline/2');
    expect(useUserConfig().userConfig.value.redirectUrl).toBe('');
  });

  it('keeps the redirect url while the login page is open', async () => {
    useUserConfig().setUserConfig('redirectUrl', '/repos/1/pipeline/2');

    await router.push('/login?url=/repos/1/pipeline/2');

    expect(router.currentRoute.value.name).toBe('login');
    expect(useUserConfig().userConfig.value.redirectUrl).toBe('/repos/1/pipeline/2');
  });

  it('saves the requested page of a route that requires a login', async () => {
    await router.push('/repos/add');

    expect(router.currentRoute.value.name).toBe('login');
    expect(useUserConfig().userConfig.value.redirectUrl).toBe('/repos/add');
  });
});
