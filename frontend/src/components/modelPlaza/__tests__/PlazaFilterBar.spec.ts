import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import PlazaFilterBar from '../PlazaFilterBar.vue'

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string) => key
    })
  }
})

const groups = [
  { id: 1, name: 'Claude', description: 'Stable Claude group', platform: 'anthropic', rate: 0.8, rateMultiplier: 0.8, subscriptionType: 'standard' },
  { id: 2, name: 'GPT', description: 'Fast GPT group', platform: 'openai', rate: 1, rateMultiplier: 1, subscriptionType: 'subscription' }
]

const SelectStub = {
  props: ['modelValue', 'options', 'id'],
  emits: ['update:modelValue'],
  computed: {
    selectedOption() {
      return (this as any).options.find((option: any) => option.value === (this as any).modelValue) || null
    }
  },
  template: `
    <div>
      <select :id="id" :value="modelValue" @change="$emit('update:modelValue', $event.target.value)">
        <option v-for="option in options" :key="String(option.value)" :value="option.value" :disabled="option.disabled">{{ option.label }}</option>
      </select>
      <div v-for="option in options" :key="'slot-' + String(option.value)">
        <slot name="option" :option="option" :selected="option.value === modelValue" />
      </div>
      <slot name="selected" :option="selectedOption" />
    </div>
  `
}

function mountFilter(overrides: Record<string, unknown> = {}) {
  return mount(PlazaFilterBar, {
    props: {
      platforms: ['anthropic', 'openai'],
      groups,
      rates: [0.8, 1],
      platform: 'all',
      groupId: 'all',
      rate: 'all',
      search: '',
      resultGroups: 2,
      resultModels: 5,
      ...overrides
    },
    global: {
      stubs: {
        Select: SelectStub,
        GroupBadge: {
          props: ['name', 'platform'],
          template: '<span data-testid="selected-group-badge" :data-platform="platform">{{ name }}</span>'
        },
        GroupOptionItem: {
          props: ['name', 'platform', 'description'],
          template: '<div data-testid="group-option-item" :data-platform="platform"><span>{{ name }}</span><p>{{ description }}</p></div>'
        },
        PlatformIcon: true,
        Icon: true
      }
    }
  })
}

describe('PlazaFilterBar', () => {
  it('emits numeric group and rate values from shared Select controls', async () => {
    const wrapper = mountFilter()
    const selects = wrapper.findAll('select')

    await selects[0].setValue('2')
    await selects[1].setValue('0.8')

    expect(wrapper.emitted('update:groupId')?.[0]).toEqual([2])
    expect(wrapper.emitted('update:rate')?.[0]).toEqual([0.8])
  })

  it('renders group icons and descriptions through the API-key group option pattern', () => {
    const wrapper = mountFilter()
    const groupItems = wrapper.findAll('[data-testid="group-option-item"]')

    expect(groupItems).toHaveLength(2)
    expect(groupItems[0].attributes('data-platform')).toBe('anthropic')
    expect(groupItems[0].text()).toContain('Claude')
    expect(groupItems[0].text()).toContain('Stable Claude group')
    expect(groupItems[1].attributes('data-platform')).toBe('openai')
    expect(groupItems[1].text()).toContain('Fast GPT group')
  })

  it('keeps faceted platform availability and emits the selected platform', async () => {
    const wrapper = mountFilter({ rate: 0.8 })
    const platformButtons = wrapper.findAll('button').filter((button) =>
      ['anthropic', 'openai'].includes(button.text())
    )

    expect(platformButtons.find((button) => button.text() === 'openai')?.attributes('disabled')).toBeDefined()
    await platformButtons.find((button) => button.text() === 'anthropic')?.trigger('click')

    expect(wrapper.emitted('update:platform')?.[0]).toEqual(['anthropic'])
  })

  it('shows reset only for active filters and emits reset', async () => {
    const clean = mountFilter()
    expect(clean.text()).not.toContain('modelPlaza.filters.reset')

    const filtered = mountFilter({ search: 'claude' })
    const reset = filtered.findAll('button').find((button) =>
      button.text().includes('modelPlaza.filters.reset')
    )
    expect(reset).toBeDefined()
    await reset?.trigger('click')
    expect(filtered.emitted('reset')).toHaveLength(1)
  })
})
