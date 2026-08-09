import type { GroupClientProtocol, GroupPlatform } from '@/types'

const TEXT_PROTOCOLS: GroupClientProtocol[] = [
  'anthropic_messages',
  'openai_responses',
  'openai_chat_completions',
  'gemini_generate_content'
]

export function supportedGroupClientProtocols(platform: GroupPlatform): GroupClientProtocol[] {
  switch (platform) {
    case 'anthropic':
    case 'openai':
    case 'grok':
      return TEXT_PROTOCOLS.slice(0, 3)
    case 'gemini':
    case 'antigravity':
    case 'composite':
      return [...TEXT_PROTOCOLS]
    default:
      return []
  }
}

export function defaultGroupClientProtocols(platform: GroupPlatform): GroupClientProtocol[] {
  const supported = supportedGroupClientProtocols(platform)
  if (platform === 'openai') {
    return supported.filter(protocol => protocol !== 'anthropic_messages')
  }
  return supported
}

export function setGroupClientProtocol(
  protocols: GroupClientProtocol[],
  target: GroupClientProtocol,
  enabled: boolean
): GroupClientProtocol[] {
  const selected = new Set(protocols)
  if (enabled) selected.add(target)
  else selected.delete(target)
  return TEXT_PROTOCOLS.filter(protocol => selected.has(protocol))
}
