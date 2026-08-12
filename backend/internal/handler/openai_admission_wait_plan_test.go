package handler

import (
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestOpenAIManagedReacquireWaitPlanPreservesConfiguredBudgets(t *testing.T) {
	h := &OpenAIGatewayHandler{gatewayService: &service.OpenAIGatewayService{}}

	sticky := h.openAIManagedReacquireWaitPlan(nil, 41, 3, true)
	require.Equal(t, &service.AccountWaitPlan{
		AccountID:      41,
		MaxConcurrency: 3,
		Timeout:        45 * time.Second,
		MaxWaiting:     3,
	}, sticky)

	fallback := h.openAIManagedReacquireWaitPlan(nil, 42, 4, false)
	require.Equal(t, &service.AccountWaitPlan{
		AccountID:      42,
		MaxConcurrency: 4,
		Timeout:        30 * time.Second,
		MaxWaiting:     100,
	}, fallback)
}

func TestOpenAIManagedReacquireWaitPlanPreservesExistingBudgets(t *testing.T) {
	h := &OpenAIGatewayHandler{gatewayService: &service.OpenAIGatewayService{}}
	existing := &service.AccountWaitPlan{
		AccountID:      1,
		MaxConcurrency: 2,
		Timeout:        9 * time.Second,
		MaxWaiting:     5,
	}

	plan := h.openAIManagedReacquireWaitPlan(existing, 51, 6, true)
	require.Equal(t, &service.AccountWaitPlan{
		AccountID:      51,
		MaxConcurrency: 6,
		Timeout:        9 * time.Second,
		MaxWaiting:     5,
	}, plan)
	require.Equal(t, int64(1), existing.AccountID, "the scheduler-owned plan must not be mutated")
}
