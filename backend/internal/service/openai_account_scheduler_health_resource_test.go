package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type schedulerMigrationHealthBatchCall struct {
	cohort     string
	accountIDs []int64
}

type schedulerMigrationHealthBatchCache struct {
	GatewayCache
	calls []schedulerMigrationHealthBatchCall
}

func (c *schedulerMigrationHealthBatchCache) GetOpenAIAccountHealthWindows(
	_ context.Context,
	accountIDs []int64,
	cohort string,
) (map[int64]OpenAIAccountHealthWindow, error) {
	c.calls = append(c.calls, schedulerMigrationHealthBatchCall{
		cohort:     cohort,
		accountIDs: append([]int64(nil), accountIDs...),
	})
	now := time.Now()
	ttft := int64(100)
	windows := make(map[int64]OpenAIAccountHealthWindow, len(accountIDs))
	for _, accountID := range accountIDs {
		samples := make([]OpenAIAccountHealthSample, 4)
		for index := range samples {
			samples[index] = OpenAIAccountHealthSample{
				ObservedAtUnixMilli: now.Add(time.Duration(index-4) * time.Second).UnixMilli(),
				Success:             true,
				TTFTMS:              &ttft,
			}
		}
		windows[accountID] = OpenAIAccountHealthWindow{
			AccountID: accountID,
			Cohort:    cohort,
			Samples:   samples,
		}
	}
	return windows, nil
}

func TestBuildOpenAIAccountLoadPlanBoundsAndBatchesMigrationHealthReads(t *testing.T) {
	const accountCount = 40
	filtered := make([]*Account, 0, accountCount)
	for accountID := int64(1); accountID <= accountCount; accountID++ {
		mappedModel := "cohort-a"
		if accountID%2 == 0 {
			mappedModel = "cohort-b"
		}
		filtered = append(filtered, &Account{
			ID:       accountID,
			Platform: PlatformOpenAI,
			Credentials: map[string]any{
				"model_mapping": map[string]any{"requested-model": mappedModel},
			},
		})
	}

	cache := &schedulerMigrationHealthBatchCache{}
	service := &OpenAIGatewayService{cache: cache}
	scheduler := &defaultOpenAIAccountScheduler{service: service}
	loadMap := make(map[int64]*AccountLoadInfo, accountCount)
	for accountID := int64(1); accountID <= accountCount; accountID++ {
		loadRate := 100
		if accountID == 39 {
			loadRate = 0
		}
		loadMap[accountID] = &AccountLoadInfo{AccountID: accountID, LoadRate: loadRate}
	}
	policy := *DefaultOpenAIAdmissionPolicySettings()
	policy.Mode = OpenAIAdmissionPolicyModeActive
	ctx := withOpenAIAdmissionPolicy(context.Background(), policy)
	req := OpenAIAccountScheduleRequest{
		Platform:                   PlatformOpenAI,
		RequestedModel:             "requested-model",
		MigrationSourceAccountID:   1000,
		MigrationPreferredBackupID: accountCount,
	}

	plan := scheduler.buildOpenAIAccountLoadPlan(ctx, req, filtered, loadMap)

	requestedIDs := make(map[int64]struct{}, openAIMigrationHealthReadLimit)
	for _, call := range cache.calls {
		require.NotEmpty(t, call.cohort)
		for _, accountID := range call.accountIDs {
			requestedIDs[accountID] = struct{}{}
		}
	}
	require.Len(t, cache.calls, 2, "accounts sharing a cohort should use one batch read")
	require.Len(t, requestedIDs, openAIMigrationHealthReadLimit)
	require.Contains(t, requestedIDs, int64(accountCount), "the preferred backup must be inspected even beyond the initial cap")
	require.Contains(t, requestedIDs, int64(39), "the best base-ranked candidate must be inspected even near the end of repository order")
	require.NotContains(t, requestedIDs, int64(31))
	require.NotContains(t, requestedIDs, int64(32))

	candidates := make(map[int64]openAIAccountCandidateScore, len(plan.allCandidates))
	for _, candidate := range plan.allCandidates {
		candidates[candidate.account.ID] = candidate
	}
	require.Equal(t, policy.Migration.MinimumBackupHealthSamples, candidates[accountCount].backupHealthSamples)
	require.True(t, candidates[accountCount].backupKnownHealthy)
	require.Zero(t, candidates[32].backupHealthSamples, "account outside the %d-account inspection budget should remain unknown", openAIMigrationHealthReadLimit)
}
