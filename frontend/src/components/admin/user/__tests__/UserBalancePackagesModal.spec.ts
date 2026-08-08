import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'

const api = vi.hoisted(() => ({
  getUserBalancePackages: vi.fn(),
  getBalancePackagePlans: vi.fn(),
  grantUserBalancePackage: vi.fn(),
  resetUserBalancePackageUsage: vi.fn(),
  updateUserBalancePackageExpiry: vi.fn(),
  voidUserBalancePackage: vi.fn(),
  restoreUserBalancePackage: vi.fn(),
}))

vi.mock('@/api/admin/payment', () => ({ adminPaymentAPI: api }))
vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ showError: vi.fn(), showSuccess: vi.fn() }),
}))
vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return { ...actual, useI18n: () => ({ t: (key: string) => key }) }
})
vi.mock('@/components/common/BaseDialog.vue', () => ({
  default: {
    name: 'BaseDialog',
    props: ['show', 'title', 'width'],
    template: '<div v-if="show"><slot /><slot name="footer" /></div>',
  },
}))

import UserBalancePackagesModal from '../UserBalancePackagesModal.vue'

const packageFixture = {
  id: 7,
  user_id: 99,
  plan_id: 3,
  name: 'Lite',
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
}

async function mountAndOpen() {
  const wrapper = mount(UserBalancePackagesModal, {
    props: { show: false, user: { id: 99, email: 'user@example.com' } as any },
    global: { stubs: { Icon: true } },
  })
  await wrapper.setProps({ show: true })
  await flushPromises()
  return wrapper
}

beforeEach(() => {
  vi.clearAllMocks()
  api.getUserBalancePackages.mockResolvedValue({ data: [packageFixture] })
  api.getBalancePackagePlans.mockResolvedValue({
    data: [{ id: 3, name: 'Lite', balance_amount: 50 }],
  })
  api.grantUserBalancePackage.mockResolvedValue({ data: packageFixture })
  api.resetUserBalancePackageUsage.mockResolvedValue({ data: packageFixture })
})

describe('UserBalancePackagesModal', () => {
  it('loads and renders packages for the selected user', async () => {
    const wrapper = await mountAndOpen()
    expect(api.getUserBalancePackages).toHaveBeenCalledWith(99)
    expect(api.getBalancePackagePlans).toHaveBeenCalledOnce()
    expect(wrapper.text()).toContain('Lite')
    expect(wrapper.text()).toContain('$12')
  })

  it('grants a selected plan with an audit reason', async () => {
    const wrapper = await mountAndOpen()
    const grantButton = wrapper.findAll('button').find((button) => button.text().includes('admin.users.balancePackages.grant'))
    expect(grantButton).toBeTruthy()
    await grantButton!.trigger('click')
    await wrapper.find('select').setValue('3')
    await wrapper.find('textarea').setValue('manual support grant')
    await wrapper.find('form').trigger('submit')
    await flushPromises()

    expect(api.grantUserBalancePackage).toHaveBeenCalledWith({
      user_id: 99,
      plan_id: 3,
      reason: 'manual support grant',
    })
  })

  it('resets selected usage windows', async () => {
    const wrapper = await mountAndOpen()
    await wrapper.find('[title="admin.users.balancePackages.resetUsage"]').trigger('click')
    await wrapper.find('textarea').setValue('reset rolling windows')
    await wrapper.find('form').trigger('submit')
    await flushPromises()

    expect(api.resetUserBalancePackageUsage).toHaveBeenCalledWith(7, {
      daily: true,
      weekly: true,
      monthly: true,
      reason: 'reset rolling windows',
    })
  })

  it('opens a requested package action after loading', async () => {
    const wrapper = mount(UserBalancePackagesModal, {
      props: {
        show: false,
        user: { id: 99, email: 'user@example.com' },
        initialPackageId: 7,
        initialAction: 'expiry',
      },
      global: { stubs: { Icon: true } },
    })
    await wrapper.setProps({ show: true })
    await flushPromises()

    expect(wrapper.text()).toContain('admin.users.balancePackages.actions.expiry')
    expect(wrapper.find('input[type="datetime-local"]').exists()).toBe(true)
  })
})
