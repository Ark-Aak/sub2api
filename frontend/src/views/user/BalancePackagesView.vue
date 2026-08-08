<template>
  <AppLayout>
    <div class="mx-auto max-w-6xl space-y-6" data-testid="balance-packages-page">
      <div class="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h2 class="text-lg font-semibold text-gray-900 dark:text-white">
            {{ t('balancePackages.title') }}
          </h2>
          <p class="mt-1 text-sm text-gray-500 dark:text-dark-400">
            {{ t('balancePackages.deductionOrder') }}
          </p>
        </div>
        <div class="flex items-center gap-2">
          <button type="button" class="btn btn-secondary" :disabled="loading" @click="loadPackages">
            <Icon name="refresh" size="sm" />
            <span>{{ t('common.refresh') }}</span>
          </button>
          <router-link to="/purchase?tab=balance_package" class="btn btn-primary">
            <Icon name="plus" size="sm" />
            <span>{{ t('balancePackages.buy') }}</span>
          </router-link>
        </div>
      </div>

      <div v-if="loading && packages.length === 0" class="py-20 text-center text-sm text-gray-500 dark:text-dark-400">
        {{ t('common.loading') }}
      </div>

      <div v-else-if="error && packages.length === 0" class="border-y border-gray-200 py-16 text-center dark:border-dark-700">
        <Icon name="exclamationCircle" size="lg" class="mx-auto text-red-500" />
        <p class="mt-3 text-sm text-gray-600 dark:text-gray-300">{{ t('balancePackages.loadFailed') }}</p>
        <button type="button" class="btn btn-secondary mt-4" @click="loadPackages">
          {{ t('balancePackages.retry') }}
        </button>
      </div>

      <div v-else-if="packages.length === 0" class="border-y border-gray-200 py-16 text-center dark:border-dark-700">
        <Icon name="creditCard" size="xl" class="mx-auto text-gray-400 dark:text-dark-500" />
        <p class="mt-3 font-medium text-gray-800 dark:text-gray-200">{{ t('balancePackages.empty') }}</p>
        <router-link to="/purchase?tab=balance_package" class="btn btn-primary mt-4">
          {{ t('balancePackages.buy') }}
        </router-link>
      </div>

      <div v-else class="grid gap-4 md:grid-cols-2 xl:grid-cols-3">
        <article
          v-for="balancePackage in packages"
          :key="balancePackage.id"
          class="card flex min-w-0 flex-col p-5"
          data-testid="balance-package-card"
        >
          <div class="flex items-start justify-between gap-3">
            <div class="min-w-0">
              <h3 class="break-words text-base font-semibold text-gray-900 dark:text-white">
                {{ balancePackage.name }}
              </h3>
              <p class="mt-1 text-xs text-gray-500 dark:text-dark-400">#{{ balancePackage.id }}</p>
            </div>
            <span
              class="inline-flex shrink-0 rounded-full px-2 py-0.5 text-xs font-medium"
              :class="balancePackageStatusClass(displayStatus(balancePackage))"
            >
              {{ statusLabel(balancePackage) }}
            </span>
          </div>

          <div class="mt-5">
            <div>
              <p class="text-xs text-gray-500 dark:text-dark-400">{{ t('balancePackages.effectiveAvailable') }}</p>
              <p class="mt-1 text-lg font-semibold text-emerald-700 dark:text-emerald-300">
                {{ formatBalancePackageAmount(balancePackageEffectiveAvailable(balancePackage)) }}
              </p>
            </div>
          </div>

          <div class="mt-5 space-y-3 border-t border-gray-100 pt-4 dark:border-dark-700">
            <div v-for="limit in packageLimits(balancePackage)" :key="limit.key">
              <div class="flex items-center justify-between gap-3 text-xs">
                <span class="text-gray-500 dark:text-dark-400">{{ limit.label }}</span>
                <span class="font-medium text-gray-700 dark:text-gray-300">
                  {{ formatBalancePackageAmount(limit.usage) }} / {{ limit.limit == null ? t('balancePackages.unlimited') : formatBalancePackageAmount(limit.limit) }}
                </span>
              </div>
              <div v-if="limit.limit != null" class="mt-1.5 h-1.5 overflow-hidden rounded-full bg-gray-100 dark:bg-dark-700">
                <div
                  class="h-full rounded-full bg-amber-500"
                  :style="{ width: `${balancePackageLimitProgress(limit.usage, limit.limit)}%` }"
                ></div>
              </div>
              <p v-if="limit.limit != null" class="mt-1 text-[11px] text-gray-400 dark:text-dark-500">
                {{ windowResetLabel(limit.windowStart, limit.durationHours) }}
              </p>
            </div>
          </div>

          <dl class="mt-5 space-y-2 border-t border-gray-100 pt-4 text-xs dark:border-dark-700">
            <div class="flex items-start justify-between gap-4">
              <dt class="shrink-0 text-gray-500 dark:text-dark-400">{{ t('balancePackages.startsAt') }}</dt>
              <dd class="text-right font-medium text-gray-700 dark:text-gray-300">{{ formatPackageDate(balancePackage.starts_at) }}</dd>
            </div>
            <div class="flex items-start justify-between gap-4">
              <dt class="shrink-0 text-gray-500 dark:text-dark-400">{{ t('balancePackages.expiresAt') }}</dt>
              <dd class="text-right font-medium text-gray-700 dark:text-gray-300">{{ formatPackageDate(balancePackage.expires_at) }}</dd>
            </div>
            <div class="flex items-start justify-between gap-4">
              <dt class="shrink-0 text-gray-500 dark:text-dark-400">{{ t('balancePackages.createdAt') }}</dt>
              <dd class="text-right font-medium text-gray-700 dark:text-gray-300">{{ formatPackageDate(balancePackage.created_at) }}</dd>
            </div>
          </dl>
        </article>
      </div>
    </div>
  </AppLayout>
</template>

<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { paymentAPI } from '@/api/payment'
import Icon from '@/components/icons/Icon.vue'
import AppLayout from '@/components/layout/AppLayout.vue'
import type { UserBalancePackage } from '@/types/payment'
import { formatDateTimeToMinute } from '@/utils/format'
import {
  balancePackageDisplayStatus,
  balancePackageEffectiveAvailable,
  balancePackageLimitProgress,
  balancePackageStatusClass,
  formatBalancePackageAmount,
} from '@/utils/balancePackages'

const { t } = useI18n()
const packages = ref<UserBalancePackage[]>([])
const loading = ref(true)
const error = ref(false)

function displayStatus(balancePackage: UserBalancePackage) {
  return balancePackageDisplayStatus(balancePackage)
}

function statusLabel(balancePackage: UserBalancePackage) {
  return t(`balancePackages.status.${displayStatus(balancePackage)}`)
}

function formatPackageDate(value: string) {
  return formatDateTimeToMinute(value) || '-'
}

function packageLimits(balancePackage: UserBalancePackage) {
  return [
    { key: 'daily', label: t('balancePackages.dailyLimit'), usage: balancePackage.daily_usage_usd, limit: balancePackage.daily_limit_usd, windowStart: balancePackage.daily_window_start, durationHours: 24 },
    { key: 'weekly', label: t('balancePackages.weeklyLimit'), usage: balancePackage.weekly_usage_usd, limit: balancePackage.weekly_limit_usd, windowStart: balancePackage.weekly_window_start, durationHours: 24 * 7 },
    { key: 'monthly', label: t('balancePackages.monthlyLimit'), usage: balancePackage.monthly_usage_usd, limit: balancePackage.monthly_limit_usd, windowStart: balancePackage.monthly_window_start, durationHours: 24 * 30 },
  ]
}

function windowResetLabel(windowStart: string | null | undefined, durationHours: number) {
  if (!windowStart) return t('balancePackages.startsOnFirstCharge')
  const resetAt = new Date(windowStart).getTime() + durationHours * 60 * 60 * 1000
  if (!Number.isFinite(resetAt) || resetAt <= Date.now()) return t('balancePackages.resetsOnNextCharge')
  return t('balancePackages.resetsAt', { time: formatPackageDate(new Date(resetAt).toISOString()) })
}

async function loadPackages() {
  loading.value = true
  error.value = false
  try {
    const response = await paymentAPI.getMyBalancePackages()
    packages.value = response.data || []
  } catch {
    error.value = true
  } finally {
    loading.value = false
  }
}

onMounted(loadPackages)
</script>
