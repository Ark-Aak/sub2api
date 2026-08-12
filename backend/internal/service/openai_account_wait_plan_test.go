package service

import (
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestBuildOpenAIAccountWaitPlanUsesConfiguredBudgets(t *testing.T) {
	cfg := &config.Config{}
	cfg.Gateway.Scheduling.StickySessionWaitTimeout = 17 * time.Second
	cfg.Gateway.Scheduling.StickySessionMaxWaiting = 7
	cfg.Gateway.Scheduling.FallbackWaitTimeout = 13 * time.Second
	cfg.Gateway.Scheduling.FallbackMaxWaiting = 11
	svc := &OpenAIGatewayService{cfg: cfg}

	require.Equal(t, &AccountWaitPlan{
		AccountID:      41,
		MaxConcurrency: 3,
		Timeout:        17 * time.Second,
		MaxWaiting:     7,
	}, svc.BuildOpenAIAccountWaitPlan(41, 3, true))
	require.Equal(t, &AccountWaitPlan{
		AccountID:      42,
		MaxConcurrency: 4,
		Timeout:        13 * time.Second,
		MaxWaiting:     11,
	}, svc.BuildOpenAIAccountWaitPlan(42, 4, false))
}
