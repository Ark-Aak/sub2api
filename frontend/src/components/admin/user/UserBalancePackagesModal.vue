<template>
  <BaseDialog
    :show="show"
    :title="t('admin.users.balancePackages.title')"
    width="wide"
    @close="$emit('close')"
  >
    <div v-if="user" class="space-y-5">
      <div class="flex items-center justify-between gap-3 border-b border-gray-200 pb-4 dark:border-dark-700">
        <div class="min-w-0">
          <p class="truncate font-medium text-gray-900 dark:text-white">{{ user.email }}</p>
          <p class="text-sm text-gray-500 dark:text-gray-400">
            {{ t('admin.users.balancePackages.count', { count: packages.length }) }}
          </p>
        </div>
        <button type="button" class="btn btn-primary" @click="toggleGrant">
          <Icon name="plus" size="sm" class="mr-2" />
          {{ t('admin.users.balancePackages.grant') }}
        </button>
      </div>

      <form
        v-if="showGrant"
        class="grid gap-4 border-b border-gray-200 pb-5 dark:border-dark-700 md:grid-cols-2"
        @submit.prevent="submitGrant"
      >
        <div>
          <label class="input-label">{{ t('admin.users.balancePackages.plan') }}</label>
          <select v-model.number="grantForm.planId" class="input" required>
            <option :value="0" disabled>{{ t('admin.users.balancePackages.selectPlan') }}</option>
            <option v-for="plan in plans" :key="plan.id" :value="plan.id">
              {{ plan.name }} (${{ formatAmount(plan.monthly_limit_usd || plan.balance_amount) }} / 30d)
            </option>
          </select>
        </div>
        <div>
          <label class="input-label">{{ t('admin.users.balancePackages.customExpiry') }}</label>
          <input v-model="grantForm.expiresAt" type="datetime-local" class="input" />
        </div>
        <div class="md:col-span-2">
          <label class="input-label">{{ t('admin.users.balancePackages.reason') }}</label>
          <textarea v-model="grantForm.reason" rows="2" maxlength="1000" class="input" required></textarea>
        </div>
        <div class="flex justify-end gap-2 md:col-span-2">
          <button type="button" class="btn btn-secondary" @click="showGrant = false">
            {{ t('common.cancel') }}
          </button>
          <button type="submit" class="btn btn-primary" :disabled="submitting || grantForm.planId <= 0 || !grantForm.reason.trim()">
            {{ t('common.confirm') }}
          </button>
        </div>
      </form>

      <div v-if="loading" class="py-12 text-center text-sm text-gray-500">
        {{ t('common.loading') }}
      </div>
      <div v-else-if="packages.length === 0" class="py-12 text-center text-sm text-gray-500">
        {{ t('admin.users.balancePackages.empty') }}
      </div>
      <div v-else class="overflow-x-auto">
        <table class="min-w-full text-sm">
          <thead>
            <tr class="border-b border-gray-200 text-left text-gray-600 dark:border-dark-700 dark:text-gray-400">
              <th class="px-3 py-2 font-medium">{{ t('admin.users.balancePackages.package') }}</th>
              <th class="px-3 py-2 font-medium">{{ t('admin.users.balancePackages.effective') }}</th>
              <th class="px-3 py-2 font-medium">{{ t('admin.users.balancePackages.usage') }}</th>
              <th class="px-3 py-2 font-medium">{{ t('admin.users.balancePackages.expiry') }}</th>
              <th class="px-3 py-2 text-right font-medium">{{ t('admin.users.columns.actions') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr
              v-for="pkg in packages"
              :key="pkg.id"
              class="border-b border-gray-100 align-top dark:border-dark-800"
              :class="selectedPackage?.id === pkg.id ? 'bg-gray-50 dark:bg-dark-800/60' : ''"
            >
              <td class="px-3 py-3">
                <p class="font-medium text-gray-900 dark:text-white">{{ pkg.name }}</p>
                <span :class="statusClass(pkg.status)" class="mt-1 inline-flex rounded-full px-2 py-0.5 text-xs font-medium">
                  {{ statusLabel(pkg.status) }}
                </span>
              </td>
              <td class="whitespace-nowrap px-3 py-3 text-gray-800 dark:text-gray-200">
                ${{ formatAmount(pkg.effective_available) }}
              </td>
              <td class="whitespace-nowrap px-3 py-3 text-xs text-gray-600 dark:text-gray-400">
                <p>{{ t('admin.users.balancePackages.dailyShort') }} {{ formatUsage(pkg.daily_usage_usd, pkg.daily_limit_usd) }}</p>
                <p>{{ t('admin.users.balancePackages.weeklyShort') }} {{ formatUsage(pkg.weekly_usage_usd, pkg.weekly_limit_usd) }}</p>
                <p>{{ t('admin.users.balancePackages.monthlyShort') }} {{ formatUsage(pkg.monthly_usage_usd, pkg.monthly_limit_usd) }}</p>
              </td>
              <td class="whitespace-nowrap px-3 py-3 text-gray-600 dark:text-gray-400">
                {{ formatDateTime(pkg.expires_at) }}
              </td>
              <td class="px-3 py-3">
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

      <form
        v-if="selectedPackage && action"
        class="space-y-4 border-t border-gray-200 pt-5 dark:border-dark-700"
        @submit.prevent="submitAction"
      >
        <div class="flex items-center justify-between gap-3">
          <h3 class="text-sm font-semibold text-gray-900 dark:text-white">
            {{ actionTitle }} · {{ selectedPackage.name }}
          </h3>
          <button type="button" class="icon-action" :title="t('common.close')" @click="closeAction">
            <Icon name="x" size="sm" />
          </button>
        </div>

        <div v-if="action === 'reset'" class="flex flex-wrap gap-4">
          <label v-for="window in resetWindows" :key="window.key" class="flex items-center gap-2 text-sm text-gray-700 dark:text-gray-300">
            <input v-model="resetForm[window.key]" type="checkbox" class="h-4 w-4 rounded border-gray-300 text-primary-600" />
            {{ window.label }}
          </label>
        </div>

        <div v-if="action === 'expiry'">
          <label class="input-label">{{ t('admin.users.balancePackages.expiry') }}</label>
          <input v-model="actionForm.expiresAt" type="datetime-local" class="input max-w-sm" required />
        </div>

        <div>
          <label class="input-label">{{ t('admin.users.balancePackages.reason') }}</label>
          <textarea v-model="actionForm.reason" rows="2" maxlength="1000" class="input" required></textarea>
        </div>
        <div class="flex justify-end gap-2">
          <button type="button" class="btn btn-secondary" @click="closeAction">{{ t('common.cancel') }}</button>
          <button type="submit" class="btn" :class="action === 'void' ? 'btn-danger' : 'btn-primary'" :disabled="!canSubmitAction || submitting">
            {{ t('common.confirm') }}
          </button>
        </div>
      </form>
    </div>

    <template #footer>
      <div class="flex justify-end">
        <button type="button" class="btn btn-secondary" @click="$emit('close')">{{ t('common.close') }}</button>
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAppStore } from '@/stores/app'
import { adminPaymentAPI } from '@/api/admin/payment'
import type { AdminUser } from '@/types'
import type { BalancePackagePlan, UserBalancePackage } from '@/types/payment'
import { formatDateTime } from '@/utils/format'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Icon from '@/components/icons/Icon.vue'

type ActionKind = 'reset' | 'expiry' | 'void' | 'restore'

type BalancePackageUser = Pick<AdminUser, 'id' | 'email'>

const props = defineProps<{
  show: boolean
  user: BalancePackageUser | null
  initialPackageId?: number | null
  initialAction?: ActionKind | null
}>()
const emit = defineEmits(['close', 'success'])
const { t } = useI18n()
const appStore = useAppStore()

const loading = ref(false)
const submitting = ref(false)
const showGrant = ref(false)
const packages = ref<UserBalancePackage[]>([])
const plans = ref<BalancePackagePlan[]>([])
const selectedPackage = ref<UserBalancePackage | null>(null)
const action = ref<ActionKind | null>(null)

const grantForm = reactive({ planId: 0, expiresAt: '', reason: '' })
const resetForm = reactive({ daily: true, weekly: true, monthly: true })
const actionForm = reactive({ expiresAt: '', reason: '' })

const resetWindows = computed(() => [
  { key: 'daily' as const, label: t('admin.users.balancePackages.daily') },
  { key: 'weekly' as const, label: t('admin.users.balancePackages.weekly') },
  { key: 'monthly' as const, label: t('admin.users.balancePackages.monthly') }
])

const actionTitle = computed(() => action.value ? t(`admin.users.balancePackages.actions.${action.value}`) : '')
const canSubmitAction = computed(() => {
  if (!action.value || !actionForm.reason.trim()) return false
  if (action.value === 'reset') return resetForm.daily || resetForm.weekly || resetForm.monthly
  if (action.value === 'expiry') return actionForm.expiresAt !== ''
  return true
})

watch(() => props.show, async (visible) => {
  if (visible && props.user) {
    await load()
    const pkg = packages.value.find(item => item.id === props.initialPackageId)
    if (pkg && props.initialAction) openAction(pkg, props.initialAction)
  }
  if (!visible) resetModal()
})

async function load() {
  if (!props.user) return
  loading.value = true
  try {
    const [packageResponse, planResponse] = await Promise.all([
      adminPaymentAPI.getUserBalancePackages(props.user.id),
      adminPaymentAPI.getBalancePackagePlans()
    ])
    packages.value = packageResponse.data || []
    plans.value = planResponse.data || []
  } catch (error: any) {
    appStore.showError(error.response?.data?.detail || t('admin.users.balancePackages.loadFailed'))
  } finally {
    loading.value = false
  }
}

function resetModal() {
  packages.value = []
  plans.value = []
  showGrant.value = false
  grantForm.planId = 0
  grantForm.expiresAt = ''
  grantForm.reason = ''
  closeAction()
}

function toggleGrant() {
  showGrant.value = !showGrant.value
  closeAction()
}

async function submitGrant() {
  if (!props.user || grantForm.planId <= 0 || !grantForm.reason.trim()) return
  submitting.value = true
  try {
    await adminPaymentAPI.grantUserBalancePackage({
      user_id: props.user.id,
      plan_id: grantForm.planId,
      ...(grantForm.expiresAt ? { expires_at: new Date(grantForm.expiresAt).toISOString() } : {}),
      reason: grantForm.reason.trim()
    })
    appStore.showSuccess(t('admin.users.balancePackages.grantSuccess'))
    showGrant.value = false
    grantForm.planId = 0
    grantForm.expiresAt = ''
    grantForm.reason = ''
    await load()
    emit('success')
  } catch (error: any) {
    appStore.showError(error.response?.data?.detail || t('admin.users.balancePackages.operationFailed'))
  } finally {
    submitting.value = false
  }
}

function openAction(pkg: UserBalancePackage, kind: ActionKind) {
  showGrant.value = false
  selectedPackage.value = pkg
  action.value = kind
  resetForm.daily = true
  resetForm.weekly = true
  resetForm.monthly = true
  actionForm.expiresAt = toDateTimeLocal(pkg.expires_at)
  actionForm.reason = ''
}

function closeAction() {
  selectedPackage.value = null
  action.value = null
  actionForm.reason = ''
}

async function submitAction() {
  const pkg = selectedPackage.value
  const kind = action.value
  if (!pkg || !kind || !canSubmitAction.value) return
  submitting.value = true
  const reason = actionForm.reason.trim()
  try {
    if (kind === 'reset') {
      await adminPaymentAPI.resetUserBalancePackageUsage(pkg.id, { ...resetForm, reason })
    } else if (kind === 'expiry') {
      await adminPaymentAPI.updateUserBalancePackageExpiry(pkg.id, {
        expires_at: new Date(actionForm.expiresAt).toISOString(), reason
      })
    } else if (kind === 'void') {
      await adminPaymentAPI.voidUserBalancePackage(pkg.id, reason)
    } else {
      await adminPaymentAPI.restoreUserBalancePackage(pkg.id, reason)
    }
    appStore.showSuccess(t('admin.users.balancePackages.operationSuccess'))
    closeAction()
    await load()
    emit('success')
  } catch (error: any) {
    appStore.showError(error.response?.data?.detail || t('admin.users.balancePackages.operationFailed'))
  } finally {
    submitting.value = false
  }
}

function formatAmount(value: number): string {
  return Number(value || 0).toFixed(8).replace(/\.?0+$/, '') || '0'
}

function formatUsage(usage: number, limit?: number | null): string {
  const used = formatAmount(usage)
  return limit == null ? used : `${used} / ${formatAmount(limit)}`
}

function toDateTimeLocal(value: string): string {
  const date = new Date(value)
  const offset = date.getTimezoneOffset() * 60_000
  return new Date(date.getTime() - offset).toISOString().slice(0, 16)
}

function statusLabel(status: UserBalancePackage['status']): string {
  return t(`admin.users.balancePackages.status.${status}`)
}

function statusClass(status: UserBalancePackage['status']): string {
  if (status === 'active') return 'bg-emerald-100 text-emerald-700 dark:bg-emerald-900/30 dark:text-emerald-300'
  if (status === 'voided' || status === 'refunded') return 'bg-red-100 text-red-700 dark:bg-red-900/30 dark:text-red-300'
  return 'bg-gray-100 text-gray-700 dark:bg-dark-700 dark:text-gray-300'
}
</script>

<style scoped>
.icon-action {
  @apply inline-flex h-8 w-8 items-center justify-center rounded-md text-gray-500 transition-colors hover:bg-gray-100 hover:text-gray-900 dark:text-gray-400 dark:hover:bg-dark-700 dark:hover:text-white;
}
</style>
