<template>
  <div>
    <details class="group border-y border-gray-200 dark:border-dark-700" data-testid="novelai-references">
    <summary class="flex cursor-pointer list-none items-center justify-between gap-3 py-3 text-sm font-medium text-gray-800 dark:text-gray-200">
      <span class="flex min-w-0 items-center gap-2">
        <Icon name="sparkles" size="sm" />
        <span>{{ t('onlineImage.novelai.references.title') }}</span>
        <span class="text-xs font-normal tabular-nums text-gray-500 dark:text-dark-400">{{ modelValue.length }}/{{ maxNovelAIPreciseReferences }}</span>
      </span>
      <Icon name="chevronDown" size="sm" class="shrink-0 transition-transform group-open:rotate-180" />
    </summary>

    <div class="pb-4">
      <input ref="fileInput" type="file" accept="image/png,image/jpeg,image/webp" multiple class="hidden" data-testid="reference-file-input" @change="onFiles" />
      <p class="mb-2 flex items-center gap-1.5 text-xs text-gray-500 dark:text-dark-400" data-testid="reference-settings-hint">
        <Icon name="infoCircle" size="xs" class="shrink-0" />
        <span>{{ t('onlineImage.novelai.references.settingsHint') }}</span>
      </p>
      <div class="flex gap-2 overflow-x-auto pb-1">
        <div v-for="(reference, index) in modelValue" :key="reference.id" class="relative w-28 shrink-0">
          <button
            type="button"
            class="h-16 w-full overflow-hidden rounded border border-gray-200 bg-gray-50 transition-colors hover:border-primary-500 dark:border-dark-600 dark:bg-dark-800"
            :title="t('onlineImage.novelai.references.edit')"
            :aria-label="t('onlineImage.novelai.references.editItem', { index: index + 1 })"
            :data-testid="`reference-${index}`"
            :disabled="disabled"
            @click="editIndex = index"
          >
            <img :src="reference.dataURL" alt="" class="h-full w-full object-cover" />
          </button>
          <div :data-testid="`reference-meta-${index}`" class="mt-1 min-w-0 text-[10px] leading-4 text-gray-500 dark:text-dark-400">
            <p class="truncate font-medium text-gray-700 dark:text-gray-300" :title="referenceTypeLabel(reference.description)">{{ referenceTypeLabel(reference.description) }}</p>
            <p class="truncate tabular-nums">{{ t('onlineImage.novelai.references.strength') }} {{ reference.strength.toFixed(2) }}</p>
            <p class="truncate tabular-nums">{{ t('onlineImage.novelai.references.fidelity') }} {{ reference.fidelity.toFixed(2) }}</p>
          </div>
          <button
            type="button"
            class="absolute -right-1 -top-1 flex h-5 w-5 items-center justify-center rounded-full border border-gray-200 bg-white text-red-600 shadow-sm dark:border-dark-600 dark:bg-dark-800"
            :title="t('onlineImage.novelai.references.remove')"
            :aria-label="t('onlineImage.novelai.references.removeItem', { index: index + 1 })"
            :disabled="disabled"
            @click="remove(index)"
          >
            <Icon name="x" size="xs" :stroke-width="2" />
          </button>
        </div>

        <button
          v-if="modelValue.length < maxNovelAIPreciseReferences"
          type="button"
          class="flex h-16 w-20 shrink-0 items-center justify-center rounded border border-dashed border-gray-300 text-gray-500 transition-colors hover:border-primary-500 hover:text-primary-600 dark:border-dark-600 dark:text-dark-400"
          :title="t('onlineImage.novelai.references.add')"
          :aria-label="t('onlineImage.novelai.references.add')"
          :disabled="disabled || loading"
          data-testid="add-reference"
          @click="fileInput?.click()"
        >
          <Icon :name="loading ? 'refresh' : 'plus'" size="md" :class="loading ? 'animate-spin' : ''" />
        </button>
      </div>
    </div>
    </details>

    <NovelAIReferenceEditorDialog
      :show="editIndex !== null"
      :reference="editIndex === null ? null : modelValue[editIndex] || null"
      @close="editIndex = null"
      @save="saveEdited"
    />
  </div>
</template>

<script setup lang="ts">
import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import Icon from '@/components/icons/Icon.vue'
import NovelAIReferenceEditorDialog from './NovelAIReferenceEditorDialog.vue'
import { maxNovelAIPreciseReferences, readNovelAIImageFile, type NovelAIPreciseReferenceAsset } from '@/utils/novelAIImageInputs'

const props = defineProps<{
  modelValue: NovelAIPreciseReferenceAsset[]
  disabled?: boolean
}>()

const emit = defineEmits<{
  'update:modelValue': [references: NovelAIPreciseReferenceAsset[]]
  error: [code: string]
}>()

const { t } = useI18n()
const fileInput = ref<HTMLInputElement | null>(null)
const editIndex = ref<number | null>(null)
const loading = ref(false)

function referenceTypeLabel(value: NovelAIPreciseReferenceAsset['description']) {
  const key = value === 'character&style' ? 'characterAndStyle' : value
  return t(`onlineImage.novelai.references.types.${key}`)
}

async function onFiles(event: Event) {
  const input = event.target as HTMLInputElement
  const files = Array.from(input.files || []).slice(0, maxNovelAIPreciseReferences - props.modelValue.length)
  input.value = ''
  if (!files.length) return
  loading.value = true
  try {
    const additions: NovelAIPreciseReferenceAsset[] = []
    for (const file of files) {
      const asset = await readNovelAIImageFile(file)
      additions.push({ ...asset, description: 'character&style', strength: 1, fidelity: 1, informationExtracted: 1 })
    }
    emit('update:modelValue', [...props.modelValue, ...additions])
  } catch (error) {
    emit('error', error instanceof Error ? error.message : 'invalid_image')
  } finally {
    loading.value = false
  }
}

function remove(index: number) {
  emit('update:modelValue', props.modelValue.filter((_, itemIndex) => itemIndex !== index))
  if (editIndex.value === index) editIndex.value = null
}

function saveEdited(reference: NovelAIPreciseReferenceAsset) {
  if (editIndex.value === null) return
  const references = [...props.modelValue]
  references[editIndex.value] = reference
  emit('update:modelValue', references)
  editIndex.value = null
}
</script>
