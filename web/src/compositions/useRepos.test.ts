import { createPinia, setActivePinia } from 'pinia';
import { beforeEach, describe, expect, it } from 'vitest';
import { nextTick } from 'vue';

import type { Repo, User } from '~/lib/api/types';

import useRepos from './useRepos';

function loginAs(id: number) {
  window.WOODPECKER_USER = { id } as User;
}

describe('useRepos', () => {
  beforeEach(() => {
    setActivePinia(createPinia());
    localStorage.clear();
  });

  it('keeps the last access per user', async () => {
    const repo = { id: 5 } as Repo;

    loginAs(1);
    useRepos().updateLastAccess(repo.id);
    await nextTick();
    expect(useRepos().sortReposByLastAccess([repo])).toEqual([repo]);

    loginAs(2);
    expect(useRepos().sortReposByLastAccess([repo])).toEqual([]);
  });
});
