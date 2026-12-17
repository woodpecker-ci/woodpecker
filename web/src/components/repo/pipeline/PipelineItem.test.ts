import { mount } from '@vue/test-utils';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { ref } from 'vue';
import { createI18n } from 'vue-i18n';

import en from '~/assets/locales/en.json';
import PipelineItem from '~/components/repo/pipeline/PipelineItem.vue';
import type { Pipeline, RepoPermissions } from '~/lib/api/types';
import { WebhookEvents } from '~/lib/api/types';

const push = vi.fn();
vi.mock('vue-router', () => ({
  useRouter: () => ({ push }),
}));

const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } });

function makePipeline(event: WebhookEvents): Pipeline {
  const fields: Partial<Pipeline> = {
    id: 1,
    number: 42,
    event,
    status: 'success',
    branch: 'main',
    commit: 'abcdef1234567890',
    ref: 'refs/pull/7/head',
    message: 'MANUAL PIPELINE @ main',
    created: 0,
    started: 0,
    finished: 0,
  };
  return fields as Pipeline;
}

function mountItem(event: WebhookEvents, permissions: Partial<RepoPermissions> = { push: true }) {
  return mount(PipelineItem, {
    props: { pipeline: makePipeline(event) },
    global: {
      plugins: [i18n],
      provide: { 'repo-permissions': ref(permissions as RepoPermissions) },
      stubs: { 'router-link': true, RouterLink: true },
    },
  });
}

function runAgainButton(wrapper: ReturnType<typeof mountItem>) {
  return wrapper.find('button[title="Run again"]');
}

describe('pipelineItem', () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it('offers to run a manual run again', () => {
    expect(runAgainButton(mountItem(WebhookEvents.Manual)).exists()).toBe(true);
  });

  it('does not offer to run a pull request run again', () => {
    expect(runAgainButton(mountItem(WebhookEvents.PullRequest)).exists()).toBe(false);
  });

  it('does not offer to run again without push permission', () => {
    expect(runAgainButton(mountItem(WebhookEvents.Manual, { push: false })).exists()).toBe(false);
  });

  it('keeps the same columns for runs that cannot be run again, so the list lines up', () => {
    const manualCard = mountItem(WebhookEvents.Manual).element as HTMLElement;
    const pullRequestCard = mountItem(WebhookEvents.PullRequest).element as HTMLElement;

    expect(pullRequestCard.children).toHaveLength(manualCard.children.length);
  });

  it('opens the manual form for this run without opening the run itself', async () => {
    const wrapper = mountItem(WebhookEvents.Manual);
    const cardClick = vi.fn();
    (wrapper.element as HTMLElement).addEventListener('click', cardClick);

    await runAgainButton(wrapper).trigger('click');

    expect(push).toHaveBeenCalledWith({ name: 'repo-manual', query: { from: 42 } });
    expect(cardClick).not.toHaveBeenCalled();
  });
});
