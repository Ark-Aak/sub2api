import { describe, expect, it } from 'vitest'

import en from '../locales/en'
import zh from '../locales/zh'

describe('NovelAI locale keys', () => {
  it('labels NovelAI groups and accounts in both locales', () => {
    expect(en.admin.groups.platforms.novelai).toBe('NovelAI')
    expect(zh.admin.groups.platforms.novelai).toBe('NovelAI')
    expect(en.admin.accounts.platforms.novelai).toBe('NovelAI')
    expect(zh.admin.accounts.platforms.novelai).toBe('NovelAI')
  })

  it('uses dedicated NovelAI account help instead of Anthropic help', () => {
    expect(en.admin.accounts.novelai.baseUrlHint).toContain('NovelAI')
    expect(en.admin.accounts.novelai.apiKeyHint).toContain('NovelAI')
    expect(zh.admin.accounts.novelai.baseUrlHint).toContain('NovelAI')
    expect(zh.admin.accounts.novelai.apiKeyHint).toContain('NovelAI')
  })

  it('provides the online image prompt, advanced option, and character labels', () => {
    expect(zh.onlineImage.positivePrompt).toBe('正向提示词')
    expect(zh.onlineImage.negativePrompt).toBe('反向提示词')
    expect(zh.onlineImage.advancedOptions).toBe('高级选项')
    expect(zh.onlineImage.novelai.characters.title).toBe('角色信息')
    expect(zh.onlineImage.novelai.references.settingsHint).toContain('点击参考图')
    expect(zh.onlineImage.novelai.samplers.eulerAncestral.label).toContain('Euler')

    expect(en.onlineImage.positivePrompt).toBe('Positive prompt')
    expect(en.onlineImage.negativePrompt).toBe('Negative prompt')
    expect(en.onlineImage.advancedOptions).toBe('Advanced options')
    expect(en.onlineImage.novelai.characters.title).toBe('Characters')
    expect(en.onlineImage.novelai.references.settingsHint).toContain('Click a reference image')
    expect(en.onlineImage.novelai.noiseSchedules.karras.label).toContain('Karras')
  })
})
