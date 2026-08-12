package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOpenAIAdmissionCapacityLossFailoverClassification(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		cause      error
		wantReason GatewayFailureReason
		wantScope  GatewayFailureScope
		wantRetry  bool
	}{
		{
			name:       "upstream account lease",
			cause:      ErrUpstreamAccountSlotLeaseLost,
			wantReason: OpenAIAdmissionUpstreamAccountLeaseLostReason,
			wantScope:  GatewayFailureScopeAccount,
			wantRetry:  true,
		},
		{
			name:       "user lease",
			cause:      ErrUserSlotLeaseLost,
			wantReason: OpenAIAdmissionUserSlotLeaseLostReason,
			wantScope:  GatewayFailureScopeRequest,
			wantRetry:  false,
		},
		{
			name:       "health probe ownership",
			cause:      ErrOpenAIAccountHealthProbeOwnershipLost,
			wantReason: OpenAIAdmissionHealthProbeLeaseLostReason,
			wantScope:  GatewayFailureScopeAccount,
			wantRetry:  true,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			wrapped := fmt.Errorf("forward canceled: %w", test.cause)
			require.True(t, IsOpenAIAdmissionCapacityLoss(wrapped))

			failoverErr := NewOpenAIAdmissionCapacityFailoverError(wrapped)
			require.NotNil(t, failoverErr)
			require.ErrorIs(t, failoverErr, test.cause)
			require.Equal(t, http.StatusServiceUnavailable, failoverErr.StatusCode)
			require.Equal(t, http.StatusServiceUnavailable, failoverErr.ClientStatusCode)
			require.Equal(t, OpenAIAdmissionCapacityLostClientMessage, failoverErr.ClientMessage)
			require.Equal(t, GatewayFailureStageAdmissionCapacity, failoverErr.Stage)
			require.Equal(t, test.wantReason, failoverErr.Reason)
			require.Equal(t, test.wantScope, failoverErr.Scope)
			require.Equal(t, test.wantRetry, failoverErr.ShouldRetryNextAccount())
			require.True(t, failoverErr.SafeToFailoverAfterWrite)
			require.False(t, failoverErr.ShouldReportAccountScheduleFailure())
			require.True(t, failoverErr.IsOpenAIAdmissionCapacityLoss())
		})
	}
}

func TestOpenAIAdmissionCapacityLossExcludesUnrelatedCancellation(t *testing.T) {
	t.Parallel()

	require.False(t, IsOpenAIAdmissionCapacityLoss(nil))
	require.False(t, IsOpenAIAdmissionCapacityLoss(context.Canceled))
	require.False(t, IsOpenAIAdmissionCapacityLoss(ErrOpenAIWSIngressLeaseLost))
	require.Nil(t, NewOpenAIAdmissionCapacityFailoverError(errors.New("unrelated")))
}
