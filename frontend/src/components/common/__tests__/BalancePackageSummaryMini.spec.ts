import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { UserBalancePackage } from '@/types/payment'

const getMyBalancePackages = vi.hoisted(() => vi.fn())

vi.mock('@/api/payment', () => ({
  paymentAPI: { getMyBalancePackages },
}))

vi.mock('vue-router', async () => {
  const actual = await vi.importActual<typeof import('vue-router')>('vue-router')
  return {
    ...actual,
    useRoute: () => ({ fullPath: '/dashboard' }),
  }
})

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: { count?: number }) => params?.count == null ? key : `${key}:${params.count}`,
    }),
  }
})

import BalancePackageSummaryMini from '../BalancePackageSummaryMini.vue'

function fixture(id: number, name: string, overrides: Partial<UserBalancePackage> = {}): UserBalancePackage {
  return {
    id,
    user_id: 9,
    name,
    status: 'active',
    total_amount: 100,
    remaining_amount: 80,
    effective_available: 15,
    daily_limit_usd: 20,
    weekly_limit_usd: null,
    monthly_limit_usd: 100,
    daily_usage_usd: 5,
    weekly_usage_usd: 8,
    monthly_usage_usd: 30,
    starts_at: '2020-01-01T00:00:00Z',
    expires_at: '2099-01-01T00:00:00Z',
    created_at: '2026-08-01T00:00:00Z',
    updated_at: '2026-08-01T00:00:00Z',
    ...overrides,
  }
}

function mountSummary() {
  return mount(BalancePackageSummaryMini, {
    props: { userId: 9 },
    global: {
      stubs: {
        RouterLink: { props: ['to'], template: '<a :href="to"><slot /></a>' },
        Icon: true,
      },
    },
  })
}

beforeEach(() => {
  vi.clearAllMocks()
})

describe('BalancePackageSummaryMini', () => {
  it('counts only spendable packages and lists every package with details', async () => {
    getMyBalancePackages.mockResolvedValue({
      data: [
        fixture(1, 'Active Package'),
        fixture(2, 'Scheduled Package', { starts_at: '2098-01-01T00:00:00Z' }),
        fixture(3, 'Voided Package', { status: 'voided' }),
      ],
    })
    const wrapper = mountSummary()
    await flushPromises()

    expect(wrapper.get('[data-testid="active-package-count"]').text()).toBe('1')
    expect(wrapper.text()).toContain('Active Package')
    expect(wrapper.text()).toContain('Scheduled Package')
    expect(wrapper.text()).toContain('Voided Package')
    expect(wrapper.text()).toContain('balancePackages.dailyShort')
    expect(wrapper.text()).toContain('balancePackages.startsAt')
    expect(wrapper.text()).toContain('balancePackages.createdAt')
    expect(wrapper.get('a').attributes('href')).toBe('/balance-packages')
  })

  it('degrades to an error state and supports retry', async () => {
    getMyBalancePackages
      .mockRejectedValueOnce(new Error('network'))
      .mockResolvedValueOnce({ data: [fixture(1, 'Recovered Package')] })
    const wrapper = mountSummary()
    await flushPromises()

    expect(wrapper.text()).toContain('balancePackages.loadFailed')
    await wrapper.get('button').trigger('click')
    await flushPromises()

    expect(getMyBalancePackages).toHaveBeenCalledTimes(2)
    expect(wrapper.text()).toContain('Recovered Package')
  })
})
