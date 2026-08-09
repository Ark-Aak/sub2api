<template>
  <div class="mt-3">
    <label class="block text-xs font-medium text-gray-500 dark:text-gray-400">
      {{ t('admin.channels.form.endpointRestrictions.label') }}
    </label>
    <button
      type="button"
      data-testid="endpoint-restriction-trigger"
      class="mt-1 flex w-full items-center justify-between gap-3 rounded border border-gray-200 bg-white px-3 py-2 text-left text-sm transition-colors hover:border-primary-300 dark:border-dark-600 dark:bg-dark-700 dark:hover:border-primary-700"
      :aria-expanded="expanded"
      @click="expanded = !expanded"
    >
      <span class="min-w-0">
        <span class="block font-medium text-gray-700 dark:text-gray-200">{{ summary }}</span>
        <span class="mt-0.5 block text-xs text-gray-400 dark:text-gray-500">
          {{ t('admin.channels.form.endpointRestrictions.hint') }}
        </span>
      </span>
      <Icon
        name="chevronDown"
        size="sm"
        class="shrink-0 text-gray-400 transition-transform"
        :class="expanded ? 'rotate-180' : ''"
      />
    </button>

    <div
      v-if="expanded"
      data-testid="endpoint-restriction-options"
      class="mt-2 rounded border border-gray-200 bg-white p-2 dark:border-dark-600 dark:bg-dark-700"
    >
      <div class="mb-2 flex items-center justify-between gap-2 px-1">
        <span class="text-xs text-gray-500 dark:text-gray-400">
          {{ t('admin.channels.form.endpointRestrictions.selectionHint') }}
        </span>
        <button
          v-if="modelValue.length > 0"
          type="button"
          data-testid="endpoint-restriction-clear"
          class="shrink-0 text-xs font-medium text-primary-600 hover:text-primary-700 dark:text-primary-400"
          @click="emit('update:modelValue', [])"
        >
          {{ t('admin.channels.form.endpointRestrictions.allowAll') }}
        </button>
      </div>

      <div class="grid gap-1 sm:grid-cols-2">
        <label
          v-for="endpoint in channelModelEndpoints"
          :key="endpoint"
          class="flex cursor-pointer items-start gap-2 rounded px-2 py-2 hover:bg-gray-50 dark:hover:bg-dark-600"
        >
          <input
            type="checkbox"
            class="mt-0.5 h-4 w-4 shrink-0 rounded border-gray-300 text-primary-600 focus:ring-primary-500 dark:border-dark-500 dark:bg-dark-700"
            :data-testid="`endpoint-option-${endpoint}`"
            :checked="modelValue.includes(endpoint)"
            @change="toggle(endpoint)"
          />
          <span class="min-w-0">
            <span class="block text-xs font-medium text-gray-700 dark:text-gray-200">
              {{ t(`admin.channels.form.endpointRestrictions.options.${endpoint}.label`) }}
            </span>
            <span class="mt-0.5 block text-xs leading-4 text-gray-400 dark:text-gray-500">
              {{ t(`admin.channels.form.endpointRestrictions.options.${endpoint}.description`) }}
            </span>
          </span>
        </label>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import Icon from '@/components/icons/Icon.vue'
import {
  channelModelEndpoints,
  type ChannelModelEndpoint
} from '@/api/admin/channels'

const props = defineProps<{
  modelValue: ChannelModelEndpoint[]
}>()

const emit = defineEmits<{
  'update:modelValue': [value: ChannelModelEndpoint[]]
}>()

const { t } = useI18n()
const expanded = ref(false)

const summary = computed(() => props.modelValue.length === 0
  ? t('admin.channels.form.endpointRestrictions.allEndpoints')
  : t('admin.channels.form.endpointRestrictions.selected', { count: props.modelValue.length }))

function toggle(endpoint: ChannelModelEndpoint) {
  const selected = new Set(props.modelValue)
  if (selected.has(endpoint)) {
    selected.delete(endpoint)
  } else {
    selected.add(endpoint)
  }
  emit('update:modelValue', channelModelEndpoints.filter(item => selected.has(item)))
}
</script>
