package service

import (
	"context"
	"net/http"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func fastModeTestContext(policy string, groupID int64) context.Context {
	ctx := context.WithValue(context.Background(), ctxkey.Group, &Group{
		ID:       groupID,
		Platform: PlatformOpenAI,
		Status:   StatusActive,
	})
	return withAPIKeyFastModePolicy(ctx, policy)
}

func fastModeTestResolver(model string, pricing *ModelPricing) *ModelPricingResolver {
	billing := &BillingService{fallbackPrices: map[string]*ModelPricing{model: pricing}}
	return NewModelPricingResolver(nil, billing)
}

func TestApplyOpenAIAPIKeyFastModeThreeStatePolicy(t *testing.T) {
	const model = "gpt-5.6-sol"
	resolver := fastModeTestResolver(model, &ModelPricing{
		InputPricePerToken:          1,
		InputPricePerTokenPriority:  2,
		OutputPricePerToken:         3,
		OutputPricePerTokenPriority: 6,
	})
	svc := &OpenAIGatewayService{resolver: resolver}
	account := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey}

	forced, err := svc.applyOpenAIFastPolicyToBody(
		fastModeTestContext(APIKeyFastModePolicyForceOn, 11),
		account,
		model,
		[]byte(`{"model":"gpt-5.6-sol"}`),
	)
	require.NoError(t, err)
	require.Equal(t, OpenAIFastTierPriority, gjson.GetBytes(forced, "service_tier").String())

	followed, err := svc.applyOpenAIFastPolicyToBody(
		fastModeTestContext(APIKeyFastModePolicyFollowRequest, 11),
		account,
		model,
		[]byte(`{"model":"gpt-5.6-sol","service_tier":"fast"}`),
	)
	require.NoError(t, err)
	require.Equal(t, OpenAIFastTierPriority, gjson.GetBytes(followed, "service_tier").String())

	forcedOff, err := svc.applyOpenAIFastPolicyToBody(
		fastModeTestContext(APIKeyFastModePolicyForceOff, 11),
		account,
		model,
		[]byte(`{"model":"gpt-5.6-sol","service_tier":"priority"}`),
	)
	require.NoError(t, err)
	require.False(t, gjson.GetBytes(forcedOff, "service_tier").Exists())

	flex, err := svc.applyOpenAIFastPolicyToBody(
		fastModeTestContext(APIKeyFastModePolicyForceOff, 11),
		account,
		model,
		[]byte(`{"model":"gpt-5.6-sol","service_tier":"flex"}`),
	)
	require.NoError(t, err)
	require.Equal(t, OpenAIFastTierFlex, gjson.GetBytes(flex, "service_tier").String())
}

func TestApplyOpenAIAPIKeyFastModeForceOnRequiresFastPricing(t *testing.T) {
	const model = "plain-model"
	svc := &OpenAIGatewayService{resolver: fastModeTestResolver(model, &ModelPricing{
		InputPricePerToken:  1,
		OutputPricePerToken: 2,
	})}
	body, err := svc.applyOpenAIFastPolicyToBody(
		fastModeTestContext(APIKeyFastModePolicyForceOn, 12),
		&Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
		model,
		[]byte(`{"model":"plain-model"}`),
	)
	require.NoError(t, err)
	require.False(t, gjson.GetBytes(body, "service_tier").Exists())
}

func TestChannelFastModeMultiplierAppliesToEveryTokenCostComponent(t *testing.T) {
	multiplier := 1.25
	pricing := &ModelPricing{
		InputPricePerToken:         1,
		OutputPricePerToken:        2,
		CacheCreationPricePerToken: 3,
		CacheReadPricePerToken:     4,
		FastModeMultiplier:         &multiplier,
	}

	cost := (&BillingService{}).computeTokenBreakdown(pricing, UsageTokens{
		InputTokens:         10,
		OutputTokens:        5,
		CacheCreationTokens: 2,
		CacheReadTokens:     1,
	}, 2, OpenAIFastTierPriority, false)

	require.InDelta(t, 12.5, cost.InputCost, 1e-9)
	require.InDelta(t, 12.5, cost.OutputCost, 1e-9)
	require.InDelta(t, 7.5, cost.CacheCreationCost, 1e-9)
	require.InDelta(t, 5, cost.CacheReadCost, 1e-9)
	require.InDelta(t, 37.5, cost.TotalCost, 1e-9)
	require.InDelta(t, 75, cost.ActualCost, 1e-9)
}

func TestApplyClaudeAPIKeyFastModeForceOnAndOff(t *testing.T) {
	const model = "claude-sonnet-4"
	resolver := fastModeTestResolver(model, &ModelPricing{
		InputPricePerToken:  1,
		OutputPricePerToken: 2,
		SupportsServiceTier: true,
	})
	svc := &GatewayService{resolver: resolver}
	account := &Account{Platform: PlatformAnthropic, Type: AccountTypeAPIKey}

	forced, headers, err := svc.applyClaudeAPIKeyFastMode(
		fastModeTestContext(APIKeyFastModePolicyForceOn, 13),
		account,
		model,
		[]byte(`{"model":"claude-sonnet-4"}`),
		http.Header{},
	)
	require.NoError(t, err)
	require.Equal(t, "fast", gjson.GetBytes(forced, "speed").String())
	require.Contains(t, getHeaderRaw(headers, "anthropic-beta"), "fast-mode")

	forcedOff, headers, err := svc.applyClaudeAPIKeyFastMode(
		fastModeTestContext(APIKeyFastModePolicyForceOff, 13),
		account,
		model,
		forced,
		headers,
	)
	require.NoError(t, err)
	require.False(t, gjson.GetBytes(forcedOff, "speed").Exists())
	require.NotContains(t, getHeaderRaw(headers, "anthropic-beta"), "fast-mode")
}
