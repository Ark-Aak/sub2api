package service

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
)

type openAIAdmissionPolicyContextKey struct{}
type openAIHealthAvailabilityFallbackContextKey struct{}

func openAIAdmissionPolicyFromContext(ctx context.Context) (OpenAIAdmissionPolicySettings, bool) {
	if ctx == nil {
		return OpenAIAdmissionPolicySettings{}, false
	}
	policy, ok := ctx.Value(openAIAdmissionPolicyContextKey{}).(OpenAIAdmissionPolicySettings)
	if !ok {
		return OpenAIAdmissionPolicySettings{}, false
	}
	return *cloneOpenAIAdmissionPolicySettings(&policy), true
}

func withOpenAIHealthAvailabilityFallback(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, openAIHealthAvailabilityFallbackContextKey{}, true)
}

func openAIHealthAvailabilityFallback(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	enabled, _ := ctx.Value(openAIHealthAvailabilityFallbackContextKey{}).(bool)
	return enabled
}

// OpenAIAdmissionPolicySnapshot returns a detached immutable policy for one
// admission decision. Configuration failures fail open to the disabled
// default; routing must never become unavailable because settings storage is
// temporarily unhealthy.
func (s *OpenAIGatewayService) OpenAIAdmissionPolicySnapshot(ctx context.Context) OpenAIAdmissionPolicySettings {
	if policy, ok := openAIAdmissionPolicyFromContext(ctx); ok {
		return policy
	}
	defaults := DefaultOpenAIAdmissionPolicySettings()
	if s == nil || s.settingService == nil {
		return *defaults
	}
	settings, _ := s.settingService.GetOpenAIAdmissionPolicySettings(ctx)
	if settings == nil {
		return *defaults
	}
	return *settings
}

func withOpenAIAdmissionPolicy(ctx context.Context, policy OpenAIAdmissionPolicySettings) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, openAIAdmissionPolicyContextKey{}, *cloneOpenAIAdmissionPolicySettings(&policy))
}

// WithOpenAIAdmissionPolicySnapshot pins one already-resolved policy to a
// request/turn context. All later scheduler, slot, and lifecycle reads observe
// the same immutable snapshot even if an administrator changes settings while
// the attempt is waiting for capacity.
func WithOpenAIAdmissionPolicySnapshot(ctx context.Context, policy OpenAIAdmissionPolicySettings) context.Context {
	return withOpenAIAdmissionPolicy(ctx, policy)
}

// WithOpenAIAdmissionPolicyDisabled pins one unsupported protocol path to the
// legacy scheduler. It prevents partial lease, health-probe, and sticky-CAS
// behavior until that protocol implements the complete attempt lifecycle.
func WithOpenAIAdmissionPolicyDisabled(ctx context.Context) context.Context {
	policy := DefaultOpenAIAdmissionPolicySettings()
	policy.Mode = OpenAIAdmissionPolicyModeOff
	return withOpenAIAdmissionPolicy(ctx, *policy)
}

func openAIAdmissionPolicyTargetsGroup(policy OpenAIAdmissionPolicySettings, groupID *int64) bool {
	if len(policy.Rollout.GroupAllowlist) == 0 {
		return true
	}
	wanted := int64(0)
	if groupID != nil {
		wanted = *groupID
	}
	for _, candidate := range policy.Rollout.GroupAllowlist {
		if candidate == wanted {
			return true
		}
	}
	return false
}

func openAIAdmissionShadowLogSampled(
	policy OpenAIAdmissionPolicySettings,
	groupID *int64,
	stableKey string,
	accountID int64,
	healthRevision int64,
) bool {
	rate := policy.Rollout.ShadowLogSampleRate
	if rate <= 0 {
		return false
	}
	if rate >= 1 {
		return true
	}
	group := int64(0)
	if groupID != nil {
		group = *groupID
	}
	key := strconv.FormatInt(group, 10) + ":" + strings.TrimSpace(stableKey) + ":" +
		strconv.FormatInt(accountID, 10) + ":" + strconv.FormatInt(healthRevision, 10)
	digest := sha256.Sum256([]byte(key))
	value := float64(binary.BigEndian.Uint64(digest[:8])) / float64(^uint64(0))
	return value < rate
}

func openAIAdmissionRolloutStableKey(ctx context.Context, stableKey string, group int64) string {
	if key := strings.TrimSpace(stableKey); key != "" {
		return "session:" + key
	}
	if ctx != nil {
		if requestID, _ := ctx.Value(ctxkey.RequestID).(string); strings.TrimSpace(requestID) != "" {
			return "request:" + strings.TrimSpace(requestID)
		}
		if clientRequestID, _ := ctx.Value(ctxkey.ClientRequestID).(string); strings.TrimSpace(clientRequestID) != "" {
			return "client_request:" + strings.TrimSpace(clientRequestID)
		}
	}
	// Background/unit callers without request identity retain deterministic
	// group behavior. Gateway HTTP routes always install a request ID.
	return "group:" + strconv.FormatInt(group, 10)
}

// EffectiveOpenAIAdmissionPolicy applies group and deterministic percentage
// rollout without mutating the persisted policy. Requests outside the rollout
// stay on the legacy path by receiving mode=off.
func (s *OpenAIGatewayService) EffectiveOpenAIAdmissionPolicy(
	ctx context.Context,
	groupID *int64,
	stableKey string,
) OpenAIAdmissionPolicySettings {
	// A context snapshot is already the resolved policy for this request/turn.
	// Reapplying rollout after a pool-mode request creates a temporary session
	// key could otherwise flip one in-flight request from active to off midway
	// through admission, mixing managed and legacy slot semantics.
	if policy, ok := openAIAdmissionPolicyFromContext(ctx); ok {
		return policy
	}
	policy := s.OpenAIAdmissionPolicySnapshot(ctx)
	if policy.Mode == OpenAIAdmissionPolicyModeOff || !openAIAdmissionPolicyTargetsGroup(policy, groupID) {
		policy.Mode = OpenAIAdmissionPolicyModeOff
		return policy
	}
	percentage := policy.Rollout.Percentage
	if percentage >= 100 {
		return policy
	}
	if percentage <= 0 {
		policy.Mode = OpenAIAdmissionPolicyModeOff
		return policy
	}
	group := int64(0)
	if groupID != nil {
		group = *groupID
	}
	key := openAIAdmissionRolloutStableKey(ctx, stableKey, group)
	digest := sha256.Sum256([]byte(strconv.FormatInt(group, 10) + ":" + key))
	bucket := int(binary.BigEndian.Uint64(digest[:8]) % 100)
	if bucket >= percentage {
		policy.Mode = OpenAIAdmissionPolicyModeOff
	}
	return policy
}

func OpenAIAdmissionPolicyFingerprint(policy OpenAIAdmissionPolicySettings) [32]byte {
	encoded, err := json.Marshal(policy)
	if err != nil {
		return [32]byte{}
	}
	return sha256.Sum256(encoded)
}

func (s *OpenAIGatewayService) OpenAIAdmissionPolicyMatches(ctx context.Context, expected [32]byte) bool {
	current := s.OpenAIAdmissionPolicySnapshot(ctx)
	return OpenAIAdmissionPolicyFingerprint(current) == expected
}
