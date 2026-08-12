package service

import (
	"context"
	"errors"
	"strings"
	"time"
)

type openAIStickyHealthRoutingDecision struct {
	Assessment          OpenAIAccountHealthAssessment
	Cohort              string
	HotSession          bool
	CacheTelemetryKnown bool
	CacheTelemetryGrace bool
	MigrationBlocked    bool
	PreferredBackupID   int64
}

func (d openAIStickyHealthRoutingDecision) SourceChanged() bool {
	return d.Assessment.Reason == "source_changed"
}

func openAIStickyHealthUsesGlobalCircuit(policy OpenAIAdmissionPolicySettings, reason string) bool {
	return reason == "error_rate" && policy.Sticky.ErrorRateGlobalCircuitEnabled
}

func openAIStickyHealthUsesSessionMigration(policy OpenAIAdmissionPolicySettings, reason string) bool {
	if !policy.Sticky.SlowTTFTSessionMigrationEnabled {
		return false
	}
	return reason == "consecutive_slow_ttft" || reason == "slow_ttft_window"
}

const openAIAccountHealthPeerReadLimit = 32

func openAIStickyMigrationStateTTL(policy OpenAIAdmissionPolicySettings, stickyTTL time.Duration) time.Duration {
	ttl := stickyTTL
	for _, candidate := range []time.Duration{
		time.Duration(policy.Migration.StableBackupTTLSeconds) * time.Second,
		time.Duration(policy.Migration.MigrationCooldownSeconds) * time.Second,
		time.Duration(policy.Migration.MinimumBackupResidenceSeconds) * time.Second,
		time.Duration(policy.Sticky.SampleMaxAgeSeconds) * time.Second,
	} {
		if candidate > ttl {
			ttl = candidate
		}
	}
	if ttl < time.Minute {
		ttl = time.Minute
	}
	return ttl
}

func (s *OpenAIGatewayService) getOpenAIStickyMigrationState(ctx context.Context, groupID *int64, sessionHash string) (OpenAIStickyMigrationState, bool) {
	if s == nil || s.cache == nil || sessionHash == "" {
		return OpenAIStickyMigrationState{}, false
	}
	store, ok := s.cache.(OpenAIStickyMigrationStore)
	if !ok {
		return OpenAIStickyMigrationState{}, false
	}
	state, err := store.GetOpenAIStickyMigrationState(ctx, derefGroupID(groupID), s.openAISessionCacheKey(sessionHash))
	if errors.Is(err, ErrOpenAIStickyMigrationNotFound) || err != nil {
		return OpenAIStickyMigrationState{}, false
	}
	return state, true
}

func openAIStickySessionCacheTelemetry(
	state OpenAIStickyMigrationState,
	found bool,
	policy OpenAIAdmissionPolicySettings,
	now time.Time,
) (hot bool, known bool) {
	if !found || !policy.CacheProtection.Enabled || state.CacheObservedAtUnixMilli <= 0 {
		return false, false
	}
	maxAge := time.Duration(policy.Sticky.SampleMaxAgeSeconds) * time.Second
	if maxAge <= 0 || now.Sub(time.UnixMilli(state.CacheObservedAtUnixMilli)) > maxAge {
		return false, false
	}
	return state.LastCachedTokens >= int64(policy.CacheProtection.HotSessionMinCachedTokens) &&
		state.CacheHitRate() >= policy.CacheProtection.HotSessionMinCacheHitRate, true
}

func (s *OpenAIGatewayService) assessOpenAIStickyHealth(
	ctx context.Context,
	req OpenAIAccountScheduleRequest,
	account *Account,
	policy OpenAIAdmissionPolicySettings,
) openAIStickyHealthRoutingDecision {
	decision := openAIStickyHealthRoutingDecision{}
	if s == nil || account == nil || policy.Mode == OpenAIAdmissionPolicyModeOff || openAIHealthAvailabilityFallback(ctx) {
		return decision
	}
	cohort := openAIAccountHealthCohortForScheduleRequest(req, account)
	decision.Cohort = cohort
	if s.supportsRevisionedOpenAIStickyBindings() && strings.TrimSpace(req.SessionHash) != "" {
		binding, found, bindingErr := s.getRevisionedOpenAIStickyBinding(ctx, req.GroupID, req.SessionHash)
		if bindingErr != nil || !found || !binding.Valid() || binding.AccountID != account.ID {
			decision.Assessment.Reason = "source_changed"
			return decision
		}
		if req.MigrationSourceBindingRevision > 0 && binding.Revision != req.MigrationSourceBindingRevision {
			decision.Assessment.Reason = "source_changed"
			return decision
		}
	}
	window, found, err := s.GetOpenAIAccountHealth(ctx, account.ID, cohort)
	if err != nil || !found {
		return decision
	}

	now := time.Now()
	migrationState, migrationFound := s.getOpenAIStickyMigrationState(ctx, req.GroupID, req.SessionHash)
	if migrationFound && (migrationState.CurrentAccountID != account.ID ||
		migrationState.HealthCohort != "" && migrationState.HealthCohort != cohort ||
		req.MigrationSourceBindingRevision > 0 && migrationState.BindingRevision != req.MigrationSourceBindingRevision) {
		decision.Assessment.Reason = "source_changed"
		return decision
	}
	decision.HotSession, decision.CacheTelemetryKnown = openAIStickySessionCacheTelemetry(migrationState, migrationFound, policy, now)
	migrationProtected := false
	if migrationFound {
		if migrationState.CurrentAccountID == account.ID &&
			(now.UnixMilli() < migrationState.ResidenceUntilUnixMilli || now.UnixMilli() < migrationState.MigrationCooldownUntilMilli) {
			migrationProtected = true
		}
		if migrationState.PreferredSourceAccountID == account.ID &&
			migrationState.PreferredBackupAccountID > 0 && now.UnixMilli() < migrationState.PreferredBackupUntilMilli {
			decision.PreferredBackupID = migrationState.PreferredBackupAccountID
		}
	}

	peerWindows := make([]OpenAIAccountHealthWindow, 0, 8)
	accounts, listErr := s.listSchedulableAccounts(ctx, req.GroupID, req.Platform)
	if listErr == nil {
		peerIDs := make([]int64, 0, openAIAccountHealthPeerReadLimit)
		for index := range accounts {
			peer := &accounts[index]
			if peer.ID == account.ID || !peer.IsSchedulable() || peer.Platform != normalizeOpenAICompatiblePlatform(req.Platform) {
				continue
			}
			if openAIAccountHealthCohortForScheduleRequest(req, peer) != cohort {
				continue
			}
			peerIDs = append(peerIDs, peer.ID)
			if len(peerIDs) >= openAIAccountHealthPeerReadLimit {
				break
			}
		}
		windows, _ := s.GetOpenAIAccountHealthBatch(ctx, peerIDs, cohort)
		for _, peerID := range peerIDs {
			if peerWindow, found := windows[peerID]; found {
				peerWindows = append(peerWindows, peerWindow)
			}
		}
	}
	decision.Assessment = AssessOpenAIAccountHealth(window, peerWindows, policy, decision.HotSession, now)
	switch decision.Assessment.Reason {
	case "consecutive_slow_ttft", "slow_ttft_window":
		// Unknown cache state fails safe for the first active request after a
		// binding generation has no migration state, giving that request a chance
		// to publish revision-checked usage. Thereafter the grace is bounded by both
		// the configured sample window and the raw health window's wall-clock age;
		// compatible upstreams without usage cannot pin a slow account forever.
		// Shadow never writes active cache state, so it uses only the bounded branch.
		withinUnknownWallClockGrace := false
		if decision.Assessment.OldestObservedAtUnixMilli > 0 {
			maxAge := time.Duration(policy.Sticky.SampleMaxAgeSeconds) * time.Second
			withinUnknownWallClockGrace = maxAge > 0 &&
				now.Sub(time.UnixMilli(decision.Assessment.OldestObservedAtUnixMilli)) < maxAge
		}
		pendingTelemetry := migrationFound && migrationState.CacheTelemetryPendingUntilMS > now.UnixMilli()
		firstActiveGenerationRequest := policy.Mode == OpenAIAdmissionPolicyModeActive && !migrationFound
		boundedUnknownGrace := decision.Assessment.RawValidSampleCount < policy.Sticky.SampleWindow &&
			withinUnknownWallClockGrace
		activeTelemetryGrace := firstActiveGenerationRequest || pendingTelemetry
		shadowTelemetryGrace := policy.Mode == OpenAIAdmissionPolicyModeShadow && boundedUnknownGrace
		decision.CacheTelemetryGrace = policy.CacheProtection.Enabled &&
			!decision.CacheTelemetryKnown &&
			(activeTelemetryGrace || shadowTelemetryGrace)
		decision.MigrationBlocked = migrationProtected || decision.CacheTelemetryGrace
	}
	return decision
}

func (s *OpenAIGatewayService) claimOpenAIStickyPreferredBackup(
	ctx context.Context,
	req OpenAIAccountScheduleRequest,
	backupAccountID int64,
) (OpenAIStickyPreferredBackupClaim, error) {
	fallback := OpenAIStickyPreferredBackupClaim{WinnerID: backupAccountID}
	if s == nil || s.cache == nil || req.MigrationSourceAccountID <= 0 || backupAccountID <= 0 || req.SessionHash == "" {
		return fallback, nil
	}
	policy := s.OpenAIAdmissionPolicySnapshot(ctx)
	if policy.Mode != OpenAIAdmissionPolicyModeActive {
		return fallback, nil
	}
	store, ok := s.cache.(OpenAIStickyMigrationStore)
	if !ok {
		return fallback, nil
	}
	stableBackupTTL := time.Duration(policy.Migration.StableBackupTTLSeconds) * time.Second
	stateTTL := openAIStickyMigrationStateTTL(policy, s.openAIWSSessionStickyTTL())
	if revisioned, ok := s.cache.(OpenAIStickyMigrationClaimStore); ok {
		if _, bindingAware := s.cache.(StickySessionBindingCache); bindingAware && req.MigrationSourceBindingRevision <= 0 {
			return OpenAIStickyPreferredBackupClaim{}, ErrOpenAIStickyMigrationSourceChanged
		}
		return revisioned.ClaimOpenAIStickyPreferredBackupState(
			ctx,
			derefGroupID(req.GroupID),
			s.openAISessionCacheKey(req.SessionHash),
			req.MigrationSourceAccountID,
			req.MigrationSourceBindingRevision,
			backupAccountID,
			stableBackupTTL,
			stateTTL,
		)
	}
	winner, err := store.ClaimOpenAIStickyPreferredBackup(
		ctx,
		derefGroupID(req.GroupID),
		s.openAISessionCacheKey(req.SessionHash),
		req.MigrationSourceAccountID,
		backupAccountID,
		stableBackupTTL,
		stateTTL,
	)
	if err != nil {
		return OpenAIStickyPreferredBackupClaim{}, err
	}
	if winner <= 0 {
		return OpenAIStickyPreferredBackupClaim{}, ErrOpenAIStickyMigrationCorrupt
	}
	return OpenAIStickyPreferredBackupClaim{WinnerID: winner}, nil
}

func (s *OpenAIGatewayService) replaceOpenAIStickyPreferredBackup(
	ctx context.Context,
	req OpenAIAccountScheduleRequest,
	expected OpenAIStickyPreferredBackupClaim,
	backupAccountID int64,
) (OpenAIStickyPreferredBackupClaim, bool, error) {
	if s == nil || s.cache == nil || req.MigrationSourceAccountID <= 0 || expected.WinnerID <= 0 ||
		expected.StateRevision <= 0 || backupAccountID <= 0 || req.SessionHash == "" {
		return OpenAIStickyPreferredBackupClaim{}, false, ErrOpenAIStickyMigrationInvalid
	}
	policy := s.OpenAIAdmissionPolicySnapshot(ctx)
	if policy.Mode != OpenAIAdmissionPolicyModeActive {
		return OpenAIStickyPreferredBackupClaim{}, false, ErrOpenAIStickyMigrationInvalid
	}
	store, ok := s.cache.(OpenAIStickyMigrationClaimStore)
	if !ok {
		return OpenAIStickyPreferredBackupClaim{}, false, ErrOpenAIStickyMigrationInvalid
	}
	if _, bindingAware := s.cache.(StickySessionBindingCache); bindingAware && req.MigrationSourceBindingRevision <= 0 {
		return OpenAIStickyPreferredBackupClaim{}, false, ErrOpenAIStickyMigrationSourceChanged
	}
	return store.ReplaceOpenAIStickyPreferredBackup(
		ctx,
		derefGroupID(req.GroupID),
		s.openAISessionCacheKey(req.SessionHash),
		req.MigrationSourceAccountID,
		req.MigrationSourceBindingRevision,
		expected.WinnerID,
		expected.StateRevision,
		backupAccountID,
		time.Duration(policy.Migration.StableBackupTTLSeconds)*time.Second,
		openAIStickyMigrationStateTTL(policy, s.openAIWSSessionStickyTTL()),
	)
}

func (s *OpenAIGatewayService) RecordOpenAIStickyCacheUsage(
	ctx context.Context,
	selection *AccountSelectionResult,
	bindingRevision int64,
	inputTokens int,
	cachedTokens int,
	policy OpenAIAdmissionPolicySettings,
) error {
	if s == nil || s.cache == nil || selection == nil || selection.Account == nil || selection.Admission == nil ||
		selection.Admission.SessionHash == "" || bindingRevision <= 0 || inputTokens <= 0 || cachedTokens < 0 {
		return nil
	}
	if cachedTokens > inputTokens {
		cachedTokens = inputTokens
	}
	store, ok := s.cache.(OpenAIStickyMigrationStore)
	if !ok {
		return nil
	}
	_, err := store.RecordOpenAIStickyCacheUsage(
		ctx,
		selection.Admission.GroupID,
		s.openAISessionCacheKey(selection.Admission.SessionHash),
		selection.Account.ID,
		bindingRevision,
		OpenAIAccountHealthCohort(selection, selection.Account),
		int64(inputTokens),
		int64(cachedTokens),
		openAIStickyMigrationStateTTL(policy, s.openAIWSSessionStickyTTL()),
	)
	return err
}

func (s *OpenAIGatewayService) ConsumeOpenAIStickyColdMigrationSample(
	ctx context.Context,
	selection *AccountSelectionResult,
	bindingRevision int64,
	policy OpenAIAdmissionPolicySettings,
) (bool, error) {
	if s == nil || s.cache == nil || policy.Mode != OpenAIAdmissionPolicyModeActive ||
		!policy.CacheProtection.Enabled || policy.CacheProtection.ColdMigrationSamplesToSkip <= 0 ||
		selection == nil || selection.Account == nil || selection.Admission == nil ||
		selection.Admission.SessionHash == "" || bindingRevision <= 0 {
		return false, nil
	}
	store, ok := s.cache.(OpenAIStickyMigrationStore)
	if !ok {
		return false, nil
	}
	return store.ConsumeOpenAIStickyColdMigrationSample(
		ctx,
		selection.Admission.GroupID,
		s.openAISessionCacheKey(selection.Admission.SessionHash),
		selection.Account.ID,
		bindingRevision,
		OpenAIAccountHealthCohort(selection, selection.Account),
		openAIStickyMigrationStateTTL(policy, s.openAIWSSessionStickyTTL()),
	)
}

func (s *OpenAIGatewayService) recordOpenAIStickyBindingTransition(
	ctx context.Context,
	intent *OpenAIStickyBindingIntent,
	mutation StickySessionBindingMutation,
	policy OpenAIAdmissionPolicySettings,
) error {
	if s == nil || s.cache == nil || !intent.Valid() || !mutation.Applied ||
		!mutation.Current.Valid() || mutation.Current.AccountID != intent.TargetID {
		return nil
	}
	store, ok := s.cache.(OpenAIStickyMigrationStore)
	if !ok {
		return nil
	}
	previous := mutation.Previous.AccountID
	coldMigrationSamplesToSkip := 0
	if intent.Kind == OpenAIStickyBindingMigrate && policy.CacheProtection.Enabled {
		coldMigrationSamplesToSkip = policy.CacheProtection.ColdMigrationSamplesToSkip
	}
	_, err := store.RecordOpenAIStickyBindingTransition(
		ctx,
		intent.GroupID,
		s.openAISessionCacheKey(intent.SessionHash),
		previous,
		mutation.Current.AccountID,
		mutation.Current.Revision,
		intent.HealthCohort,
		coldMigrationSamplesToSkip,
		time.Duration(policy.CacheProtection.CacheTelemetryPendingSeconds)*time.Second,
		time.Duration(policy.Migration.MinimumBackupResidenceSeconds)*time.Second,
		time.Duration(policy.Migration.MigrationCooldownSeconds)*time.Second,
		time.Duration(policy.Migration.StableBackupTTLSeconds)*time.Second,
		openAIStickyMigrationStateTTL(policy, s.openAIWSSessionStickyTTL()),
	)
	return err
}

func (s *OpenAIGatewayService) openAIMigrationCostAllowed(ctx context.Context, source, candidate *Account, policy OpenAIAdmissionPolicySettings) bool {
	if source == nil || candidate == nil || policy.Migration.MaximumBackupCostMultiplier <= 0 {
		return true
	}
	now := time.Now()
	sourceRate, sourceKnown := openAISchedulingRate(source, now, s.openAIOAuthSchedulingRateMultiplier(ctx))
	candidateRate, candidateKnown := openAISchedulingRate(candidate, now, s.openAIOAuthSchedulingRateMultiplier(ctx))
	if !sourceKnown {
		sourceRate = source.BillingRateMultiplier()
	}
	if !candidateKnown {
		candidateRate = candidate.BillingRateMultiplier()
	}
	if sourceRate < 0 || candidateRate < 0 {
		return true
	}
	if sourceRate == 0 {
		return candidateRate == 0
	}
	return candidateRate <= sourceRate*policy.Migration.MaximumBackupCostMultiplier
}
