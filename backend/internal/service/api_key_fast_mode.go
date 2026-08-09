package service

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func apiKeyFastModePolicyFromContext(ctx context.Context) string {
	if ctx == nil {
		return APIKeyFastModePolicyFollowRequest
	}
	raw, _ := ctx.Value(ctxkey.APIKeyFastModePolicy).(string)
	policy, ok := NormalizeAPIKeyFastModePolicy(strings.TrimSpace(raw))
	if !ok {
		return APIKeyFastModePolicyFollowRequest
	}
	return policy
}

func withAPIKeyFastModePolicy(ctx context.Context, policy string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	normalized, ok := NormalizeAPIKeyFastModePolicy(strings.TrimSpace(policy))
	if !ok {
		normalized = APIKeyFastModePolicyFollowRequest
	}
	return context.WithValue(ctx, ctxkey.APIKeyFastModePolicy, normalized)
}

func apiKeyFastModePricingModel(ctx context.Context, fallback string) string {
	if ctx != nil {
		if model, ok := ctx.Value(ctxkey.Model).(string); ok && strings.TrimSpace(model) != "" {
			return strings.TrimSpace(model)
		}
	}
	return strings.TrimSpace(fallback)
}

func apiKeyFastModeForceOnSupported(ctx context.Context, resolver *ModelPricingResolver, model string) bool {
	if ctx == nil || resolver == nil || resolver.billingService == nil {
		return false
	}
	group, ok := ctx.Value(ctxkey.Group).(*Group)
	if !ok || group == nil || group.ID <= 0 {
		return false
	}
	groupID := group.ID
	resolved := resolver.Resolve(ctx, PricingInput{
		Model:   apiKeyFastModePricingModel(ctx, model),
		GroupID: &groupID,
	})
	if resolved == nil || resolved.Mode != BillingModeToken || resolved.BasePricing == nil {
		return false
	}
	if resolved.SupportsServiceTier || usePriorityServiceTierPricing(OpenAIFastTierPriority, resolved.BasePricing) {
		return true
	}
	_, configured := normalizedFastModeMultiplier(resolved.BasePricing)
	return configured
}

func (s *OpenAIGatewayService) openAIAPIKeyFastModeForceOnSupported(ctx context.Context, account *Account, model string) bool {
	return account != nil && account.IsOpenAI() && apiKeyFastModeForceOnSupported(ctx, s.resolver, model)
}

func (s *GatewayService) claudeAPIKeyFastModeForceOnSupported(ctx context.Context, account *Account, model string) bool {
	return account != nil && account.IsAnthropic() && account.Type == AccountTypeAPIKey &&
		apiKeyFastModeForceOnSupported(ctx, s.resolver, model)
}

func addAnthropicBetaToken(header, token string) string {
	if containsBetaToken(header, token) {
		return header
	}
	header = strings.TrimSpace(header)
	if header == "" {
		return token
	}
	return header + "," + token
}

// applyClaudeAPIKeyFastMode only mutates direct Anthropic API-key requests.
// The resulting beta token is evaluated by the system policy again at the
// caller, so a per-key force_on cannot bypass an administrator block/filter.
func (s *GatewayService) applyClaudeAPIKeyFastMode(
	ctx context.Context,
	account *Account,
	model string,
	body []byte,
	headers http.Header,
) ([]byte, http.Header, error) {
	policy := apiKeyFastModePolicyFromContext(ctx)
	if policy == APIKeyFastModePolicyForceOff {
		if account == nil || !account.IsAnthropic() || account.Type != AccountTypeAPIKey {
			return body, headers, nil
		}
		if headers == nil {
			headers = make(http.Header)
		}
		updated := body
		if strings.EqualFold(strings.TrimSpace(gjson.GetBytes(body, "speed").String()), "fast") {
			var err error
			updated, err = sjson.DeleteBytes(body, "speed")
			if err != nil {
				return body, headers, fmt.Errorf("remove Claude fast speed: %w", err)
			}
		}
		cloned := headers.Clone()
		fastOnly := map[string]struct{}{claude.BetaFastMode: {}}
		setHeaderRaw(cloned, "anthropic-beta", stripBetaTokensWithSet(getHeaderRaw(cloned, "anthropic-beta"), fastOnly))
		return updated, cloned, nil
	}

	if !s.claudeAPIKeyFastModeForceOnSupported(ctx, account, model) {
		return body, headers, nil
	}
	if headers == nil {
		headers = make(http.Header)
	}

	fastRequested := strings.EqualFold(strings.TrimSpace(gjson.GetBytes(body, "speed").String()), "fast") ||
		containsBetaToken(getHeaderRaw(headers, "anthropic-beta"), claude.BetaFastMode)
	if policy != APIKeyFastModePolicyForceOn && !fastRequested {
		return body, headers, nil
	}

	updated, err := sjson.SetBytes(body, "speed", "fast")
	if err != nil {
		return body, headers, fmt.Errorf("set Claude fast speed: %w", err)
	}
	cloned := headers.Clone()
	setHeaderRaw(cloned, "anthropic-beta", addAnthropicBetaToken(getHeaderRaw(cloned, "anthropic-beta"), claude.BetaFastMode))
	return updated, cloned, nil
}
