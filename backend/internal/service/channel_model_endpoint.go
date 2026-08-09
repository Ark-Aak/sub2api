package service

import (
	"context"
	"sort"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

// ChannelModelEndpoint identifies the client-facing API surface used for a
// model request. It intentionally describes protocols/endpoints rather than
// transport modes such as sync, stream, or websocket.
type ChannelModelEndpoint string

const (
	ChannelModelEndpointAnthropicMessages       ChannelModelEndpoint = "anthropic_messages"
	ChannelModelEndpointOpenAIResponses         ChannelModelEndpoint = "openai_responses"
	ChannelModelEndpointOpenAIChatCompletions   ChannelModelEndpoint = "openai_chat_completions"
	ChannelModelEndpointOpenAIEmbeddings        ChannelModelEndpoint = "openai_embeddings"
	ChannelModelEndpointOpenAIAlphaSearch       ChannelModelEndpoint = "openai_alpha_search"
	ChannelModelEndpointOpenAILive              ChannelModelEndpoint = "openai_live"
	ChannelModelEndpointOpenAIImagesGenerations ChannelModelEndpoint = "openai_images_generations"
	ChannelModelEndpointOpenAIImagesEdits       ChannelModelEndpoint = "openai_images_edits"
	ChannelModelEndpointOpenAIImagesBatches     ChannelModelEndpoint = "openai_images_batches"
	ChannelModelEndpointOpenAIVideosGenerations ChannelModelEndpoint = "openai_videos_generations"
	ChannelModelEndpointOpenAIVideosEdits       ChannelModelEndpoint = "openai_videos_edits"
	ChannelModelEndpointOpenAIVideosExtensions  ChannelModelEndpoint = "openai_videos_extensions"
	ChannelModelEndpointGeminiGenerateContent   ChannelModelEndpoint = "gemini_generate_content"
)

var channelModelEndpointOrder = []ChannelModelEndpoint{
	ChannelModelEndpointAnthropicMessages,
	ChannelModelEndpointOpenAIResponses,
	ChannelModelEndpointOpenAIChatCompletions,
	ChannelModelEndpointOpenAIEmbeddings,
	ChannelModelEndpointOpenAIAlphaSearch,
	ChannelModelEndpointOpenAILive,
	ChannelModelEndpointOpenAIImagesGenerations,
	ChannelModelEndpointOpenAIImagesEdits,
	ChannelModelEndpointOpenAIImagesBatches,
	ChannelModelEndpointOpenAIVideosGenerations,
	ChannelModelEndpointOpenAIVideosEdits,
	ChannelModelEndpointOpenAIVideosExtensions,
	ChannelModelEndpointGeminiGenerateContent,
}

var channelModelEndpointRank = func() map[ChannelModelEndpoint]int {
	ranks := make(map[ChannelModelEndpoint]int, len(channelModelEndpointOrder))
	for i, endpoint := range channelModelEndpointOrder {
		ranks[endpoint] = i
	}
	return ranks
}()

func (e ChannelModelEndpoint) IsValid() bool {
	_, ok := channelModelEndpointRank[e]
	return ok
}

// NormalizeChannelModelEndpoints validates, de-duplicates, and consistently
// orders an endpoint allowlist before it enters the cache or database.
func NormalizeChannelModelEndpoints(endpoints []ChannelModelEndpoint) ([]ChannelModelEndpoint, error) {
	if len(endpoints) == 0 {
		return []ChannelModelEndpoint{}, nil
	}
	seen := make(map[ChannelModelEndpoint]struct{}, len(endpoints))
	out := make([]ChannelModelEndpoint, 0, len(endpoints))
	for _, endpoint := range endpoints {
		normalized := ChannelModelEndpoint(strings.ToLower(strings.TrimSpace(string(endpoint))))
		if !normalized.IsValid() {
			return nil, infraerrors.BadRequest(
				"INVALID_CHANNEL_MODEL_ENDPOINT",
				"unsupported channel model endpoint: "+string(endpoint),
			)
		}
		if _, exists := seen[normalized]; exists {
			continue
		}
		seen[normalized] = struct{}{}
		out = append(out, normalized)
	}
	sort.Slice(out, func(i, j int) bool {
		return channelModelEndpointRank[out[i]] < channelModelEndpointRank[out[j]]
	})
	return out, nil
}

func WithChannelModelEndpoint(ctx context.Context, endpoint ChannelModelEndpoint) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ctxkey.ChannelModelEndpoint, endpoint)
}

func ChannelModelEndpointFromContext(ctx context.Context) (ChannelModelEndpoint, bool) {
	if ctx == nil {
		return "", false
	}
	endpoint, ok := ctx.Value(ctxkey.ChannelModelEndpoint).(ChannelModelEndpoint)
	return endpoint, ok && endpoint.IsValid()
}

func (p *ChannelModelPricing) AllowsEndpoint(endpoint ChannelModelEndpoint) bool {
	if p == nil || len(p.AllowedEndpoints) == 0 {
		return true
	}
	if !endpoint.IsValid() {
		return false
	}
	for _, allowed := range p.AllowedEndpoints {
		if allowed == endpoint {
			return true
		}
	}
	return false
}

func (c *Channel) HasEndpointRestrictions() bool {
	if c == nil {
		return false
	}
	for i := range c.ModelPricing {
		if len(c.ModelPricing[i].AllowedEndpoints) > 0 {
			return true
		}
	}
	return false
}

type ChannelModelAccessDecision string

const (
	ChannelModelAccessAllowed            ChannelModelAccessDecision = "allowed"
	ChannelModelAccessModelNotPriced     ChannelModelAccessDecision = "model_not_priced"
	ChannelModelAccessEndpointNotAllowed ChannelModelAccessDecision = "endpoint_not_allowed"
)

// CheckModelEndpointAccess applies model and endpoint restrictions to the
// already-selected billing model. A configured allowlist fails closed when
// the caller did not provide a recognized endpoint context.
func (s *ChannelService) CheckModelEndpointAccess(ctx context.Context, groupID int64, model string) ChannelModelAccessDecision {
	if s == nil {
		return ChannelModelAccessAllowed
	}
	lk, err := s.lookupGroupChannel(ctx, groupID)
	if err != nil || lk == nil {
		return ChannelModelAccessAllowed
	}
	pricing := lookupPricingAcrossPlatforms(lk.cache, groupID, lk.platform, strings.ToLower(model))
	if pricing == nil {
		if lk.channel.RestrictModels {
			return ChannelModelAccessModelNotPriced
		}
		return ChannelModelAccessAllowed
	}
	endpoint, _ := ChannelModelEndpointFromContext(ctx)
	if !pricing.AllowsEndpoint(endpoint) {
		return ChannelModelAccessEndpointNotAllowed
	}
	return ChannelModelAccessAllowed
}
