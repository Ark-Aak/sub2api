<template>
  <BaseDialog
    :show="show"
    :title="t('onlineImage.novelai.references.editTitle')"
    width="wide"
    @close="emit('close')"
  >
    <div v-if="draft" class="grid gap-6 md:grid-cols-[minmax(220px,0.9fr)_minmax(280px,1.1fr)]">
      <div class="flex min-h-64 items-center justify-center overflow-hidden border-y border-gray-200 bg-gray-50 dark:border-dark-700 dark:bg-dark-900">
        <img :src="draft.dataURL" :alt="draft.name" class="max-h-[55vh] w-full object-contain" />
      </div>

      <div class="space-y-6">
        <div>
          <label class="input-label" for="novelai-reference-description">{{ t('onlineImage.novelai.references.description') }}</label>
          <Select
            id="novelai-reference-description"
            v-model="draft.description"
            :options="descriptionOptions"
          />
        </div>

        <div>
          <div class="mb-2 flex items-center justify-between gap-3">
            <label class="input-label mb-0" for="novelai-reference-strength">{{ t('onlineImage.novelai.references.strength') }}</label>
            <span class="text-sm font-semibold tabular-nums text-gray-800 dark:text-gray-200">{{ draft.strength.toFixed(2) }}</span>
          </div>
          <input
            id="novelai-reference-strength"
            v-model.number="draft.strength"
            type="range"
            min="0"
            max="1"
            step="0.05"
            class="h-2 w-full cursor-pointer accent-primary-600"
          />
        </div>

        <div>
          <div class="mb-2 flex items-center justify-between gap-3">
            <label class="input-label mb-0" for="novelai-reference-fidelity">{{ t('onlineImage.novelai.references.fidelity') }}</label>
            <span class="text-sm font-semibold tabular-nums text-gray-800 dark:text-gray-200">{{ draft.fidelity.toFixed(2) }}</span>
          </div>
          <input
            id="novelai-reference-fidelity"
            v-model.number="draft.fidelity"
            type="range"
            min="0"
            max="1"
            step="0.05"
            class="h-2 w-full cursor-pointer accent-primary-600"
          />
        </div>

        <dl class="grid grid-cols-2 gap-3 border-y border-gray-200 py-3 text-xs dark:border-dark-700">
          <div>
            <dt class="text-gray-500 dark:text-dark-400">{{ t('onlineImage.novelai.references.file') }}</dt>
            <dd class="mt-1 truncate font-medium text-gray-800 dark:text-gray-200">{{ draft.name }}</dd>
          </div>
          <div>
            <dt class="text-gray-500 dark:text-dark-400">{{ t('onlineImage.novelai.references.dimensions') }}</dt>
            <dd class="mt-1 font-medium tabular-nums text-gray-800 dark:text-gray-200">{{ draft.width }} × {{ draft.height }}</dd>
          </div>
        </dl>
      </div>
    </div>

    <template #footer>
      <button type="button" class="btn btn-secondary" @click="emit('close')">{{ t('common.cancel') }}</button>
      <button type="button" class="btn btn-primary" :disabled="!draft" data-testid="save-reference" @click="save">
        <Icon name="check" size="sm" />
        <span>{{ t('common.save') }}</span>
      </button>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Select from '@/components/common/Select.vue'
import Icon from '@/components/icons/Icon.vue'
import type { NovelAIPreciseReferenceDescription } from '@/api/onlineImages'
import type { NovelAIPreciseReferenceAsset } from '@/utils/novelAIImageInputs'

const props = defineProps<{
  show: boolean
  reference: NovelAIPreciseReferenceAsset | null
}>()

const emit = defineEmits<{
  close: []
  save: [reference: NovelAIPreciseReferenceAsset]
}>()

const { t } = useI18n()
const draft = ref<NovelAIPreciseReferenceAsset | null>(null)
const descriptionOptions = computed(() => (['character&style', 'character', 'style'] as NovelAIPreciseReferenceDescription[]).map(value => ({
  value,
  label: t(`onlineImage.novelai.references.types.${value === 'character&style' ? 'characterAndStyle' : value}`),
})))

watch(() => [props.show, props.reference] as const, () => {
  draft.value = props.reference ? { ...props.reference } : null
}, { immediate: true, deep: true })

function save() {
  if (!draft.value) return
  emit('save', {
    ...draft.value,
    strength: clamp01(draft.value.strength),
    fidelity: clamp01(draft.value.fidelity),
    informationExtracted: clamp01(draft.value.informationExtracted),
  })
}

function clamp01(value: number) {
  return Math.min(1, Math.max(0, Number(value) || 0))
}
</script>
