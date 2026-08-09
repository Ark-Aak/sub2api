package service

import (
	"context"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
)

const defaultSchedulerAvailabilityFreshnessBase = 5 * time.Minute

type activeGroupsByPlatformLiteLister interface {
	ListActiveByPlatformLite(ctx context.Context, platform string) ([]Group, error)
}

func (s *APIKeyService) SetSchedulerAvailabilityObserver(observer SchedulerAvailabilityObserver) {
	s.schedulerAvailability = observer
}

// ApplyGatewayGroupFallback returns a request-owned API key view when an
// enabled per-key fallback policy selects another group. The authentication
// cache snapshot and all objects reachable from it remain unchanged.
func (s *APIKeyService) ApplyGatewayGroupFallback(ctx context.Context, apiKey *APIKey) *APIKey {
	if s == nil || apiKey == nil || !apiKey.FallbackToDefaultGroupWhenUnavailable || apiKey.Group == nil || apiKey.GroupID == nil {
		return apiKey
	}
	boundGroup := apiKey.Group
	if boundGroup.ID <= 0 || *apiKey.GroupID != boundGroup.ID || strings.TrimSpace(boundGroup.Platform) == "" {
		return apiKey
	}
	if !s.groupUnavailableForFallback(ctx, boundGroup) {
		return apiKey
	}

	if fallback := s.findConfiguredUnavailableFallbackGroup(ctx, apiKey, boundGroup); fallback != nil {
		return s.apiKeyWithRequestGroup(ctx, apiKey, fallback)
	}
	if fallback := s.findPlatformDefaultGroup(ctx, apiKey, boundGroup.Platform, boundGroup.ID); fallback != nil {
		return s.apiKeyWithRequestGroup(ctx, apiKey, fallback)
	}
	return apiKey
}

func (s *APIKeyService) groupUnavailableForFallback(ctx context.Context, group *Group) bool {
	if group == nil {
		return false
	}
	if !group.IsActive() {
		return true
	}
	if s.schedulerAvailability == nil || group.Platform == PlatformComposite {
		return false
	}
	bucket, ok := schedulerAvailabilityBucket(ctx, group)
	if !ok {
		return false
	}
	observation, found, err := s.schedulerAvailability.GetAvailabilityObservation(ctx, bucket)
	if err != nil || !found || observation.ObservedAt.IsZero() {
		return false
	}
	now := time.Now()
	if observation.ObservedAt.After(now.Add(time.Minute)) || now.Sub(observation.ObservedAt) > s.schedulerAvailabilityFreshness() {
		return false
	}
	return observation.AvailableCount == 0
}

func schedulerAvailabilityBucket(ctx context.Context, group *Group) (SchedulerBucket, bool) {
	if group == nil || group.ID <= 0 {
		return SchedulerBucket{}, false
	}
	platform := strings.TrimSpace(group.Platform)
	if platform == "" || platform == PlatformComposite {
		return SchedulerBucket{}, false
	}
	if ctx != nil {
		if forcedPlatform, ok := ctx.Value(ctxkey.ForcePlatform).(string); ok {
			if forcedPlatform = strings.TrimSpace(forcedPlatform); forcedPlatform != "" {
				return SchedulerBucket{GroupID: group.ID, Platform: forcedPlatform, Mode: SchedulerModeForced}, true
			}
		}
	}
	mode := SchedulerModeSingle
	if platform == PlatformAnthropic || platform == PlatformGemini {
		mode = SchedulerModeMixed
	}
	return SchedulerBucket{GroupID: group.ID, Platform: platform, Mode: mode}, true
}

func (s *APIKeyService) schedulerAvailabilityFreshness() time.Duration {
	base := defaultSchedulerAvailabilityFreshnessBase
	if s != nil && s.cfg != nil && s.cfg.Gateway.Scheduling.FullRebuildIntervalSeconds > 0 {
		base = time.Duration(s.cfg.Gateway.Scheduling.FullRebuildIntervalSeconds) * time.Second
	}
	margin := base / 2
	if margin < time.Minute {
		margin = time.Minute
	}
	return base + margin
}

func (s *APIKeyService) findConfiguredUnavailableFallbackGroup(ctx context.Context, apiKey *APIKey, bound *Group) *Group {
	if s == nil || s.groupRepo == nil || bound == nil {
		return nil
	}
	visited := map[int64]struct{}{bound.ID: {}}
	nextID := cloneGroupValuePointer(bound.UnavailableFallbackGroupID)
	for nextID != nil && *nextID > 0 {
		id := *nextID
		if _, seen := visited[id]; seen {
			return nil
		}
		visited[id] = struct{}{}

		group, err := s.groupRepo.GetByIDLite(ctx, id)
		if err != nil || group == nil || group.ID != id || group.Platform != bound.Platform || group.IsSubscriptionType() {
			return nil
		}
		if group.IsActive() && apiKeyUserCanBindFallbackGroup(apiKey, group) && !s.groupUnavailableForFallback(ctx, group) {
			return group
		}
		nextID = cloneGroupValuePointer(group.UnavailableFallbackGroupID)
	}
	return nil
}

func apiKeyUserCanBindFallbackGroup(apiKey *APIKey, group *Group) bool {
	if apiKey == nil || group == nil || group.IsSubscriptionType() {
		return false
	}
	if !group.IsExclusive {
		return true
	}
	return apiKey.User != nil && apiKey.User.CanBindGroup(group.ID, true)
}

func eligibleFallbackGroup(group *Group, platform string, excludedID int64) bool {
	return group != nil && group.ID > 0 && group.ID != excludedID && group.IsActive() &&
		group.Platform == platform && !group.IsSubscriptionType()
}

func (s *APIKeyService) findPlatformDefaultGroup(ctx context.Context, apiKey *APIKey, platform string, excludedID int64) *Group {
	if s == nil || s.groupRepo == nil || strings.TrimSpace(platform) == "" {
		return nil
	}
	var (
		groups []Group
		err    error
	)
	if lite, ok := s.groupRepo.(activeGroupsByPlatformLiteLister); ok {
		groups, err = lite.ListActiveByPlatformLite(ctx, platform)
	} else {
		groups, err = s.groupRepo.ListActiveByPlatform(ctx, platform)
	}
	if err != nil {
		return nil
	}
	for i := range groups {
		if groups[i].IsDefault && eligibleFallbackGroup(&groups[i], platform, excludedID) &&
			apiKeyUserCanBindFallbackGroup(apiKey, &groups[i]) &&
			!s.groupUnavailableForFallback(ctx, &groups[i]) {
			return cloneGroupForGatewayRequest(&groups[i])
		}
	}
	for _, preferredName := range historicalDefaultGroupNames(platform) {
		for i := range groups {
			if groups[i].Name == preferredName && eligibleFallbackGroup(&groups[i], platform, excludedID) &&
				apiKeyUserCanBindFallbackGroup(apiKey, &groups[i]) &&
				!s.groupUnavailableForFallback(ctx, &groups[i]) {
				return cloneGroupForGatewayRequest(&groups[i])
			}
		}
	}
	if platform == PlatformAntigravity {
		for i := range groups {
			if strings.HasPrefix(groups[i].Name, PlatformAntigravity+"-default-") && eligibleFallbackGroup(&groups[i], platform, excludedID) &&
				apiKeyUserCanBindFallbackGroup(apiKey, &groups[i]) &&
				!s.groupUnavailableForFallback(ctx, &groups[i]) {
				return cloneGroupForGatewayRequest(&groups[i])
			}
		}
	}
	return nil
}

func historicalDefaultGroupNames(platform string) []string {
	if strings.TrimSpace(platform) == "" {
		return nil
	}
	if platform == PlatformAnthropic {
		return []string{PlatformAnthropic + "-default", "default"}
	}
	return []string{platform + "-default"}
}

// defaultAccountBindingGroupID keeps legacy name-based defaults working while
// making the explicit platform default authoritative for new account binding.
func defaultAccountBindingGroupID(groups []Group, platform string) (int64, bool) {
	for i := range groups {
		if groups[i].ID > 0 && groups[i].Platform == platform && groups[i].IsActive() &&
			groups[i].IsDefault && !groups[i].IsSubscriptionType() {
			return groups[i].ID, true
		}
	}
	for _, preferredName := range historicalDefaultGroupNames(platform) {
		for i := range groups {
			if groups[i].ID > 0 && groups[i].Platform == platform && groups[i].IsActive() &&
				groups[i].Name == preferredName && !groups[i].IsSubscriptionType() {
				return groups[i].ID, true
			}
		}
	}
	return 0, false
}

func (s *APIKeyService) apiKeyWithRequestGroup(ctx context.Context, apiKey *APIKey, group *Group) *APIKey {
	selected := cloneAPIKeyForGatewayRequest(apiKey)
	if selected == nil || group == nil {
		return apiKey
	}
	selected.Group = cloneGroupForGatewayRequest(group)
	groupID := group.ID
	selected.GroupID = &groupID
	if selected.User != nil {
		selected.User.UserGroupRPMOverride = nil
		if s.userGroupRateRepo != nil && selected.User.ID > 0 {
			if override, err := s.userGroupRateRepo.GetRPMOverrideByUserAndGroup(ctx, selected.User.ID, groupID); err == nil {
				selected.User.UserGroupRPMOverride = cloneGroupValuePointer(override)
			}
		}
	}
	return selected
}

func cloneAPIKeyForGatewayRequest(apiKey *APIKey) *APIKey {
	if apiKey == nil {
		return nil
	}
	clone := *apiKey
	clone.GroupID = cloneGroupValuePointer(apiKey.GroupID)
	clone.ModelMapping = CloneModelMapping(apiKey.ModelMapping)
	clone.IPWhitelist = append([]string(nil), apiKey.IPWhitelist...)
	clone.IPBlacklist = append([]string(nil), apiKey.IPBlacklist...)
	clone.Group = cloneGroupForGatewayRequest(apiKey.Group)
	if apiKey.User != nil {
		userCopy := *apiKey.User
		userCopy.AllowedGroups = append([]int64(nil), apiKey.User.AllowedGroups...)
		userCopy.BalanceNotifyExtraEmails = append([]NotifyEmailEntry(nil), apiKey.User.BalanceNotifyExtraEmails...)
		userCopy.UserGroupRPMOverride = cloneGroupValuePointer(apiKey.User.UserGroupRPMOverride)
		clone.User = &userCopy
	}
	return &clone
}

func cloneGroupForGatewayRequest(group *Group) *Group {
	if group == nil {
		return nil
	}
	clone := *group
	clone.UnavailableFallbackGroupID = cloneGroupValuePointer(group.UnavailableFallbackGroupID)
	clone.AllowedClientProtocols = append([]GroupClientProtocol(nil), group.AllowedClientProtocols...)
	clone.SupportedModelScopes = append([]string(nil), group.SupportedModelScopes...)
	clone.ReasoningEffortMappings = append([]ReasoningEffortMapping(nil), group.ReasoningEffortMappings...)
	clone.AccountGroups = append([]AccountGroup(nil), group.AccountGroups...)
	return &clone
}
