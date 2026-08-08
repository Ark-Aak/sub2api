<template>
  <div class="space-y-4">
    <!-- 独立页面需要自己的页头；内嵌页面由 AppHeader 提供标题。 -->
    <header v-if="!embedded" class="flex flex-col gap-3 border-b border-primary-100 pb-5 dark:border-dark-700 sm:flex-row sm:items-end sm:justify-between">
      <div>
        <h1 class="text-2xl font-semibold text-gray-950 dark:text-white">{{ t('modelPlaza.title') }}</h1>
        <p class="mt-1 text-sm text-gray-500 dark:text-dark-400">{{ t('modelPlaza.description') }}</p>
      </div>
      <p v-if="response" class="text-xs font-medium text-gray-500 dark:text-dark-400">
        {{ t('modelPlaza.overview', { platforms: platforms.length, groups: totalGroups, models: totalModels }) }}
      </p>
    </header>

    <!-- 全局价格说明(管理员配置,Markdown) -->
    <div
      v-if="descriptionHtml"
      class="plaza-description rounded-lg border border-gray-200 bg-white px-4 py-3 text-sm shadow-sm dark:border-dark-700 dark:bg-dark-900"
      v-html="descriptionHtml"
    ></div>

    <!-- 未登录提示 -->
    <p
      v-if="!isAuthenticated"
      class="flex items-center gap-1.5 rounded-lg border border-primary-100 bg-primary-50/40 px-3 py-2 text-xs text-gray-500 dark:border-dark-700 dark:bg-dark-900 dark:text-dark-400"
    >
      <Icon name="infoCircle" size="xs" class="h-3.5 w-3.5" />
      {{ t('modelPlaza.anonymousHint') }}
    </p>

    <!-- 加载/错误/空 -->
    <div v-if="loading" class="flex min-h-[260px] items-center justify-center rounded-lg border border-gray-200 bg-white dark:border-dark-700 dark:bg-dark-900">
      <div class="h-7 w-7 animate-spin rounded-full border-2 border-primary-600/20 border-t-primary-600 dark:border-primary-400/20 dark:border-t-primary-400"></div>
    </div>
    <div
      v-else-if="error"
      class="rounded-lg border border-red-200 bg-red-50 px-5 py-8 text-center text-sm text-red-600 dark:border-red-500/30 dark:bg-red-500/10 dark:text-red-300"
    >
      {{ t('modelPlaza.loadFailed') }}
    </div>
    <template v-else>
      <!-- 筛选区:平台 → 分组 → 倍率 -->
      <PlazaFilterBar
        :platforms="platforms"
        :groups="groupOptions"
        :rates="rates"
        :platform="selectedPlatform"
        :group-id="selectedGroupId"
        :rate="selectedRate"
        :search="searchQuery"
        :result-groups="filteredGroups.length"
        :result-models="filteredModelCount"
        @update:platform="selectedPlatform = $event"
        @update:group-id="selectedGroupId = $event"
        @update:rate="selectedRate = $event"
        @update:search="searchQuery = $event"
        @reset="resetFilters"
      />

      <!-- 分组目录 + 模型价格工作区。目录只负责页内定位，不改变筛选语义。 -->
      <div v-if="filteredGroups.length > 0" class="grid items-start gap-4 xl:grid-cols-[220px_minmax(0,1fr)]">
        <aside class="min-w-0 rounded-lg border border-primary-100 bg-primary-50/30 p-2 shadow-sm dark:border-dark-700 dark:bg-dark-900 xl:sticky xl:top-20">
          <div class="flex items-center justify-between px-2 py-1.5">
            <h2 class="text-xs font-semibold text-gray-700 dark:text-gray-200">{{ t('modelPlaza.directory') }}</h2>
            <span class="text-[11px] tabular-nums text-gray-400 dark:text-dark-500">{{ filteredGroups.length }}</span>
          </div>
          <nav class="flex gap-1.5 overflow-x-auto pb-1 xl:max-h-[calc(100vh-9rem)] xl:flex-col xl:overflow-y-auto xl:pb-0" :aria-label="t('modelPlaza.directory')">
            <button
              v-for="g in filteredGroups"
              :key="`directory-${g.id}`"
              type="button"
              class="flex min-w-[176px] items-center gap-2 rounded-md px-2.5 py-2 text-left transition-colors hover:bg-gray-100 dark:hover:bg-dark-800 xl:min-w-0"
              @click="scrollToGroup(g.id)"
            >
              <PlatformIcon :platform="g.platform as GroupPlatform" size="sm" class="shrink-0" />
              <span class="min-w-0 flex-1">
                <span class="block truncate text-xs font-medium text-gray-800 dark:text-gray-100">{{ g.name }}</span>
                <span class="mt-0.5 block text-[11px] text-gray-400 dark:text-dark-500">
                  {{ t('modelPlaza.modelCount', { count: g.models.length }) }}
                </span>
              </span>
              <span class="shrink-0 font-mono text-[11px] font-medium text-gray-500 dark:text-dark-400">{{ effectiveRate(g) }}x</span>
            </button>
          </nav>
        </aside>

        <div class="min-w-0 space-y-4">
          <PlazaGroupSection
            v-for="g in filteredGroups"
            :id="`plaza-group-${g.id}`"
            :key="g.id"
            :group="g"
            class="scroll-mt-20"
          />
        </div>
      </div>
      <div
        v-else
        class="rounded-lg border border-dashed border-gray-300 bg-white px-5 py-12 text-center text-sm text-gray-500 dark:border-dark-600 dark:bg-dark-900 dark:text-dark-400"
      >
        {{ filterActive ? t('modelPlaza.noSearchResult') : t('modelPlaza.empty') }}
      </div>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { marked } from 'marked'
import DOMPurify from 'dompurify'
import Icon from '@/components/icons/Icon.vue'
import PlatformIcon from '@/components/common/PlatformIcon.vue'
import PlazaFilterBar from './PlazaFilterBar.vue'
import PlazaGroupSection from './PlazaGroupSection.vue'
import type { ModelPlazaGroup, ModelPlazaResponse } from '@/api/modelPlaza'
import type { GroupPlatform } from '@/types'
import { useAuthStore } from '@/stores/auth'

const props = defineProps<{
  response: ModelPlazaResponse | null
  loading: boolean
  error?: boolean
  /** 后台内嵌形态(AppLayout 内):隐藏页头。 */
  embedded?: boolean
}>()

const { t } = useI18n()
const authStore = useAuthStore()
const isAuthenticated = computed(() => authStore.isAuthenticated)

const selectedPlatform = ref<string>('all')
const selectedGroupId = ref<number | 'all'>('all')
const selectedRate = ref<number | 'all'>('all')
const searchQuery = ref('')

const filterActive = computed(
  () =>
    searchQuery.value.trim() !== '' ||
    selectedPlatform.value !== 'all' ||
    selectedGroupId.value !== 'all' ||
    selectedRate.value !== 'all'
)

const descriptionHtml = computed(() => {
  const md = props.response?.description?.trim()
  if (!md) return ''
  return DOMPurify.sanitize(marked.parse(md) as string)
})

/** 生效倍率 = 用户专属倍率 ?? 分组默认倍率。 */
function effectiveRate(g: ModelPlazaGroup): number {
  return g.user_rate_multiplier ?? g.rate_multiplier
}

const platforms = computed(() =>
  [...new Set((props.response?.groups ?? []).map((g) => g.platform).filter(Boolean))].sort()
)

const totalGroups = computed(() => props.response?.groups.length ?? 0)
const totalModels = computed(() =>
  (props.response?.groups ?? []).reduce((count, group) => count + group.models.length, 0)
)

const groupOptions = computed(() =>
  (props.response?.groups ?? []).map((g) => ({
    id: g.id,
    name: g.name,
    description: g.description,
    platform: g.platform as GroupPlatform,
    rate: effectiveRate(g),
    rateMultiplier: g.rate_multiplier,
    userRateMultiplier: g.user_rate_multiplier ?? null,
    subscriptionType: g.subscription_type as 'standard' | 'subscription',
    peakRateEnabled: g.peak_rate_enabled,
    peakStart: g.peak_start,
    peakEnd: g.peak_end,
    peakRateMultiplier: g.peak_rate_multiplier
  }))
)

/** 全量生效倍率;当前组合下不可用的项由 FilterBar 置灰而非隐藏。 */
const rates = computed(() =>
  [...new Set((props.response?.groups ?? []).map(effectiveRate))].sort((a, b) => a - b)
)

/** 数据刷新后选中的倍率可能不复存在,重置为全部。 */
watch(rates, (list) => {
  if (selectedRate.value !== 'all' && !list.includes(selectedRate.value)) {
    selectedRate.value = 'all'
  }
})

const filteredGroups = computed(() => {
  let groups = props.response?.groups ?? []
  if (selectedPlatform.value !== 'all') {
    groups = groups.filter((g) => g.platform === selectedPlatform.value)
  }
  if (selectedGroupId.value !== 'all') {
    groups = groups.filter((g) => g.id === selectedGroupId.value)
  }
  if (selectedRate.value !== 'all') {
    groups = groups.filter((g) => effectiveRate(g) === selectedRate.value)
  }
  // 模型名搜索:分组内只留命中的模型,整组无命中则隐藏该分组。
  const q = searchQuery.value.trim().toLowerCase()
  if (q) {
    groups = groups
      .map((g) => ({ ...g, models: g.models.filter((m) => m.name.toLowerCase().includes(q)) }))
      .filter((g) => g.models.length > 0)
  }
  // 专属倍率会改变生效值,不能只依赖后端按默认倍率的排序。
  return [...groups].sort(
    (a, b) => effectiveRate(a) - effectiveRate(b) || a.name.localeCompare(b.name)
  )
})

const filteredModelCount = computed(() =>
  filteredGroups.value.reduce((count, group) => count + group.models.length, 0)
)

function resetFilters(): void {
  selectedPlatform.value = 'all'
  selectedGroupId.value = 'all'
  selectedRate.value = 'all'
  searchQuery.value = ''
}

function scrollToGroup(id: number): void {
  document.getElementById(`plaza-group-${id}`)?.scrollIntoView({ behavior: 'smooth', block: 'start' })
}
</script>

<style scoped>
.plaza-description {
  line-height: 1.7;
  overflow-wrap: anywhere;
}

.plaza-description :deep(h1),
.plaza-description :deep(h2),
.plaza-description :deep(h3) {
  @apply mb-2 mt-3 font-semibold text-gray-900 first:mt-0 dark:text-white;
}

.plaza-description :deep(p) {
  @apply mb-2 text-gray-700 last:mb-0 dark:text-dark-200;
}

.plaza-description :deep(a) {
  @apply text-primary-600 underline underline-offset-4 hover:text-primary-700 dark:text-primary-300;
}

.plaza-description :deep(ul) {
  @apply mb-2 list-disc pl-5;
}

.plaza-description :deep(ol) {
  @apply mb-2 list-decimal pl-5;
}

.plaza-description :deep(li) {
  @apply mb-0.5 text-gray-700 dark:text-dark-200;
}

.plaza-description :deep(code) {
  @apply rounded bg-gray-100 px-1.5 py-0.5 font-mono text-xs dark:bg-dark-800;
}

.plaza-description :deep(blockquote) {
  @apply my-2 border-l-4 border-gray-300 pl-3 text-gray-600 dark:border-dark-600 dark:text-dark-300;
}
</style>
