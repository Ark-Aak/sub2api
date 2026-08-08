import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'

const api = vi.hoisted(() => ({
  listKeys: vi.fn(),
  createKey: vi.fn(),
  listGroups: vi.fn(),
  generatePrompt: vi.fn(),
}))

vi.mock('@/api/keys', () => ({
  keysAPI: { list: api.listKeys, create: api.createKey },
}))
vi.mock('@/api/groups', () => ({
  userGroupsAPI: { getAvailable: api.listGroups },
}))
vi.mock('@/api/grokPromptAssistant', () => ({
  generateNovelAIPrompt: api.generatePrompt,
}))
vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return { ...actual, useI18n: () => ({ t: (key: string) => key }) }
})

import GrokPromptAssistantDialog from '../GrokPromptAssistantDialog.vue'

const promptBriefStorageKey = 'sub2api:online-images:grok-prompt-assistant-brief'
const grokGroup = {
  id: 12,
  name: 'Grok',
  platform: 'grok',
  status: 'active',
}
const existingKey = {
  id: 91,
  user_id: 7,
  key: 'sk-existing-grok-key',
  name: 'My Grok Key',
  group_id: 12,
  group: grokGroup,
  status: 'active',
}

const SelectStub = {
  props: ['modelValue', 'options', 'id', 'disabled'],
  emits: ['update:modelValue'],
  template: `
    <select :id="id" :value="modelValue" :disabled="disabled" @change="$emit('update:modelValue', Number($event.target.value))">
      <option v-for="option in options" :key="String(option.value)" :value="option.value">{{ option.label }}</option>
    </select>
  `,
}

function mountDialog(sourceImage: { dataURL: string; mode: 'image-to-image' | 'inpaint' } | null = null) {
  return mount(GrokPromptAssistantDialog, {
    props: {
      show: true,
      sourceImage,
      references: [{
        id: 'ref-1',
        name: 'reference.png',
        dataURL: 'data:image/png;base64,QUJD',
        width: 832,
        height: 1216,
        description: 'character&style',
        strength: 0.9,
        fidelity: 0.75,
        informationExtracted: 1,
      }],
    },
    global: {
      stubs: {
        BaseDialog: {
          props: ['show', 'title'],
          emits: ['close'],
          template: '<div v-if="show"><slot /><footer><slot name="footer" /></footer></div>',
        },
        Select: SelectStub,
        TextArea: {
          props: ['modelValue', 'id', 'disabled'],
          emits: ['update:modelValue'],
          template: '<textarea :id="id" :value="modelValue" :disabled="disabled" @input="$emit(\'update:modelValue\', $event.target.value)" />',
        },
        LoadingSpinner: true,
        Icon: true,
      },
    },
  })
}

beforeEach(() => {
  vi.clearAllMocks()
  localStorage.removeItem(promptBriefStorageKey)
  api.listKeys.mockResolvedValue({ items: [existingKey], total: 1, page: 1, page_size: 100, pages: 1 })
  api.listGroups.mockResolvedValue([grokGroup])
  api.generatePrompt.mockResolvedValue({
    positivePrompt: '2 characters, city',
    negativePrompt: 'blurry',
    characterCount: 2,
    characters: [
      { gender: 'girl', prompt: 'silver hair', negativePrompt: 'short hair' },
      { gender: 'boy', prompt: 'black coat', negativePrompt: 'hat' },
    ],
  })
  api.createKey.mockResolvedValue({ ...existingKey, id: 92, key: 'sk-created-grok-key', group: undefined })
})

describe('GrokPromptAssistantDialog', () => {
  it('uses a selected existing Grok key and uploads Precise Reference images', async () => {
    const wrapper = mountDialog()
    await flushPromises()

    expect(wrapper.get('[data-testid="grok-reference-upload-notice"]').text()).toContain('onlineImage.grokAssistant.referenceUploadNotice')
    expect(wrapper.get('#grok-prompt-api-key').element).toHaveProperty('value', '91')
    await wrapper.get('#grok-prompt-brief').setValue('an adult woman in a city')
    await wrapper.get('[data-testid="generate-grok-prompt"]').trigger('click')
    await flushPromises()

    expect(api.generatePrompt).toHaveBeenCalledWith(expect.objectContaining({
      apiKey: 'sk-existing-grok-key',
      brief: 'an adult woman in a city',
      references: [{
        dataURL: 'data:image/png;base64,QUJD',
        description: 'character&style',
        strength: 0.9,
        fidelity: 0.75,
      }],
      signal: expect.any(AbortSignal),
    }))
    expect(wrapper.emitted('apply')?.[0]).toEqual([expect.objectContaining({
      positivePrompt: '2 characters, city',
      characterCount: 2,
      characters: expect.any(Array),
    })])
    expect(wrapper.emitted('close')).toHaveLength(1)
  })

  it('restores only the assistant draft instead of copying the positive prompt', async () => {
    localStorage.setItem(promptBriefStorageKey, 'cached natural-language request')
    const wrapper = mountDialog()
    await flushPromises()

    const input = wrapper.get('#grok-prompt-brief')
    expect(input.element).toHaveProperty('value', 'cached natural-language request')
    await input.setValue('new independent request')
    expect(localStorage.getItem(promptBriefStorageKey)).toBe('new independent request')

    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true })
    expect(wrapper.get('#grok-prompt-brief').element).toHaveProperty('value', 'new independent request')

    wrapper.unmount()
    const remounted = mountDialog()
    await flushPromises()
    expect(remounted.get('#grok-prompt-brief').element).toHaveProperty('value', 'new independent request')
  })

  it('discloses and forwards the unmasked inpaint source image', async () => {
    const sourceImage = {
      dataURL: 'data:image/webp;base64,U09VUkNF',
      mode: 'inpaint' as const,
    }
    const wrapper = mountDialog(sourceImage)
    await flushPromises()
    await wrapper.get('#grok-prompt-brief').setValue('repair the painted area')

    const notice = wrapper.get('[data-testid="grok-source-upload-notice"]')
    expect(notice.text()).toContain('onlineImage.grokAssistant.inpaintSourceUploadNotice')
    expect(notice.classes()).toContain('border')
    expect(notice.classes()).not.toContain('border-y')

    await wrapper.get('[data-testid="generate-grok-prompt"]').trigger('click')
    await flushPromises()

    expect(api.generatePrompt).toHaveBeenCalledWith(expect.objectContaining({ sourceImage }))
    expect(api.generatePrompt.mock.calls[0]?.[0]).not.toHaveProperty('maskDataURL')
  })

  it('creates a site API key from the selected Grok group when none exists', async () => {
    api.listKeys.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 100, pages: 1 })
    const wrapper = mountDialog()
    await flushPromises()
    await wrapper.get('#grok-prompt-brief').setValue('a cinematic portrait')

    expect(wrapper.get('[data-testid="credential-create"]').attributes('aria-checked')).toBe('true')
    expect(wrapper.get('#grok-prompt-group').element).toHaveProperty('value', '12')
    await wrapper.get('[data-testid="generate-grok-prompt"]').trigger('click')
    await flushPromises()

    expect(api.createKey).toHaveBeenCalledWith('onlineImage.grokAssistant.autoKeyName', 12)
    expect(api.generatePrompt).toHaveBeenCalledWith(expect.objectContaining({ apiKey: 'sk-created-grok-key' }))
    expect(wrapper.emitted('apply')?.[0]).toEqual([expect.objectContaining({ characterCount: 2 })])
  })
})
