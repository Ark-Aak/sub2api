package service

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/stretchr/testify/require"
)

func TestOpenAIAdmissionShadowLogSamplingHonorsBoundsAndIsStable(t *testing.T) {
	policy := *DefaultOpenAIAdmissionPolicySettings()
	groupID := int64(9)

	policy.Rollout.ShadowLogSampleRate = 0
	require.False(t, openAIAdmissionShadowLogSampled(policy, &groupID, "session", 12, 3))

	policy.Rollout.ShadowLogSampleRate = 1
	require.True(t, openAIAdmissionShadowLogSampled(policy, &groupID, "session", 12, 3))

	policy.Rollout.ShadowLogSampleRate = 0.5
	first := openAIAdmissionShadowLogSampled(policy, &groupID, "session", 12, 3)
	for index := 0; index < 10; index++ {
		require.Equal(t, first, openAIAdmissionShadowLogSampled(policy, &groupID, "session", 12, 3))
	}
}

func TestWithOpenAIAdmissionPolicyDisabledOverridesActiveSnapshot(t *testing.T) {
	policy := *DefaultOpenAIAdmissionPolicySettings()
	policy.Mode = OpenAIAdmissionPolicyModeActive
	ctx := withOpenAIAdmissionPolicy(context.Background(), policy)
	ctx = WithOpenAIAdmissionPolicyDisabled(ctx)

	got := (&OpenAIGatewayService{}).OpenAIAdmissionPolicySnapshot(ctx)
	require.Equal(t, OpenAIAdmissionPolicyModeOff, got.Mode)
}

func TestOpenAIAdmissionRolloutStableKeyUsesRequestIdentityWithoutSession(t *testing.T) {
	ctx := context.WithValue(context.Background(), ctxkey.RequestID, "req-123")
	require.Equal(t, "request:req-123", openAIAdmissionRolloutStableKey(ctx, "", 9))
	require.Equal(t, "session:sticky", openAIAdmissionRolloutStableKey(ctx, "sticky", 9))
	require.Equal(t, "group:9", openAIAdmissionRolloutStableKey(context.Background(), "", 9))
}

func TestWithOpenAIAdmissionPolicySnapshotClonesNestedRolloutState(t *testing.T) {
	policy := *DefaultOpenAIAdmissionPolicySettings()
	policy.Rollout.GroupAllowlist = []int64{7}
	ctx := WithOpenAIAdmissionPolicySnapshot(context.Background(), policy)
	policy.Rollout.GroupAllowlist[0] = 99

	got := (&OpenAIGatewayService{}).OpenAIAdmissionPolicySnapshot(ctx)
	require.Equal(t, []int64{7}, got.Rollout.GroupAllowlist)
}

func TestEffectiveOpenAIAdmissionPolicyDoesNotRerollPinnedSnapshot(t *testing.T) {
	policy := *DefaultOpenAIAdmissionPolicySettings()
	policy.Mode = OpenAIAdmissionPolicyModeActive
	// Percentage remains metadata from the persisted rollout. Once the request
	// has been admitted into active mode, downstream session-key changes must
	// not run the percentage gate again.
	policy.Rollout.Percentage = 0
	ctx := WithOpenAIAdmissionPolicySnapshot(context.Background(), policy)

	got := (&OpenAIGatewayService{}).EffectiveOpenAIAdmissionPolicy(ctx, nil, "pool-retry-session")
	require.Equal(t, OpenAIAdmissionPolicyModeActive, got.Mode)
}
