/**
 * Admin Payment API endpoints
 * Handles payment management operations for administrators
 */

import { apiClient } from '../client'
import type {
  DashboardStats,
  PaymentOrder,
  PaymentChannel,
  ProviderInstance,
  BalancePackagePlan,
  UserBalancePackage
} from '@/types/payment'
import type { BasePaginationResponse } from '@/types'

/** Admin-facing payment config returned by GET /admin/payment/config */
export interface AdminPaymentConfig {
  enabled: boolean
  min_amount: number
  max_amount: number
  daily_limit: number
  order_timeout_minutes: number
  max_pending_orders: number
  enabled_payment_types: string[]
  balance_disabled: boolean
  balance_recharge_multiplier: number
  balance_package_usd_to_cny_rate: number
  recharge_fee_rate: number
  recharge_fee_mode: 'multiplier' | 'divisor'
  load_balance_strategy: string
  product_name_prefix: string
  product_name_suffix: string
  help_image_url: string
  help_text: string
}

/** Fields accepted by PUT /admin/payment/config (all optional via pointer semantics) */
export interface UpdatePaymentConfigRequest {
  enabled?: boolean
  min_amount?: number
  max_amount?: number
  daily_limit?: number
  order_timeout_minutes?: number
  max_pending_orders?: number
  enabled_payment_types?: string[]
  balance_disabled?: boolean
  balance_recharge_multiplier?: number
  balance_package_usd_to_cny_rate?: number
  recharge_fee_rate?: number
  recharge_fee_mode?: 'multiplier' | 'divisor'
  load_balance_strategy?: string
  product_name_prefix?: string
  product_name_suffix?: string
  help_image_url?: string
  help_text?: string
}

export interface RefundResult {
  success: boolean
  warning?: string
  require_force?: boolean
  balance_deducted?: number
  package_balance_deducted?: number
  subscription_days_deducted?: number
}

export const adminPaymentAPI = {
  // ==================== Config ====================

  /** Get payment configuration (admin view) */
  getConfig() {
    return apiClient.get<AdminPaymentConfig>('/admin/payment/config')
  },

  /** Update payment configuration */
  updateConfig(data: UpdatePaymentConfigRequest) {
    return apiClient.put('/admin/payment/config', data)
  },

  // ==================== Dashboard ====================

  /** Get payment dashboard statistics */
  getDashboard(days?: number) {
    return apiClient.get<DashboardStats>('/admin/payment/dashboard', {
      params: days ? { days } : undefined
    })
  },

  // ==================== Orders ====================

  /** Get all orders (paginated, with filters) */
  getOrders(params?: {
    page?: number
    page_size?: number
    status?: string
    payment_type?: string
    user_id?: number
    keyword?: string
    start_date?: string
    end_date?: string
    order_type?: string
  }) {
    return apiClient.get<BasePaginationResponse<PaymentOrder>>('/admin/payment/orders', { params })
  },

  /** Get a specific order by ID */
  getOrder(id: number) {
    return apiClient.get<PaymentOrder>(`/admin/payment/orders/${id}`)
  },

  /** Cancel an order (admin) */
  cancelOrder(id: number) {
    return apiClient.post(`/admin/payment/orders/${id}/cancel`)
  },

  /** Retry recharge for a failed order */
  retryRecharge(id: number) {
    return apiClient.post(`/admin/payment/orders/${id}/retry`)
  },

  /** Process a refund */
  refundOrder(id: number, data: { amount: number; reason: string; deduct_balance?: boolean; force?: boolean }) {
    return apiClient.post<RefundResult>(`/admin/payment/orders/${id}/refund`, data)
  },

  /** Query and finalize a pending refund */
  queryRefund(id: number) {
    return apiClient.post<RefundResult>(`/admin/payment/orders/${id}/refund/query`)
  },

  // ==================== Channels ====================

  /** Get all payment channels */
  getChannels() {
    return apiClient.get<PaymentChannel[]>('/admin/payment/channels')
  },

  /** Create a payment channel */
  createChannel(data: Partial<PaymentChannel>) {
    return apiClient.post<PaymentChannel>('/admin/payment/channels', data)
  },

  /** Update a payment channel */
  updateChannel(id: number, data: Partial<PaymentChannel>) {
    return apiClient.put<PaymentChannel>(`/admin/payment/channels/${id}`, data)
  },

  /** Delete a payment channel */
  deleteChannel(id: number) {
    return apiClient.delete(`/admin/payment/channels/${id}`)
  },

  // ==================== Balance Package Plans ====================

  getBalancePackagePlans() {
    return apiClient.get<BalancePackagePlan[]>('/admin/payment/balance-package-plans')
  },

  createBalancePackagePlan(data: Record<string, unknown>) {
    return apiClient.post<BalancePackagePlan>('/admin/payment/balance-package-plans', data)
  },

  updateBalancePackagePlan(id: number, data: Record<string, unknown>) {
    return apiClient.put<BalancePackagePlan>(`/admin/payment/balance-package-plans/${id}`, data)
  },

  deleteBalancePackagePlan(id: number) {
    return apiClient.delete(`/admin/payment/balance-package-plans/${id}`)
  },

  getBalancePackages(params?: {
    page?: number
    page_size?: number
    keyword?: string
    status?: UserBalancePackage['status'] | ''
    plan_id?: number
  }) {
    return apiClient.get<BasePaginationResponse<UserBalancePackage>>('/admin/payment/balance-packages', { params })
  },

  getUserBalancePackages(userId: number) {
    return apiClient.get<UserBalancePackage[]>('/admin/payment/user-balance-packages', {
      params: { user_id: userId }
    })
  },

  grantUserBalancePackage(data: {
    user_id: number
    plan_id: number
    starts_at?: string
    expires_at?: string
    reason: string
  }) {
    return apiClient.post<UserBalancePackage>('/admin/payment/user-balance-packages', data)
  },

  resetUserBalancePackageUsage(id: number, data: {
    daily: boolean
    weekly: boolean
    monthly: boolean
    reason: string
  }) {
    return apiClient.post<UserBalancePackage>(`/admin/payment/user-balance-packages/${id}/reset-usage`, data)
  },

  updateUserBalancePackageExpiry(id: number, data: { expires_at: string; reason: string }) {
    return apiClient.post<UserBalancePackage>(`/admin/payment/user-balance-packages/${id}/update-expiry`, data)
  },

  voidUserBalancePackage(id: number, reason: string) {
    return apiClient.post<UserBalancePackage>(`/admin/payment/user-balance-packages/${id}/void`, { reason })
  },

  restoreUserBalancePackage(id: number, reason: string) {
    return apiClient.post<UserBalancePackage>(`/admin/payment/user-balance-packages/${id}/restore`, { reason })
  },

  // ==================== Provider Instances ====================

  /** Get all provider instances */
  getProviders() {
    return apiClient.get<ProviderInstance[]>('/admin/payment/providers')
  },

  /** Create a provider instance */
  createProvider(data: Partial<ProviderInstance>) {
    return apiClient.post<ProviderInstance>('/admin/payment/providers', data)
  },

  /** Update a provider instance */
  updateProvider(id: number, data: Partial<ProviderInstance>) {
    return apiClient.put<ProviderInstance>(`/admin/payment/providers/${id}`, data)
  },

  /** Delete a provider instance */
  deleteProvider(id: number) {
    return apiClient.delete(`/admin/payment/providers/${id}`)
  }
}

export default adminPaymentAPI
