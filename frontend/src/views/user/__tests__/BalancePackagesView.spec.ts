import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { UserBalancePackage } from '@/types/payment'

const getMyBalancePackages = vi.hoisted(() => vi.fn())

vi.mock('@/api/payment', () => ({ paymentAPI: { getMyBalancePackages } }))
vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return { ...actual, useI18n: () => ({ t: (key: string) => key }) }
})

import BalancePackagesView from '../BalancePackagesView.vue'

function fixture(id: number, name: string, status: UserBalancePackage['status'] = 'active'): UserBalancePackage {
  return {
    id,
    user_id: 9,
    name,
    status,
    total_amount: 100,
    remaining_amount: 70,
    effective_available: 12,
    daily_limit_usd: 20,
    weekly_limit_usd: null,
    monthly_limit_usd: 80,
    daily_usage_usd: 8,
    weekly_usage_usd: 15,
    monthly_usage_usd: 30,
    starts_at: '2026-08-01T00:00:00Z',
    expires_at: '2099-08-31T00:00:00Z',
    created_at: '2026-08-01T00:00:00Z',
    updated_at: '2026-08-01T00:00:00Z',
  }
}

function mountView() {
  return mount(BalancePackagesView, {
    global: {
      stubs: {
        AppLayout: { template: '<div><slot /></div>' },
        RouterLink: { props: ['to'], template: '<a :href="to"><slot /></a>' },
        Icon: true,
      },
    },
  })
}

beforeEach(() => vi.clearAllMocks())

describe('BalancePackagesView', () => {
  it('renders all package cards with balances, limits, and dates', async () => {
    getMyBalancePackages.mockResolvedValue({
      data: [fixture(1, 'GPT-Plus'), fixture(2, 'Legacy Package', 'expired')],
    })
    const wrapper = mountView()
    await flushPromises()

    expect(wrapper.findAll('[data-testid="balance-package-card"]')).toHaveLength(2)
    expect(wrapper.text()).toContain('GPT-Plus')
    expect(wrapper.text()).toContain('Legacy Package')
    expect(wrapper.text()).toContain('balancePackages.effectiveAvailable')
    expect(wrapper.text()).toContain('balancePackages.dailyLimit')
    expect(wrapper.text()).toContain('balancePackages.weeklyLimit')
    expect(wrapper.text()).toContain('balancePackages.monthlyLimit')
    expect(wrapper.text()).toContain('balancePackages.startsAt')
    expect(wrapper.text()).toContain('balancePackages.expiresAt')
    expect(wrapper.text()).toContain('balancePackages.createdAt')
  })

  it('shows an empty state', async () => {
    getMyBalancePackages.mockResolvedValue({ data: [] })
    const wrapper = mountView()
    await flushPromises()

    expect(wrapper.text()).toContain('balancePackages.empty')
    expect(wrapper.findAll('[data-testid="balance-package-card"]')).toHaveLength(0)
  })

  it('shows an error and retries the request', async () => {
    getMyBalancePackages
      .mockRejectedValueOnce(new Error('network'))
      .mockResolvedValueOnce({ data: [fixture(1, 'Recovered Package')] })
    const wrapper = mountView()
    await flushPromises()

    expect(wrapper.text()).toContain('balancePackages.loadFailed')
    const retryButton = wrapper.findAll('button').find(button => button.text() === 'balancePackages.retry')
    await retryButton?.trigger('click')
    await flushPromises()

    expect(getMyBalancePackages).toHaveBeenCalledTimes(2)
    expect(wrapper.text()).toContain('Recovered Package')
  })
})
