import { describe, expect, it } from 'vitest'

import { formatImageOutputSize, formatImageSummarySize } from '@/utils/imageUsage'

const t = (key: string) => key

describe('image usage pixel formatting', () => {
  it('formats output dimensions as decimal K/M pixel counts', () => {
    expect(formatImageOutputSize({ image_output_size: '832x1216' } as never, t)).toBe('1.01M px')
    expect(formatImageOutputSize({ image_output_size: '640x640' } as never, t)).toBe('409.6K px')
    expect(formatImageOutputSize({ image_output_size: '3840x2160' } as never, t)).toBe('8.29M px')
  })

  it('uses output pixels in the row summary and falls back safely', () => {
    expect(formatImageSummarySize({ image_size: '2K', image_output_size: '832x1216' } as never, t)).toBe('1.01M px')
    expect(formatImageSummarySize({ image_size: '1K', image_input_size: '1024x1024' } as never, t)).toBe('1.05M px')
    expect(formatImageSummarySize({ image_size: '2K' } as never, t)).toBe('2K')
  })
})
