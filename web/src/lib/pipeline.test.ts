import { describe, expect, it } from 'vitest';

import type { Pipeline } from '~/lib/api/types';
import { WebhookEvents } from '~/lib/api/types';

import { canRunAgain, manualPipelineOptionsFrom } from './pipeline';

function makePipeline(overrides: Partial<Pipeline>): Pipeline {
  return {
    number: 42,
    event: WebhookEvents.Manual,
    branch: 'main',
    message: '',
    ...overrides,
  } as Pipeline;
}

describe('canRunAgain', () => {
  it.each([WebhookEvents.Manual, WebhookEvents.Push, WebhookEvents.Cron])('allows %s runs', (event) => {
    expect(canRunAgain(makePipeline({ event }))).toBe(true);
  });

  it.each([
    WebhookEvents.PullRequest,
    WebhookEvents.PullRequestClosed,
    WebhookEvents.PullRequestMetadata,
    WebhookEvents.Tag,
    WebhookEvents.Release,
    WebhookEvents.Deploy,
  ])('rejects %s runs, which the manual form cannot reproduce', (event) => {
    expect(canRunAgain(makePipeline({ event }))).toBe(false);
  });
});

describe('manualPipelineOptionsFrom', () => {
  it('copies every form field from a manual run', () => {
    const pipeline = makePipeline({
      message: 'MANUAL: deploy @ main',
      variables: { A: '1' },
      selected_workflow: 'build',
    });

    expect(manualPipelineOptionsFrom(pipeline)).toEqual({
      message: 'deploy',
      branch: 'main',
      variables: { A: '1' },
      workflow: 'build',
    });
  });

  it('leaves the message empty when the manual run had none', () => {
    const pipeline = makePipeline({ message: 'MANUAL PIPELINE @ main' });

    expect(manualPipelineOptionsFrom(pipeline).message).toBe('');
  });

  it('keeps @ signs that belong to the message', () => {
    const pipeline = makePipeline({ message: 'MANUAL: a @ b @ main' });

    expect(manualPipelineOptionsFrom(pipeline).message).toBe('a @ b');
  });

  it('leaves the message empty when it does not have the manual run shape', () => {
    const pipeline = makePipeline({ message: 'something else entirely' });

    expect(manualPipelineOptionsFrom(pipeline).message).toBe('');
  });

  it('copies only the branch from a push run', () => {
    const pipeline = makePipeline({
      event: WebhookEvents.Push,
      branch: 'feature/x',
      message: 'fix: a commit message',
    });

    expect(manualPipelineOptionsFrom(pipeline)).toEqual({
      message: '',
      branch: 'feature/x',
      variables: {},
      workflow: '',
    });
  });
});
