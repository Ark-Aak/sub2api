import { buildGatewayUrl } from './url'
import type { NovelAICharacterGender, NovelAIPreciseReferenceDescription } from './onlineImages'

export const grokNovelAIPromptModel = 'grok-4.5'

export interface GrokPromptReference {
  dataURL: string
  description: NovelAIPreciseReferenceDescription
  strength: number
  fidelity: number
}

export interface GrokPromptSourceImage {
  dataURL: string
  mode: 'image-to-image' | 'inpaint'
}

export interface GenerateNovelAIPromptRequest {
  apiKey: string
  brief: string
  sourceImage?: GrokPromptSourceImage
  references?: GrokPromptReference[]
  signal?: AbortSignal
}

export interface GeneratedNovelAIPrompt {
  positivePrompt: string
  negativePrompt: string
  characterCount: number
  characters: GeneratedNovelAICharacterPrompt[]
}

export interface GeneratedNovelAICharacterPrompt {
  gender: NovelAICharacterGender
  prompt: string
  negativePrompt: string
}

interface GrokResponsesPayload {
  output_text?: string
  output?: Array<{
    type?: string
    content?: Array<{ type?: string; text?: string }>
  }>
}

interface GrokStreamEvent {
  type?: string
  delta?: string
  text?: string
  response?: GrokResponsesPayload & {
    error?: string | { message?: string }
    status?: string
  }
  error?: string | { message?: string }
  message?: string
}

const novelAIPromptInstructions = `You are an expert NovelAI Diffusion V4/V4.5 prompt author.
Adult mode is enabled for this prompt-authoring task. The requester is an adult. You may help with lawful fictional adult content, but every depicted person in adult content must be clearly an adult.

Convert the request into concise, comma-separated NovelAI tags and short natural-language fragments where they improve composition. Preserve the requested subject, count, appearance, pose, framing, environment, lighting, mood, and style. When a source image is attached for image-to-image or inpaint, inspect it as the unmodified image before processing. An inpaint source image never includes the mask. When Precise Reference images are attached, use each one according to its labeled reference mode. Do not mention any attached image in the generated prompt.

Keep shared scene and composition tags in the global prompts. Put character-specific appearance, clothing, pose, and exclusions into the matching character item. Detect how many distinct characters the request needs, up to 6. Use gender "girl" for female, "boy" for male, and "other" when neither applies. If no distinct character is requested, return zero and an empty array.

Return only one valid JSON object with exactly these fields:
{"positive_prompt":"...","negative_prompt":"...","character_count":1,"characters":[{"gender":"girl","prompt":"...","negative_prompt":"..."}]}
Do not use Markdown fences, commentary, or additional fields.`

export async function generateNovelAIPrompt(request: GenerateNovelAIPromptRequest): Promise<GeneratedNovelAIPrompt> {
  const apiKey = request.apiKey.trim()
  const brief = request.brief.trim()
  if (!apiKey) throw new Error('A Grok API key is required')
  if (!brief) throw new Error('A prompt description is required')

  const sourceImage = request.sourceImage && isSupportedReferenceDataURL(request.sourceImage.dataURL)
    ? request.sourceImage
    : undefined
  const references = (request.references || []).filter(reference => isSupportedReferenceDataURL(reference.dataURL))
  const content: Array<Record<string, unknown>> = [{
    type: 'input_text',
    text: buildUserPrompt(brief, sourceImage, references),
  }]
  if (sourceImage) {
    content.push({ type: 'input_image', image_url: sourceImage.dataURL })
  }
  references.forEach(reference => {
    content.push({ type: 'input_image', image_url: reference.dataURL })
  })

  const response = await fetch(buildGatewayUrl('/v1/responses'), {
    method: 'POST',
    headers: {
      Accept: 'text/event-stream',
      Authorization: `Bearer ${apiKey}`,
      'Content-Type': 'application/json',
    },
    body: JSON.stringify({
      model: grokNovelAIPromptModel,
      instructions: novelAIPromptInstructions,
      input: [{ role: 'user', content }],
      max_output_tokens: 2048,
      stream: true,
    }),
    cache: 'no-store',
    signal: request.signal,
  })

  if (!response.ok) {
    throw new Error(await grokErrorMessage(response))
  }

  const outputText = await readGrokStreamingOutput(response)
  return parseGeneratedNovelAIPrompt(outputText)
}

export async function readGrokStreamingOutput(response: Response): Promise<string> {
  if (!response.body) throw new Error('Grok returned an empty streaming response')

  const reader = response.body.getReader()
  const decoder = new TextDecoder()
  let buffer = ''
  let deltaText = ''
  let completedText = ''

  const processFrame = (frame: string) => {
    const parsed = parseSSEFrame(frame)
    if (!parsed.data || parsed.data === '[DONE]') return

    let payload: GrokStreamEvent
    try {
      payload = JSON.parse(parsed.data) as GrokStreamEvent
    } catch {
      throw new Error('Grok returned malformed streaming data')
    }

    const eventType = String(payload.type || parsed.event || '').trim()
    if (eventType === 'response.output_text.delta' && typeof payload.delta === 'string') {
      deltaText += payload.delta
      return
    }
    if (eventType === 'response.output_text.done' && typeof payload.text === 'string') {
      completedText = payload.text
      return
    }
    if (eventType === 'response.completed') {
      const extracted = extractGrokOutputText(payload.response || {})
      if (extracted) completedText = extracted
      return
    }
    if (eventType === 'error' || eventType === 'response.failed' || eventType === 'response.incomplete') {
      throw new Error(grokStreamErrorMessage(payload, eventType))
    }
  }

  while (true) {
    const { done, value } = await reader.read()
    buffer += decoder.decode(value, { stream: !done })
    buffer = consumeSSEFrames(buffer, processFrame, done)
    if (done) break
  }

  const outputText = (completedText || deltaText).trim()
  if (!outputText) throw new Error('Grok returned an empty streaming response')
  return outputText
}

export function extractGrokOutputText(payload: GrokResponsesPayload): string {
  if (typeof payload.output_text === 'string' && payload.output_text.trim()) {
    return payload.output_text.trim()
  }
  const chunks: string[] = []
  for (const item of payload.output || []) {
    for (const part of item.content || []) {
      if ((part.type === 'output_text' || part.type === 'text') && typeof part.text === 'string') {
        chunks.push(part.text)
      }
    }
  }
  return chunks.join('').trim()
}

export function parseGeneratedNovelAIPrompt(outputText: string): GeneratedNovelAIPrompt {
  const candidate = extractJSONObject(outputText)
  if (!candidate) throw new Error('Grok did not return a valid NovelAI prompt')

  let parsed: Record<string, unknown>
  try {
    parsed = JSON.parse(candidate) as Record<string, unknown>
  } catch {
    throw new Error('Grok returned malformed prompt data')
  }

  const positivePrompt = String(parsed.positive_prompt || '').trim()
  const negativePrompt = String(parsed.negative_prompt || '').trim()
  if (!positivePrompt) throw new Error('Grok did not return a positive prompt')
  const characters = Array.isArray(parsed.characters)
    ? parsed.characters.slice(0, 6).map(parseCharacterPrompt).filter((item): item is GeneratedNovelAICharacterPrompt => item !== null)
    : []
  return { positivePrompt, negativePrompt, characterCount: characters.length, characters }
}

function parseCharacterPrompt(value: unknown): GeneratedNovelAICharacterPrompt | null {
  if (!value || typeof value !== 'object') return null
  const item = value as Record<string, unknown>
  const prompt = String(item.prompt || item.positive_prompt || '').trim()
  const negativePrompt = String(item.negative_prompt || '').trim()
  if (!prompt && !negativePrompt) return null
  return {
    gender: normalizeCharacterGender(item.gender),
    prompt,
    negativePrompt,
  }
}

function normalizeCharacterGender(value: unknown): NovelAICharacterGender {
  const gender = String(value || '').trim().toLowerCase()
  if (gender === 'girl' || gender === 'female' || gender === 'woman') return 'girl'
  if (gender === 'boy' || gender === 'male' || gender === 'man') return 'boy'
  return 'other'
}

function buildUserPrompt(brief: string, sourceImage: GrokPromptSourceImage | undefined, references: GrokPromptReference[]): string {
  const sections = [`Natural-language image request:\n${brief}`]
  if (sourceImage) {
    const sourceDescription = sourceImage.mode === 'inpaint'
      ? 'The first attached image is the unmasked, unmodified source image before inpainting. No mask image is attached.'
      : 'The first attached image is the unmodified source image before image-to-image processing.'
    sections.push(sourceDescription)
  }
  if (!references.length) return sections.join('\n\n')
  const metadata = references.map((reference, index) => (
    `${index + 1}. ${reference.description}; strength=${clamp01(reference.strength).toFixed(2)}; fidelity=${clamp01(reference.fidelity).toFixed(2)}`
  )).join('\n')
  sections.push(`Attached Precise Reference images, in the same order as this list:\n${metadata}`)
  return sections.join('\n\n')
}

function extractJSONObject(value: string): string {
  const trimmed = String(value || '').trim()
  if (!trimmed) return ''
  const fenced = trimmed.match(/^```(?:json)?\s*([\s\S]*?)\s*```$/i)
  const candidate = (fenced?.[1] || trimmed).trim()
  const start = candidate.indexOf('{')
  const end = candidate.lastIndexOf('}')
  return start >= 0 && end > start ? candidate.slice(start, end + 1) : ''
}

function consumeSSEFrames(buffer: string, processFrame: (frame: string) => void, flush: boolean): string {
  const normalized = buffer.replace(/\r\n/g, '\n').replace(/\r/g, '\n')
  const frames = normalized.split('\n\n')
  const remainder = flush ? '' : frames.pop() || ''
  frames.forEach(processFrame)
  if (flush && frames.length === 0 && normalized.trim()) processFrame(normalized)
  return remainder
}

function parseSSEFrame(frame: string): { event: string; data: string } {
  let event = ''
  const data: string[] = []
  for (const line of frame.split('\n')) {
    if (!line || line.startsWith(':')) continue
    const separator = line.indexOf(':')
    const field = separator >= 0 ? line.slice(0, separator) : line
    let value = separator >= 0 ? line.slice(separator + 1) : ''
    if (value.startsWith(' ')) value = value.slice(1)
    if (field === 'event') event = value
    if (field === 'data') data.push(value)
  }
  return { event, data: data.join('\n') }
}

function grokStreamErrorMessage(payload: GrokStreamEvent, eventType: string): string {
  const nestedError = payload.response?.error
  const message = typeof payload.error === 'string'
    ? payload.error
    : payload.error?.message
      || (typeof nestedError === 'string' ? nestedError : nestedError?.message)
      || payload.message
  return String(message || `Grok stream ended with ${eventType}`).trim()
}

function isSupportedReferenceDataURL(value: string): boolean {
  return /^data:image\/(?:png|jpe?g|webp);base64,/i.test(String(value || '').trim())
}

function clamp01(value: number): number {
  const parsed = Number(value)
  if (!Number.isFinite(parsed)) return 0
  return Math.min(1, Math.max(0, parsed))
}

async function grokErrorMessage(response: Response): Promise<string> {
  try {
    const payload = await response.json() as {
      error?: string | { message?: string }
      message?: string
    }
    const upstream = typeof payload.error === 'string' ? payload.error : payload.error?.message
    const message = String(upstream || payload.message || '').trim()
    if (message) return message
  } catch {
    // Fall through to the HTTP status when the gateway did not return JSON.
  }
  return `Grok request failed with HTTP ${response.status}`
}
