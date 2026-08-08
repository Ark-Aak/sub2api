<template>
  <div
    v-if="userId"
    class="balance-package-summary-group relative shrink-0"
    data-testid="balance-package-summary"
  >
    <router-link
      to="/balance-packages"
      class="flex h-9 items-center gap-1.5 rounded-xl bg-emerald-50 px-2.5 text-emerald-700 transition-colors hover:bg-emerald-100 focus:outline-none focus:ring-2 focus:ring-emerald-500 focus:ring-offset-2 dark:bg-emerald-900/20 dark:text-emerald-300 dark:hover:bg-emerald-900/35 dark:focus:ring-offset-dark-900"
      :aria-label="t('balancePackages.headerAria', { count: activeCount })"
    >
      <Icon name="creditCard" size="sm" />
      <span class="text-sm font-semibold tabular-nums" data-testid="active-package-count">
        {{ loading && packages.length === 0 ? '...' : activeCount }}
      </span>
    </router-link>

    <div
      class="balance-package-summary-popover invisible absolute right-0 top-full z-50 w-[min(24rem,calc(100vw-1rem))] pt-2 opacity-0 transition-opacity"
      data-testid="balance-package-popover"
    >
      <div class="overflow-hidden rounded-lg border border-gray-200 bg-white shadow-xl dark:border-dark-700 dark:bg-dark-800">
        <div class="flex items-center justify-between border-b border-gray-100 px-4 py-3 dark:border-dark-700">
          <div>
            <p class="text-sm font-semibold text-gray-900 dark:text-white">
              {{ t('balancePackages.headerTitle') }}
            </p>
            <p class="mt-0.5 text-xs text-gray-500 dark:text-dark-400">
              {{ t('balancePackages.activeCount', { count: activeCount }) }}
            </p>
          </div>
          <router-link
            to="/balance-packages"
            class="text-xs font-medium text-primary-600 hover:text-primary-700 dark:text-primary-400 dark:hover:text-primary-300"
          >
            {{ t('balancePackages.viewAll') }}
          </router-link>
        </div>

        <div v-if="loading && packages.length === 0" class="px-4 py-8 text-center text-sm text-gray-500 dark:text-dark-400">
          {{ t('common.loading') }}
        </div>
        <div v-else-if="error" class="px-4 py-6 text-center">
          <p class="text-sm text-gray-600 dark:text-gray-300">{{ t('balancePackages.loadFailed') }}</p>
          <button type="button" class="mt-2 text-xs font-medium text-primary-600 dark:text-primary-400" @click.prevent="loadPackages">
            {{ t('balancePackages.retry') }}
          </button>
        </div>
        <div v-else-if="packages.length === 0" class="px-4 py-8 text-center text-sm text-gray-500 dark:text-dark-400">
          {{ t('balancePackages.empty') }}
        </div>
        <div v-else class="max-h-[min(28rem,65vh)] divide-y divide-gray-100 overflow-y-auto dark:divide-dark-700">
          <div v-for="balancePackage in packages" :key="balancePackage.id" class="px-4 py-3">
            <div class="flex items-start justify-between gap-3">
              <div class="min-w-0">
                <p class="truncate text-sm font-medium text-gray-900 dark:text-white">
                  {{ balancePackage.name }}
                </p>
                <p class="mt-1 text-xs text-gray-500 dark:text-dark-400">
                  {{ t('balancePackages.expiresAt') }} {{ formatPackageDate(balancePackage.expires_at) }}
                </p>
              </div>
              <span
                class="inline-flex shrink-0 rounded-full px-2 py-0.5 text-xs font-medium"
                :class="balancePackageStatusClass(displayStatus(balancePackage))"
              >
                {{ statusLabel(balancePackage) }}
              </span>
            </div>
            <div class="mt-2 flex items-center justify-between gap-3 text-xs">
              <span class="text-gray-500 dark:text-dark-400">{{ t('balancePackages.effectiveAvailable') }}</span>
              <span class="font-semibold text-emerald-700 dark:text-emerald-300">
                {{ formatBalancePackageAmount(balancePackageEffectiveAvailable(balancePackage)) }}
              </span>
            </div>
            <div class="mt-2 grid grid-cols-3 gap-2 border-t border-gray-100 pt-2 text-xs dark:border-dark-700">
              <div v-for="limit in packageLimits(balancePackage)" :key="limit.key" class="min-w-0">
                <p class="truncate text-gray-500 dark:text-dark-400">{{ limit.label }}</p>
                <p class="mt-0.5 truncate font-medium text-gray-800 dark:text-gray-200" :title="limit.value">
                  {{ limit.value }}
                </p>
                <p v-if="limit.reset" class="mt-0.5 truncate text-[10px] text-gray-400 dark:text-dark-500" :title="limit.reset">
                  {{ limit.reset }}
                </p>
              </div>
            </div>
            <dl class="mt-2 space-y-1 text-xs">
              <div class="flex items-start justify-between gap-3">
                <dt class="shrink-0 text-gray-500 dark:text-dark-400">{{ t('balancePackages.startsAt') }}</dt>
                <dd class="text-right text-gray-700 dark:text-gray-300">{{ formatPackageDate(balancePackage.starts_at) }}</dd>
              </div>
              <div class="flex items-start justify-between gap-3">
                <dt class="shrink-0 text-gray-500 dark:text-dark-400">{{ t('balancePackages.createdAt') }}</dt>
                <dd class="text-right text-gray-700 dark:text-gray-300">{{ formatPackageDate(balancePackage.created_at) }}</dd>
              </div>
            </dl>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { paymentAPI } from '@/api/payment'
import Icon from '@/components/icons/Icon.vue'
import type { UserBalancePackage } from '@/types/payment'
import { formatDateTimeToMinute } from '@/utils/format'
import {
  balancePackageDisplayStatus,
  balancePackageEffectiveAvailable,
  balancePackageStatusClass,
  formatBalancePackageAmount,
  isBalancePackageSpendable,
} from '@/utils/balancePackages'

const props = defineProps<{ userId: number | null | undefined }>()
const { t } = useI18n()
const route = useRoute()
const packages = ref<UserBalancePackage[]>([])
const loading = ref(false)
const error = ref(false)
let requestSequence = 0

const activeCount = computed(() => packages.value.filter(item => isBalancePackageSpendable(item)).length)

function displayStatus(balancePackage: UserBalancePackage) {
  return balancePackageDisplayStatus(balancePackage)
}

function statusLabel(balancePackage: UserBalancePackage) {
  return t(`balancePackages.status.${displayStatus(balancePackage)}`)
}

function formatPackageDate(value: string) {
  return formatDateTimeToMinute(value) || '-'
}

function formatLimit(usage: number, limit?: number | null) {
  return `${formatBalancePackageAmount(usage)} / ${limit == null ? t('balancePackages.unlimited') : formatBalancePackageAmount(limit)}`
}

function packageLimits(balancePackage: UserBalancePackage) {
  return [
    { key: 'daily', label: t('balancePackages.dailyShort'), value: formatLimit(balancePackage.daily_usage_usd, balancePackage.daily_limit_usd), reset: windowResetLabel(balancePackage.daily_window_start, 24, balancePackage.daily_limit_usd) },
    { key: 'weekly', label: t('balancePackages.weeklyShort'), value: formatLimit(balancePackage.weekly_usage_usd, balancePackage.weekly_limit_usd), reset: windowResetLabel(balancePackage.weekly_window_start, 24 * 7, balancePackage.weekly_limit_usd) },
    { key: 'monthly', label: t('balancePackages.monthlyShort'), value: formatLimit(balancePackage.monthly_usage_usd, balancePackage.monthly_limit_usd), reset: windowResetLabel(balancePackage.monthly_window_start, 24 * 30, balancePackage.monthly_limit_usd) },
  ]
}

function windowResetLabel(windowStart: string | null | undefined, durationHours: number, limit?: number | null) {
  if (limit == null) return ''
  if (!windowStart) return t('balancePackages.firstChargeShort')
  const resetAt = new Date(windowStart).getTime() + durationHours * 60 * 60 * 1000
  if (!Number.isFinite(resetAt) || resetAt <= Date.now()) return t('balancePackages.nextChargeShort')
  return formatPackageDate(new Date(resetAt).toISOString())
}

async function loadPackages() {
  if (!props.userId) {
    packages.value = []
    return
  }
  const sequence = ++requestSequence
  loading.value = true
  error.value = false
  try {
    const response = await paymentAPI.getMyBalancePackages()
    if (sequence === requestSequence) packages.value = response.data || []
  } catch {
    if (sequence === requestSequence) error.value = true
  } finally {
    if (sequence === requestSequence) loading.value = false
  }
}

function handleFocus() {
  void loadPackages()
}

function handleVisibilityChange() {
  if (document.visibilityState === 'visible') void loadPackages()
}

watch(() => props.userId, () => void loadPackages(), { immediate: true })
watch(() => route.fullPath, () => void loadPackages())

onMounted(() => {
  window.addEventListener('focus', handleFocus)
  document.addEventListener('visibilitychange', handleVisibilityChange)
})

onBeforeUnmount(() => {
  requestSequence++
  window.removeEventListener('focus', handleFocus)
  document.removeEventListener('visibilitychange', handleVisibilityChange)
})
</script>

<style scoped>
@media (min-width: 768px) and (hover: hover) and (pointer: fine) {
  .balance-package-summary-group:hover .balance-package-summary-popover,
  .balance-package-summary-group:focus-within .balance-package-summary-popover {
    visibility: visible;
    opacity: 1;
  }
}
</style>
