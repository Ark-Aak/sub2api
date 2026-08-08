import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import {
  extractGrokOutputText,
  generateNovelAIPrompt,
  parseGeneratedNovelAIPrompt,
} from '@/api/grokPromptAssistant'

const fetchMock = vi.fn()

beforeEach(() => {
  fetchMock.mockReset()
  vi.stubGlobal('fetch', fetchMock)
})

afterEach(() => {
  vi.unstubAllGlobals()
})

describe('Grok NovelAI prompt assistant API', () => {
  it('calls Grok 4.5 with adult mode, normal API key auth, and Precise Reference images', async () => {
    fetchMock.mockResolvedValue(streamingResponse([
      ': keepalive\n\n',
      'event: response.output_text.delta\ndata: {"type":"response.output_text.delta","delta":"{\\"positive_prompt\\":\\"2 characters, city\\",\\"negative_prompt\\":\\"blurry\\",\\"character_count\\":2,"}\n\n',
      'event: response.output_text.delta\ndata: {"type":"response.output_text.delta","delta":"\\"characters\\":[{\\"gender\\":\\"woman\\",\\"prompt\\":\\"silver hair\\",\\"negative_prompt\\":\\"short hair\\"},{\\"gender\\":\\"boy\\",\\"prompt\\":\\"black coat\\",\\"negative_prompt\\":\\"hat\\"}]}"}\n\n',
      'event: response.completed\ndata: {"type":"response.completed","response":{"status":"completed"}}\n\n',
    ]))

    await expect(generateNovelAIPrompt({
      apiKey: 'sk-grok-test',
      brief: 'A silver-haired adult woman at night',
      references: [{
        dataURL: 'data:image/png;base64,QUJD',
        description: 'character&style',
        strength: 0.8,
        fidelity: 0.65,
      }],
    })).resolves.toEqual({
      positivePrompt: '2 characters, city',
      negativePrompt: 'blurry',
      characterCount: 2,
      characters: [
        { gender: 'girl', prompt: 'silver hair', negativePrompt: 'short hair' },
        { gender: 'boy', prompt: 'black coat', negativePrompt: 'hat' },
      ],
    })

    expect(fetchMock).toHaveBeenCalledTimes(1)
    const [url, options] = fetchMock.mock.calls[0] as [string, RequestInit]
    expect(url).toMatch(/\/v1\/responses$/)
    expect(options.headers).toEqual(expect.objectContaining({
      Accept: 'text/event-stream',
      Authorization: 'Bearer sk-grok-test',
    }))
    const body = JSON.parse(String(options.body))
    expect(body.model).toBe('grok-4.5')
    expect(body.stream).toBe(true)
    expect(body.instructions).toContain('Adult mode is enabled')
    expect(body.instructions).toContain('clearly an adult')
    expect(body.instructions).toContain('character_count')
    expect(body.input[0].content).toEqual([
      expect.objectContaining({
        type: 'input_text',
        text: expect.stringContaining('character&style; strength=0.80; fidelity=0.65'),
      }),
      { type: 'input_image', image_url: 'data:image/png;base64,QUJD' },
    ])
  })

  it.each([
    {
      mode: 'image-to-image' as const,
      sourceText: 'unmodified source image before image-to-image processing',
    },
    {
      mode: 'inpaint' as const,
      sourceText: 'unmasked, unmodified source image before inpainting',
    },
  ])('uploads the original $mode image before Precise Reference images without a mask', async ({ mode, sourceText }) => {
    fetchMock.mockResolvedValue(streamingResponse([
      'data: {"type":"response.output_text.delta","delta":"{\\"positive_prompt\\":\\"portrait\\",\\"negative_prompt\\":\\"blurry\\",\\"character_count\\":0,\\"characters\\":[]}"}\n\n',
      'data: {"type":"response.completed","response":{"status":"completed"}}\n\n',
    ]))

    await generateNovelAIPrompt({
      apiKey: 'sk-grok-test',
      brief: 'preserve the composition',
      sourceImage: {
        dataURL: 'data:image/webp;base64,U09VUkNF',
        mode,
      },
      references: [{
        dataURL: 'data:image/png;base64,UkVGRVJFTkNF',
        description: 'style',
        strength: 0.4,
        fidelity: 0.7,
      }],
    })

    const body = JSON.parse(String((fetchMock.mock.calls[0]?.[1] as RequestInit).body))
    const content = body.input[0].content
    expect(content[0].text).toContain(sourceText)
    expect(content).toEqual([
      expect.objectContaining({ type: 'input_text' }),
      { type: 'input_image', image_url: 'data:image/webp;base64,U09VUkNF' },
      { type: 'input_image', image_url: 'data:image/png;base64,UkVGRVJFTkNF' },
    ])
    expect(content.filter((part: { type: string }) => part.type === 'input_image')).toHaveLength(2)
    expect(content.map((part: { image_url?: string }) => part.image_url).filter(Boolean)).not.toContain('data:image/png;base64,TUFTSw==')
    if (mode === 'inpaint') {
      expect(content[0].text).toContain('No mask image is attached')
    }
  })

  it('extracts output text and accepts a fenced JSON response', () => {
    expect(extractGrokOutputText({ output_text: ' direct result ' })).toBe('direct result')
    expect(parseGeneratedNovelAIPrompt('```json\n{"positive_prompt":"cat","negative_prompt":"text","character_count":0,"characters":[]}\n```')).toEqual({
      positivePrompt: 'cat',
      negativePrompt: 'text',
      characterCount: 0,
      characters: [],
    })
  })

  it('uses the completed response text when the gateway provides it', async () => {
    fetchMock.mockResolvedValue(streamingResponse([
      'event: response.created\ndata: {"type":"response.created"}\n\n',
      'event: response.completed\ndata: {"type":"response.completed","response":{"output":[{"type":"message","content":[{"type":"output_text","text":"{\\"positive_prompt\\":\\"completed portrait\\",\\"negative_prompt\\":\\"blur\\",\\"character_count\\":0,\\"characters\\":[]}"}]}]}}\n\n',
    ], 17))

    await expect(generateNovelAIPrompt({
      apiKey: 'sk-grok-test',
      brief: 'portrait',
    })).resolves.toEqual(expect.objectContaining({ positivePrompt: 'completed portrait' }))
  })

  it('surfaces a response.failed error from an HTTP 200 stream', async () => {
    fetchMock.mockResolvedValue(streamingResponse([
      'event: response.failed\ndata: {"type":"response.failed","response":{"status":"failed","error":{"message":"Upstream generation timed out"}}}\n\n',
    ]))

    await expect(generateNovelAIPrompt({
      apiKey: 'sk-grok-test',
      brief: 'portrait',
    })).rejects.toThrow('Upstream generation timed out')
  })

  it('passes a gateway error message through to the UI', async () => {
    fetchMock.mockResolvedValue({
      ok: false,
      status: 403,
      json: async () => ({ error: { message: 'Insufficient account balance' } }),
    })

    await expect(generateNovelAIPrompt({
      apiKey: 'sk-grok-test',
      brief: 'portrait',
    })).rejects.toThrow('Insufficient account balance')
  })
})

function streamingResponse(chunks: string[], splitEvery = 0): Response {
  const encoder = new TextEncoder()
  const encodedChunks = splitEvery > 0
    ? chunks.flatMap(chunk => {
      const parts: string[] = []
      for (let offset = 0; offset < chunk.length; offset += splitEvery) parts.push(chunk.slice(offset, offset + splitEvery))
      return parts
    })
    : chunks
  return new Response(new ReadableStream({
    start(controller) {
      encodedChunks.forEach(chunk => controller.enqueue(encoder.encode(chunk)))
      controller.close()
    },
  }), {
    status: 200,
    headers: { 'Content-Type': 'text/event-stream' },
  })
}
