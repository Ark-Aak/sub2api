<template>
  <AppLayout>
    <div class="space-y-5">
      <div class="grid grid-cols-1 gap-3 sm:grid-cols-3">
        <div class="card p-4">
          <p class="text-xs font-medium text-gray-500 dark:text-gray-400">{{ t('usageRanking.totalTokens') }}</p>
          <p class="mt-1 text-xl font-semibold tabular-nums text-gray-900 dark:text-white">{{ formatCompactNumber(result.total_tokens) }}</p>
        </div>
        <div class="card p-4">
          <p class="text-xs font-medium text-gray-500 dark:text-gray-400">{{ t('usageRanking.totalRequests') }}</p>
          <p class="mt-1 text-xl font-semibold tabular-nums text-gray-900 dark:text-white">{{ formatCompactNumber(result.total_requests) }}</p>
        </div>
        <div class="card p-4">
          <p class="text-xs font-medium text-gray-500 dark:text-gray-400">{{ t('usageRanking.totalCost') }}</p>
          <p class="mt-1 text-xl font-semibold tabular-nums text-gray-900 dark:text-white">${{ result.total_actual_cost.toFixed(4) }}</p>
        </div>
      </div>

      <div class="card p-4">
        <div class="flex flex-wrap items-center gap-4">
          <div class="flex items-center gap-2">
            <span class="text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('usageRanking.timeRange') }}</span>
            <DateRangePicker
              v-model:start-date="startDate"
              v-model:end-date="endDate"
              @change="loadRanking"
            />
          </div>
          <div class="flex items-center gap-2 sm:ml-auto">
            <span class="text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('usageRanking.showTop') }}</span>
            <Select v-model="limit" :options="limitOptions" class="w-28" @change="loadRanking" />
            <button
              type="button"
              class="btn btn-secondary px-3"
              :disabled="loading"
              :title="t('common.refresh')"
              @click="loadRanking"
            >
              <Icon name="refresh" size="md" :class="loading ? 'animate-spin' : ''" />
            </button>
          </div>
        </div>
      </div>

      <div class="card overflow-hidden">
        <DataTable :columns="columns" :data="result.ranking" :loading="loading">
          <template #cell-rank="{ value }">
            <span
              :class="[
                'inline-flex h-7 min-w-7 items-center justify-center rounded-md px-1.5 text-sm font-semibold tabular-nums',
                rankClass(Number(value))
              ]"
            >
              {{ value }}
            </span>
          </template>

          <template #cell-user="{ row }">
            <div class="flex min-w-0 items-center gap-3">
              <img
                v-if="row.avatar_url"
                :src="row.avatar_url"
                :alt="row.display_name"
                class="h-9 w-9 flex-shrink-0 rounded-full border border-gray-200 object-cover dark:border-dark-600"
                loading="lazy"
              />
              <span
                v-else
                class="flex h-9 w-9 flex-shrink-0 items-center justify-center rounded-full bg-gray-100 text-sm font-semibold text-gray-600 dark:bg-dark-700 dark:text-gray-300"
              >
                {{ displayInitial(row.display_name) }}
              </span>
              <div class="min-w-0">
                <span class="block truncate font-medium text-gray-900 dark:text-white">{{ row.display_name }}</span>
                <span v-if="row.user_id === currentUserId" class="text-xs font-medium text-primary-600 dark:text-primary-400">
                  {{ t('usageRanking.you') }}
                </span>
              </div>
            </div>
          </template>

          <template #cell-requests="{ value }">
            <span class="tabular-nums text-gray-700 dark:text-gray-300">{{ formatCompactNumber(Number(value)) }}</span>
          </template>
          <template #cell-input_tokens="{ value }"><span class="tabular-nums">{{ formatCompactNumber(Number(value)) }}</span></template>
          <template #cell-output_tokens="{ value }"><span class="tabular-nums">{{ formatCompactNumber(Number(value)) }}</span></template>
          <template #cell-cache_tokens="{ row }"><span class="tabular-nums">{{ formatCompactNumber(row.cache_creation_tokens + row.cache_read_tokens) }}</span></template>
          <template #cell-total_tokens="{ value }">
            <span class="font-semibold tabular-nums text-gray-900 dark:text-white">{{ formatCompactNumber(Number(value)) }}</span>
          </template>
          <template #cell-actual_cost="{ value }">
            <span class="tabular-nums text-gray-700 dark:text-gray-300">${{ Number(value).toFixed(4) }}</span>
          </template>

          <template #empty>
            <EmptyState
              :title="t('usageRanking.empty')"
              :description="t('usageRanking.emptyHint')"
              icon="chart"
            />
          </template>
        </DataTable>
      </div>
    </div>
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { usageAPI } from '@/api'
import type { UsageRankingResponse } from '@/types'
import type { Column } from '@/components/common/types'
import AppLayout from '@/components/layout/AppLayout.vue'
import DataTable from '@/components/common/DataTable.vue'
import DateRangePicker from '@/components/common/DateRangePicker.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import Select from '@/components/common/Select.vue'
import Icon from '@/components/icons/Icon.vue'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import { extractApiErrorMessage } from '@/utils/apiError'
import { formatCompactNumber } from '@/utils/format'

const { t } = useI18n()
const appStore = useAppStore()
const authStore = useAuthStore()
const currentUserId = computed(() => authStore.user?.id ?? 0)
const loading = ref(false)
const limit = ref(20)
let abortController: AbortController | null = null

function formatLocalDate(date: Date): string {
  const year = date.getFullYear()
  const month = String(date.getMonth() + 1).padStart(2, '0')
  const day = String(date.getDate()).padStart(2, '0')
  return `${year}-${month}-${day}`
}

const today = formatLocalDate(new Date())
const startDate = ref(today)
const endDate = ref(today)
const result = reactive<UsageRankingResponse>({
  ranking: [],
  total_requests: 0,
  total_tokens: 0,
  total_actual_cost: 0,
  start_date: today,
  end_date: today,
  limit: 20
})

const limitOptions = computed(() => [20, 50, 100].map(value => ({
  value,
  label: t('usageRanking.topCount', { count: value })
})))

const columns = computed<Column[]>(() => [
  { key: 'rank', label: t('usageRanking.columns.rank'), sortable: false },
  { key: 'user', label: t('usageRanking.columns.user'), sortable: false },
  { key: 'requests', label: t('usageRanking.columns.requests'), sortable: false },
  { key: 'input_tokens', label: t('usageRanking.columns.input'), sortable: false },
  { key: 'output_tokens', label: t('usageRanking.columns.output'), sortable: false },
  { key: 'cache_tokens', label: t('usageRanking.columns.cache'), sortable: false },
  { key: 'total_tokens', label: t('usageRanking.columns.total'), sortable: false },
  { key: 'actual_cost', label: t('usageRanking.columns.cost'), sortable: false }
])

function rankClass(rank: number): string {
  if (rank === 1) return 'bg-amber-100 text-amber-800 dark:bg-amber-900/30 dark:text-amber-300'
  if (rank === 2) return 'bg-gray-200 text-gray-700 dark:bg-dark-600 dark:text-gray-200'
  if (rank === 3) return 'bg-orange-100 text-orange-800 dark:bg-orange-900/25 dark:text-orange-300'
  return 'bg-gray-100 text-gray-500 dark:bg-dark-700 dark:text-gray-400'
}

function displayInitial(name: string): string {
  return Array.from(name.trim())[0]?.toUpperCase() || '#'
}

async function loadRanking() {
  abortController?.abort()
  const controller = new AbortController()
  abortController = controller
  loading.value = true
  try {
    const data = await usageAPI.getRanking(
      {
        start_date: startDate.value,
        end_date: endDate.value,
        limit: limit.value,
        timezone: Intl.DateTimeFormat().resolvedOptions().timeZone
      },
      { signal: controller.signal }
    )
    if (controller.signal.aborted || abortController !== controller) return
    Object.assign(result, data)
  } catch (error: unknown) {
    const requestError = error as { name?: string; code?: string }
    if (requestError.name === 'AbortError' || requestError.code === 'ERR_CANCELED') return
    appStore.showError(extractApiErrorMessage(error, t('usageRanking.loadFailed')))
  } finally {
    if (abortController === controller) {
      loading.value = false
      abortController = null
    }
  }
}

onMounted(loadRanking)
onBeforeUnmount(() => abortController?.abort())
</script>
