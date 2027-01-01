import { mount } from '@vue/test-utils';
import { describe, expect, it } from 'vitest';

import ComboboxField from './ComboboxField.vue';

const options = [
  { text: 'main', value: 'main', badge: 'default' },
  { text: 'release', value: 'release' },
  { text: 'feature/search', value: 'feature/search' },
];

describe('combobox field', () => {
  it('shows the selected value on the trigger without filtering the list', async () => {
    const wrapper = mount(ComboboxField, {
      props: {
        modelValue: 'main',
        options,
      },
      global: {
        stubs: { teleport: true },
        mocks: {
          $t: (key: string) => key,
        },
      },
    });

    expect(wrapper.get('button').text()).toContain('main');
    expect(wrapper.get('button').text()).toContain('default');
    expect(wrapper.find('ul').exists()).toBe(false);

    await wrapper.get('button').trigger('click');

    expect(wrapper.findAll('[role="option"]')).toHaveLength(3);
  });

  it('filters options from a separate search input', async () => {
    const wrapper = mount(ComboboxField, {
      props: {
        modelValue: 'main',
        options,
      },
      global: {
        stubs: { teleport: true },
        mocks: {
          $t: (key: string) => key,
        },
      },
    });

    await wrapper.get('button').trigger('click');
    await wrapper.get('input[type="text"]:not(.sr-only)').setValue('RELE');

    expect(wrapper.findAll('[role="option"]')).toHaveLength(1);
    expect(wrapper.get('[role="option"]').text()).toContain('release');
  });

  it('emits the selected value when an option is clicked', async () => {
    const wrapper = mount(ComboboxField, {
      props: {
        modelValue: '',
        options,
      },
      global: {
        stubs: { teleport: true },
        mocks: {
          $t: (key: string) => key,
        },
      },
    });

    await wrapper.get('button').trigger('click');
    await wrapper.get('[role="option"]').trigger('mousedown');

    expect(wrapper.emitted('update:modelValue')).toEqual([['main']]);
    expect(wrapper.find('ul').exists()).toBe(false);
  });

  describe('keyboard', () => {
    const versions = ['main', 'v1.10.0', 'v1.1'].map((value) => ({ text: value, value }));

    async function openList(modelValue: string) {
      const wrapper = mount(ComboboxField, {
        props: { modelValue, options: versions },
        global: { stubs: { teleport: true }, mocks: { $t: (key: string) => key } },
        attachTo: document.body,
      });
      await wrapper.get('button').trigger('click');
      return { wrapper, search: wrapper.get('input[role="combobox"]') };
    }

    it.each([
      { name: 'keeps the selected option without a search', query: '', keys: ['enter'], expected: 'v1.10.0' },
      { name: 'selects the first match', query: 'v1', keys: ['enter'], expected: 'v1.10.0' },
      { name: 'prefers an exact match', query: 'v1.1', keys: ['enter'], expected: 'v1.1' },
      { name: 'moves down', query: 'v1', keys: ['down', 'enter'], expected: 'v1.1' },
      { name: 'moves up', query: '', keys: ['up', 'enter'], expected: 'main' },
      { name: 'stops at the last option', query: '', keys: ['down', 'down', 'down', 'enter'], expected: 'v1.1' },
    ])('$name', async ({ query, keys, expected }) => {
      const { wrapper, search } = await openList('v1.10.0');

      if (query) {
        await search.setValue(query);
      }
      for (const key of keys) {
        await search.trigger(`keydown.${key}`);
      }

      expect(wrapper.emitted('update:modelValue')).toEqual([[expected]]);
      expect(wrapper.find('ul').exists()).toBe(false);
      expect(document.activeElement).toBe(wrapper.get('button').element);
      wrapper.unmount();
    });

    it('returns to the field without a change on Escape', async () => {
      const { wrapper, search } = await openList('main');

      await search.trigger('keydown.esc');

      expect(wrapper.emitted('update:modelValue')).toBeUndefined();
      expect(document.activeElement).toBe(wrapper.get('button').element);
      wrapper.unmount();
    });

    it('says when nothing matches', async () => {
      const { wrapper, search } = await openList('main');

      await search.setValue('v2');
      await search.trigger('keydown.enter');

      expect(wrapper.text()).toContain('no_results');
      expect(wrapper.emitted('update:modelValue')).toBeUndefined();
      wrapper.unmount();
    });
  });

  it('shows a badge for the selected option on the trigger', async () => {
    const wrapper = mount(ComboboxField, {
      props: {
        modelValue: 'main',
        options,
      },
      global: {
        stubs: { teleport: true },
        mocks: {
          $t: (key: string) => key,
        },
      },
    });

    expect(wrapper.get('button').text()).toContain('default');
  });

  it('renders the options outside of the field so that a surrounding panel does not clip them', async () => {
    const wrapper = mount(ComboboxField, {
      props: {
        modelValue: 'main',
        options,
      },
      global: {
        mocks: {
          $t: (key: string) => key,
        },
      },
      attachTo: document.body,
    });

    await wrapper.get('button').trigger('click');

    const listbox = document.body.querySelector('[role="listbox"]');
    expect(listbox?.querySelectorAll('[role="option"]')).toHaveLength(3);
    expect(wrapper.find('[role="listbox"]').exists()).toBe(false);

    wrapper.unmount();
  });
});
