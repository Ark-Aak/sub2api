import { beforeEach, describe, expect, it, vi } from 'vitest'

const { get } = vi.hoisted(() => ({ get: vi.fn() }))

vi.mock('@/api/client', () => ({
  apiClient: { get },
}))

import { getRanking } from '@/api/usage'

describe('usage ranking api', () => {
  beforeEach(() => get.mockReset())

  it('sends range, limit, timezone, and cancellation signal', async () => {
    const controller = new AbortController()
    const response = {
      ranking: [],
      total_requests: 0,
      total_tokens: 0,
      total_actual_cost: 0,
      start_date: '2026-08-01',
      end_date: '2026-08-09',
      limit: 50,
    }
    get.mockResolvedValue({ data: response })

    const result = await getRanking({
      start_date: '2026-08-01',
      end_date: '2026-08-09',
      limit: 50,
      timezone: 'Asia/Shanghai',
    }, { signal: controller.signal })

    expect(get).toHaveBeenCalledWith('/usage/ranking', {
      params: {
        start_date: '2026-08-01',
        end_date: '2026-08-09',
        limit: 50,
        timezone: 'Asia/Shanghai',
      },
      signal: controller.signal,
    })
    expect(result).toEqual(response)
  })
})
