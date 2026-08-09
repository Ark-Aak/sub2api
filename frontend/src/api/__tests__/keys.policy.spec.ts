import { beforeEach, describe, expect, it, vi } from 'vitest'

const { post, put } = vi.hoisted(() => ({ post: vi.fn(), put: vi.fn() }))

vi.mock('@/api/client', () => ({
  apiClient: { post, put },
}))

import { create, update } from '@/api/keys'

describe('API key request policies', () => {
  beforeEach(() => {
    post.mockReset()
    put.mockReset()
  })

  it('includes all policy fields when creating a key', async () => {
    post.mockResolvedValue({ data: { id: 1 } })
    await create('policy-key', 9, undefined, undefined, undefined, undefined, undefined, undefined, {
      fast_mode_policy: 'force_on',
      model_mapping: { 'client-*': 'gpt-5.6-sol' },
      fallback_to_default_group_when_unavailable: false,
    })

    expect(post).toHaveBeenCalledWith('/keys', {
      name: 'policy-key',
      group_id: 9,
      fast_mode_policy: 'force_on',
      model_mapping: { 'client-*': 'gpt-5.6-sol' },
      fallback_to_default_group_when_unavailable: false,
    })
  })

  it('preserves explicit empty mappings and false fallback updates', async () => {
    put.mockResolvedValue({ data: { id: 1 } })
    await update(1, {
      fast_mode_policy: 'force_off',
      model_mapping: {},
      fallback_to_default_group_when_unavailable: false,
    })

    expect(put).toHaveBeenCalledWith('/keys/1', {
      fast_mode_policy: 'force_off',
      model_mapping: {},
      fallback_to_default_group_when_unavailable: false,
    })
  })
})
