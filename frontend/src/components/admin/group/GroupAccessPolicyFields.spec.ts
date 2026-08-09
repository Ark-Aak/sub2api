import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'

import GroupAccessPolicyFields from './GroupAccessPolicyFields.vue'
import type { AdminGroup } from '@/types'

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return {
    ...actual,
    useI18n: () => ({ t: (key: string) => key }),
  }
})

const SelectStub = {
  name: 'Select',
  props: ['modelValue', 'options'],
  template: '<div data-test="select" />',
}

const ToggleStub = {
  name: 'Toggle',
  props: ['modelValue'],
  emits: ['update:modelValue'],
  template: '<button type="button" @click="$emit(\'update:modelValue\', !modelValue)">toggle</button>',
}

function group(overrides: Partial<AdminGroup>): AdminGroup {
  return {
    id: 1,
    name: 'Group',
    description: null,
    platform: 'openai',
    rate_multiplier: 1,
    is_exclusive: false,
    is_default: false,
    status: 'active',
    session_isolation_enabled: false,
    unavailable_fallback_group_id: null,
    allowed_client_protocols: [],
    subscription_type: 'standard',
    ...overrides,
  } as AdminGroup
}

function mountFields(groups: AdminGroup[]) {
  return mount(GroupAccessPolicyFields, {
    props: {
      platform: 'openai',
      status: 'active',
      groups,
      currentGroupId: 1,
      isDefault: false,
      sessionIsolationEnabled: false,
      unavailableFallbackGroupId: 2,
      allowedClientProtocols: ['openai_responses'],
    },
    global: {
      stubs: {
        Select: SelectStub,
        Toggle: ToggleStub,
        GroupBadge: true,
        GroupOptionItem: true,
      },
    },
  })
}

describe('GroupAccessPolicyFields', () => {
  it('only offers active standard fallback groups on the same platform', () => {
    const wrapper = mountFields([
      group({ id: 1, name: 'Current' }),
      group({ id: 2, name: 'Eligible' }),
      group({ id: 3, name: 'Inactive', status: 'inactive' }),
      group({ id: 4, name: 'Other platform', platform: 'gemini' }),
      group({ id: 5, name: 'Legacy subscription', subscription_type: 'subscription' }),
    ])

    const options = wrapper.findComponent({ name: 'Select' }).props('options') as Array<{ value: number }>
    expect(options.map(option => option.value)).toEqual([2])
  })

  it('emits canonical protocol changes', async () => {
    const wrapper = mountFields([])
    const checkboxes = wrapper.findAll('input[type="checkbox"]')
    expect(checkboxes).toHaveLength(3)
    await checkboxes[2].setValue(true)

    expect(wrapper.emitted('update:allowedClientProtocols')?.at(-1)?.[0]).toEqual([
      'openai_responses',
      'openai_chat_completions',
    ])
  })

  it('resets create-form protocols and fallback when the platform changes', async () => {
    const wrapper = mount(GroupAccessPolicyFields, {
      props: {
        platform: 'openai',
        status: 'active',
        groups: [],
        currentGroupId: null,
        isDefault: false,
        sessionIsolationEnabled: false,
        unavailableFallbackGroupId: 9,
        allowedClientProtocols: ['openai_responses'],
      },
      global: {
        stubs: {
          Select: SelectStub,
          Toggle: ToggleStub,
          GroupBadge: true,
          GroupOptionItem: true,
        },
      },
    })

    await wrapper.setProps({ platform: 'gemini' })
    await nextTick()
    expect(wrapper.emitted('update:allowedClientProtocols')?.at(-1)?.[0]).toEqual([
      'anthropic_messages',
      'openai_responses',
      'openai_chat_completions',
      'gemini_generate_content',
    ])
    expect(wrapper.emitted('update:unavailableFallbackGroupId')?.at(-1)?.[0]).toBeNull()
  })
})
