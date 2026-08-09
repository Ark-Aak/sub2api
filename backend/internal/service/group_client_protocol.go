package service

import "github.com/Wei-Shaw/sub2api/internal/domain"

const (
	GroupClientProtocolAnthropicMessages     = domain.GroupClientProtocolAnthropicMessages
	GroupClientProtocolOpenAIResponses       = domain.GroupClientProtocolOpenAIResponses
	GroupClientProtocolOpenAIChatCompletions = domain.GroupClientProtocolOpenAIChatCompletions
	GroupClientProtocolGeminiGenerateContent = domain.GroupClientProtocolGeminiGenerateContent
)

func (g *Group) EffectiveAllowedClientProtocols() []GroupClientProtocol {
	if g == nil {
		return []GroupClientProtocol{}
	}
	return append([]GroupClientProtocol{}, g.AllowedClientProtocols...)
}

func (g *Group) AllowsClientProtocol(protocol GroupClientProtocol) bool {
	if g == nil {
		return false
	}
	return domain.HasGroupClientProtocol(g.AllowedClientProtocols, protocol)
}

func PlatformSupportsClientProtocol(platform string, protocol GroupClientProtocol) bool {
	return domain.HasGroupClientProtocol(domain.SupportedGroupClientProtocols(platform), protocol)
}

func normalizeExplicitGroupClientProtocols(platform string, protocols []GroupClientProtocol) ([]GroupClientProtocol, error) {
	return domain.ValidateGroupClientProtocols(platform, protocols)
}

func filterGroupClientProtocolsForPlatform(platform string, protocols []GroupClientProtocol) []GroupClientProtocol {
	supported := domain.SupportedGroupClientProtocols(platform)
	selected := make(map[GroupClientProtocol]struct{}, len(protocols))
	for _, protocol := range protocols {
		selected[protocol] = struct{}{}
	}
	out := make([]GroupClientProtocol, 0, len(protocols))
	for _, protocol := range supported {
		if _, ok := selected[protocol]; ok {
			out = append(out, protocol)
		}
	}
	return out
}

func defaultGroupClientProtocols(platform string) []GroupClientProtocol {
	return domain.DefaultGroupClientProtocols(platform)
}

func setGroupClientProtocol(protocols []GroupClientProtocol, protocol GroupClientProtocol, enabled bool) []GroupClientProtocol {
	return domain.SetGroupClientProtocol(protocols, protocol, enabled)
}
