//go:build unit

package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNormalizeChannelModelEndpoints(t *testing.T) {
	got, err := NormalizeChannelModelEndpoints([]ChannelModelEndpoint{
		" openai_images_edits ",
		ChannelModelEndpointOpenAIResponses,
		ChannelModelEndpointOpenAIImagesEdits,
		"OPENAI_IMAGES_GENERATIONS",
	})
	require.NoError(t, err)
	require.Equal(t, []ChannelModelEndpoint{
		ChannelModelEndpointOpenAIResponses,
		ChannelModelEndpointOpenAIImagesGenerations,
		ChannelModelEndpointOpenAIImagesEdits,
	}, got)

	empty, err := NormalizeChannelModelEndpoints(nil)
	require.NoError(t, err)
	require.NotNil(t, empty)
	require.Empty(t, empty)

	_, err = NormalizeChannelModelEndpoints([]ChannelModelEndpoint{"unknown_endpoint"})
	require.Error(t, err)
	require.Contains(t, err.Error(), "unsupported channel model endpoint")
}

func TestChannelModelEndpointContext(t *testing.T) {
	_, ok := ChannelModelEndpointFromContext(context.Background())
	require.False(t, ok)

	ctx := WithChannelModelEndpoint(context.Background(), ChannelModelEndpointOpenAIImagesGenerations)
	got, ok := ChannelModelEndpointFromContext(ctx)
	require.True(t, ok)
	require.Equal(t, ChannelModelEndpointOpenAIImagesGenerations, got)

	invalid := WithChannelModelEndpoint(context.Background(), "invalid")
	_, ok = ChannelModelEndpointFromContext(invalid)
	require.False(t, ok)
}

func TestChannelModelPricingCloneCopiesAllowedEndpoints(t *testing.T) {
	original := ChannelModelPricing{
		AllowedEndpoints: []ChannelModelEndpoint{ChannelModelEndpointOpenAIResponses},
	}
	clone := original.Clone()
	clone.AllowedEndpoints[0] = ChannelModelEndpointOpenAIImagesGenerations
	require.Equal(t, ChannelModelEndpointOpenAIResponses, original.AllowedEndpoints[0])
}

func TestCheckModelEndpointAccess(t *testing.T) {
	channel := Channel{
		ID:                 1,
		Status:             StatusActive,
		GroupIDs:           []int64{10},
		RestrictModels:     false,
		BillingModelSource: BillingModelSourceRequested,
		ModelPricing: []ChannelModelPricing{
			{
				Platform:         PlatformOpenAI,
				Models:           []string{"gpt-image-2"},
				AllowedEndpoints: []ChannelModelEndpoint{ChannelModelEndpointOpenAIImagesGenerations},
			},
			{
				Platform:         PlatformOpenAI,
				Models:           []string{"gpt-legacy-*"},
				AllowedEndpoints: []ChannelModelEndpoint{ChannelModelEndpointOpenAIResponses},
			},
			{
				Platform: PlatformOpenAI,
				Models:   []string{"gpt-unrestricted"},
			},
		},
	}
	svc := newTestChannelService(makeStandardRepo(channel, map[int64]string{10: PlatformOpenAI}))

	generationCtx := WithChannelModelEndpoint(context.Background(), ChannelModelEndpointOpenAIImagesGenerations)
	responsesCtx := WithChannelModelEndpoint(context.Background(), ChannelModelEndpointOpenAIResponses)

	require.Equal(t, ChannelModelAccessAllowed, svc.CheckModelEndpointAccess(generationCtx, 10, "GPT-IMAGE-2"))
	require.Equal(t, ChannelModelAccessEndpointNotAllowed, svc.CheckModelEndpointAccess(responsesCtx, 10, "gpt-image-2"))
	require.Equal(t, ChannelModelAccessEndpointNotAllowed, svc.CheckModelEndpointAccess(context.Background(), 10, "gpt-image-2"))
	require.Equal(t, ChannelModelAccessAllowed, svc.CheckModelEndpointAccess(responsesCtx, 10, "gpt-legacy-2025"))
	require.Equal(t, ChannelModelAccessEndpointNotAllowed, svc.CheckModelEndpointAccess(generationCtx, 10, "gpt-legacy-2025"))
	require.Equal(t, ChannelModelAccessAllowed, svc.CheckModelEndpointAccess(context.Background(), 10, "gpt-unrestricted"))
	require.Equal(t, ChannelModelAccessAllowed, svc.CheckModelEndpointAccess(context.Background(), 10, "unpriced-model"))

	channel.RestrictModels = true
	restrictedSvc := newTestChannelService(makeStandardRepo(channel, map[int64]string{10: PlatformOpenAI}))
	require.Equal(t, ChannelModelAccessModelNotPriced, restrictedSvc.CheckModelEndpointAccess(generationCtx, 10, "unpriced-model"))
}

func TestValidateChannelConfigNormalizesEndpointRestrictions(t *testing.T) {
	pricing := []ChannelModelPricing{{
		Platform: PlatformOpenAI,
		Models:   []string{"gpt-image-2"},
		AllowedEndpoints: []ChannelModelEndpoint{
			ChannelModelEndpointOpenAIImagesEdits,
			ChannelModelEndpointOpenAIImagesGenerations,
			ChannelModelEndpointOpenAIImagesEdits,
		},
	}}
	require.NoError(t, validateChannelConfig(pricing, nil))
	require.Equal(t, []ChannelModelEndpoint{
		ChannelModelEndpointOpenAIImagesGenerations,
		ChannelModelEndpointOpenAIImagesEdits,
	}, pricing[0].AllowedEndpoints)
}
