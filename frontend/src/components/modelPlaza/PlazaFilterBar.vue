<template>
  <section class="rounded-lg border border-primary-100 bg-gradient-to-br from-white to-primary-50/40 p-3 shadow-sm dark:border-dark-700 dark:from-dark-900 dark:to-dark-900 sm:p-4">
    <div class="mb-3 flex flex-wrap items-center justify-between gap-2">
      <div class="flex items-center gap-2">
        <span class="flex h-7 w-7 items-center justify-center rounded-md bg-gray-100 text-gray-500 dark:bg-dark-800 dark:text-dark-300">
          <Icon name="filter" size="xs" />
        </span>
        <div>
          <h2 class="text-sm font-semibold text-gray-900 dark:text-white">{{ t('modelPlaza.filters.title') }}</h2>
          <p class="text-[11px] text-gray-400 dark:text-dark-500">
            {{ t('modelPlaza.filters.resultSummary', { groups: resultGroups, models: resultModels }) }}
          </p>
        </div>
      </div>
      <button
        v-if="hasActiveFilters"
        type="button"
        class="inline-flex items-center gap-1 rounded-md px-2 py-1 text-xs font-medium text-gray-500 transition-colors hover:bg-gray-100 hover:text-gray-800 dark:text-dark-400 dark:hover:bg-dark-800 dark:hover:text-white"
        @click="$emit('reset')"
      >
        <Icon name="refresh" size="xs" />
        {{ t('modelPlaza.filters.reset') }}
      </button>
    </div>

    <div class="grid gap-2.5 md:grid-cols-[minmax(220px,1fr)_minmax(160px,0.55fr)_minmax(140px,0.4fr)]">
      <label class="block min-w-0">
        <span class="mb-1 block text-[11px] font-medium text-gray-500 dark:text-dark-400">{{ t('modelPlaza.filters.modelLabel') }}</span>
        <span class="relative block">
          <Icon name="search" size="sm" class="absolute left-3 top-1/2 -translate-y-1/2 text-gray-400 dark:text-dark-500" />
          <input
            :value="search"
            type="search"
            :placeholder="t('modelPlaza.filters.searchPlaceholder')"
            class="input h-9 rounded-md py-1.5 pl-9 pr-9"
            @input="$emit('update:search', ($event.target as HTMLInputElement).value)"
          />
          <button
            v-if="search"
            type="button"
            class="absolute right-2.5 top-1/2 -translate-y-1/2 text-gray-400 transition-colors hover:text-gray-700 dark:text-dark-500 dark:hover:text-gray-200"
            :aria-label="t('modelPlaza.filters.clearSearch')"
            @click="$emit('update:search', '')"
          >
            <Icon name="x" size="xs" class="h-3.5 w-3.5" />
          </button>
        </span>
      </label>

      <label class="block min-w-0">
        <span class="mb-1 block text-[11px] font-medium text-gray-500 dark:text-dark-400">{{ t('modelPlaza.filters.groupLabel') }}</span>
        <Select
          id="model-plaza-group-filter"
          :model-value="groupId"
          :options="groupSelectOptions"
          :placeholder="t('modelPlaza.filters.allGroups')"
          :searchable="true"
          :search-placeholder="t('modelPlaza.filters.searchGroups')"
          :aria-label="t('modelPlaza.filters.groupLabel')"
          @update:model-value="handleGroupChange"
        >
          <template #selected="{ option }">
            <GroupBadge
              v-if="option && option.value !== 'all'"
              :name="(option as unknown as GroupFilterOption).label"
              :platform="(option as unknown as GroupFilterOption).platform"
              :subscription-type="(option as unknown as GroupFilterOption).subscriptionType"
              :rate-multiplier="(option as unknown as GroupFilterOption).rateMultiplier"
              :user-rate-multiplier="(option as unknown as GroupFilterOption).userRateMultiplier"
              :peak-rate-enabled="(option as unknown as GroupFilterOption).peakRateEnabled"
              :peak-start="(option as unknown as GroupFilterOption).peakStart"
              :peak-end="(option as unknown as GroupFilterOption).peakEnd"
              :peak-rate-multiplier="(option as unknown as GroupFilterOption).peakRateMultiplier"
            />
            <span v-else class="flex items-center gap-2 text-sm text-gray-600 dark:text-dark-300">
              <Icon name="grid" size="sm" class="shrink-0 text-gray-400 dark:text-dark-500" />
              <span>{{ option?.label || t('modelPlaza.filters.allGroups') }}</span>
            </span>
          </template>
          <template #option="{ option, selected }">
            <div v-if="option.value === 'all'" class="flex min-w-0 flex-1 items-center justify-between gap-3">
              <span class="flex min-w-0 items-center gap-2 text-sm text-gray-700 dark:text-gray-200">
                <Icon name="grid" size="sm" class="shrink-0 text-gray-400 dark:text-dark-500" />
                <span class="truncate">{{ option.label }}</span>
              </span>
              <Icon v-if="selected" name="check" size="sm" class="shrink-0 text-primary-500" :stroke-width="2" />
            </div>
            <GroupOptionItem
              v-else
              :name="(option as unknown as GroupFilterOption).label"
              :platform="(option as unknown as GroupFilterOption).platform"
              :subscription-type="(option as unknown as GroupFilterOption).subscriptionType"
              :rate-multiplier="(option as unknown as GroupFilterOption).rateMultiplier"
              :user-rate-multiplier="(option as unknown as GroupFilterOption).userRateMultiplier"
              :peak-rate-enabled="(option as unknown as GroupFilterOption).peakRateEnabled"
              :peak-start="(option as unknown as GroupFilterOption).peakStart"
              :peak-end="(option as unknown as GroupFilterOption).peakEnd"
              :peak-rate-multiplier="(option as unknown as GroupFilterOption).peakRateMultiplier"
              :description="(option as unknown as GroupFilterOption).description"
              :selected="selected"
            />
          </template>
        </Select>
      </label>

      <label class="block min-w-0">
        <span class="mb-1 block text-[11px] font-medium text-gray-500 dark:text-dark-400">{{ t('modelPlaza.filters.rateLabel') }}</span>
        <Select
          id="model-plaza-rate-filter"
          :model-value="rate"
          :options="rateSelectOptions"
          :placeholder="t('modelPlaza.filters.allRates')"
          :searchable="false"
          :aria-label="t('modelPlaza.filters.rateLabel')"
          @update:model-value="handleRateChange"
        >
          <template #selected="{ option }">
            <span class="text-sm tabular-nums text-gray-700 dark:text-gray-200">{{ option?.label || t('modelPlaza.filters.allRates') }}</span>
          </template>
          <template #option="{ option, selected }">
            <span class="flex min-w-0 flex-1 items-center justify-between gap-3 text-sm tabular-nums">
              <span class="truncate">{{ option.label }}</span>
              <Icon v-if="selected" name="check" size="sm" class="shrink-0 text-primary-500" :stroke-width="2" />
            </span>
          </template>
        </Select>
      </label>
    </div>

    <!-- 平台保持为带图标的单选带，便于快速识别服务商。 -->
    <div class="mt-3 flex min-w-0 items-center gap-2 border-t border-gray-100 pt-3 dark:border-dark-800">
      <span class="shrink-0 text-[11px] font-medium text-gray-500 dark:text-dark-400">{{ t('modelPlaza.filters.platformLabel') }}</span>
      <div class="flex min-w-0 flex-1 gap-1.5 overflow-x-auto pb-0.5">
        <button
          v-for="p in ['all', ...platforms]"
          :key="`platform-${p}`"
          type="button"
          class="inline-flex shrink-0 items-center gap-1.5 rounded-md px-2.5 py-1.5 text-xs font-medium transition-colors disabled:cursor-not-allowed disabled:opacity-40 disabled:grayscale"
          :class="p === 'all' ? chipClass(platform === 'all') : platform === p ? 'chip-tinted-active' : 'chip-tinted'"
          :style="p === 'all' ? undefined : { '--chip-accent': platformAccentColor(p) }"
          :disabled="p !== 'all' && !platformEnabled(p)"
          @click="$emit('update:platform', p)"
        >
          <PlatformIcon v-if="p !== 'all'" :platform="p as GroupPlatform" size="xs" />
          {{ p === 'all' ? t('modelPlaza.filters.all') : p }}
        </button>
      </div>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import Icon from '@/components/icons/Icon.vue'
import PlatformIcon from '@/components/common/PlatformIcon.vue'
import Select from '@/components/common/Select.vue'
import GroupBadge from '@/components/common/GroupBadge.vue'
import GroupOptionItem from '@/components/common/GroupOptionItem.vue'
import { platformAccentColor } from '@/utils/platformColors'
import type { GroupPlatform, SubscriptionType } from '@/types'

interface GroupFilterOption extends Record<string, unknown> {
  value: number | 'all'
  label: string
  description?: string | null
  platform: GroupPlatform
  subscriptionType: SubscriptionType
  rateMultiplier: number
  userRateMultiplier: number | null
  peakRateEnabled: boolean
  peakStart: string
  peakEnd: string
  peakRateMultiplier: number
  disabled?: boolean
}

const props = defineProps<{
  /** 数据中出现的平台(去重排序后)。 */
  platforms: string[]
  /** 全量分组(含平台与生效倍率),三个维度的置灰联动由此推导。 */
  groups: Array<{
    id: number
    name: string
    description?: string | null
    platform: GroupPlatform
    rate: number
    rateMultiplier?: number
    userRateMultiplier?: number | null
    subscriptionType?: SubscriptionType
    peakRateEnabled?: boolean
    peakStart?: string
    peakEnd?: string
    peakRateMultiplier?: number
  }>
  /** 全量生效倍率去重升序。 */
  rates: number[]
  platform: string
  groupId: number | 'all'
  rate: number | 'all'
  /** 模型名搜索词(纯前端过滤)。 */
  search: string
  resultGroups: number
  resultModels: number
}>()

const emit = defineEmits<{
  'update:platform': [value: string]
  'update:groupId': [value: number | 'all']
  'update:rate': [value: number | 'all']
  'update:search': [value: string]
  reset: []
}>()

const { t } = useI18n()

const hasActiveFilters = computed(
  () => props.platform !== 'all' || props.groupId !== 'all' || props.rate !== 'all' || props.search.trim() !== ''
)

const groupSelectOptions = computed<GroupFilterOption[]>(() => [
  {
    value: 'all',
    label: t('modelPlaza.filters.allGroups'),
    platform: 'openai',
    subscriptionType: 'standard',
    rateMultiplier: 0,
    userRateMultiplier: null,
    peakRateEnabled: false,
    peakStart: '',
    peakEnd: '',
    peakRateMultiplier: 0
  },
  ...props.groups.map((group) => ({
    value: group.id,
    label: group.name,
    description: group.description,
    platform: group.platform,
    subscriptionType: group.subscriptionType ?? 'standard',
    rateMultiplier: group.rateMultiplier ?? group.rate,
    userRateMultiplier: group.userRateMultiplier ?? null,
    peakRateEnabled: group.peakRateEnabled ?? false,
    peakStart: group.peakStart ?? '',
    peakEnd: group.peakEnd ?? '',
    peakRateMultiplier: group.peakRateMultiplier ?? group.rate,
    disabled: !groupEnabled(group)
  }))
])

const rateSelectOptions = computed(() => [
  { value: 'all' as const, label: t('modelPlaza.filters.allRates') },
  ...props.rates.map((value) => ({ value, label: `${value}x`, disabled: !rateEnabled(value) }))
])

function handleGroupChange(value: string | number | boolean | null): void {
  if (value === 'all' || value === null || value === undefined || value === '') {
    emit('update:groupId', 'all')
    return
  }
  emit('update:groupId', Number(value))
}

function handleRateChange(value: string | number | boolean | null): void {
  if (value === 'all' || value === null || value === undefined || value === '') {
    emit('update:rate', 'all')
    return
  }
  emit('update:rate', Number(value))
}

/**
 * 三个维度互为约束(faceted):某选项可点 ⟺ 在「其他两维」当前选择下仍有分组命中。
 * 「全部」永远可点,作为解除本维约束的出口;可点项组合恒有结果,无需选择修正。
 */
function platformEnabled(p: string): boolean {
  return props.groups.some(
    (g) =>
      g.platform === p &&
      (props.groupId === 'all' || g.id === props.groupId) &&
      (props.rate === 'all' || g.rate === props.rate)
  )
}

function groupEnabled(g: { platform: string; rate: number }): boolean {
  return (
    (props.platform === 'all' || g.platform === props.platform) &&
    (props.rate === 'all' || g.rate === props.rate)
  )
}

function rateEnabled(r: number): boolean {
  return props.groups.some(
    (g) =>
      g.rate === r &&
      (props.platform === 'all' || g.platform === props.platform) &&
      (props.groupId === 'all' || g.id === props.groupId)
  )
}

function chipClass(active: boolean): string {
  return active
    ? 'bg-primary-600 text-white shadow-sm dark:bg-primary-500 dark:text-white'
    : 'bg-white text-gray-600 ring-1 ring-inset ring-gray-200 enabled:hover:bg-gray-50 enabled:hover:text-gray-900 enabled:hover:ring-gray-300 dark:bg-dark-800 dark:text-dark-300 dark:ring-dark-700 dark:enabled:hover:text-white'
}
</script>

<style scoped>
/* 平台/分组 chip 的配色统一从 --chip-accent(平台主色)派生,新增平台无需扩展样式。
   激活态与非激活态在模板上互斥挂载,避免选择器优先级互相覆盖。 */
.chip-tinted {
  color: var(--chip-accent);
  color: color-mix(in srgb, var(--chip-accent) 78%, black);
  background-color: color-mix(in srgb, var(--chip-accent) 9%, transparent);
  box-shadow: inset 0 0 0 1px color-mix(in srgb, var(--chip-accent) 25%, transparent);
}

.chip-tinted:not(:disabled):hover {
  background-color: color-mix(in srgb, var(--chip-accent) 16%, transparent);
}

.dark .chip-tinted {
  color: color-mix(in srgb, var(--chip-accent) 72%, white);
  background-color: color-mix(in srgb, var(--chip-accent) 12%, transparent);
  box-shadow: inset 0 0 0 1px color-mix(in srgb, var(--chip-accent) 30%, transparent);
}

.dark .chip-tinted:not(:disabled):hover {
  background-color: color-mix(in srgb, var(--chip-accent) 18%, transparent);
}

.chip-tinted-active {
  color: #fff;
  background-color: var(--chip-accent);
  background-color: color-mix(in srgb, var(--chip-accent) 85%, black);
  box-shadow: 0 1px 2px 0 color-mix(in srgb, var(--chip-accent) 35%, transparent);
}

.chip-tinted-active:not(:disabled):hover {
  background-color: color-mix(in srgb, var(--chip-accent) 75%, black);
}

.dark .chip-tinted-active {
  background-color: color-mix(in srgb, var(--chip-accent) 80%, transparent);
}

.dark .chip-tinted-active:not(:disabled):hover {
  background-color: var(--chip-accent);
}
</style>
