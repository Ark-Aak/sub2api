package domain

import "fmt"

// GroupClientProtocol identifies a public text protocol accepted by a group.
type GroupClientProtocol string

const (
	GroupClientProtocolAnthropicMessages     GroupClientProtocol = "anthropic_messages"
	GroupClientProtocolOpenAIResponses       GroupClientProtocol = "openai_responses"
	GroupClientProtocolOpenAIChatCompletions GroupClientProtocol = "openai_chat_completions"
	GroupClientProtocolGeminiGenerateContent GroupClientProtocol = "gemini_generate_content"
)

var canonicalGroupClientProtocols = []GroupClientProtocol{
	GroupClientProtocolAnthropicMessages,
	GroupClientProtocolOpenAIResponses,
	GroupClientProtocolOpenAIChatCompletions,
	GroupClientProtocolGeminiGenerateContent,
}

// SupportedGroupClientProtocols returns protocols implemented for a concrete
// platform. Composite groups are validated again after their target platform
// is resolved, so they may configure every public protocol.
func SupportedGroupClientProtocols(platform string) []GroupClientProtocol {
	switch platform {
	case PlatformAnthropic, PlatformOpenAI, PlatformGrok:
		return []GroupClientProtocol{
			GroupClientProtocolAnthropicMessages,
			GroupClientProtocolOpenAIResponses,
			GroupClientProtocolOpenAIChatCompletions,
		}
	case PlatformGemini, PlatformAntigravity, PlatformComposite:
		return append([]GroupClientProtocol{}, canonicalGroupClientProtocols...)
	default:
		return []GroupClientProtocol{}
	}
}

// DefaultGroupClientProtocols preserves the protocols accepted before the
// explicit gate was introduced.
func DefaultGroupClientProtocols(platform string) []GroupClientProtocol {
	switch platform {
	case PlatformAnthropic:
		return []GroupClientProtocol{
			GroupClientProtocolAnthropicMessages,
			GroupClientProtocolOpenAIResponses,
			GroupClientProtocolOpenAIChatCompletions,
		}
	case PlatformOpenAI:
		return []GroupClientProtocol{
			GroupClientProtocolOpenAIResponses,
			GroupClientProtocolOpenAIChatCompletions,
		}
	case PlatformGemini, PlatformAntigravity, PlatformComposite:
		return append([]GroupClientProtocol{}, canonicalGroupClientProtocols...)
	case PlatformGrok:
		return []GroupClientProtocol{
			GroupClientProtocolAnthropicMessages,
			GroupClientProtocolOpenAIResponses,
			GroupClientProtocolOpenAIChatCompletions,
		}
	default:
		return []GroupClientProtocol{}
	}
}

// ValidateGroupClientProtocols validates and canonicalizes an explicit set.
func ValidateGroupClientProtocols(platform string, protocols []GroupClientProtocol) ([]GroupClientProtocol, error) {
	supported := make(map[GroupClientProtocol]struct{})
	for _, protocol := range SupportedGroupClientProtocols(platform) {
		supported[protocol] = struct{}{}
	}
	known := make(map[GroupClientProtocol]struct{}, len(canonicalGroupClientProtocols))
	for _, protocol := range canonicalGroupClientProtocols {
		known[protocol] = struct{}{}
	}
	seen := make(map[GroupClientProtocol]struct{}, len(protocols))
	for i, protocol := range protocols {
		if _, ok := known[protocol]; !ok {
			return nil, fmt.Errorf("allowed_client_protocols[%d] contains unknown protocol %q", i, protocol)
		}
		if _, ok := supported[protocol]; !ok {
			return nil, fmt.Errorf("protocol %q is not supported by platform %q", protocol, platform)
		}
		if _, ok := seen[protocol]; ok {
			return nil, fmt.Errorf("protocol %q is duplicated", protocol)
		}
		seen[protocol] = struct{}{}
	}
	out := make([]GroupClientProtocol, 0, len(seen))
	for _, protocol := range canonicalGroupClientProtocols {
		if _, ok := seen[protocol]; ok {
			out = append(out, protocol)
		}
	}
	return out, nil
}

func HasGroupClientProtocol(protocols []GroupClientProtocol, target GroupClientProtocol) bool {
	for _, protocol := range protocols {
		if protocol == target {
			return true
		}
	}
	return false
}

func SetGroupClientProtocol(protocols []GroupClientProtocol, target GroupClientProtocol, enabled bool) []GroupClientProtocol {
	selected := make(map[GroupClientProtocol]struct{}, len(protocols)+1)
	for _, protocol := range protocols {
		selected[protocol] = struct{}{}
	}
	if enabled {
		selected[target] = struct{}{}
	} else {
		delete(selected, target)
	}
	out := make([]GroupClientProtocol, 0, len(selected))
	for _, protocol := range canonicalGroupClientProtocols {
		if _, ok := selected[protocol]; ok {
			out = append(out, protocol)
		}
	}
	return out
}
