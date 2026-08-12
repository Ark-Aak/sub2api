import { describe, expect, it } from 'vitest'
import {
  DEFAULT_ACCOUNT_QUOTA_ESTIMATE_SETTINGS,
  classifyAccountQuotaEstimate,
  estimateWeeklyQuotaUSD,
  isAccountQuotaEstimateSettings
} from '../accountQuotaEstimate'

describe('account quota estimate', () => {
  it('estimates the full weekly quota from account cost and 7d utilization', () => {
    expect(estimateWeeklyQuotaUSD(17, 10)).toBe(170)
    expect(estimateWeeklyQuotaUSD(42, 35)).toBeCloseTo(120)
  })

  it('does not estimate without a positive finite sample', () => {
    expect(estimateWeeklyQuotaUSD(0, 10)).toBeNull()
    expect(estimateWeeklyQuotaUSD(10, 0)).toBeNull()
    expect(estimateWeeklyQuotaUSD(-1, 10)).toBeNull()
    expect(estimateWeeklyQuotaUSD(Number.NaN, 10)).toBeNull()
    expect(estimateWeeklyQuotaUSD(10, Number.POSITIVE_INFINITY)).toBeNull()
  })

  it('uses strict low and high quality thresholds', () => {
    expect(classifyAccountQuotaEstimate(99.99, DEFAULT_ACCOUNT_QUOTA_ESTIMATE_SETTINGS)).toBe('poor')
    expect(classifyAccountQuotaEstimate(100, DEFAULT_ACCOUNT_QUOTA_ESTIMATE_SETTINGS)).toBe('neutral')
    expect(classifyAccountQuotaEstimate(120, DEFAULT_ACCOUNT_QUOTA_ESTIMATE_SETTINGS)).toBe('neutral')
    expect(classifyAccountQuotaEstimate(120.01, DEFAULT_ACCOUNT_QUOTA_ESTIMATE_SETTINGS)).toBe('good')
  })

  it('honors custom thresholds', () => {
    const settings = {
      low_quality_threshold_usd: 80,
      high_quality_threshold_usd: 150
    }
    expect(classifyAccountQuotaEstimate(79, settings)).toBe('poor')
    expect(classifyAccountQuotaEstimate(100, settings)).toBe('neutral')
    expect(classifyAccountQuotaEstimate(151, settings)).toBe('good')
  })

  it('accepts only complete, finite, ordered quota settings responses', () => {
    expect(isAccountQuotaEstimateSettings({
      low_quality_threshold_usd: 100,
      high_quality_threshold_usd: 120
    })).toBe(true)
    expect(isAccountQuotaEstimateSettings(null)).toBe(false)
    expect(isAccountQuotaEstimateSettings({
      low_quality_threshold_usd: '100',
      high_quality_threshold_usd: 120
    })).toBe(false)
    expect(isAccountQuotaEstimateSettings({
      low_quality_threshold_usd: Number.NaN,
      high_quality_threshold_usd: 120
    })).toBe(false)
    expect(isAccountQuotaEstimateSettings({
      low_quality_threshold_usd: 120,
      high_quality_threshold_usd: 120
    })).toBe(false)
  })
})
