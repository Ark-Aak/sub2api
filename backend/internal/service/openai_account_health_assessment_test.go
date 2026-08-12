package service

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func openAIHealthWindowForAssessment(accountID int64, revision int64, now time.Time, values ...int64) OpenAIAccountHealthWindow {
	samples := make([]OpenAIAccountHealthSample, 0, len(values))
	for index, value := range values {
		value := value
		samples = append(samples, OpenAIAccountHealthSample{
			ObservedAtUnixMilli: now.Add(time.Duration(index-len(values)) * time.Second).UnixMilli(),
			Success:             true,
			TTFTMS:              &value,
		})
	}
	return OpenAIAccountHealthWindow{
		AccountID: accountID,
		Cohort:    "openai:responses:gpt-test",
		State:     OpenAIAccountHealthState{Revision: revision, UpdatedAtUnixMilli: now.UnixMilli()},
		Samples:   samples,
	}
}

func TestAssessOpenAIAccountHealthUsesFiveOfEightWithoutConsecutiveFalsePositive(t *testing.T) {
	now := time.Now()
	policy := *DefaultOpenAIAdmissionPolicySettings()
	policy.Sticky.AbsoluteTTFTMS = 1_000
	policy.Sticky.RelativeTTFTMultiplier = 2
	current := openAIHealthWindowForAssessment(1, 8, now,
		2_000, 2_000, 100, 2_000, 100, 2_000, 100, 2_000)
	peer := openAIHealthWindowForAssessment(2, 8, now, 400, 500, 500, 500, 500, 500, 600, 500)

	assessment := AssessOpenAIAccountHealth(current, []OpenAIAccountHealthWindow{peer}, policy, false, now)
	require.True(t, assessment.Unhealthy)
	require.Equal(t, "slow_ttft_window", assessment.Reason)
	require.Equal(t, 5, assessment.SlowCount)
	require.Equal(t, 1, assessment.ConsecutiveSlow)
	require.Equal(t, float64(1_000), assessment.TTFTThresholdMS)
}

func TestAssessOpenAIAccountHealthRequiresSameCohortRelativeThreshold(t *testing.T) {
	now := time.Now()
	policy := *DefaultOpenAIAdmissionPolicySettings()
	policy.Sticky.AbsoluteTTFTMS = 1_000
	policy.Sticky.RelativeTTFTMultiplier = 2
	current := openAIHealthWindowForAssessment(1, 8, now, 9_000, 9_000, 9_000, 9_000, 9_000, 9_000, 9_000, 9_000)
	peer := openAIHealthWindowForAssessment(2, 8, now, 5_000, 5_000, 5_000, 5_000, 5_000, 5_000, 5_000, 5_000)

	assessment := AssessOpenAIAccountHealth(current, []OpenAIAccountHealthWindow{peer}, policy, false, now)
	require.False(t, assessment.Unhealthy)
	require.Equal(t, float64(5_000), assessment.PeerMedianTTFT)
	require.Equal(t, float64(10_000), assessment.TTFTThresholdMS)
}

func TestAssessOpenAIAccountHealthRaisesThresholdForHotSession(t *testing.T) {
	now := time.Now()
	policy := *DefaultOpenAIAdmissionPolicySettings()
	policy.Sticky.AbsoluteTTFTMS = 1_000
	policy.CacheProtection.HotSessionTTFTMultiplier = 2
	current := openAIHealthWindowForAssessment(1, 8, now, 1_500, 1_500, 1_500, 1_500, 1_500, 1_500, 1_500, 1_500)

	cold := AssessOpenAIAccountHealth(current, nil, policy, false, now)
	hot := AssessOpenAIAccountHealth(current, nil, policy, true, now)
	require.True(t, cold.Unhealthy)
	require.False(t, hot.Unhealthy)
	require.Equal(t, float64(2_000), hot.TTFTThresholdMS)
}

func TestAssessOpenAIAccountHealthErrorRateAndMinimumSamples(t *testing.T) {
	now := time.Now()
	policy := *DefaultOpenAIAdmissionPolicySettings()
	window := openAIHealthWindowForAssessment(1, 8, now, 100, 100, 100, 100, 100, 100, 100, 100)
	for index := 0; index < 4; index++ {
		window.Samples[index].Success = false
		window.Samples[index].TTFTMS = nil
	}

	assessment := AssessOpenAIAccountHealth(window, nil, policy, false, now)
	require.True(t, assessment.Unhealthy)
	require.Equal(t, "error_rate", assessment.Reason)
	require.Equal(t, 0.5, assessment.ErrorRate)

	window.Samples = window.Samples[:7]
	assessment = AssessOpenAIAccountHealth(window, nil, policy, false, now)
	require.False(t, assessment.Unhealthy)
}

func TestAssessOpenAIBackupAccountHealthUsesBackupMinimum(t *testing.T) {
	now := time.Now()
	policy := *DefaultOpenAIAdmissionPolicySettings()
	policy.Sticky.MinSamples = 8
	policy.Migration.MinimumBackupHealthSamples = 4
	window := openAIHealthWindowForAssessment(1, 4, now, 100, 100, 100, 100)
	for index := range window.Samples {
		window.Samples[index].Success = false
		window.Samples[index].TTFTMS = nil
	}

	assessment, known := assessOpenAIBackupAccountHealth(window, policy, now)
	require.True(t, known)
	require.True(t, assessment.Unhealthy)
	require.Equal(t, 4, assessment.FailureCount)
}
