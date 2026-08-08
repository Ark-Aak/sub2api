import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'

const api = vi.hoisted(() => ({
  listModels: vi.fn(),
  estimate: vi.fn(),
  generate: vi.fn(),
  getTask: vi.fn(),
}))

const historyStore = vi.hoisted(() => ({
  records: [] as any[],
  save: vi.fn(async (record: any) => { historyStore.records.unshift(record) }),
  list: vi.fn(async () => [...historyStore.records]),
  delete: vi.fn(async (id: string) => { historyStore.records = historyStore.records.filter(record => record.id !== id) }),
  clear: vi.fn(async () => { historyStore.records = [] }),
}))

const imageInputs = vi.hoisted(() => ({
  readBlob: vi.fn(),
}))

vi.mock('@/api/onlineImages', () => ({ onlineImagesAPI: api }))
vi.mock('@/utils/onlineImageHistory', () => ({
  saveOnlineImageHistory: historyStore.save,
  listOnlineImageHistory: historyStore.list,
  deleteOnlineImageHistory: historyStore.delete,
  clearOnlineImageHistory: historyStore.clear,
}))
vi.mock('@/utils/novelAIImageInputs', async () => {
  const actual = await vi.importActual<typeof import('@/utils/novelAIImageInputs')>('@/utils/novelAIImageInputs')
  return { ...actual, readNovelAIImageBlob: imageInputs.readBlob }
})
vi.mock('file-saver', () => ({ saveAs: vi.fn() }))
vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return { ...actual, useI18n: () => ({ t: (key: string) => key }) }
})

import OnlineImagesView from '../OnlineImagesView.vue'
import GrokPromptAssistantDialog from '@/components/online-image/GrokPromptAssistantDialog.vue'
import NovelAIImageModePanel from '@/components/online-image/NovelAIImageModePanel.vue'
import NovelAIReferenceStrip from '@/components/online-image/NovelAIReferenceStrip.vue'

const models = [
  { model: 'gpt-image-2', platform: 'openai', group_id: 11, group_name: 'GPT-Plus' },
  { model: 'grok-imagine', platform: 'grok', group_id: 12, group_name: 'Grok' },
  { model: 'nai-diffusion-4-5-full', platform: 'novelai', group_id: 13, group_name: 'NovelAI' },
]

const SelectStub = {
  props: ['modelValue', 'options', 'id', 'disabled'],
  emits: ['update:modelValue', 'change'],
  computed: {
    selectedOption() {
      return this.options.find((option: any) => option.value === this.modelValue) || null
    },
  },
  template: `
    <div>
      <select
        :id="id"
        :value="modelValue"
        :disabled="disabled"
        @change="$emit('update:modelValue', $event.target.value); $emit('change', $event.target.value)"
      >
        <option v-for="option in options" :key="String(option.value)" :value="option.value">{{ option.label }}</option>
      </select>
      <div data-testid="select-selected-slot"><slot name="selected" :option="selectedOption" /></div>
      <div v-for="option in options" :key="'slot-' + String(option.value)">
        <slot name="option" :option="option" :selected="option.value === modelValue" />
      </div>
    </div>
  `,
}

const InputStub = {
  props: ['modelValue', 'id', 'type', 'disabled'],
  emits: ['update:modelValue'],
  template: '<input :id="id" :type="type || \'text\'" :value="modelValue" :disabled="disabled" @input="$emit(\'update:modelValue\', $event.target.value)" />',
}

const TextAreaStub = {
  props: ['modelValue', 'id', 'disabled'],
  emits: ['update:modelValue'],
  template: '<textarea :id="id" :value="modelValue" :disabled="disabled" @input="$emit(\'update:modelValue\', $event.target.value)"></textarea>',
}

function mountView() {
  return mount(OnlineImagesView, {
    global: {
      stubs: {
        AppLayout: { template: '<div><slot /></div>' },
        Icon: true,
        LoadingSpinner: true,
        PlatformIcon: {
          props: ['platform'],
          template: '<span :data-platform-icon="platform"></span>',
        },
        Select: SelectStub,
        Input: InputStub,
        TextArea: TextAreaStub,
        NovelAIInpaintEditorDialog: {
          name: 'NovelAIInpaintEditorDialog',
          props: ['show', 'source', 'maskDataUrl'],
          template: '<div data-testid="inpaint-editor-stub" :data-show="String(show)"></div>',
        },
        Toggle: {
          props: ['modelValue'],
          emits: ['update:modelValue'],
          template: '<button type="button" @click="$emit(\'update:modelValue\', !modelValue)"></button>',
        },
      },
    },
  })
}

function displayedHistoryRecord() {
  return {
    id: 'history-current',
    taskId: 'imgtask_history',
    createdAt: 1722800000000,
    model: 'gpt-image-2',
    platform: 'openai',
    groupName: 'GPT-Plus',
    prompt: 'current image',
    width: 1024,
    height: 1024,
    mimeType: 'image/png',
    extension: 'png',
    estimatedCost: 0.01,
    revisedPrompt: '',
    generationMode: 'text-to-image' as const,
    referenceCount: 0,
    blob: new Blob(['history-image'], { type: 'image/png' }),
  }
}

beforeEach(() => {
  vi.clearAllMocks()
  historyStore.records = []
  Object.defineProperty(URL, 'createObjectURL', { configurable: true, value: vi.fn(() => 'blob:test') })
  Object.defineProperty(URL, 'revokeObjectURL', { configurable: true, value: vi.fn() })
  api.listModels.mockResolvedValue(models)
  api.estimate.mockResolvedValue({ estimated_cost: 0.0123, currency: 'USD', billing_mode: 'image', conservative: false })
  api.generate.mockResolvedValue({ task_id: 'imgtask_test', status: 'processing' })
  api.getTask.mockResolvedValue({ task_id: 'imgtask_test', status: 'completed', result: { data: [{ b64_json: 'aW1hZ2U=' }] } })
  imageInputs.readBlob.mockResolvedValue({
    id: 'history-source',
    name: '2024-08-04T19-33-20-000Z-1-gpt-image-2.png',
    dataURL: 'data:image/png;base64,aGlzdG9yeQ==',
    width: 1024,
    height: 1024,
  })
})

describe('OnlineImagesView', () => {
  it('uses the form card as the page header and keeps only basic NovelAI controls visible', async () => {
    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('#online-image-model').setValue('13::nai-diffusion-4-5-full')

    expect(wrapper.find('header').exists()).toBe(false)
    expect(wrapper.get('[data-testid="online-image-form"] [data-testid="refresh-models"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="prompt-fields"] #online-image-prompt').exists()).toBe(true)
    expect(wrapper.get('[data-testid="prompt-fields"] #online-image-negative-prompt').exists()).toBe(true)

    const basic = wrapper.get('[data-testid="novelai-basic-options"]')
    expect(basic.get('[data-testid="dimension-portrait"]').exists()).toBe(true)
    expect(basic.get('[data-testid="dimension-landscape"]').exists()).toBe(true)
    expect(basic.get('[data-testid="dimension-square"]').exists()).toBe(true)
    expect(basic.find('#novelai-width').exists()).toBe(false)
    await basic.get('[data-testid="dimension-custom"]').trigger('click')
    expect(basic.get('#novelai-width').exists()).toBe(true)
    expect(basic.get('#novelai-height').exists()).toBe(true)
    expect(basic.get('#novelai-steps').attributes('type')).toBe('range')
    expect(basic.find('#novelai-sampler').exists()).toBe(false)
    expect(wrapper.get('[data-testid="advanced-options"] #novelai-sampler').exists()).toBe(true)
    expect(wrapper.get('[data-testid="advanced-options"] #online-image-count').exists()).toBe(true)

    const references = wrapper.get('[data-testid="novelai-references"]')
    const characters = wrapper.get('[data-testid="novelai-characters"]')
    expect(references.get('[data-testid="reference-settings-hint"]').text()).toBe('onlineImage.novelai.references.settingsHint')
    expect(wrapper.get('[data-testid="advanced-options"]').find('[data-testid="novelai-characters"]').exists()).toBe(false)
    expect(references.element.compareDocumentPosition(characters.element) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })

  it('opens the Grok assistant only for NovelAI and applies both generated prompts', async () => {
    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('#online-image-model').setValue('13::nai-diffusion-4-5-full')

    expect(wrapper.get('[data-testid="open-grok-prompt-assistant"]').exists()).toBe(true)
    wrapper.getComponent(GrokPromptAssistantDialog).vm.$emit('apply', {
      positivePrompt: '2 characters, cinematic lighting',
      negativePrompt: 'blurry, text, watermark',
      characterCount: 2,
      characters: [
        { gender: 'girl', prompt: 'silver hair, red dress', negativePrompt: 'short hair' },
        { gender: 'boy', prompt: 'black hair, suit', negativePrompt: 'hat' },
      ],
    })
    await wrapper.vm.$nextTick()
    expect(wrapper.get('#online-image-prompt').element).toHaveProperty('value', '2 characters, cinematic lighting')
    expect(wrapper.get('#online-image-negative-prompt').element).toHaveProperty('value', 'blurry, text, watermark')
    expect(wrapper.findAll('[data-testid^="character-"]')).toHaveLength(2)
    expect(wrapper.get('#novelai-character-0-prompt').element).toHaveProperty('value', 'silver hair, red dress')
    expect(wrapper.get('#novelai-character-1-negative-prompt').element).toHaveProperty('value', 'hat')

    await wrapper.get('#online-image-model').setValue('11::gpt-image-2')
    expect(wrapper.find('[data-testid="open-grok-prompt-assistant"]').exists()).toBe(false)
  })

  it('renders only models returned by the authorized model endpoint', async () => {
    const wrapper = mountView()
    await flushPromises()

    expect(api.listModels).toHaveBeenCalledTimes(1)
    const options = wrapper.find('#online-image-model').findAll('option').map(option => option.text())
    expect(options).toHaveLength(3)
    expect(options.join(' ')).toContain('gpt-image-2')
    expect(options.join(' ')).toContain('grok-imagine')
    expect(options.join(' ')).toContain('nai-diffusion-4-5-full')
  })

  it.each([
    {
      name: 'NovelAI 4.5 Curated',
      available: [
        ...models,
        { model: 'nai-diffusion-4-5-curated', platform: 'novelai', group_id: 14, group_name: 'NovelAI Curated' },
      ],
      selected: '14::nai-diffusion-4-5-curated',
    },
    {
      name: 'NovelAI 4.5 Full',
      available: models,
      selected: '13::nai-diffusion-4-5-full',
    },
    {
      name: 'GPT Image 2',
      available: models.filter(model => model.platform !== 'novelai'),
      selected: '11::gpt-image-2',
    },
    {
      name: 'Grok Imagine',
      available: models.filter(model => model.platform === 'grok'),
      selected: '12::grok-imagine',
    },
    {
      name: 'the first authorized model as a final fallback',
      available: [{ model: 'other-image-model', platform: 'openai', group_id: 15, group_name: 'Other' }],
      selected: '15::other-image-model',
    },
  ])('defaults to $name according to the explicit priority', async ({ available, selected }) => {
    api.listModels.mockResolvedValue(available)
    const wrapper = mountView()
    await flushPromises()

    expect(wrapper.get('#online-image-model').element).toHaveProperty('value', selected)
  })

  it('orders only NovelAI slots and marks V4/V3 models as Legacy', async () => {
    api.listModels.mockResolvedValue([
      { model: 'nai-diffusion-3', platform: 'novelai', group_id: 21, group_name: 'NAI V3' },
      { model: 'gpt-image-2', platform: 'openai', group_id: 11, group_name: 'GPT-Plus' },
      { model: 'nai-diffusion-4-full', platform: 'novelai', group_id: 22, group_name: 'NAI V4' },
      { model: 'grok-imagine', platform: 'grok', group_id: 12, group_name: 'Grok' },
      { model: 'nai-diffusion-4-5-full', platform: 'novelai', group_id: 23, group_name: 'NAI V4.5 Full' },
      { model: 'nai-diffusion-furry-3', platform: 'novelai', group_id: 24, group_name: 'NAI V3 Furry' },
      { model: 'nai-diffusion-4-curated-preview', platform: 'novelai', group_id: 25, group_name: 'NAI V4 Preview' },
      { model: 'nai-diffusion-4-5-curated', platform: 'novelai', group_id: 27, group_name: 'NAI V4.5 Curated' },
    ])
    const wrapper = mountView()
    await flushPromises()

    const options = wrapper.find('#online-image-model').findAll('option')
    expect(options.map(option => (option.element as HTMLOptionElement).value)).toEqual([
      '27::nai-diffusion-4-5-curated',
      '11::gpt-image-2',
      '23::nai-diffusion-4-5-full',
      '12::grok-imagine',
      '25::nai-diffusion-4-curated-preview',
      '22::nai-diffusion-4-full',
      '21::nai-diffusion-3',
      '24::nai-diffusion-furry-3',
    ])
    expect(options[0].text()).not.toContain('onlineImage.novelai.legacyBadge')
    expect(options[2].text()).not.toContain('onlineImage.novelai.legacyBadge')
    expect(options[4].text()).toContain('onlineImage.novelai.legacyBadge')
    expect(options.slice(5).every(option => option.text().includes('onlineImage.novelai.legacyBadge'))).toBe(true)
    expect(wrapper.findAll('[data-testid="model-legacy-badge"]')).toHaveLength(4)
  })

  it('preserves a still-authorized current selection when models are refreshed', async () => {
    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('#online-image-model').setValue('11::gpt-image-2')
    await wrapper.get('[data-testid="refresh-models"]').trigger('click')
    await flushPromises()

    expect(wrapper.get('#online-image-model').element).toHaveProperty('value', '11::gpt-image-2')
  })

  it('shows provider icons in the selected model and every dropdown option', async () => {
    const wrapper = mountView()
    await flushPromises()

    expect(wrapper.get('[data-testid="selected-model-option"] [data-platform-icon="novelai"]').exists()).toBe(true)
    const optionIcons = wrapper.findAll('[data-testid="model-option"] [data-platform-icon]')
    expect(optionIcons.map(icon => icon.attributes('data-platform-icon'))).toEqual(['openai', 'grok', 'novelai'])

    await wrapper.get('#online-image-model').setValue('13::nai-diffusion-4-5-full')
    expect(wrapper.get('[data-testid="selected-model-option"] [data-platform-icon="novelai"]').exists()).toBe(true)
  })

  it('submits NovelAI-specific settings under the novelai namespace', async () => {
    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('#online-image-model').setValue('13::nai-diffusion-4-5-full')
    await wrapper.get('#online-image-prompt').setValue('portrait, cinematic lighting')
    await wrapper.get('#online-image-negative-prompt').setValue('blurry, text')
    await wrapper.get('[data-testid="online-image-form"]').trigger('submit')
    await flushPromises()

    const generatedPayload = api.generate.mock.calls.at(-1)?.[0]
    expect(generatedPayload?.online_image_session_id).toMatch(/^online-image-/)
    expect(api.estimate).toHaveBeenCalledWith(expect.objectContaining({
      online_image_session_id: generatedPayload?.online_image_session_id,
    }))

    expect(api.generate).toHaveBeenCalledWith(expect.objectContaining({
      group_id: 13,
      model: 'nai-diffusion-4-5-full',
      prompt: 'portrait, cinematic lighting',
      size: '832x1216',
      response_format: 'b64_json',
      novelai: expect.objectContaining({
        sampler: 'k_euler_ancestral',
        steps: 23,
        cfg_scale: 5,
        quality_tags: true,
        negative_prompt: 'blurry, text',
      }),
    }))
    const payload = api.generate.mock.calls[0][0]
    expect(payload).not.toHaveProperty('quality')
    expect(payload).not.toHaveProperty('background')
    expect(api.getTask).toHaveBeenCalledWith('imgtask_test')
    expect(historyStore.save).toHaveBeenCalledTimes(1)
    expect(wrapper.get('[data-testid="online-image-results"] img').attributes('src')).toBe('blob:test')
  })

  it('submits image-to-image source data and stores the submitted mode', async () => {
    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('#online-image-model').setValue('13::nai-diffusion-4-5-full')
    await wrapper.get('#online-image-prompt').setValue('redraw this portrait')

    const modePanel = wrapper.getComponent(NovelAIImageModePanel)
    modePanel.vm.$emit('update:modelValue', 'image-to-image')
    modePanel.vm.$emit('update:source', {
      id: 'source-1', name: 'source.png', dataURL: 'data:image/png;base64,c291cmNl', width: 832, height: 1216,
    })
    modePanel.vm.$emit('update:strength', 0.45)
    await wrapper.vm.$nextTick()
    await wrapper.get('[data-testid="online-image-form"]').trigger('submit')
    await flushPromises()

    expect(api.generate).toHaveBeenCalledWith(expect.objectContaining({
      novelai: expect.objectContaining({
        action: 'img2img',
        image: 'data:image/png;base64,c291cmNl',
        strength: 0.45,
        noise: 0,
      }),
    }))
    expect(historyStore.save).toHaveBeenCalledWith(expect.objectContaining({ generationMode: 'image-to-image' }))
  })

  it.each([
    { mode: 'image-to-image' as const, source: 'data:image/png;base64,SU1HMklNRw==' },
    { mode: 'inpaint' as const, source: 'data:image/webp;base64,SU5QQUlOVA==' },
  ])('gives the prompt assistant the original $mode image and never the inpaint mask', async ({ mode, source }) => {
    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('#online-image-model').setValue('13::nai-diffusion-4-5-full')

    const modePanel = wrapper.getComponent(NovelAIImageModePanel)
    modePanel.vm.$emit('update:modelValue', mode)
    modePanel.vm.$emit('update:source', {
      id: `source-${mode}`,
      name: 'source.webp',
      dataURL: source,
      width: 1216,
      height: 832,
    })
    modePanel.vm.$emit('update:maskDataUrl', 'data:image/png;base64,TUFTSw==')
    await wrapper.vm.$nextTick()

    const assistant = wrapper.getComponent(GrokPromptAssistantDialog)
    expect(assistant.props('sourceImage')).toEqual({ dataURL: source, mode })
    expect(assistant.props('sourceImage')).not.toHaveProperty('maskDataURL')
  })

  it('requires an inpaint mask and submits the source, mask, and inpaint options', async () => {
    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('#online-image-model').setValue('13::nai-diffusion-4-5-full')
    await wrapper.get('#online-image-prompt').setValue('replace the sky')

    const modePanel = wrapper.getComponent(NovelAIImageModePanel)
    modePanel.vm.$emit('update:modelValue', 'inpaint')
    modePanel.vm.$emit('update:source', {
      id: 'source-2', name: 'scene.webp', dataURL: 'data:image/webp;base64,c291cmNl', width: 1216, height: 832,
    })
    await wrapper.vm.$nextTick()
    expect(wrapper.find('[data-testid="dimension-portrait"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="dimension-custom"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="generation-input-error"]').text()).toContain('onlineImage.novelai.inpaint.maskRequired')
    expect(wrapper.get('[data-testid="generate-images"]').attributes('disabled')).toBeDefined()

    modePanel.vm.$emit('update:maskDataUrl', 'data:image/png;base64,bWFzaw==')
    await wrapper.vm.$nextTick()
    await wrapper.get('[data-testid="advanced-options"]').trigger('click')
    await wrapper.get('#novelai-inpaint-strength').setValue('0.65')
    await wrapper.get('[data-testid="online-image-form"]').trigger('submit')
    await flushPromises()

    expect(api.generate).toHaveBeenCalledWith(expect.objectContaining({
      size: '1216x832',
      novelai: expect.objectContaining({
        action: 'infill',
        image: 'data:image/webp;base64,c291cmNl',
        mask: 'data:image/png;base64,bWFzaw==',
        inpaint_img2img_strength: 0.65,
      }),
    }))
    expect(api.estimate).toHaveBeenCalledWith(expect.objectContaining({ size: '1216x832' }))
    expect(historyStore.save).toHaveBeenCalledWith(expect.objectContaining({ generationMode: 'inpaint' }))
  })

  it('rejects an inpaint template whose exact dimensions are unsupported', async () => {
    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('#online-image-model').setValue('13::nai-diffusion-4-5-full')

    const modePanel = wrapper.getComponent(NovelAIImageModePanel)
    modePanel.vm.$emit('update:modelValue', 'inpaint')
    modePanel.vm.$emit('update:source', {
      id: 'source-invalid-size', name: 'scene.png', dataURL: 'data:image/png;base64,c291cmNl', width: 1000, height: 832,
    })
    modePanel.vm.$emit('update:maskDataUrl', 'data:image/png;base64,bWFzaw==')
    await wrapper.vm.$nextTick()

    expect(wrapper.get('[data-testid="generation-input-error"]').text()).toContain('onlineImage.novelai.inpaint.sourceDimensionsInvalid')
    expect(wrapper.get('[data-testid="generate-images"]').attributes('disabled')).toBeDefined()
    expect(api.generate).not.toHaveBeenCalled()
  })

  it('submits Precise Reference settings only for NovelAI V4.5 models', async () => {
    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('#online-image-model').setValue('13::nai-diffusion-4-5-full')
    await wrapper.get('#online-image-prompt').setValue('keep the same character')

    wrapper.getComponent(NovelAIReferenceStrip).vm.$emit('update:modelValue', [
      {
        id: 'reference-1',
        name: 'character.jpg',
        dataURL: 'data:image/jpeg;base64,cmVmZXJlbmNl',
        width: 1024,
        height: 1536,
        description: 'character',
        strength: 0.8,
        fidelity: 0.7,
        informationExtracted: 1,
      },
      {
        id: 'reference-2',
        name: 'style.webp',
        dataURL: 'data:image/webp;base64,c3R5bGU=',
        width: 1216,
        height: 832,
        description: 'style',
        strength: 0.35,
        fidelity: 0.4,
        informationExtracted: 0.6,
      },
      {
        id: 'reference-3',
        name: 'character-and-style.png',
        dataURL: 'data:image/png;base64,Ym90aA==',
        width: 1024,
        height: 1024,
        description: 'character&style',
        strength: 0.55,
        fidelity: 0.9,
        informationExtracted: 0.8,
      },
    ])
    await wrapper.vm.$nextTick()
    expect(wrapper.get('[data-testid="reference-meta-0"]').text()).toContain('onlineImage.novelai.references.types.character')
    expect(wrapper.get('[data-testid="reference-meta-0"]').text()).toContain('0.80')
    expect(wrapper.get('[data-testid="reference-meta-0"]').text()).toContain('0.70')
    expect(wrapper.get('[data-testid="reference-meta-1"]').text()).toContain('onlineImage.novelai.references.types.style')
    expect(wrapper.get('[data-testid="reference-meta-2"]').text()).toContain('onlineImage.novelai.references.types.characterAndStyle')
    await wrapper.get('[data-testid="online-image-form"]').trigger('submit')
    await flushPromises()

    expect(api.generate).toHaveBeenCalledWith(expect.objectContaining({
      novelai: expect.objectContaining({
        references: [
          {
            image: 'data:image/jpeg;base64,cmVmZXJlbmNl',
            description: 'character',
            strength: 0.8,
            fidelity: 0.7,
            information_extracted: 1,
          },
          {
            image: 'data:image/webp;base64,c3R5bGU=',
            description: 'style',
            strength: 0.35,
            fidelity: 0.4,
            information_extracted: 0.6,
          },
          {
            image: 'data:image/png;base64,Ym90aA==',
            description: 'character&style',
            strength: 0.55,
            fidelity: 0.9,
            information_extracted: 0.8,
          },
        ],
      }),
    }))
    expect(historyStore.save).toHaveBeenCalledWith(expect.objectContaining({ referenceCount: 3 }))
  })

  it('uses the displayed history image directly as an image-to-image source', async () => {
    historyStore.records = [displayedHistoryRecord()]
    const wrapper = mountView()
    await flushPromises()

    await wrapper.get('[data-testid="use-displayed-for-img2img"]').trigger('click')
    await flushPromises()

    expect(wrapper.get('#online-image-model').element).toHaveProperty('value', '13::nai-diffusion-4-5-full')
    const modePanel = wrapper.getComponent(NovelAIImageModePanel)
    expect(modePanel.props('modelValue')).toBe('image-to-image')
    expect(modePanel.props('source')).toMatchObject({ name: expect.stringContaining('gpt-image-2.png'), width: 1024, height: 1024 })
    expect(modePanel.props('source').dataURL).toMatch(/^data:image\/png;base64,/)
    expect(wrapper.get('[data-testid="dimension-square"]').attributes('aria-checked')).toBe('true')
  })

  it('uses the displayed history image for inpaint and opens the mask editor', async () => {
    historyStore.records = [displayedHistoryRecord()]
    const wrapper = mountView()
    await flushPromises()

    await wrapper.get('[data-testid="use-displayed-for-inpaint"]').trigger('click')
    await flushPromises()

    expect(wrapper.getComponent(NovelAIImageModePanel).props('modelValue')).toBe('inpaint')
    expect(wrapper.get('[data-testid="inpaint-editor-stub"]').attributes('data-show')).toBe('true')
  })

  it('warns about high-Strength Style references during inpaint without blocking generation', async () => {
    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('#online-image-model').setValue('13::nai-diffusion-4-5-full')

    const modePanel = wrapper.getComponent(NovelAIImageModePanel)
    modePanel.vm.$emit('update:modelValue', 'inpaint')
    modePanel.vm.$emit('update:source', {
      id: 'source-warning', name: 'source.png', dataURL: 'data:image/png;base64,c291cmNl', width: 1024, height: 1024,
    })
    modePanel.vm.$emit('update:maskDataUrl', 'data:image/png;base64,bWFzaw==')
    wrapper.getComponent(NovelAIReferenceStrip).vm.$emit('update:modelValue', [{
      id: 'style-warning', name: 'style.png', dataURL: 'data:image/png;base64,c3R5bGU=', width: 1024, height: 1024,
      description: 'character&style', strength: 0.85, fidelity: 0.6, informationExtracted: 1,
    }])
    await wrapper.vm.$nextTick()

    expect(wrapper.get('[data-testid="style-reference-inpaint-warning"]').text()).toContain('onlineImage.novelai.references.inpaintHighStrengthWarning')
    expect(wrapper.find('[data-testid="generation-input-error"]').exists()).toBe(false)
  })

  it('submits per-character gender and positive and negative prompts for NovelAI V4', async () => {
    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('#online-image-model').setValue('13::nai-diffusion-4-5-full')
    await wrapper.get('#online-image-prompt').setValue('2 characters, outdoors')
    await wrapper.get('[data-testid="add-character"]').trigger('click')
    await wrapper.get('#novelai-character-0-prompt').setValue('black jacket, short hair')
    await wrapper.get('#novelai-character-0-negative-prompt').setValue('hat')
    await wrapper.get('[data-testid="character-0"] [role="group"] button:nth-child(2)').trigger('click')
    await wrapper.get('[data-testid="online-image-form"]').trigger('submit')
    await flushPromises()

    expect(api.generate).toHaveBeenCalledWith(expect.objectContaining({
      novelai: expect.objectContaining({
        characters: [{
          gender: 'boy',
          prompt: 'black jacket, short hair',
          negative_prompt: 'hat',
        }],
      }),
    }))
  })

  it('refreshes models from the button inside the form card', async () => {
    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('[data-testid="refresh-models"]').trigger('click')
    await flushPromises()

    expect(api.listModels).toHaveBeenCalledTimes(2)
  })

  it('keeps GPT and Grok generation payloads provider-appropriate', async () => {
    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('#online-image-model').setValue('11::gpt-image-2')
    await wrapper.get('#online-image-prompt').setValue('a clean product photograph')
    await wrapper.get('[data-testid="online-image-form"]').trigger('submit')
    await flushPromises()

    const gptPayload = api.generate.mock.calls[0][0]
    expect(gptPayload).toMatchObject({ group_id: 11, model: 'gpt-image-2', output_format: 'png' })
    expect(gptPayload).not.toHaveProperty('novelai')

    await wrapper.get('#online-image-model').setValue('12::grok-imagine')
    await wrapper.get('[data-testid="online-image-form"]').trigger('submit')
    await flushPromises()

    const grokPayload = api.generate.mock.calls[1][0]
    expect(grokPayload).toMatchObject({ group_id: 12, model: 'grok-imagine', response_format: 'b64_json' })
    expect(grokPayload).not.toHaveProperty('novelai')
    expect(grokPayload).not.toHaveProperty('quality')
    expect(grokPayload).not.toHaveProperty('background')
    expect(grokPayload).not.toHaveProperty('output_format')
  })

  it('blocks custom NovelAI dimensions above the pixel limit before submitting', async () => {
    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('#online-image-model').setValue('13::nai-diffusion-4-5-full')
    await wrapper.get('[data-testid="dimension-custom"]').trigger('click')
    await wrapper.get('#novelai-width').setValue('2048')
    await wrapper.get('#novelai-height').setValue('2048')
    await wrapper.get('#online-image-prompt').setValue('large image')

    expect(wrapper.get('[data-testid="generate-images"]').attributes('disabled')).toBeDefined()
    expect(wrapper.text()).toContain('onlineImage.novelai.pixelLimit')
  })

  it('shows the estimate on the generation button and stores task results in local history', async () => {
    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('#online-image-model').setValue('11::gpt-image-2')
    await wrapper.get('#online-image-prompt').setValue('product shot')
    await wrapper.get('[data-testid="online-image-form"]').trigger('submit')
    await flushPromises()

    expect(api.estimate).toHaveBeenCalled()
    expect(wrapper.get('[data-testid="generate-images"]').text()).toContain('$0.0123')
    expect(wrapper.get('[data-testid="online-image-history"]').text()).toContain('gpt-image-2')
  })

  it('deletes one history item without clearing the remaining records', async () => {
    const first = displayedHistoryRecord()
    const second = { ...displayedHistoryRecord(), id: 'history-older', createdAt: first.createdAt - 1000, prompt: 'older image' }
    historyStore.records = [first, second]
    const confirm = vi.spyOn(window, 'confirm').mockReturnValue(true)
    const wrapper = mountView()
    await flushPromises()

    expect(wrapper.get('[data-testid="online-image-history"] .overflow-y-auto').classes()).toContain('p-1')
    expect(wrapper.findAll('[data-testid^="history-"]')).toHaveLength(2)
    await wrapper.get('[data-testid="delete-history-history-current"]').trigger('click')
    await flushPromises()

    expect(confirm).toHaveBeenCalledWith('onlineImage.history.deleteConfirm')
    expect(historyStore.delete).toHaveBeenCalledWith('history-current')
    expect(wrapper.find('[data-testid="history-history-current"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="history-history-older"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="online-image-results"]').exists()).toBe(true)
    confirm.mockRestore()
  })
})
