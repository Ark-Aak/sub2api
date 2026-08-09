import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'

const { getRanking, showError } = vi.hoisted(() => ({
  getRanking: vi.fn(),
  showError: vi.fn(),
}))

vi.mock('@/api', () => ({
  usageAPI: { getRanking },
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ showError }),
}))

vi.mock('@/stores/auth', () => ({
  useAuthStore: () => ({ user: { id: 7 } }),
}))

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: { count?: number }) => params?.count ? `${key}:${params.count}` : key,
    }),
  }
})

import UsageRankingView from '../UsageRankingView.vue'

const DataTableStub = {
  name: 'DataTable',
  props: ['data', 'loading'],
  template: `
    <div>
      <div v-for="row in data" :key="row.user_id" data-test="ranking-row">
        <slot name="cell-rank" :value="row.rank" :row="row" />
        <slot name="cell-user" :value="row.display_name" :row="row" />
        <slot name="cell-total_tokens" :value="row.total_tokens" :row="row" />
      </div>
      <slot v-if="data.length === 0" name="empty" />
    </div>
  `,
}

function mountView() {
  return mount(UsageRankingView, {
    global: {
      stubs: {
        AppLayout: { template: '<main><slot /></main>' },
        DataTable: DataTableStub,
        DateRangePicker: { template: '<div data-test="date-range" />' },
        EmptyState: { template: '<div data-test="empty" />' },
        Select: { template: '<div data-test="limit-select" />' },
        Icon: { template: '<span />' },
      },
    },
  })
}

describe('UsageRankingView', () => {
  beforeEach(() => {
    getRanking.mockReset()
    showError.mockReset()
  })

  it('loads global totals and marks the current user', async () => {
    getRanking.mockResolvedValue({
      ranking: [{
        rank: 1,
        user_id: 7,
        display_name: 'Current User',
        avatar_url: '',
        requests: 5,
        input_tokens: 100,
        output_tokens: 50,
        cache_creation_tokens: 10,
        cache_read_tokens: 5,
        total_tokens: 165,
        actual_cost: 1.25,
      }],
      total_requests: 5,
      total_tokens: 165,
      total_actual_cost: 1.25,
      start_date: '2026-08-09',
      end_date: '2026-08-09',
      limit: 20,
    })

    const wrapper = mountView()
    await flushPromises()

    expect(getRanking).toHaveBeenCalledTimes(1)
    expect(getRanking.mock.calls[0][0]).toMatchObject({ limit: 20 })
    expect(getRanking.mock.calls[0][0].timezone).toBeTruthy()
    expect(wrapper.text()).toContain('Current User')
    expect(wrapper.text()).toContain('usageRanking.you')
    expect(wrapper.text()).toContain('165')
    expect(wrapper.text()).toContain('$1.2500')
  })

  it('reports load failures through the app store', async () => {
    getRanking.mockRejectedValue(new Error('network failed'))
    mountView()
    await flushPromises()
    expect(showError).toHaveBeenCalledTimes(1)
  })
})
