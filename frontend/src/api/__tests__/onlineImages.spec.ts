import { beforeEach, describe, expect, it, vi } from 'vitest'

const { get, post } = vi.hoisted(() => ({
  get: vi.fn(),
  post: vi.fn(),
}))

vi.mock('@/api/client', () => ({
  apiClient: { get, post },
}))

import { onlineImagesAPI } from '@/api/onlineImages'

describe('online images api', () => {
  beforeEach(() => {
    get.mockReset()
    post.mockReset()
  })

  it('loads the server-authorized model list with JWT client authentication', async () => {
    const models = [{ model: 'gpt-image-2', platform: 'openai', group_id: 7, group_name: 'GPT-Plus' }]
    get.mockResolvedValue({ data: models })

    await expect(onlineImagesAPI.listModels()).resolves.toEqual(models)
    expect(get).toHaveBeenCalledWith('/online-images/models')
  })

  it('estimates, submits, and polls generation tasks without accepting an API key argument', async () => {
    const payload = { group_id: 7, model: 'gpt-image-2', prompt: 'city', n: 1 } as const
    const estimate = { estimated_cost: 0.04, currency: 'USD', billing_mode: 'image', conservative: false }
    const submitted = { task_id: 'imgtask_1', status: 'processing', created_at: 1, expires_at: 2, poll_url: '/online-images/tasks/imgtask_1' }
    const completed = { id: 'imgtask_1', task_id: 'imgtask_1', status: 'completed', result: { data: [{ b64_json: 'abc' }] }, created_at: 1, expires_at: 2 }
    post.mockResolvedValueOnce({ data: estimate }).mockResolvedValueOnce({ data: submitted })
    get.mockResolvedValueOnce({ data: completed })

    await expect(onlineImagesAPI.estimate(payload)).resolves.toEqual(estimate)
    await expect(onlineImagesAPI.generate(payload)).resolves.toEqual(submitted)
    await expect(onlineImagesAPI.getTask('imgtask_1')).resolves.toEqual(completed)
    expect(post).toHaveBeenNthCalledWith(1, '/online-images/estimate', payload)
    expect(post).toHaveBeenNthCalledWith(2, '/online-images/generations', payload)
    expect(get).toHaveBeenCalledWith('/online-images/tasks/imgtask_1')
  })
})
