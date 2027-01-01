import { flushPromises, shallowMount } from '@vue/test-utils';
import { expect, it, vi } from 'vitest';
import { createI18n } from 'vue-i18n';

import Crons from './Crons.vue';

vi.mock('~/router', () => ({ default: {} }));
vi.mock('~/compositions/useWPTitle', () => ({ useWPTitle: vi.fn() }));
vi.mock('~/compositions/useDate', () => ({ useDate: vi.fn() }));
vi.mock('~/compositions/useInjectProvide', () => ({ requiredInject: () => ({ value: { id: 1 } }) }));
vi.mock('~/compositions/useApiClient', () => ({
  default: () => ({ getCronList: async () => [{ id: 7, name: 'nightly', enabled: true }] }),
}));

it('discards cron edits on cancel', async () => {
  const wrapper = shallowMount(Crons, {
    global: {
      plugins: [createI18n({ legacy: false, locale: 'en', missingWarn: false, fallbackWarn: false })],
      renderStubDefaultSlot: true,
    },
  });
  await flushPromises();
  await wrapper.get('[icon="edit"]').trigger('click');
  await wrapper.getComponent({ name: 'TextField' }).setValue('weekly');
  await wrapper.getComponent({ name: 'Checkbox' }).setValue(false);
  await wrapper.get('[text="cancel"]').trigger('click');
  expect(wrapper.text()).toContain('nightly');
  expect(wrapper.text()).not.toContain('disabled');
  wrapper.unmount();
});
