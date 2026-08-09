package service

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGroupClientProtocolDefaultsPreserveLegacyPlatformBehavior(t *testing.T) {
	require.Equal(t, []GroupClientProtocol{
		GroupClientProtocolOpenAIResponses,
		GroupClientProtocolOpenAIChatCompletions,
	}, defaultGroupClientProtocols(PlatformOpenAI))
	require.Equal(t, []GroupClientProtocol{
		GroupClientProtocolAnthropicMessages,
		GroupClientProtocolOpenAIResponses,
		GroupClientProtocolOpenAIChatCompletions,
		GroupClientProtocolGeminiGenerateContent,
	}, defaultGroupClientProtocols(PlatformGemini))
	require.Empty(t, defaultGroupClientProtocols(PlatformNovelAI))
}

func TestNormalizeExplicitGroupClientProtocolsCanonicalizesOrder(t *testing.T) {
	protocols, err := normalizeExplicitGroupClientProtocols(PlatformGemini, []GroupClientProtocol{
		GroupClientProtocolGeminiGenerateContent,
		GroupClientProtocolAnthropicMessages,
		GroupClientProtocolOpenAIChatCompletions,
	})
	require.NoError(t, err)
	require.Equal(t, []GroupClientProtocol{
		GroupClientProtocolAnthropicMessages,
		GroupClientProtocolOpenAIChatCompletions,
		GroupClientProtocolGeminiGenerateContent,
	}, protocols)
}

func TestNormalizeExplicitGroupClientProtocolsRejectsUnknownUnsupportedAndDuplicate(t *testing.T) {
	_, err := normalizeExplicitGroupClientProtocols(PlatformOpenAI, []GroupClientProtocol{"unknown"})
	require.Error(t, err)

	_, err = normalizeExplicitGroupClientProtocols(PlatformOpenAI, []GroupClientProtocol{GroupClientProtocolGeminiGenerateContent})
	require.Error(t, err)

	_, err = normalizeExplicitGroupClientProtocols(PlatformOpenAI, []GroupClientProtocol{
		GroupClientProtocolOpenAIResponses,
		GroupClientProtocolOpenAIResponses,
	})
	require.Error(t, err)
}

func TestGroupAllowsOnlyExplicitClientProtocols(t *testing.T) {
	group := &Group{AllowedClientProtocols: []GroupClientProtocol{GroupClientProtocolOpenAIResponses}}
	require.True(t, group.AllowsClientProtocol(GroupClientProtocolOpenAIResponses))
	require.False(t, group.AllowsClientProtocol(GroupClientProtocolOpenAIChatCompletions))
	require.False(t, (*Group)(nil).AllowsClientProtocol(GroupClientProtocolOpenAIResponses))
}
