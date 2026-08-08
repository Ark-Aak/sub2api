<template>
  <AppLayout>
    <TablePageLayout>
      <template #filters>
        <div class="flex flex-wrap items-center gap-3">
          <div class="relative w-full sm:w-72">
            <Icon name="search" size="md" class="absolute left-3 top-1/2 -translate-y-1/2 text-gray-400" />
            <input
              v-model="filters.keyword"
              type="search"
              class="input pl-10"
              :placeholder="t('admin.users.balancePackages.search')"
              @input="scheduleSearch"
              @keyup.enter="applyFilters"
            />
          </div>
          <div class="w-full sm:w-40">
            <Select v-model="filters.status" :options="statusOptions" @change="applyFilters" />
          </div>
          <div class="w-full sm:w-52">
            <Select v-model="filters.planId" :options="planOptions" @change="applyFilters" />
          </div>
          <button
            type="button"
            class="btn btn-secondary h-10 w-10 p-0"
            :title="t('common.refresh')"
            :disabled="loading"
            @click="loadPackages"
          >
            <Icon name="refresh" size="sm" :class="{ 'animate-spin': loading }" />
          </button>
          <span class="text-sm text-gray-500 dark:text-gray-400">
            {{ t('admin.users.balancePackages.totalCount', { count: pagination.total }) }}
          </span>
        </div>
      </template>

      <template #table>
        <div class="table-wrapper">
          <table class="min-w-[1120px]">
            <thead>
              <tr>
                <th>{{ t('admin.users.balancePackages.user') }}</th>
                <th>{{ t('admin.users.balancePackages.package') }}</th>
                <th>{{ t('admin.users.balancePackages.effective') }}</th>
                <th>{{ t('admin.users.balancePackages.usage') }}</th>
                <th>{{ t('admin.users.balancePackages.validity') }}</th>
                <th class="text-right">{{ t('admin.users.columns.actions') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-if="loading && packages.length === 0">
                <td colspan="6" class="py-16 text-center text-gray-500">{{ t('common.loading') }}</td>
              </tr>
              <tr v-else-if="packages.length === 0">
                <td colspan="6" class="py-16 text-center text-gray-500">{{ t('admin.users.balancePackages.emptyAll') }}</td>
              </tr>
              <tr v-for="pkg in packages" v-else :key="pkg.id">
                <td>
                  <p class="font-medium text-gray-900 dark:text-white">{{ pkg.user_username || pkg.user_email || `#${pkg.user_id}` }}</p>
                  <p v-if="pkg.user_email" class="mt-0.5 text-xs text-gray-500 dark:text-gray-400">{{ pkg.user_email }}</p>
                </td>
                <td>
                  <div class="flex items-center gap-2">
                    <p class="font-medium text-gray-900 dark:text-white">{{ pkg.name }}</p>
                    <span :class="statusClass(pkg.status)" class="inline-flex rounded-full px-2 py-0.5 text-xs font-medium">
                      {{ statusLabel(pkg.status) }}
                    </span>
                  </div>
                  <p class="mt-1 text-xs text-gray-500">#{{ pkg.id }}</p>
                </td>
                <td class="whitespace-nowrap">
                  <p class="font-medium text-emerald-700 dark:text-emerald-300">${{ formatAmount(pkg.effective_available) }}</p>
                </td>
                <td class="whitespace-nowrap text-xs leading-5">
                  <p>{{ t('admin.users.balancePackages.dailyShort') }} {{ formatUsage(pkg.daily_usage_usd, pkg.daily_limit_usd) }}</p>
                  <p>{{ t('admin.users.balancePackages.weeklyShort') }} {{ formatUsage(pkg.weekly_usage_usd, pkg.weekly_limit_usd) }}</p>
                  <p>{{ t('admin.users.balancePackages.monthlyShort') }} {{ formatUsage(pkg.monthly_usage_usd, pkg.monthly_limit_usd) }}</p>
                </td>
                <td class="whitespace-nowrap text-xs leading-5">
                  <p>{{ formatDateTime(pkg.starts_at) }}</p>
                  <p class="text-gray-500">{{ formatDateTime(pkg.expires_at) }}</p>
                </td>
                <td>
                  <div class="flex justify-end gap-1">
                    <button type="button" class="icon-action" :title="t('admin.users.balancePackages.resetUsage')" @click="openAction(pkg, 'reset')">
                      <Icon name="refresh" size="sm" />
                    </button>
                    <button type="button" class="icon-action" :title="t('admin.users.balancePackages.changeExpiry')" @click="openAction(pkg, 'expiry')">
                      <Icon name="calendar" size="sm" />
                    </button>
                    <button
                      v-if="pkg.status === 'voided'"
                      type="button"
                      class="icon-action text-emerald-600 dark:text-emerald-400"
                      :title="t('admin.users.balancePackages.restore')"
                      @click="openAction(pkg, 'restore')"
                    >
                      <Icon name="sync" size="sm" />
                    </button>
                    <button
                      v-else-if="pkg.status !== 'refunded'"
                      type="button"
                      class="icon-action text-red-600 dark:text-red-400"
                      :title="t('admin.users.balancePackages.void')"
                      @click="openAction(pkg, 'void')"
                    >
                      <Icon name="ban" size="sm" />
                    </button>
                  </div>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </template>

      <template #pagination>
        <Pagination
          v-if="pagination.total > 0"
          :page="pagination.page"
          :page-size="pagination.pageSize"
          :total="pagination.total"
          @update:page="changePage"
          @update:page-size="changePageSize"
        />
      </template>
    </TablePageLayout>

    <UserBalancePackagesModal
      :show="showManager"
      :user="selectedUser"
      :initial-package-id="selectedPackageId"
      :initial-action="selectedAction"
      @close="closeManager"
      @success="loadPackages"
    />
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { adminPaymentAPI } from '@/api/admin/payment'
import { useAppStore } from '@/stores/app'
import type { BalancePackagePlan, UserBalancePackage } from '@/types/payment'
import { formatDateTime } from '@/utils/format'
import AppLayout from '@/components/layout/AppLayout.vue'
import TablePageLayout from '@/components/layout/TablePageLayout.vue'
import Pagination from '@/components/common/Pagination.vue'
import Select from '@/components/common/Select.vue'
import Icon from '@/components/icons/Icon.vue'
import UserBalancePackagesModal from '@/components/admin/user/UserBalancePackagesModal.vue'

type ActionKind = 'reset' | 'expiry' | 'void' | 'restore'

const { t } = useI18n()
const appStore = useAppStore()
const packages = ref<UserBalancePackage[]>([])
const plans = ref<BalancePackagePlan[]>([])
const loading = ref(false)
const filters = reactive<{ keyword: string; status: UserBalancePackage['status'] | ''; planId: number }>({
  keyword: '', status: '', planId: 0
})
const pagination = reactive({ page: 1, pageSize: 20, total: 0 })
const showManager = ref(false)
const selectedUser = ref<{ id: number; email: string } | null>(null)
const selectedPackageId = ref<number | null>(null)
const selectedAction = ref<ActionKind | null>(null)
let searchTimer: ReturnType<typeof setTimeout> | null = null

const statusOptions = computed(() => [
  { value: '', label: t('admin.users.balancePackages.allStatuses') },
  ...(['active', 'exhausted', 'expired', 'voided', 'refunded'] as const).map(status => ({
    value: status, label: statusLabel(status)
  }))
])
const planOptions = computed(() => [
  { value: 0, label: t('admin.users.balancePackages.allPlans') },
  ...plans.value.map(plan => ({ value: plan.id, label: plan.name }))
])

onMounted(async () => {
  await Promise.all([loadPlans(), loadPackages()])
})
onBeforeUnmount(() => {
  if (searchTimer) clearTimeout(searchTimer)
})

async function loadPlans() {
  try {
    const response = await adminPaymentAPI.getBalancePackagePlans()
    plans.value = response.data || []
  } catch (error: any) {
    appStore.showError(error.response?.data?.detail || t('admin.users.balancePackages.loadFailed'))
  }
}

async function loadPackages() {
  loading.value = true
  try {
    const response = await adminPaymentAPI.getBalancePackages({
      page: pagination.page,
      page_size: pagination.pageSize,
      ...(filters.keyword.trim() ? { keyword: filters.keyword.trim() } : {}),
      ...(filters.status ? { status: filters.status } : {}),
      ...(filters.planId > 0 ? { plan_id: filters.planId } : {})
    })
    packages.value = response.data.items || []
    pagination.total = response.data.total || 0
  } catch (error: any) {
    appStore.showError(error.response?.data?.detail || t('admin.users.balancePackages.loadFailed'))
  } finally {
    loading.value = false
  }
}

function scheduleSearch() {
  if (searchTimer) clearTimeout(searchTimer)
  searchTimer = setTimeout(applyFilters, 300)
}
function applyFilters() {
  pagination.page = 1
  void loadPackages()
}
function changePage(page: number) {
  pagination.page = page
  void loadPackages()
}
function changePageSize(pageSize: number) {
  pagination.pageSize = pageSize
  pagination.page = 1
  void loadPackages()
}
function openAction(pkg: UserBalancePackage, action: ActionKind) {
  selectedUser.value = { id: pkg.user_id, email: pkg.user_email || `#${pkg.user_id}` }
  selectedPackageId.value = pkg.id
  selectedAction.value = action
  showManager.value = true
}
function closeManager() {
  showManager.value = false
  selectedUser.value = null
  selectedPackageId.value = null
  selectedAction.value = null
}
function formatAmount(value: number): string {
  return Number(value || 0).toFixed(8).replace(/\.?0+$/, '') || '0'
}
function formatUsage(usage: number, limit?: number | null): string {
  const used = formatAmount(usage)
  return limit == null ? used : `${used} / ${formatAmount(limit)}`
}
function statusLabel(status: UserBalancePackage['status']): string {
  return t(`admin.users.balancePackages.status.${status}`)
}
function statusClass(status: UserBalancePackage['status']): string {
  if (status === 'active') return 'bg-emerald-100 text-emerald-700 dark:bg-emerald-900/30 dark:text-emerald-300'
  if (status === 'voided' || status === 'refunded') return 'bg-red-100 text-red-700 dark:bg-red-900/30 dark:text-red-300'
  if (status === 'exhausted') return 'bg-amber-100 text-amber-700 dark:bg-amber-900/30 dark:text-amber-300'
  return 'bg-gray-100 text-gray-700 dark:bg-dark-700 dark:text-gray-300'
}
</script>

<style scoped>
.icon-action {
  @apply inline-flex h-8 w-8 items-center justify-center rounded-md text-gray-500 transition-colors hover:bg-gray-100 hover:text-gray-900 dark:text-gray-400 dark:hover:bg-dark-700 dark:hover:text-white;
}
</style>
