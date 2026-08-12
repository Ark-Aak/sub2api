import type { AccountQuotaEstimateSettings } from '@/api/admin/settings'

export const DEFAULT_ACCOUNT_QUOTA_ESTIMATE_SETTINGS: Readonly<AccountQuotaEstimateSettings> = {
  low_quality_threshold_usd: 100,
  high_quality_threshold_usd: 120
}

export function isAccountQuotaEstimateSettings(
  value: unknown
): value is AccountQuotaEstimateSettings {
  if (typeof value !== 'object' || value === null) return false
  const candidate = value as Partial<AccountQuotaEstimateSettings>
  const low = candidate.low_quality_threshold_usd
  const high = candidate.high_quality_threshold_usd
  return (
    typeof low === 'number' &&
    Number.isFinite(low) &&
    low >= 0 &&
    typeof high === 'number' &&
    Number.isFinite(high) &&
    high >= 0 &&
    low < high
  )
}

export type AccountQuotaEstimateQuality = 'poor' | 'neutral' | 'good'

/**
 * Estimate the full 7-day account quota from the account-billed cost observed
 * in that same window and the upstream utilization percentage.
 */
export function estimateWeeklyQuotaUSD(
  accountBilledCost: number | null | undefined,
  utilizationPercent: number | null | undefined
): number | null {
  if (
    typeof accountBilledCost !== 'number' ||
    typeof utilizationPercent !== 'number' ||
    !Number.isFinite(accountBilledCost) ||
    !Number.isFinite(utilizationPercent) ||
    accountBilledCost <= 0 ||
    utilizationPercent <= 0
  ) {
    return null
  }

  const estimate = accountBilledCost / (utilizationPercent / 100)
  return Number.isFinite(estimate) && estimate > 0 ? estimate : null
}

/** Threshold comparisons are intentionally strict: equal values are neutral. */
export function classifyAccountQuotaEstimate(
  estimateUSD: number | null | undefined,
  settings: AccountQuotaEstimateSettings
): AccountQuotaEstimateQuality {
  if (typeof estimateUSD !== 'number' || !Number.isFinite(estimateUSD)) return 'neutral'
  if (estimateUSD < settings.low_quality_threshold_usd) return 'poor'
  if (estimateUSD > settings.high_quality_threshold_usd) return 'good'
  return 'neutral'
}
