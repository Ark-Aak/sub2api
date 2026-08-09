//go:build unit

package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/stretchr/testify/require"
)

type fallbackGroupRepoStub struct {
	stubGroupRepoForAvailable
	byID             map[int64]*Group
	activeByPlatform map[string][]Group
}

func (s *fallbackGroupRepoStub) GetByIDLite(_ context.Context, id int64) (*Group, error) {
	group := s.byID[id]
	if group == nil {
		return nil, ErrGroupNotFound
	}
	return cloneGroupForGatewayRequest(group), nil
}

func (s *fallbackGroupRepoStub) ListActiveByPlatform(_ context.Context, platform string) ([]Group, error) {
	return append([]Group(nil), s.activeByPlatform[platform]...), nil
}

func (s *fallbackGroupRepoStub) ListActiveByPlatformLite(ctx context.Context, platform string) ([]Group, error) {
	return s.ListActiveByPlatform(ctx, platform)
}

type schedulerAvailabilityObserverStub struct {
	observations map[string]SchedulerAvailabilityObservation
	errors       map[string]error
}

func (s *schedulerAvailabilityObserverStub) GetAvailabilityObservation(_ context.Context, bucket SchedulerBucket) (SchedulerAvailabilityObservation, bool, error) {
	if err := s.errors[bucket.String()]; err != nil {
		return SchedulerAvailabilityObservation{}, false, err
	}
	observation, found := s.observations[bucket.String()]
	return observation, found, nil
}

type fallbackRPMRepoStub struct {
	UserGroupRateRepository
	overrides map[int64]*int
	calls     []int64
}

func (s *fallbackRPMRepoStub) GetRPMOverrideByUserAndGroup(_ context.Context, _, groupID int64) (*int, error) {
	s.calls = append(s.calls, groupID)
	return cloneGroupValuePointer(s.overrides[groupID]), nil
}

func fallbackAPIKey(bound *Group) *APIKey {
	groupID := bound.ID
	oldOverride := 77
	return &APIKey{
		ID:                                    9,
		UserID:                                7,
		GroupID:                               &groupID,
		Group:                                 bound,
		FallbackToDefaultGroupWhenUnavailable: true,
		ModelMapping:                          map[string]string{"alias": "target"},
		User: &User{
			ID:                   7,
			AllowedGroups:        []int64{bound.ID},
			UserGroupRPMOverride: &oldOverride,
		},
	}
}

func availabilityFor(group *Group) SchedulerBucket {
	bucket, ok := schedulerAvailabilityBucket(context.Background(), group)
	if !ok {
		panic("invalid availability test group")
	}
	return bucket
}

func forcedAvailabilityFor(group *Group, platform string) SchedulerBucket {
	ctx := context.WithValue(context.Background(), ctxkey.ForcePlatform, platform)
	bucket, ok := schedulerAvailabilityBucket(ctx, group)
	if !ok {
		panic("invalid forced availability test group")
	}
	return bucket
}

func newFallbackAPIKeyService(repo *fallbackGroupRepoStub, observer SchedulerAvailabilityObserver, rpmRepo UserGroupRateRepository) *APIKeyService {
	return &APIKeyService{
		groupRepo:             repo,
		userGroupRateRepo:     rpmRepo,
		schedulerAvailability: observer,
		cfg:                   &config.Config{},
	}
}

func TestApplyGatewayGroupFallbackUsesConfiguredAvailableGroupWithoutMutatingSnapshot(t *testing.T) {
	now := time.Now()
	fallbackID := int64(2)
	bound := &Group{
		ID:                         1,
		Name:                       "bound",
		Platform:                   PlatformOpenAI,
		Status:                     StatusActive,
		UnavailableFallbackGroupID: &fallbackID,
		AllowedClientProtocols:     []GroupClientProtocol{GroupClientProtocolOpenAIResponses},
	}
	fallback := &Group{ID: 2, Name: "fallback", Platform: PlatformOpenAI, Status: StatusActive}
	repo := &fallbackGroupRepoStub{byID: map[int64]*Group{2: fallback}}
	observer := &schedulerAvailabilityObserverStub{observations: map[string]SchedulerAvailabilityObservation{
		availabilityFor(bound).String():    {AvailableCount: 0, ObservedAt: now},
		availabilityFor(fallback).String(): {AvailableCount: 3, ObservedAt: now},
	}}
	override := 12
	rpmRepo := &fallbackRPMRepoStub{overrides: map[int64]*int{fallback.ID: &override}}
	svc := newFallbackAPIKeyService(repo, observer, rpmRepo)
	original := fallbackAPIKey(bound)

	selected := svc.ApplyGatewayGroupFallback(context.Background(), original)
	require.NotSame(t, original, selected)
	require.Equal(t, fallback.ID, *selected.GroupID)
	require.Equal(t, fallback.ID, selected.Group.ID)
	require.NotNil(t, selected.User.UserGroupRPMOverride)
	require.Equal(t, override, *selected.User.UserGroupRPMOverride)
	require.Equal(t, []int64{fallback.ID}, rpmRepo.calls)

	selected.ModelMapping["alias"] = "changed"
	selected.Group.AllowedClientProtocols = append(selected.Group.AllowedClientProtocols, GroupClientProtocolOpenAIChatCompletions)
	selected.User.AllowedGroups[0] = 999
	require.Equal(t, "target", original.ModelMapping["alias"])
	require.Equal(t, bound.ID, *original.GroupID)
	require.Equal(t, []GroupClientProtocol{GroupClientProtocolOpenAIResponses}, original.Group.AllowedClientProtocols)
	require.Equal(t, []int64{bound.ID}, original.User.AllowedGroups)
}

func TestApplyGatewayGroupFallbackUsesForcedPlatformAvailability(t *testing.T) {
	now := time.Now()
	fallbackID := int64(2)
	bound := &Group{
		ID:                         1,
		Platform:                   PlatformAnthropic,
		Status:                     StatusActive,
		UnavailableFallbackGroupID: &fallbackID,
	}
	fallback := &Group{ID: 2, Platform: PlatformAnthropic, Status: StatusActive}
	repo := &fallbackGroupRepoStub{byID: map[int64]*Group{fallback.ID: fallback}}
	observer := &schedulerAvailabilityObserverStub{observations: map[string]SchedulerAvailabilityObservation{
		availabilityFor(bound).String():                               {AvailableCount: 4, ObservedAt: now},
		forcedAvailabilityFor(bound, PlatformAntigravity).String():    {AvailableCount: 0, ObservedAt: now},
		forcedAvailabilityFor(fallback, PlatformAntigravity).String(): {AvailableCount: 1, ObservedAt: now},
	}}
	ctx := context.WithValue(context.Background(), ctxkey.ForcePlatform, PlatformAntigravity)

	selected := newFallbackAPIKeyService(repo, observer, nil).ApplyGatewayGroupFallback(ctx, fallbackAPIKey(bound))
	require.Equal(t, fallback.ID, *selected.GroupID)
}

func TestApplyGatewayGroupFallbackSkipsUnavailableChainHops(t *testing.T) {
	now := time.Now()
	firstID := int64(2)
	secondID := int64(3)
	bound := &Group{ID: 1, Platform: PlatformOpenAI, Status: StatusActive, UnavailableFallbackGroupID: &firstID}
	first := &Group{ID: 2, Platform: PlatformOpenAI, Status: StatusActive, UnavailableFallbackGroupID: &secondID}
	second := &Group{ID: 3, Platform: PlatformOpenAI, Status: StatusActive}
	repo := &fallbackGroupRepoStub{byID: map[int64]*Group{2: first, 3: second}}
	observer := &schedulerAvailabilityObserverStub{observations: map[string]SchedulerAvailabilityObservation{
		availabilityFor(bound).String():  {AvailableCount: 0, ObservedAt: now},
		availabilityFor(first).String():  {AvailableCount: 0, ObservedAt: now},
		availabilityFor(second).String(): {AvailableCount: 1, ObservedAt: now},
	}}

	selected := newFallbackAPIKeyService(repo, observer, nil).ApplyGatewayGroupFallback(context.Background(), fallbackAPIKey(bound))
	require.Equal(t, second.ID, *selected.GroupID)
}

func TestApplyGatewayGroupFallbackSkipsUnauthorizedExclusiveChainHop(t *testing.T) {
	now := time.Now()
	firstID := int64(2)
	secondID := int64(3)
	bound := &Group{ID: 1, Platform: PlatformOpenAI, Status: StatusActive, UnavailableFallbackGroupID: &firstID}
	unauthorized := &Group{ID: 2, Platform: PlatformOpenAI, Status: StatusActive, IsExclusive: true, UnavailableFallbackGroupID: &secondID}
	allowed := &Group{ID: 3, Platform: PlatformOpenAI, Status: StatusActive}
	repo := &fallbackGroupRepoStub{byID: map[int64]*Group{2: unauthorized, 3: allowed}}
	observer := &schedulerAvailabilityObserverStub{observations: map[string]SchedulerAvailabilityObservation{
		availabilityFor(bound).String():        {AvailableCount: 0, ObservedAt: now},
		availabilityFor(unauthorized).String(): {AvailableCount: 1, ObservedAt: now},
		availabilityFor(allowed).String():      {AvailableCount: 1, ObservedAt: now},
	}}

	selected := newFallbackAPIKeyService(repo, observer, nil).ApplyGatewayGroupFallback(context.Background(), fallbackAPIKey(bound))
	require.Equal(t, allowed.ID, *selected.GroupID)
}

func TestApplyGatewayGroupFallbackUsesPlatformDefaultAfterConfiguredChain(t *testing.T) {
	now := time.Now()
	configuredID := int64(2)
	bound := &Group{ID: 1, Platform: PlatformOpenAI, Status: StatusActive, UnavailableFallbackGroupID: &configuredID}
	configured := &Group{ID: 2, Platform: PlatformOpenAI, Status: StatusDisabled}
	defaultGroup := Group{ID: 3, Name: "chosen", Platform: PlatformOpenAI, Status: StatusActive, IsDefault: true}
	repo := &fallbackGroupRepoStub{
		byID:             map[int64]*Group{2: configured},
		activeByPlatform: map[string][]Group{PlatformOpenAI: {defaultGroup}},
	}
	observer := &schedulerAvailabilityObserverStub{observations: map[string]SchedulerAvailabilityObservation{
		availabilityFor(bound).String():         {AvailableCount: 0, ObservedAt: now},
		availabilityFor(&defaultGroup).String(): {AvailableCount: 1, ObservedAt: now},
	}}

	selected := newFallbackAPIKeyService(repo, observer, nil).ApplyGatewayGroupFallback(context.Background(), fallbackAPIKey(bound))
	require.Equal(t, defaultGroup.ID, *selected.GroupID)
}

func TestApplyGatewayGroupFallbackSkipsObservedEmptyDefaultAndUsesHistoricalDefault(t *testing.T) {
	now := time.Now()
	bound := &Group{ID: 1, Platform: PlatformOpenAI, Status: StatusDisabled}
	emptyDefault := Group{ID: 2, Name: "empty", Platform: PlatformOpenAI, Status: StatusActive, IsDefault: true}
	historical := Group{ID: 3, Name: "openai-default", Platform: PlatformOpenAI, Status: StatusActive}
	repo := &fallbackGroupRepoStub{activeByPlatform: map[string][]Group{
		PlatformOpenAI: {emptyDefault, historical},
	}}
	observer := &schedulerAvailabilityObserverStub{observations: map[string]SchedulerAvailabilityObservation{
		availabilityFor(&emptyDefault).String(): {AvailableCount: 0, ObservedAt: now},
		availabilityFor(&historical).String():   {AvailableCount: 2, ObservedAt: now},
	}}

	selected := newFallbackAPIKeyService(repo, observer, nil).ApplyGatewayGroupFallback(context.Background(), fallbackAPIKey(bound))
	require.Equal(t, historical.ID, *selected.GroupID)
}

func TestApplyGatewayGroupFallbackSkipsUnauthorizedExclusivePlatformDefault(t *testing.T) {
	bound := &Group{ID: 1, Platform: PlatformOpenAI, Status: StatusDisabled}
	unauthorized := Group{ID: 2, Name: "private-default", Platform: PlatformOpenAI, Status: StatusActive, IsDefault: true, IsExclusive: true}
	historical := Group{ID: 3, Name: "openai-default", Platform: PlatformOpenAI, Status: StatusActive}
	repo := &fallbackGroupRepoStub{activeByPlatform: map[string][]Group{
		PlatformOpenAI: {unauthorized, historical},
	}}

	selected := newFallbackAPIKeyService(repo, nil, nil).ApplyGatewayGroupFallback(context.Background(), fallbackAPIKey(bound))
	require.Equal(t, historical.ID, *selected.GroupID)
}

func TestApplyGatewayGroupFallbackTreatsMissingStaleAndErrorObservationsAsUnknown(t *testing.T) {
	bound := &Group{ID: 1, Platform: PlatformOpenAI, Status: StatusActive}
	tests := []struct {
		name     string
		observer *schedulerAvailabilityObserverStub
	}{
		{name: "missing", observer: &schedulerAvailabilityObserverStub{}},
		{name: "stale", observer: &schedulerAvailabilityObserverStub{observations: map[string]SchedulerAvailabilityObservation{
			availabilityFor(bound).String(): {AvailableCount: 0, ObservedAt: time.Now().Add(-time.Hour)},
		}}},
		{name: "error", observer: &schedulerAvailabilityObserverStub{errors: map[string]error{
			availabilityFor(bound).String(): errors.New("redis unavailable"),
		}}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			original := fallbackAPIKey(bound)
			selected := newFallbackAPIKeyService(&fallbackGroupRepoStub{}, test.observer, nil).
				ApplyGatewayGroupFallback(context.Background(), original)
			require.Same(t, original, selected)
		})
	}
}

func TestApplyGatewayGroupFallbackDisabledPolicyIsNoOp(t *testing.T) {
	bound := &Group{ID: 1, Platform: PlatformOpenAI, Status: StatusDisabled}
	key := fallbackAPIKey(bound)
	key.FallbackToDefaultGroupWhenUnavailable = false
	selected := newFallbackAPIKeyService(&fallbackGroupRepoStub{}, nil, nil).
		ApplyGatewayGroupFallback(context.Background(), key)
	require.Same(t, key, selected)
}

func TestDefaultAccountBindingGroupIDPrefersExplicitThenHistoricalDefault(t *testing.T) {
	groups := []Group{
		{ID: 1, Name: PlatformOpenAI + "-default", Platform: PlatformOpenAI, Status: StatusActive},
		{ID: 2, Name: "configured", Platform: PlatformOpenAI, Status: StatusActive, IsDefault: true},
	}
	groupID, ok := defaultAccountBindingGroupID(groups, PlatformOpenAI)
	require.True(t, ok)
	require.Equal(t, int64(2), groupID)

	groups[1].Status = StatusDisabled
	groupID, ok = defaultAccountBindingGroupID(groups, PlatformOpenAI)
	require.True(t, ok)
	require.Equal(t, int64(1), groupID)
}
