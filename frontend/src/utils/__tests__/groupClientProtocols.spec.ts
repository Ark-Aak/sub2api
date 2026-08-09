import { describe, expect, it } from 'vitest'

import {
  defaultGroupClientProtocols,
  setGroupClientProtocol,
  supportedGroupClientProtocols,
} from '../groupClientProtocols'

describe('groupClientProtocols', () => {
  it('preserves legacy platform defaults', () => {
    expect(defaultGroupClientProtocols('openai')).toEqual([
      'openai_responses',
      'openai_chat_completions',
    ])
    expect(defaultGroupClientProtocols('gemini')).toEqual([
      'anthropic_messages',
      'openai_responses',
      'openai_chat_completions',
      'gemini_generate_content',
    ])
    expect(defaultGroupClientProtocols('novelai')).toEqual([])
  })

  it('limits concrete platforms to implemented protocols', () => {
    expect(supportedGroupClientProtocols('anthropic')).not.toContain('gemini_generate_content')
    expect(supportedGroupClientProtocols('composite')).toContain('gemini_generate_content')
  })

  it('adds and removes protocols in canonical order without duplicates', () => {
    const enabled = setGroupClientProtocol(
      ['openai_chat_completions', 'openai_chat_completions'],
      'anthropic_messages',
      true,
    )
    expect(enabled).toEqual(['anthropic_messages', 'openai_chat_completions'])
    expect(setGroupClientProtocol(enabled, 'anthropic_messages', false)).toEqual([
      'openai_chat_completions',
    ])
  })
})
