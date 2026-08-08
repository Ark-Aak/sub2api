import { describe, expect, it } from 'vitest'

import {
  platformAccentColor,
  platformBadgeClass,
  platformLabel,
  platformTextClass,
} from '../platformColors'

describe('NovelAI platform presentation', () => {
  it('has a first-class label and rose presentation', () => {
    expect(platformLabel('novelai')).toBe('NovelAI')
    expect(platformAccentColor('novelai')).toBe('#f43f5e')
    expect(platformBadgeClass('novelai')).toContain('rose')
    expect(platformTextClass('novelai')).toContain('rose')
  })
})
