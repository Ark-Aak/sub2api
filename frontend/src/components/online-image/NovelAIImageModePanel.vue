<template>
  <div data-testid="novelai-image-mode-panel">
    <div class="grid grid-cols-3 rounded border border-gray-200 p-1 dark:border-dark-600" role="radiogroup" :aria-label="t('onlineImage.novelai.mode.title')">
      <button
        v-for="option in modeOptions"
        :key="option.value"
        type="button"
        class="min-h-9 rounded px-2 py-1.5 text-xs font-medium transition-colors"
        :class="modelValue === option.value ? 'bg-primary-600 text-white' : 'text-gray-600 hover:bg-gray-50 dark:text-gray-300 dark:hover:bg-dark-700'"
        :aria-checked="modelValue === option.value"
        :data-testid="`mode-${option.value}`"
        role="radio"
        :disabled="disabled"
        @click="setMode(option.value)"
      >
        {{ option.label }}
      </button>
    </div>

    <div v-if="modelValue !== 'text-to-image'" class="mt-3 border-y border-gray-200 py-3 dark:border-dark-700" data-testid="novelai-source-image">
      <input ref="fileInput" type="file" accept="image/png,image/jpeg,image/webp" class="hidden" data-testid="source-file-input" @change="onFile" />
      <button
        v-if="!source"
        type="button"
        class="flex min-h-16 w-full items-center justify-center gap-2 rounded border border-dashed border-gray-300 px-3 text-sm text-gray-600 transition-colors hover:border-primary-500 hover:text-primary-600 dark:border-dark-600 dark:text-gray-300"
        :disabled="disabled || loading"
        data-testid="upload-source"
        @click="fileInput?.click()"
      >
        <Icon :name="loading ? 'refresh' : 'upload'" size="sm" :class="loading ? 'animate-spin' : ''" />
        <span>{{ t('onlineImage.novelai.source.add') }}</span>
      </button>

      <div v-else class="flex min-w-0 items-center gap-3">
        <button
          type="button"
          class="h-16 w-16 shrink-0 overflow-hidden rounded border border-gray-200 bg-gray-50 dark:border-dark-600 dark:bg-dark-800"
          :title="t('onlineImage.novelai.source.replace')"
          :aria-label="t('onlineImage.novelai.source.replace')"
          :disabled="disabled"
          @click="fileInput?.click()"
        >
          <img :src="source.dataURL" alt="" class="h-full w-full object-cover" />
        </button>
        <div class="min-w-0 flex-1">
          <p class="truncate text-sm font-medium text-gray-800 dark:text-gray-200">{{ source.name }}</p>
          <p class="mt-0.5 text-xs tabular-nums text-gray-500 dark:text-dark-400">{{ source.width }} × {{ source.height }}</p>
          <button v-if="modelValue === 'inpaint'" type="button" class="mt-1 text-xs font-medium text-primary-600 hover:text-primary-700 dark:text-primary-400" :disabled="disabled" data-testid="edit-inpaint-mask" @click="showMaskEditor = true">
            {{ maskDataUrl ? t('onlineImage.novelai.inpaint.editMask') : t('onlineImage.novelai.inpaint.createMask') }}
          </button>
        </div>
        <div class="flex shrink-0 gap-1">
          <button type="button" class="btn btn-secondary h-9 w-9 p-0" :title="t('onlineImage.novelai.source.replace')" :aria-label="t('onlineImage.novelai.source.replace')" :disabled="disabled" @click="fileInput?.click()"><Icon name="upload" size="sm" /></button>
          <button type="button" class="btn btn-secondary h-9 w-9 p-0 text-red-600" :title="t('onlineImage.novelai.source.remove')" :aria-label="t('onlineImage.novelai.source.remove')" :disabled="disabled" @click="removeSource"><Icon name="trash" size="sm" /></button>
        </div>
      </div>

      <div v-if="modelValue === 'image-to-image' && source" class="mt-3">
        <div class="mb-2 flex items-center justify-between gap-3">
          <label class="input-label mb-0" for="novelai-img2img-strength">{{ t('onlineImage.novelai.source.strength') }}</label>
          <span class="text-sm font-semibold tabular-nums text-gray-800 dark:text-gray-200">{{ strength.toFixed(2) }}</span>
        </div>
        <input id="novelai-img2img-strength" :value="strength" type="range" min="0" max="1" step="0.05" class="h-2 w-full cursor-pointer accent-primary-600" :disabled="disabled" @input="updateStrength" />
      </div>
    </div>

    <NovelAIInpaintEditorDialog
      :show="showMaskEditor"
      :source="source"
      :mask-data-url="maskDataUrl"
      @close="showMaskEditor = false"
      @save="saveMask"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import Icon from '@/components/icons/Icon.vue'
import NovelAIInpaintEditorDialog from './NovelAIInpaintEditorDialog.vue'
import { readNovelAIImageFile, type NovelAIImageAsset } from '@/utils/novelAIImageInputs'

export type NovelAIGenerationMode = 'text-to-image' | 'image-to-image' | 'inpaint'

const props = defineProps<{
  modelValue: NovelAIGenerationMode
  source: NovelAIImageAsset | null
  maskDataUrl: string
  strength: number
  disabled?: boolean
}>()

const emit = defineEmits<{
  'update:modelValue': [mode: NovelAIGenerationMode]
  'update:source': [source: NovelAIImageAsset | null]
  'update:maskDataUrl': [maskDataUrl: string]
  'update:strength': [strength: number]
  error: [code: string]
}>()

const { t } = useI18n()
const fileInput = ref<HTMLInputElement | null>(null)
const loading = ref(false)
const showMaskEditor = ref(false)
const modeOptions = computed(() => (['text-to-image', 'image-to-image', 'inpaint'] as NovelAIGenerationMode[]).map(value => ({ value, label: t(`onlineImage.novelai.mode.${modeKey(value)}`) })))

function modeKey(mode: NovelAIGenerationMode) {
  if (mode === 'text-to-image') return 'textToImage'
  if (mode === 'image-to-image') return 'imageToImage'
  return 'inpaint'
}

function setMode(mode: NovelAIGenerationMode) {
  emit('update:modelValue', mode)
  if (mode !== 'inpaint') emit('update:maskDataUrl', '')
}

async function onFile(event: Event) {
  const input = event.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  if (!file) return
  loading.value = true
  try {
    emit('update:source', await readNovelAIImageFile(file))
    emit('update:maskDataUrl', '')
  } catch (error) {
    emit('error', error instanceof Error ? error.message : 'invalid_image')
  } finally {
    loading.value = false
  }
}

function removeSource() {
  emit('update:source', null)
  emit('update:maskDataUrl', '')
}

function updateStrength(event: Event) {
  const value = Number((event.target as HTMLInputElement).value)
  emit('update:strength', Math.min(1, Math.max(0, Number.isFinite(value) ? value : 0.7)))
}

function saveMask(mask: string) {
  emit('update:maskDataUrl', mask)
  showMaskEditor.value = false
}

function openMaskEditor() {
  if (props.source && !props.disabled) showMaskEditor.value = true
}

defineExpose({ openMaskEditor })
</script>
