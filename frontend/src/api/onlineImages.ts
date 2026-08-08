import { apiClient } from './client'

export type OnlineImagePlatform = 'openai' | 'grok' | 'novelai'

export interface OnlineImageModel {
  model: string
  platform: OnlineImagePlatform
  group_id: number
  group_name: string
}

export interface NovelAIImageOptions {
  undesired_content?: string
  negative_prompt?: string
  action?: NovelAIImageAction
  image?: string
  mask?: string
  strength?: number
  noise?: number
  inpaint_img2img_strength?: number
  references?: NovelAIPreciseReference[]
  seed?: number
  steps?: number
  sampler?: string
  cfg_scale?: number
  cfg_rescale?: number
  noise_schedule?: string
  smea?: boolean
  smea_dyn?: boolean
  quality_tags?: boolean
  uc_preset?: number
  characters?: NovelAICharacterPrompt[]
}

export type NovelAIImageAction = 'generate' | 'img2img' | 'infill'
export type NovelAIPreciseReferenceDescription = 'character' | 'style' | 'character&style'

export interface NovelAIPreciseReference {
  image: string
  description?: NovelAIPreciseReferenceDescription
  strength?: number
  fidelity?: number
  information_extracted?: number
}

export type NovelAICharacterGender = 'girl' | 'boy' | 'other'

export interface NovelAICharacterPrompt {
  gender?: NovelAICharacterGender
  prompt?: string
  negative_prompt?: string
  center?: {
    x: number
    y: number
  }
}

export interface OnlineImageGenerationRequest {
  group_id: number
  model: string
  prompt: string
  online_image_session_id?: string
  n?: number
  size?: string
  quality?: string
  response_format?: 'url' | 'b64_json'
  background?: 'auto' | 'opaque' | 'transparent'
  output_format?: 'png' | 'jpeg' | 'webp'
  novelai?: NovelAIImageOptions
}

export interface OnlineImageResult {
  url?: string
  b64_json?: string
  revised_prompt?: string
}

export interface OnlineImageGenerationResponse {
  created?: number
  data: OnlineImageResult[]
}

export interface OnlineImageTaskSubmission {
  task_id: string
  status: 'processing'
  created_at: number
  expires_at: number
  poll_url: string
}

export interface OnlineImageTask {
  id: string
  task_id: string
  status: 'processing' | 'completed' | 'failed'
  http_status?: number
  result?: OnlineImageGenerationResponse
  error?: { message?: string; type?: string; code?: string } | string
  created_at: number
  completed_at?: number
  expires_at: number
}

export interface OnlineImageCostEstimate {
  estimated_cost: number
  currency: string
  billing_mode: string
  anlas?: number
  conservative: boolean
}

export const onlineImagesAPI = {
  async listModels(): Promise<OnlineImageModel[]> {
    const response = await apiClient.get<OnlineImageModel[]>('/online-images/models')
    return response.data || []
  },

  async estimate(payload: OnlineImageGenerationRequest): Promise<OnlineImageCostEstimate> {
    const response = await apiClient.post<OnlineImageCostEstimate>('/online-images/estimate', payload)
    return response.data
  },

  async generate(payload: OnlineImageGenerationRequest): Promise<OnlineImageTaskSubmission> {
    const response = await apiClient.post<OnlineImageTaskSubmission>('/online-images/generations', payload)
    return response.data
  },

  async getTask(taskId: string): Promise<OnlineImageTask> {
    const response = await apiClient.get<OnlineImageTask>(`/online-images/tasks/${encodeURIComponent(taskId)}`)
    return response.data
  },
}
