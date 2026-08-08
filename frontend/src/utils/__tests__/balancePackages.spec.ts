import { describe, expect, it } from 'vitest'
import type { UserBalancePackage } from '@/types/payment'
import {
  balancePackageDisplayStatus,
  balancePackageEffectiveAvailable,
  balancePackageLimitProgress,
  balancePackageProgress,
  isBalancePackageSpendable,
} from '@/utils/balancePackages'

const now = new Date('2026-08-02T12:00:00Z')

function fixture(overrides: Partial<UserBalancePackage> = {}): UserBalancePackage {
  return {
    id: 1,
    user_id: 2,
    name: 'GPT-Plus',
    status: 'active',
    total_amount: 100,
    remaining_amount: 80,
    effective_available: 10,
    daily_limit_usd: 20,
    weekly_limit_usd: null,
    monthly_limit_usd: 100,
    daily_usage_usd: 10,
    weekly_usage_usd: 20,
    monthly_usage_usd: 30,
    starts_at: '2026-08-01T00:00:00Z',
    expires_at: '2026-09-01T00:00:00Z',
    created_at: '2026-08-01T00:00:00Z',
    updated_at: '2026-08-01T00:00:00Z',
    ...overrides,
  }
}

describe('balance package display helpers', () => {
  it('counts active, started, unexpired packages independently of legacy remaining funds', () => {
    expect(isBalancePackageSpendable(fixture(), now)).toBe(true)
    expect(isBalancePackageSpendable(fixture({ starts_at: '2026-08-03T00:00:00Z' }), now)).toBe(false)
    expect(isBalancePackageSpendable(fixture({ expires_at: '2026-08-02T11:59:59Z' }), now)).toBe(false)
    expect(isBalancePackageSpendable(fixture({ remaining_amount: 0 }), now)).toBe(true)
    expect(isBalancePackageSpendable(fixture({ status: 'voided' }), now)).toBe(false)
  })

  it('derives scheduled and expired display states without using legacy remaining funds', () => {
    expect(balancePackageDisplayStatus(fixture({ starts_at: '2026-08-03T00:00:00Z' }), now)).toBe('scheduled')
    expect(balancePackageDisplayStatus(fixture({ expires_at: '2026-08-02T11:59:59Z' }), now)).toBe('expired')
    expect(balancePackageDisplayStatus(fixture({ remaining_amount: 0 }), now)).toBe('active')
  })

  it('does not expose backend effective amounts for non-spendable packages', () => {
    expect(balancePackageEffectiveAvailable(fixture(), now)).toBe(10)
    expect(balancePackageEffectiveAvailable(fixture({ status: 'voided', effective_available: 80 }), now)).toBe(0)
    expect(balancePackageEffectiveAvailable(fixture({ starts_at: '2026-08-03T00:00:00Z', effective_available: 80 }), now)).toBe(0)
  })

  it('clamps total and rolling-limit progress', () => {
    expect(balancePackageProgress(75, 100)).toBe(25)
    expect(balancePackageProgress(-10, 100)).toBe(100)
    expect(balancePackageLimitProgress(5, 20)).toBe(25)
    expect(balancePackageLimitProgress(30, 20)).toBe(100)
    expect(balancePackageLimitProgress(5, null)).toBe(0)
  })
})
