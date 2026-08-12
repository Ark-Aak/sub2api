<template>
  <BaseDialog
    :show="show"
    :title="t('admin.accounts.quotaEstimate.settingsTitle')"
    width="narrow"
    @close="emit('close')"
  >
    <div class="space-y-5">
      <div class="rounded-lg border border-blue-100 bg-blue-50/70 px-3 py-2.5 text-xs leading-relaxed text-blue-800 dark:border-blue-900/60 dark:bg-blue-950/30 dark:text-blue-200">
        <p>{{ t('admin.accounts.quotaEstimate.settingsDescription') }}</p>
        <p class="mt-1 font-medium">{{ t('admin.accounts.quotaEstimate.formula') }}</p>
      </div>

      <div class="space-y-4">
        <label class="block">
          <span class="mb-1.5 block text-sm font-medium text-gray-700 dark:text-gray-200">
            {{ t('admin.accounts.quotaEstimate.lowThreshold') }}
          </span>
          <div class="relative">
            <span class="pointer-events-none absolute inset-y-0 left-3 flex items-center text-sm text-gray-400">$</span>
            <input
              v-model.number="lowThreshold"
              data-test="quota-estimate-low-threshold"
              type="number"
              min="0"
              step="0.01"
              class="input w-full pl-7"
              inputmode="decimal"
            />
          </div>
          <span class="mt-1 block text-xs text-gray-500 dark:text-gray-400">
            {{ t('admin.accounts.quotaEstimate.lowThresholdHint') }}
          </span>
        </label>

        <label class="block">
          <span class="mb-1.5 block text-sm font-medium text-gray-700 dark:text-gray-200">
            {{ t('admin.accounts.quotaEstimate.highThreshold') }}
          </span>
          <div class="relative">
            <span class="pointer-events-none absolute inset-y-0 left-3 flex items-center text-sm text-gray-400">$</span>
            <input
              v-model.number="highThreshold"
              data-test="quota-estimate-high-threshold"
              type="number"
              min="0"
              step="0.01"
              class="input w-full pl-7"
              inputmode="decimal"
            />
          </div>
          <span class="mt-1 block text-xs text-gray-500 dark:text-gray-400">
            {{ t('admin.accounts.quotaEstimate.highThresholdHint') }}
          </span>
        </label>
      </div>

      <p
        v-if="saveAttempted && validationError"
        data-test="quota-estimate-validation-error"
        class="text-sm text-red-600 dark:text-red-400"
      >
        {{ validationError }}
      </p>
    </div>

    <template #footer>
      <div class="flex justify-end gap-3">
        <button type="button" class="btn btn-secondary" :disabled="saving" @click="emit('close')">
          {{ t('common.cancel') }}
        </button>
        <button
          type="button"
          data-test="quota-estimate-save"
          class="btn btn-primary"
          :disabled="saving"
          @click="save"
        >
          {{ saving ? t('admin.accounts.quotaEstimate.saving') : t('common.save') }}
        </button>
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { adminAPI } from '@/api/admin'
import type { AccountQuotaEstimateSettings } from '@/api/admin/settings'
import { useAppStore } from '@/stores/app'
import { extractApiErrorMessage } from '@/utils/apiError'
import BaseDialog from '@/components/common/BaseDialog.vue'

type NumericInputValue = number | string | null

const props = defineProps<{
  show: boolean
  settings: AccountQuotaEstimateSettings
}>()

const emit = defineEmits<{
  close: []
  saved: [settings: AccountQuotaEstimateSettings]
}>()

const { t } = useI18n()
const appStore = useAppStore()
const lowThreshold = ref<NumericInputValue>(null)
const highThreshold = ref<NumericInputValue>(null)
const saving = ref(false)
const saveAttempted = ref(false)

const toFiniteNumber = (value: NumericInputValue): number | null => {
  if (typeof value === 'number') return Number.isFinite(value) ? value : null
  if (typeof value !== 'string' || value.trim() === '') return null
  const parsed = Number(value)
  return Number.isFinite(parsed) ? parsed : null
}

const parsedThresholds = computed(() => ({
  low: toFiniteNumber(lowThreshold.value),
  high: toFiniteNumber(highThreshold.value)
}))

const validationError = computed(() => {
  const { low, high } = parsedThresholds.value
  if (low === null || high === null || low < 0 || high < 0) {
    return t('admin.accounts.quotaEstimate.invalidThreshold')
  }
  if (low >= high) {
    return t('admin.accounts.quotaEstimate.thresholdOrderError')
  }
  return ''
})

const resetForm = () => {
  lowThreshold.value = props.settings.low_quality_threshold_usd
  highThreshold.value = props.settings.high_quality_threshold_usd
  saveAttempted.value = false
}

watch(
  () => props.show,
  (show) => {
    if (show) resetForm()
  },
  { immediate: true }
)

watch(
  () => props.settings,
  () => {
    if (props.show && !saving.value) resetForm()
  },
  { deep: true }
)

const save = async () => {
  saveAttempted.value = true
  if (validationError.value) return

  const { low, high } = parsedThresholds.value
  if (low === null || high === null) return

  saving.value = true
  try {
    const updated = await adminAPI.settings.updateAccountQuotaEstimateSettings({
      low_quality_threshold_usd: low,
      high_quality_threshold_usd: high
    })
    appStore.showSuccess(t('admin.accounts.quotaEstimate.saveSuccess'))
    emit('saved', updated)
    emit('close')
  } catch (error) {
    appStore.showError(
      extractApiErrorMessage(error, t('admin.accounts.quotaEstimate.saveFailed'))
    )
  } finally {
    saving.value = false
  }
}
</script>
