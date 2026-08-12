package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type healthProbeCircuitOnlyTestCache struct {
	state         OpenAIAccountHealthCircuitState
	getErr        error
	acquire       bool
	getCalls      int
	tryCalls      int
	sawNilContext bool
}

func (c *healthProbeCircuitOnlyTestCache) GetSessionAccountID(context.Context, int64, string) (int64, error) {
	return 0, ErrStickySessionNotFound
}

func (c *healthProbeCircuitOnlyTestCache) SetSessionAccountID(context.Context, int64, string, int64, time.Duration) error {
	return nil
}

func (c *healthProbeCircuitOnlyTestCache) RefreshSessionTTL(context.Context, int64, string, time.Duration) error {
	return nil
}

func (c *healthProbeCircuitOnlyTestCache) DeleteSessionAccountID(context.Context, int64, string) error {
	return nil
}

func (c *healthProbeCircuitOnlyTestCache) GetOpenAIAccountHealthCircuit(
	ctx context.Context,
	_ int64,
	_ string,
) (OpenAIAccountHealthCircuitState, error) {
	c.getCalls++
	c.sawNilContext = c.sawNilContext || ctx == nil
	return c.state, c.getErr
}

func (c *healthProbeCircuitOnlyTestCache) TripOpenAIAccountHealthCircuit(
	context.Context,
	int64,
	string,
	int64,
	time.Duration,
	time.Duration,
	time.Duration,
) (OpenAIAccountHealthCircuitState, error) {
	return c.state, nil
}

func (c *healthProbeCircuitOnlyTestCache) TryAcquireOpenAIAccountHealthProbe(
	ctx context.Context,
	_ int64,
	_ string,
	_ string,
	_ time.Duration,
	_ time.Duration,
) (OpenAIAccountHealthCircuitState, bool, error) {
	c.tryCalls++
	c.sawNilContext = c.sawNilContext || ctx == nil
	return c.state, c.acquire, nil
}

func (c *healthProbeCircuitOnlyTestCache) CompleteOpenAIAccountHealthProbe(
	context.Context,
	OpenAIAccountHealthProbe,
	bool,
	time.Duration,
	time.Duration,
	time.Duration,
) (OpenAIAccountHealthCircuitState, bool, error) {
	return c.state, false, nil
}

func (c *healthProbeCircuitOnlyTestCache) CancelOpenAIAccountHealthProbe(
	context.Context,
	OpenAIAccountHealthProbe,
	time.Duration,
) (bool, error) {
	return false, nil
}

type healthProbeRenewalTestCache struct {
	*healthProbeCircuitOnlyTestCache
	renewOwned     bool
	renewErr       error
	renewCalls     int
	renewSawNilCtx bool
}

func (c *healthProbeRenewalTestCache) RenewOpenAIAccountHealthProbe(
	ctx context.Context,
	_ OpenAIAccountHealthProbe,
	_ time.Duration,
	_ time.Duration,
) (bool, error) {
	c.renewCalls++
	c.renewSawNilCtx = c.renewSawNilCtx || ctx == nil
	return c.renewOwned, c.renewErr
}

type healthProbeRenewalLoopStore struct {
	owned bool
	err   error
	calls chan struct{}
}

func (s *healthProbeRenewalLoopStore) RenewOpenAIAccountHealthProbe(
	context.Context,
	OpenAIAccountHealthProbe,
	time.Duration,
	time.Duration,
) (bool, error) {
	select {
	case s.calls <- struct{}{}:
	default:
	}
	return s.owned, s.err
}

type healthProbeNilContextRepo struct {
	AccountRepository
	account       *Account
	sawNilContext bool
}

func (r *healthProbeNilContextRepo) GetByID(ctx context.Context, _ int64) (*Account, error) {
	r.sawNilContext = ctx == nil
	return r.account, nil
}

func healthProbeRuntimeTestAccount() *Account {
	return &Account{
		ID:          91001,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
	}
}

func healthProbeRuntimeTestSelection(account *Account) *AccountSelectionResult {
	return &AccountSelectionResult{
		Account: account,
		Admission: &OpenAIAdmissionRequirements{
			Platform:          PlatformOpenAI,
			RequiredTransport: OpenAIUpstreamTransportAny,
		},
	}
}

func activeHealthProbeRuntimeTestPolicy() OpenAIAdmissionPolicySettings {
	policy := *DefaultOpenAIAdmissionPolicySettings()
	policy.Mode = OpenAIAdmissionPolicyModeActive
	policy.Lease.OperationTimeoutMS = 100
	return policy
}

func TestConfirmOpenAIAccountHealthAfterAcquireChecksProbeExpiryWithoutRenewalStore(t *testing.T) {
	account := healthProbeRuntimeTestAccount()
	selection := healthProbeRuntimeTestSelection(account)
	cohort := OpenAIAccountHealthCohort(selection, account)
	selection.HealthProbe = &OpenAIAccountHealthProbe{AccountID: account.ID, Cohort: cohort, Token: "owner"}
	policy := activeHealthProbeRuntimeTestPolicy()
	now := time.Now()

	t.Run("unexpired owner", func(t *testing.T) {
		cache := &healthProbeCircuitOnlyTestCache{state: OpenAIAccountHealthCircuitState{
			AccountID:               account.ID,
			Cohort:                  cohort,
			Phase:                   OpenAIAccountHealthCircuitHalfOpen,
			OpenCount:               1,
			TrippedRevision:         1,
			ProbeToken:              "owner",
			ProbeStartedAtUnixMilli: now.Add(-time.Second).UnixMilli(),
			ProbeExpiresAtUnixMilli: now.Add(time.Minute).UnixMilli(),
		}}
		svc := &OpenAIGatewayService{cache: cache}

		require.True(t, svc.ConfirmOpenAIAccountHealthAfterAcquire(nil, selection, account, policy))
		require.False(t, cache.sawNilContext)
	})

	t.Run("expired owner", func(t *testing.T) {
		cache := &healthProbeCircuitOnlyTestCache{state: OpenAIAccountHealthCircuitState{
			AccountID:               account.ID,
			Cohort:                  cohort,
			Phase:                   OpenAIAccountHealthCircuitHalfOpen,
			OpenCount:               1,
			TrippedRevision:         1,
			ProbeToken:              "owner",
			ProbeStartedAtUnixMilli: now.Add(-2 * time.Second).UnixMilli(),
			ProbeExpiresAtUnixMilli: now.Add(-time.Second).UnixMilli(),
		}}
		svc := &OpenAIGatewayService{cache: cache}

		require.False(t, svc.ConfirmOpenAIAccountHealthAfterAcquire(nil, selection, account, policy))
		require.False(t, cache.sawNilContext)
	})

	t.Run("storage error cannot confirm owner", func(t *testing.T) {
		cache := &healthProbeCircuitOnlyTestCache{getErr: errors.New("redis unavailable")}
		svc := &OpenAIGatewayService{cache: cache}

		require.False(t, svc.ConfirmOpenAIAccountHealthAfterAcquire(nil, selection, account, policy))
		require.False(t, cache.sawNilContext)
	})
}

func TestOpenAIAccountHealthCircuitBlocksLetsExpiredHalfOpenProbeReenterAtomicAcquire(t *testing.T) {
	account := healthProbeRuntimeTestAccount()
	req := OpenAIAccountScheduleRequest{
		Platform:           PlatformOpenAI,
		RequestedModel:     "gpt-test",
		RequiredCapability: OpenAIEndpointCapabilityResponses,
	}
	cohort := openAIAccountHealthCohortForScheduleRequest(req, account)
	policy := activeHealthProbeRuntimeTestPolicy()
	ctx := WithOpenAIAdmissionPolicySnapshot(context.Background(), policy)
	now := time.Now()

	t.Run("expired half-open owner waits for atomic probe acquisition", func(t *testing.T) {
		cache := &healthProbeCircuitOnlyTestCache{state: OpenAIAccountHealthCircuitState{
			AccountID:               account.ID,
			Cohort:                  cohort,
			Phase:                   OpenAIAccountHealthCircuitHalfOpen,
			OpenCount:               1,
			TrippedRevision:         1,
			ProbeToken:              "expired-owner",
			ProbeStartedAtUnixMilli: now.Add(-2 * time.Minute).UnixMilli(),
			ProbeExpiresAtUnixMilli: now.Add(-time.Minute).UnixMilli(),
		}}
		svc := &OpenAIGatewayService{cache: cache}

		blocked, waitingForProbe := svc.openAIAccountHealthCircuitBlocks(ctx, req, account)

		require.False(t, blocked)
		require.True(t, waitingForProbe)
	})

	t.Run("live half-open owner remains exclusive", func(t *testing.T) {
		cache := &healthProbeCircuitOnlyTestCache{state: OpenAIAccountHealthCircuitState{
			AccountID:               account.ID,
			Cohort:                  cohort,
			Phase:                   OpenAIAccountHealthCircuitHalfOpen,
			OpenCount:               1,
			TrippedRevision:         1,
			ProbeToken:              "live-owner",
			ProbeStartedAtUnixMilli: now.Add(-time.Minute).UnixMilli(),
			ProbeExpiresAtUnixMilli: now.Add(time.Minute).UnixMilli(),
		}}
		svc := &OpenAIGatewayService{cache: cache}

		blocked, waitingForProbe := svc.openAIAccountHealthCircuitBlocks(ctx, req, account)

		require.True(t, blocked)
		require.False(t, waitingForProbe)
	})
}

func TestConfirmOpenAIAccountHealthAfterAcquireUsesOwnerCheckedRenewal(t *testing.T) {
	account := healthProbeRuntimeTestAccount()
	selection := healthProbeRuntimeTestSelection(account)
	selection.HealthProbe = &OpenAIAccountHealthProbe{
		AccountID: account.ID,
		Cohort:    OpenAIAccountHealthCohort(selection, account),
		Token:     "owner",
	}
	policy := activeHealthProbeRuntimeTestPolicy()

	t.Run("ownership lost", func(t *testing.T) {
		cache := &healthProbeRenewalTestCache{
			healthProbeCircuitOnlyTestCache: &healthProbeCircuitOnlyTestCache{},
			renewOwned:                      false,
		}
		svc := &OpenAIGatewayService{cache: cache}

		require.False(t, svc.ConfirmOpenAIAccountHealthAfterAcquire(nil, selection, account, policy))
		require.Equal(t, 1, cache.renewCalls)
		require.False(t, cache.renewSawNilCtx)
	})

	t.Run("storage error fails closed for an existing owner", func(t *testing.T) {
		cache := &healthProbeRenewalTestCache{
			healthProbeCircuitOnlyTestCache: &healthProbeCircuitOnlyTestCache{},
			renewErr:                        errors.New("redis unavailable"),
		}
		svc := &OpenAIGatewayService{cache: cache}

		require.False(t, svc.ConfirmOpenAIAccountHealthAfterAcquire(nil, selection, account, policy))
		require.Equal(t, 1, cache.renewCalls)
		require.False(t, cache.renewSawNilCtx)
	})
}

func TestBindOpenAIAccountHealthProbeRenewalFailsClosedWithoutRenewalStore(t *testing.T) {
	probe := &OpenAIAccountHealthProbe{AccountID: 92000, Cohort: "openai:responses:gpt-test", Token: "owner"}
	policy := activeHealthProbeRuntimeTestPolicy()
	svc := &OpenAIGatewayService{cache: &healthProbeCircuitOnlyTestCache{}}

	attemptCtx, stop := svc.BindOpenAIAccountHealthProbeRenewal(context.Background(), probe, policy, NewOpenAIAttemptLeaseState())
	defer stop()
	require.ErrorIs(t, context.Cause(attemptCtx), ErrOpenAIAccountHealthProbeOwnershipLost)
}

func TestOpenAIAccountHealthProbeFailClosedWindowReservesExpiryHeadroom(t *testing.T) {
	require.Equal(t, 25*time.Second, openAIAccountHealthProbeFailClosedAfter(30*time.Second, 5*time.Second))
	require.Equal(t, 18*time.Millisecond, openAIAccountHealthProbeFailClosedAfter(20*time.Millisecond, 2*time.Millisecond))
}

func TestOpenAIAccountHealthProbeRenewalLossFailsClosedOnlyBeforeSemanticOutput(t *testing.T) {
	probe := OpenAIAccountHealthProbe{AccountID: 92001, Cohort: "openai:responses:gpt-test", Token: "owner"}

	t.Run("before semantic output", func(t *testing.T) {
		store := &healthProbeRenewalLoopStore{calls: make(chan struct{}, 1)}
		state := NewOpenAIAttemptLeaseState()
		attemptCtx, cancelAttempt := context.WithCancelCause(context.Background())
		lost := make(chan struct{})
		stop := startOpenAIAccountHealthProbeRenewalLoop(
			store,
			probe,
			time.Minute,
			time.Hour,
			100*time.Millisecond,
			5*time.Millisecond,
			func() {
				state.CancelIfSemanticOutputMissing(func() { cancelAttempt(ErrOpenAIAccountHealthProbeOwnershipLost) })
				close(lost)
			},
		)
		defer stop()

		select {
		case <-lost:
		case <-time.After(time.Second):
			t.Fatal("probe ownership loss was not observed")
		}
		select {
		case <-attemptCtx.Done():
		case <-time.After(time.Second):
			t.Fatal("attempt was not canceled after probe ownership loss")
		}
		require.ErrorIs(t, context.Cause(attemptCtx), ErrOpenAIAccountHealthProbeOwnershipLost)
	})

	t.Run("after semantic output", func(t *testing.T) {
		store := &healthProbeRenewalLoopStore{calls: make(chan struct{}, 1)}
		state := NewOpenAIAttemptLeaseState()
		state.MarkSemanticOutputDelivered()
		attemptCtx, cancelAttempt := context.WithCancelCause(context.Background())
		defer cancelAttempt(nil)
		lost := make(chan struct{})
		stop := startOpenAIAccountHealthProbeRenewalLoop(
			store,
			probe,
			time.Minute,
			time.Hour,
			100*time.Millisecond,
			5*time.Millisecond,
			func() {
				state.CancelIfSemanticOutputMissing(func() { cancelAttempt(ErrOpenAIAccountHealthProbeOwnershipLost) })
				close(lost)
			},
		)
		defer stop()

		select {
		case <-lost:
		case <-time.After(time.Second):
			t.Fatal("probe ownership loss was not observed")
		}
		require.NoError(t, attemptCtx.Err())
	})
}

func TestOpenAIAccountHealthProbeRenewalPersistentErrorsFailClosedAfterTTL(t *testing.T) {
	store := &healthProbeRenewalLoopStore{
		err:   errors.New("redis unavailable"),
		calls: make(chan struct{}, 16),
	}
	probe := OpenAIAccountHealthProbe{AccountID: 92002, Cohort: "openai:responses:gpt-test", Token: "owner"}
	lost := make(chan struct{})
	stop := startOpenAIAccountHealthProbeRenewalLoop(
		store,
		probe,
		20*time.Millisecond,
		time.Hour,
		2*time.Millisecond,
		5*time.Millisecond,
		func() { close(lost) },
	)
	defer stop()

	select {
	case <-lost:
	case <-time.After(time.Second):
		t.Fatal("persistent renewal errors did not fail closed after the probe TTL")
	}
	stop()
	require.GreaterOrEqual(t, len(store.calls), 2)
}

func TestAcquireOpenAIAccountHealthPermitForSelectionPreservesWSFallback(t *testing.T) {
	account := healthProbeRuntimeTestAccount()
	selection := healthProbeRuntimeTestSelection(account)
	selection.HealthAvailabilityFallback = true
	cache := &healthProbeCircuitOnlyTestCache{state: OpenAIAccountHealthCircuitState{
		AccountID:               account.ID,
		Cohort:                  OpenAIAccountHealthCohort(selection, account),
		Phase:                   OpenAIAccountHealthCircuitHalfOpen,
		OpenCount:               1,
		TrippedRevision:         1,
		ProbeToken:              "another-turn",
		ProbeStartedAtUnixMilli: time.Now().Add(-time.Second).UnixMilli(),
		ProbeExpiresAtUnixMilli: time.Now().Add(time.Minute).UnixMilli(),
	}}
	svc := &OpenAIGatewayService{
		cache: cache,
		cfg:   &config.Config{RunMode: config.RunModeSimple},
	}
	policy := activeHealthProbeRuntimeTestPolicy()

	permit, probe := svc.AcquireOpenAIAccountHealthPermitForSelection(nil, selection, account, policy)
	require.True(t, permit)
	require.Nil(t, probe)
	require.Zero(t, cache.getCalls)
	require.Zero(t, cache.tryCalls)

	turnCtx := WithOpenAIAdmissionPolicySnapshot(context.Background(), policy)
	verdict := svc.RevalidateOpenAIAccountSelection(turnCtx, selection)
	require.True(t, verdict.Eligible)
	require.Equal(t, "eligible", verdict.Reason)
	require.Zero(t, cache.getCalls)
	require.Zero(t, cache.tryCalls)
}

func TestRevalidateOpenAIAccountSelectionNormalizesNilContext(t *testing.T) {
	account := healthProbeRuntimeTestAccount()
	repo := &healthProbeNilContextRepo{account: account}
	svc := &OpenAIGatewayService{
		accountRepo: repo,
		cfg:         &config.Config{RunMode: config.RunModeSimple},
	}

	verdict := svc.RevalidateOpenAIAccountSelection(nil, healthProbeRuntimeTestSelection(account))
	require.True(t, verdict.Eligible)
	require.False(t, repo.sawNilContext)
}

func TestRevalidateOpenAIAccountSelectionPreservesProxyFailOpenBypass(t *testing.T) {
	proxyID := int64(93001)
	account := healthProbeRuntimeTestAccount()
	account.ProxyID = &proxyID
	circuit := newOpenAIProxyStreamCircuit(openAIProxyStreamCircuitSettings{
		failureThreshold: 1,
		failureWindow:    time.Minute,
		quarantineTTL:    time.Minute,
		collapseInterval: 0,
		maxEntries:       8,
	})
	tripped, _ := circuit.recordFailure(proxyID, time.Now())
	require.True(t, tripped)
	svc := &OpenAIGatewayService{
		cfg:                      &config.Config{RunMode: config.RunModeSimple},
		openaiProxyStreamCircuit: circuit,
	}
	selection := healthProbeRuntimeTestSelection(account)

	verdict := svc.RevalidateOpenAIAccountSelection(nil, selection)
	require.False(t, verdict.Eligible)
	require.Equal(t, "proxy_quarantined", verdict.Reason)

	selection.ProxyQuarantineBypass = true
	verdict = svc.RevalidateOpenAIAccountSelection(nil, selection)
	require.True(t, verdict.Eligible)
	require.Equal(t, "eligible", verdict.Reason)
}

var _ GatewayCache = (*healthProbeCircuitOnlyTestCache)(nil)
var _ OpenAIAccountHealthCircuitStore = (*healthProbeCircuitOnlyTestCache)(nil)
var _ OpenAIAccountHealthProbeRenewalStore = (*healthProbeRenewalTestCache)(nil)
