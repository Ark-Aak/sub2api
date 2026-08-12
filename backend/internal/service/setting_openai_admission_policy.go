package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"strings"
	"time"
)

const (
	OpenAIAdmissionPolicyVersion = 1

	OpenAIAdmissionPolicyModeOff    = "off"
	OpenAIAdmissionPolicyModeShadow = "shadow"
	OpenAIAdmissionPolicyModeActive = "active"

	// Backward-compatible source aliases. Persisted observe/enforce values are
	// normalized to the canonical shadow/active names.
	OpenAIAdmissionPolicyModeObserve = OpenAIAdmissionPolicyModeShadow
	OpenAIAdmissionPolicyModeEnforce = OpenAIAdmissionPolicyModeActive

	OpenAIAdmissionWaitStrategyFixedAccount      = "fixed_account"
	OpenAIAdmissionWaitStrategyDynamicReschedule = "dynamic_reschedule"

	OpenAIAdmissionDisconnectReleaseImmediately = "release_immediately"
	OpenAIAdmissionDisconnectHoldUntilDrain     = "hold_until_upstream_drain"

	OpenAIAdmissionLeaseLostAbort                     = "abort"
	OpenAIAdmissionLeaseLostAbortBeforeOutputAndDrain = "abort_before_output_drain_after_output"

	OpenAIStickyCommitPointFirstSemanticOutput = "first_semantic_output"
	OpenAIStickyMutationVersionedCAS           = "versioned_cas"
	OpenAIStickyConflictPreserveCurrent        = "preserve_current"
)

const (
	openAIAdmissionPolicyCacheTTL      = 5 * time.Second
	openAIAdmissionPolicyErrorCacheTTL = time.Second
)

// OpenAIAdmissionSettings controls terminal admission after an account slot is
// acquired. The runtime integration is intentionally separate from this settings
// track; mode=off preserves the existing scheduler behavior.
type OpenAIAdmissionSettings struct {
	MaxReselectAttempts  int    `json:"max_reselect_attempts"`
	RequireFreshSlot     bool   `json:"require_fresh_slot"`
	ReserveBeforeForward bool   `json:"reserve_before_forward"`
	WaitStrategy         string `json:"wait_strategy"`
	TotalWaitTimeoutMS   int    `json:"total_wait_timeout_ms"`
	WaitSliceMS          int    `json:"wait_slice_ms"`
}

// OpenAIAdmissionLeaseSettings controls renewable user/account slot ownership.
type OpenAIAdmissionLeaseSettings struct {
	RenewIntervalSeconds        int    `json:"renew_interval_seconds"`
	OperationTimeoutMS          int    `json:"operation_timeout_ms"`
	FailClosedAfterSeconds      int    `json:"fail_closed_after_seconds"`
	UpstreamDrainTimeoutSeconds int    `json:"upstream_drain_timeout_seconds"`
	DisconnectPolicy            string `json:"disconnect_policy"`
	LeaseLostPolicy             string `json:"lease_lost_policy"`
}

// OpenAIAdmissionStickySettings controls health escape and the point at which a
// versioned sticky-session mutation may be committed.
type OpenAIAdmissionStickySettings struct {
	MinSamples                      int     `json:"min_samples"`
	SampleWindow                    int     `json:"sample_window"`
	SampleMaxAgeSeconds             int     `json:"sample_max_age_seconds"`
	AbsoluteTTFTMS                  int     `json:"absolute_ttft_ms"`
	RelativeTTFTMultiplier          float64 `json:"relative_ttft_multiplier"`
	ErrorRateThreshold              float64 `json:"error_rate_threshold"`
	ConsecutiveSlow                 int     `json:"consecutive_slow"`
	SlowCount                       int     `json:"slow_count"`
	SlowWindow                      int     `json:"slow_window"`
	CooldownSeconds                 int     `json:"cooldown_seconds"`
	MaxCooldownSeconds              int     `json:"max_cooldown_seconds"`
	AvailabilityFallback            bool    `json:"availability_fallback"`
	SlowTTFTSessionMigrationEnabled bool    `json:"slow_ttft_session_migration_enabled"`
	ErrorRateGlobalCircuitEnabled   bool    `json:"error_rate_global_circuit_enabled"`
	CommitPoint                     string  `json:"commit_point"`
	MutationMode                    string  `json:"mutation_mode"`
	ConflictPolicy                  string  `json:"conflict_policy"`
}

type OpenAIAdmissionRolloutSettings struct {
	GroupAllowlist      []int64 `json:"group_allowlist"`
	Percentage          int     `json:"percentage"`
	ShadowLogSampleRate float64 `json:"shadow_log_sample_rate"`
}

type OpenAIAdmissionCacheProtectionSettings struct {
	Enabled                      bool    `json:"enabled"`
	HotSessionMinCachedTokens    int     `json:"hot_session_min_cached_tokens"`
	HotSessionMinCacheHitRate    float64 `json:"hot_session_min_cache_hit_rate"`
	HotSessionTTFTMultiplier     float64 `json:"hot_session_ttft_multiplier"`
	ColdMigrationSamplesToSkip   int     `json:"cold_migration_samples_to_skip"`
	CacheTelemetryPendingSeconds int     `json:"cache_telemetry_pending_seconds"`
}

type OpenAIAdmissionMigrationSettings struct {
	MinimumBackupResidenceSeconds int     `json:"minimum_backup_residence_seconds"`
	MigrationCooldownSeconds      int     `json:"migration_cooldown_seconds"`
	StableBackupTTLSeconds        int     `json:"stable_backup_ttl_seconds"`
	MinimumBackupHealthSamples    int     `json:"minimum_backup_health_samples"`
	MaximumBackupCostMultiplier   float64 `json:"maximum_backup_cost_multiplier"`
}

type OpenAIAdmissionAutoRollbackSettings struct {
	Enabled                         bool    `json:"enabled"`
	EvaluationWindowSeconds         int     `json:"evaluation_window_seconds"`
	MinimumRequests                 int     `json:"minimum_requests"`
	MaximumLeaseLossRate            float64 `json:"maximum_lease_loss_rate"`
	MaximumErrorRateIncrease        float64 `json:"maximum_error_rate_increase"`
	MaximumTTFTP95Multiplier        float64 `json:"maximum_ttft_p95_multiplier"`
	MaximumCacheHitRateDrop         float64 `json:"maximum_cache_hit_rate_drop"`
	MaximumUpstreamCostRateIncrease float64 `json:"maximum_upstream_cost_rate_increase"`
}

// OpenAIAdmissionPolicySettings is the versioned policy envelope shared by the
// future admission, lease, and sticky state-machine integration.
type OpenAIAdmissionPolicySettings struct {
	Version         int                                    `json:"version"`
	Mode            string                                 `json:"mode"`
	Admission       OpenAIAdmissionSettings                `json:"admission"`
	Lease           OpenAIAdmissionLeaseSettings           `json:"lease"`
	Sticky          OpenAIAdmissionStickySettings          `json:"sticky"`
	Rollout         OpenAIAdmissionRolloutSettings         `json:"rollout"`
	CacheProtection OpenAIAdmissionCacheProtectionSettings `json:"cache_protection"`
	Migration       OpenAIAdmissionMigrationSettings       `json:"migration"`
	AutoRollback    OpenAIAdmissionAutoRollbackSettings    `json:"auto_rollback"`
}

type cachedOpenAIAdmissionPolicySettings struct {
	settings  *OpenAIAdmissionPolicySettings
	loadErr   error
	expiresAt int64
}

func DefaultOpenAIAdmissionPolicySettings() *OpenAIAdmissionPolicySettings {
	return &OpenAIAdmissionPolicySettings{
		Version: OpenAIAdmissionPolicyVersion,
		Mode:    OpenAIAdmissionPolicyModeOff,
		Admission: OpenAIAdmissionSettings{
			MaxReselectAttempts:  3,
			RequireFreshSlot:     true,
			ReserveBeforeForward: true,
			WaitStrategy:         OpenAIAdmissionWaitStrategyDynamicReschedule,
			TotalWaitTimeoutMS:   45_000,
			WaitSliceMS:          5_000,
		},
		Lease: OpenAIAdmissionLeaseSettings{
			RenewIntervalSeconds:        10,
			OperationTimeoutMS:          500,
			FailClosedAfterSeconds:      30,
			UpstreamDrainTimeoutSeconds: 30,
			DisconnectPolicy:            OpenAIAdmissionDisconnectHoldUntilDrain,
			LeaseLostPolicy:             OpenAIAdmissionLeaseLostAbortBeforeOutputAndDrain,
		},
		Sticky: OpenAIAdmissionStickySettings{
			MinSamples:                      8,
			SampleWindow:                    16,
			SampleMaxAgeSeconds:             1_800,
			AbsoluteTTFTMS:                  8_000,
			RelativeTTFTMultiplier:          2,
			ErrorRateThreshold:              0.5,
			ConsecutiveSlow:                 3,
			SlowCount:                       5,
			SlowWindow:                      8,
			CooldownSeconds:                 300,
			MaxCooldownSeconds:              1_800,
			AvailabilityFallback:            true,
			SlowTTFTSessionMigrationEnabled: true,
			ErrorRateGlobalCircuitEnabled:   true,
			CommitPoint:                     OpenAIStickyCommitPointFirstSemanticOutput,
			MutationMode:                    OpenAIStickyMutationVersionedCAS,
			ConflictPolicy:                  OpenAIStickyConflictPreserveCurrent,
		},
		Rollout: OpenAIAdmissionRolloutSettings{
			GroupAllowlist:      []int64{},
			Percentage:          0,
			ShadowLogSampleRate: 0.05,
		},
		CacheProtection: OpenAIAdmissionCacheProtectionSettings{
			Enabled:                      true,
			HotSessionMinCachedTokens:    2_048,
			HotSessionMinCacheHitRate:    0.25,
			HotSessionTTFTMultiplier:     1.5,
			ColdMigrationSamplesToSkip:   1,
			CacheTelemetryPendingSeconds: 120,
		},
		Migration: OpenAIAdmissionMigrationSettings{
			MinimumBackupResidenceSeconds: 300,
			MigrationCooldownSeconds:      600,
			StableBackupTTLSeconds:        1_800,
			MinimumBackupHealthSamples:    4,
			MaximumBackupCostMultiplier:   1.25,
		},
		AutoRollback: OpenAIAdmissionAutoRollbackSettings{
			Enabled:                         false,
			EvaluationWindowSeconds:         300,
			MinimumRequests:                 100,
			MaximumLeaseLossRate:            0.01,
			MaximumErrorRateIncrease:        0.05,
			MaximumTTFTP95Multiplier:        1.5,
			MaximumCacheHitRateDrop:         0.10,
			MaximumUpstreamCostRateIncrease: 0.20,
		},
	}
}

func cloneOpenAIAdmissionPolicySettings(settings *OpenAIAdmissionPolicySettings) *OpenAIAdmissionPolicySettings {
	if settings == nil {
		return nil
	}
	clone := *settings
	if settings.Rollout.GroupAllowlist == nil {
		clone.Rollout.GroupAllowlist = nil
	} else {
		clone.Rollout.GroupAllowlist = append([]int64{}, settings.Rollout.GroupAllowlist...)
	}
	return &clone
}

func normalizeOpenAIAdmissionPolicySettings(settings *OpenAIAdmissionPolicySettings) *OpenAIAdmissionPolicySettings {
	if settings == nil {
		return nil
	}
	normalized := cloneOpenAIAdmissionPolicySettings(settings)
	// The strict reader rejects JSON nulls so a programmatic caller must not be
	// able to persist a nil allowlist that works only until this process cache
	// expires. Canonicalize the empty/all-groups representation to [] before
	// validation and persistence.
	if normalized.Rollout.GroupAllowlist == nil {
		normalized.Rollout.GroupAllowlist = []int64{}
	}
	normalized.Mode = strings.ToLower(strings.TrimSpace(normalized.Mode))
	switch normalized.Mode {
	case "observe":
		normalized.Mode = OpenAIAdmissionPolicyModeShadow
	case "enforce":
		normalized.Mode = OpenAIAdmissionPolicyModeActive
	}
	normalized.Admission.WaitStrategy = strings.ToLower(strings.TrimSpace(normalized.Admission.WaitStrategy))
	normalized.Lease.DisconnectPolicy = strings.ToLower(strings.TrimSpace(normalized.Lease.DisconnectPolicy))
	normalized.Lease.LeaseLostPolicy = strings.ToLower(strings.TrimSpace(normalized.Lease.LeaseLostPolicy))
	normalized.Sticky.CommitPoint = strings.ToLower(strings.TrimSpace(normalized.Sticky.CommitPoint))
	normalized.Sticky.MutationMode = strings.ToLower(strings.TrimSpace(normalized.Sticky.MutationMode))
	normalized.Sticky.ConflictPolicy = strings.ToLower(strings.TrimSpace(normalized.Sticky.ConflictPolicy))
	return normalized
}

func validateOpenAIAdmissionPolicySettings(settings *OpenAIAdmissionPolicySettings) error {
	if settings == nil {
		return errors.New("settings cannot be nil")
	}
	if settings.Version != OpenAIAdmissionPolicyVersion {
		return fmt.Errorf("version must be %d", OpenAIAdmissionPolicyVersion)
	}
	if !oneOf(settings.Mode, OpenAIAdmissionPolicyModeOff, OpenAIAdmissionPolicyModeShadow, OpenAIAdmissionPolicyModeActive) {
		return fmt.Errorf("invalid mode %q", settings.Mode)
	}

	admission := settings.Admission
	if admission.MaxReselectAttempts < 0 || admission.MaxReselectAttempts > 8 {
		return errors.New("admission.max_reselect_attempts must be between 0 and 8")
	}
	if !oneOf(admission.WaitStrategy, OpenAIAdmissionWaitStrategyFixedAccount, OpenAIAdmissionWaitStrategyDynamicReschedule) {
		return fmt.Errorf("invalid admission.wait_strategy %q", admission.WaitStrategy)
	}
	if admission.TotalWaitTimeoutMS < 1_000 || admission.TotalWaitTimeoutMS > 300_000 {
		return errors.New("admission.total_wait_timeout_ms must be between 1000 and 300000")
	}
	if admission.WaitSliceMS < 100 || admission.WaitSliceMS > 30_000 {
		return errors.New("admission.wait_slice_ms must be between 100 and 30000")
	}
	if admission.WaitSliceMS > admission.TotalWaitTimeoutMS {
		return errors.New("admission.wait_slice_ms cannot exceed admission.total_wait_timeout_ms")
	}
	if !admission.RequireFreshSlot || !admission.ReserveBeforeForward {
		return errors.New("admission fresh-slot recheck and reserve-before-forward are mandatory safety invariants")
	}

	lease := settings.Lease
	if lease.RenewIntervalSeconds < 5 || lease.RenewIntervalSeconds > 600 {
		return errors.New("lease.renew_interval_seconds must be between 5 and 600")
	}
	if lease.OperationTimeoutMS < 50 || lease.OperationTimeoutMS > 5_000 {
		return errors.New("lease.operation_timeout_ms must be between 50 and 5000")
	}
	if lease.FailClosedAfterSeconds < 5 || lease.FailClosedAfterSeconds > 1_800 {
		return errors.New("lease.fail_closed_after_seconds must be between 5 and 1800")
	}
	if lease.RenewIntervalSeconds >= lease.FailClosedAfterSeconds {
		return errors.New("lease.renew_interval_seconds must be less than lease.fail_closed_after_seconds")
	}
	if lease.UpstreamDrainTimeoutSeconds < 1 || lease.UpstreamDrainTimeoutSeconds > 600 {
		return errors.New("lease.upstream_drain_timeout_seconds must be between 1 and 600")
	}
	if !oneOf(lease.DisconnectPolicy, OpenAIAdmissionDisconnectReleaseImmediately, OpenAIAdmissionDisconnectHoldUntilDrain) {
		return fmt.Errorf("invalid lease.disconnect_policy %q", lease.DisconnectPolicy)
	}
	if !oneOf(lease.LeaseLostPolicy, OpenAIAdmissionLeaseLostAbort, OpenAIAdmissionLeaseLostAbortBeforeOutputAndDrain) {
		return fmt.Errorf("invalid lease.lease_lost_policy %q", lease.LeaseLostPolicy)
	}
	if lease.DisconnectPolicy != OpenAIAdmissionDisconnectHoldUntilDrain || lease.LeaseLostPolicy != OpenAIAdmissionLeaseLostAbortBeforeOutputAndDrain {
		return errors.New("lease disconnect and loss policies cannot disable upstream-owned draining safety")
	}

	sticky := settings.Sticky
	if sticky.MinSamples < 1 || sticky.MinSamples > 100 {
		return errors.New("sticky.min_samples must be between 1 and 100")
	}
	if sticky.SampleWindow < 8 || sticky.SampleWindow > 64 {
		return errors.New("sticky.sample_window must be between 8 and 64")
	}
	if sticky.MinSamples > sticky.SampleWindow {
		return errors.New("sticky.min_samples cannot exceed sticky.sample_window")
	}
	if sticky.SampleMaxAgeSeconds < 30 || sticky.SampleMaxAgeSeconds > 86_400 {
		return errors.New("sticky.sample_max_age_seconds must be between 30 and 86400")
	}
	if sticky.AbsoluteTTFTMS < 100 || sticky.AbsoluteTTFTMS > 120_000 {
		return errors.New("sticky.absolute_ttft_ms must be between 100 and 120000")
	}
	if !openAIAdmissionFinite(sticky.RelativeTTFTMultiplier) || sticky.RelativeTTFTMultiplier < 1 || sticky.RelativeTTFTMultiplier > 10 {
		return errors.New("sticky.relative_ttft_multiplier must be between 1 and 10")
	}
	if !openAIAdmissionFinite(sticky.ErrorRateThreshold) || sticky.ErrorRateThreshold < 0 || sticky.ErrorRateThreshold > 1 {
		return errors.New("sticky.error_rate_threshold must be between 0 and 1")
	}
	if sticky.ConsecutiveSlow < 1 || sticky.ConsecutiveSlow > sticky.SampleWindow {
		return errors.New("sticky.consecutive_slow must be between 1 and sticky.sample_window")
	}
	if sticky.SlowWindow < 1 || sticky.SlowWindow > sticky.SampleWindow {
		return errors.New("sticky.slow_window must be between 1 and sticky.sample_window")
	}
	if sticky.SlowCount < 1 || sticky.SlowCount > sticky.SlowWindow {
		return errors.New("sticky.slow_count must be between 1 and sticky.slow_window")
	}
	if sticky.CooldownSeconds < 1 || sticky.CooldownSeconds > 86_400 {
		return errors.New("sticky.cooldown_seconds must be between 1 and 86400")
	}
	if sticky.MaxCooldownSeconds < sticky.CooldownSeconds || sticky.MaxCooldownSeconds > 604_800 {
		return errors.New("sticky.max_cooldown_seconds must be between sticky.cooldown_seconds and 604800")
	}
	// Both health actions are independently configurable. Boolean zero values
	// are valid and intentionally need no range validation.
	if sticky.CommitPoint != OpenAIStickyCommitPointFirstSemanticOutput {
		return fmt.Errorf("invalid sticky.commit_point %q", sticky.CommitPoint)
	}
	if sticky.MutationMode != OpenAIStickyMutationVersionedCAS {
		return fmt.Errorf("invalid sticky.mutation_mode %q", sticky.MutationMode)
	}
	if sticky.ConflictPolicy != OpenAIStickyConflictPreserveCurrent {
		return fmt.Errorf("invalid sticky.conflict_policy %q", sticky.ConflictPolicy)
	}

	rollout := settings.Rollout
	if rollout.Percentage < 0 || rollout.Percentage > 100 {
		return errors.New("rollout.percentage must be between 0 and 100")
	}
	if !openAIAdmissionFinite(rollout.ShadowLogSampleRate) || rollout.ShadowLogSampleRate < 0 || rollout.ShadowLogSampleRate > 1 {
		return errors.New("rollout.shadow_log_sample_rate must be between 0 and 1")
	}
	seenGroups := make(map[int64]struct{}, len(rollout.GroupAllowlist))
	for _, groupID := range rollout.GroupAllowlist {
		if groupID < 0 {
			return errors.New("rollout.group_allowlist cannot contain negative IDs")
		}
		if _, exists := seenGroups[groupID]; exists {
			return errors.New("rollout.group_allowlist cannot contain duplicates")
		}
		seenGroups[groupID] = struct{}{}
	}

	cacheProtection := settings.CacheProtection
	if cacheProtection.HotSessionMinCachedTokens < 0 || cacheProtection.HotSessionMinCachedTokens > 100_000_000 {
		return errors.New("cache_protection.hot_session_min_cached_tokens must be between 0 and 100000000")
	}
	if !openAIAdmissionFinite(cacheProtection.HotSessionMinCacheHitRate) || cacheProtection.HotSessionMinCacheHitRate < 0 || cacheProtection.HotSessionMinCacheHitRate > 1 {
		return errors.New("cache_protection.hot_session_min_cache_hit_rate must be between 0 and 1")
	}
	if !openAIAdmissionFinite(cacheProtection.HotSessionTTFTMultiplier) || cacheProtection.HotSessionTTFTMultiplier < 1 || cacheProtection.HotSessionTTFTMultiplier > 10 {
		return errors.New("cache_protection.hot_session_ttft_multiplier must be between 1 and 10")
	}
	if cacheProtection.ColdMigrationSamplesToSkip < 0 || cacheProtection.ColdMigrationSamplesToSkip > 10 {
		return errors.New("cache_protection.cold_migration_samples_to_skip must be between 0 and 10")
	}
	if cacheProtection.CacheTelemetryPendingSeconds < 1 || cacheProtection.CacheTelemetryPendingSeconds > 3_600 {
		return errors.New("cache_protection.cache_telemetry_pending_seconds must be between 1 and 3600")
	}

	migration := settings.Migration
	if migration.MinimumBackupResidenceSeconds < 0 || migration.MinimumBackupResidenceSeconds > 86_400 {
		return errors.New("migration.minimum_backup_residence_seconds must be between 0 and 86400")
	}
	if migration.MigrationCooldownSeconds < 0 || migration.MigrationCooldownSeconds > 604_800 {
		return errors.New("migration.migration_cooldown_seconds must be between 0 and 604800")
	}
	if migration.StableBackupTTLSeconds < 30 || migration.StableBackupTTLSeconds > 604_800 {
		return errors.New("migration.stable_backup_ttl_seconds must be between 30 and 604800")
	}
	if migration.MinimumBackupHealthSamples < 0 || migration.MinimumBackupHealthSamples > sticky.SampleWindow {
		return errors.New("migration.minimum_backup_health_samples must be between 0 and sticky.sample_window")
	}
	if !openAIAdmissionFinite(migration.MaximumBackupCostMultiplier) || migration.MaximumBackupCostMultiplier < 1 || migration.MaximumBackupCostMultiplier > 10 {
		return errors.New("migration.maximum_backup_cost_multiplier must be between 1 and 10")
	}

	rollback := settings.AutoRollback
	if rollback.Enabled {
		return errors.New("auto_rollback.enabled cannot be true until the rollback runtime is implemented")
	}
	if rollback.EvaluationWindowSeconds < 30 || rollback.EvaluationWindowSeconds > 86_400 {
		return errors.New("auto_rollback.evaluation_window_seconds must be between 30 and 86400")
	}
	if rollback.MinimumRequests < 1 || rollback.MinimumRequests > 1_000_000 {
		return errors.New("auto_rollback.minimum_requests must be between 1 and 1000000")
	}
	if !openAIAdmissionFinite(rollback.MaximumLeaseLossRate) || rollback.MaximumLeaseLossRate < 0 || rollback.MaximumLeaseLossRate > 1 ||
		!openAIAdmissionFinite(rollback.MaximumErrorRateIncrease) || rollback.MaximumErrorRateIncrease < 0 || rollback.MaximumErrorRateIncrease > 1 ||
		!openAIAdmissionFinite(rollback.MaximumCacheHitRateDrop) || rollback.MaximumCacheHitRateDrop < 0 || rollback.MaximumCacheHitRateDrop > 1 ||
		!openAIAdmissionFinite(rollback.MaximumUpstreamCostRateIncrease) || rollback.MaximumUpstreamCostRateIncrease < 0 || rollback.MaximumUpstreamCostRateIncrease > 10 {
		return errors.New("auto_rollback rate thresholds are out of range")
	}
	if !openAIAdmissionFinite(rollback.MaximumTTFTP95Multiplier) || rollback.MaximumTTFTP95Multiplier < 1 || rollback.MaximumTTFTP95Multiplier > 10 {
		return errors.New("auto_rollback.maximum_ttft_p95_multiplier must be between 1 and 10")
	}
	return nil
}

func openAIAdmissionFinite(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

// ValidateOpenAIAdmissionPolicySettings validates a detached, normalized copy
// without mutating or persisting the caller's value.
func ValidateOpenAIAdmissionPolicySettings(settings *OpenAIAdmissionPolicySettings) error {
	return validateOpenAIAdmissionPolicySettings(normalizeOpenAIAdmissionPolicySettings(settings))
}

func oneOf(value string, allowed ...string) bool {
	for _, candidate := range allowed {
		if value == candidate {
			return true
		}
	}
	return false
}

func decodeOpenAIAdmissionPolicySettings(raw string) (*OpenAIAdmissionPolicySettings, error) {
	if err := rejectOpenAIAdmissionPolicyNulls(raw); err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewBufferString(raw))
	decoder.DisallowUnknownFields()
	settings := *DefaultOpenAIAdmissionPolicySettings()
	if err := decoder.Decode(&settings); err != nil {
		return nil, fmt.Errorf("decode openai admission policy settings: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, errors.New("decode openai admission policy settings: trailing JSON data")
	}
	normalized := normalizeOpenAIAdmissionPolicySettings(&settings)
	if err := validateOpenAIAdmissionPolicySettings(normalized); err != nil {
		return nil, err
	}
	return normalized, nil
}

func rejectOpenAIAdmissionPolicyNulls(raw string) error {
	decoder := json.NewDecoder(bytes.NewBufferString(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return fmt.Errorf("decode openai admission policy settings: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("decode openai admission policy settings: trailing JSON data")
	}
	var walk func(any, string) error
	walk = func(current any, path string) error {
		switch typed := current.(type) {
		case nil:
			return fmt.Errorf("%s cannot be null", path)
		case map[string]any:
			for key, child := range typed {
				if err := walk(child, path+"."+key); err != nil {
					return err
				}
			}
		case []any:
			for index, child := range typed {
				if err := walk(child, fmt.Sprintf("%s[%d]", path, index)); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return walk(value, "openai_admission_policy_settings")
}

// ParseOpenAIAdmissionPolicySettingsJSON strictly parses one policy object.
// Unknown fields and trailing JSON are rejected so admin typos cannot silently
// turn into a different effective policy.
func ParseOpenAIAdmissionPolicySettingsJSON(raw []byte) (*OpenAIAdmissionPolicySettings, error) {
	return decodeOpenAIAdmissionPolicySettings(string(raw))
}

// GetOpenAIAdmissionPolicySettings returns a detached copy of the cached policy.
// The cached pointer is never exposed, so callers cannot mutate a live snapshot.
func (s *SettingService) GetOpenAIAdmissionPolicySettings(ctx context.Context) (*OpenAIAdmissionPolicySettings, error) {
	if s == nil || s.settingRepo == nil {
		return DefaultOpenAIAdmissionPolicySettings(), nil
	}
	if cached := s.loadOpenAIAdmissionPolicyCache(); cached != nil && time.Now().UnixNano() < cached.expiresAt {
		return cloneOpenAIAdmissionPolicySettings(cached.settings), cached.loadErr
	}

	result, err, _ := s.openAIAdmissionPolicySF.Do("openai_admission_policy", func() (any, error) {
		s.openAIAdmissionPolicyMu.Lock()
		defer s.openAIAdmissionPolicyMu.Unlock()
		if cached := s.loadOpenAIAdmissionPolicyCache(); cached != nil && time.Now().UnixNano() < cached.expiresAt {
			return cached, nil
		}

		value, getErr := s.settingRepo.GetValue(ctx, SettingKeyOpenAIAdmissionPolicySettings)
		settings := DefaultOpenAIAdmissionPolicySettings()
		ttl := openAIAdmissionPolicyCacheTTL
		var loadErr error
		if getErr != nil && !errors.Is(getErr, ErrSettingNotFound) {
			if errors.Is(getErr, context.Canceled) || errors.Is(getErr, context.DeadlineExceeded) {
				return nil, fmt.Errorf("get openai admission policy settings: %w", getErr)
			}
			// Preserve the last known-good snapshot through transient storage errors.
			// A short retry TTL bounds staleness without flipping an active fleet to
			// mode=off during a brief database outage.
			ttl = openAIAdmissionPolicyErrorCacheTTL
			loadErr = fmt.Errorf("get openai admission policy settings: %w", getErr)
			if previous := s.loadOpenAIAdmissionPolicyCache(); previous != nil && previous.settings != nil {
				settings = cloneOpenAIAdmissionPolicySettings(previous.settings)
			}
		} else if getErr == nil && strings.TrimSpace(value) != "" {
			decoded, decodeErr := decodeOpenAIAdmissionPolicySettings(value)
			if decodeErr != nil {
				slog.Warn("invalid openai admission policy settings, falling back to off",
					"error", decodeErr,
					"key", SettingKeyOpenAIAdmissionPolicySettings)
				ttl = openAIAdmissionPolicyErrorCacheTTL
				loadErr = fmt.Errorf("invalid stored openai admission policy settings: %w", decodeErr)
				if previous := s.loadOpenAIAdmissionPolicyCache(); previous != nil && previous.settings != nil {
					settings = cloneOpenAIAdmissionPolicySettings(previous.settings)
				}
			} else {
				settings = decoded
			}
		}

		entry := &cachedOpenAIAdmissionPolicySettings{
			settings:  cloneOpenAIAdmissionPolicySettings(settings),
			loadErr:   loadErr,
			expiresAt: time.Now().Add(ttl).UnixNano(),
		}
		s.openAIAdmissionPolicyCache.Store(entry)
		return entry, nil
	})
	if err != nil {
		return nil, err
	}
	entry, ok := result.(*cachedOpenAIAdmissionPolicySettings)
	if !ok || entry == nil || entry.settings == nil {
		return nil, errors.New("load openai admission policy settings: invalid cache entry")
	}
	return cloneOpenAIAdmissionPolicySettings(entry.settings), entry.loadErr
}

func (s *SettingService) loadOpenAIAdmissionPolicyCache() *cachedOpenAIAdmissionPolicySettings {
	if s == nil {
		return nil
	}
	cached, _ := s.openAIAdmissionPolicyCache.Load().(*cachedOpenAIAdmissionPolicySettings)
	return cached
}

// SetOpenAIAdmissionPolicySettings validates and persists the policy before
// publishing a new immutable cache snapshot.
func (s *SettingService) SetOpenAIAdmissionPolicySettings(ctx context.Context, settings *OpenAIAdmissionPolicySettings) error {
	if s == nil || s.settingRepo == nil {
		return errors.New("setting service is unavailable")
	}
	normalized := normalizeOpenAIAdmissionPolicySettings(settings)
	if err := validateOpenAIAdmissionPolicySettings(normalized); err != nil {
		return fmt.Errorf("invalid openai admission policy settings: %w", err)
	}
	data, err := json.Marshal(normalized)
	if err != nil {
		return fmt.Errorf("marshal openai admission policy settings: %w", err)
	}
	s.openAIAdmissionPolicyMu.Lock()
	defer s.openAIAdmissionPolicyMu.Unlock()
	if err := s.settingRepo.Set(ctx, SettingKeyOpenAIAdmissionPolicySettings, string(data)); err != nil {
		return fmt.Errorf("set openai admission policy settings: %w", err)
	}

	s.openAIAdmissionPolicyCache.Store(&cachedOpenAIAdmissionPolicySettings{
		settings:  cloneOpenAIAdmissionPolicySettings(normalized),
		expiresAt: time.Now().Add(openAIAdmissionPolicyCacheTTL).UnixNano(),
	})
	return nil
}
