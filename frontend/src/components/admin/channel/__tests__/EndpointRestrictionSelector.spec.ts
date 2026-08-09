import { mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'
import EndpointRestrictionSelector from '../EndpointRestrictionSelector.vue'

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, unknown>) => params?.count == null
        ? key
        : `${key}:${params.count}`,
    }),
  }
})

function mountSelector(modelValue: Array<'openai_responses' | 'openai_images_generations'> = []) {
  return mount(EndpointRestrictionSelector, {
    props: { modelValue },
    global: {
      stubs: {
        Icon: { template: '<i />' },
      },
    },
  })
}

describe('EndpointRestrictionSelector', () => {
  it('treats an empty selection as unrestricted', () => {
    const wrapper = mountSelector()
    expect(wrapper.text()).toContain('admin.channels.form.endpointRestrictions.allEndpoints')
    expect(wrapper.find('[data-testid="endpoint-restriction-options"]').exists()).toBe(false)
  })

  it('emits selected endpoints in canonical order', async () => {
    const wrapper = mountSelector(['openai_images_generations'])
    await wrapper.get('[data-testid="endpoint-restriction-trigger"]').trigger('click')
    await wrapper.get('[data-testid="endpoint-option-openai_responses"]').setValue(true)

    expect(wrapper.emitted('update:modelValue')).toEqual([
      [['openai_responses', 'openai_images_generations']],
    ])
  })

  it('can clear a restriction back to all endpoints', async () => {
    const wrapper = mountSelector(['openai_responses'])
    await wrapper.get('[data-testid="endpoint-restriction-trigger"]').trigger('click')
    await wrapper.get('[data-testid="endpoint-restriction-clear"]').trigger('click')

    expect(wrapper.emitted('update:modelValue')).toEqual([[[]]])
  })
})
