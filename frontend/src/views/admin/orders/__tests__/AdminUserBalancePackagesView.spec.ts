import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'

const api = vi.hoisted(() => ({
  getBalancePackages: vi.fn(),
  getBalancePackagePlans: vi.fn(),
}))

vi.mock('@/api/admin/payment', () => ({ adminPaymentAPI: api, default: api }))
vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ showError: vi.fn() }),
}))
vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return { ...actual, useI18n: () => ({ t: (key: string, params?: { count?: number }) => params?.count == null ? key : `${key}:${params.count}` }) }
})

import AdminUserBalancePackagesView from '../AdminUserBalancePackagesView.vue'

const packageFixture = (id: number, name: string) => ({
  id,
  user_id: 99,
  user_email: 'user@example.com',
  user_username: 'user',
  plan_id: 3,
  name,
  status: 'active' as const,
  total_amount: 50,
  remaining_amount: 40,
  effective_available: 12,
  daily_limit_usd: 17,
  weekly_limit_usd: null,
  monthly_limit_usd: 50,
  daily_usage_usd: 5,
  weekly_usage_usd: 10,
  monthly_usage_usd: 10,
  starts_at: '2026-08-01T00:00:00Z',
  expires_at: '2026-08-31T00:00:00Z',
  created_at: '2026-08-01T00:00:00Z',
  updated_at: '2026-08-01T00:00:00Z',
})

const managerStub = {
  name: 'UserBalancePackagesModal',
  props: ['show', 'user', 'initialPackageId', 'initialAction'],
  template: '<div data-test="manager" />',
}

beforeEach(() => {
  vi.clearAllMocks()
  api.getBalancePackagePlans.mockResolvedValue({ data: [{ id: 3, name: 'Lite', balance_amount: 50 }] })
  api.getBalancePackages.mockResolvedValue({
    data: {
      items: [packageFixture(7, 'Lite'), packageFixture(8, 'Lite Extra')],
      total: 2,
      page: 1,
      page_size: 20,
      pages: 1,
    },
  })
})

describe('AdminUserBalancePackagesView', () => {
  it('lists multiple simultaneously active packages for one user', async () => {
    const wrapper = mount(AdminUserBalancePackagesView, {
      global: {
        stubs: {
          AppLayout: { template: '<div><slot /></div>' },
          TablePageLayout: { template: '<div><slot name="filters" /><slot name="table" /><slot name="pagination" /></div>' },
          Pagination: true,
          Select: true,
          Icon: true,
          UserBalancePackagesModal: managerStub,
        },
      },
    })
    await flushPromises()

    expect(api.getBalancePackages).toHaveBeenCalledWith({ page: 1, page_size: 20 })
    expect(wrapper.text()).toContain('Lite')
    expect(wrapper.text()).toContain('Lite Extra')
    expect(wrapper.text()).toContain('user@example.com')
  })

  it('opens the requested package directly in reset mode', async () => {
    const wrapper = mount(AdminUserBalancePackagesView, {
      global: {
        stubs: {
          AppLayout: { template: '<div><slot /></div>' },
          TablePageLayout: { template: '<div><slot name="filters" /><slot name="table" /><slot name="pagination" /></div>' },
          Pagination: true,
          Select: true,
          Icon: true,
          UserBalancePackagesModal: managerStub,
        },
      },
    })
    await flushPromises()

    await wrapper.find('[title="admin.users.balancePackages.resetUsage"]').trigger('click')
    const manager = wrapper.findComponent(managerStub)
    expect(manager.props('show')).toBe(true)
    expect(manager.props('initialPackageId')).toBe(7)
    expect(manager.props('initialAction')).toBe('reset')
    expect(manager.props('user')).toEqual({ id: 99, email: 'user@example.com' })
  })
})
