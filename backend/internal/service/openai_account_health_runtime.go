package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math"
	"sort"
	"strings"
	"time"
)

type OpenAIAccountHealthAssessment struct {
	Unhealthy                 bool
	Reason                    string
	SampleCount               int
	FailureCount              int
	ErrorRate                 float64
	SlowCount                 int
	ConsecutiveSlow           int
	TTFTThresholdMS           float64
	PeerMedianTTFT            float64
	HealthRevision            int64
	OldestObservedAtUnixMilli int64
	RawValidSampleCount       int
}

func OpenAIAccountHealthCohort(selection *AccountSelectionResult, account *Account) string {
	platform := PlatformOpenAI
	model := "unknown"
	endpoint := "responses"
	if selection != nil && selection.Admission != nil {
		platform = normalizeOpenAICompatiblePlatform(selection.Admission.Platform)
		model = strings.ToLower(strings.TrimSpace(selection.Admission.RequestedModel))
		if selection.Admission.RequiredCapability != "" {
			endpoint = string(selection.Admission.RequiredCapability)
		}
	}
	if account != nil && model != "" && model != "unknown" {
		model = strings.ToLower(strings.TrimSpace(account.GetMappedModel(model)))
	}
	if model == "" {
		model = "unknown"
	}
	raw := platform + ":" + endpoint + ":" + model
	if len(raw) <= 200 {
		return raw
	}
	digest := sha256.Sum256([]byte(raw))
	return platform + ":" + endpoint + ":sha256-" + hex.EncodeToString(digest[:])
}

func openAIAccountHealthCohortForScheduleRequest(req OpenAIAccountScheduleRequest, account *Account) string {
	selection := &AccountSelectionResult{Admission: &OpenAIAdmissionRequirements{
		Platform:           req.Platform,
		RequestedModel:     req.RequestedModel,
		RequiredCapability: req.RequiredCapability,
	}}
	return OpenAIAccountHealthCohort(selection, account)
}

func freshOpenAIHealthSamples(samples []OpenAIAccountHealthSample, maxAge time.Duration, now time.Time) []OpenAIAccountHealthSample {
	if len(samples) == 0 {
		return nil
	}
	cutoff := now.Add(-maxAge).UnixMilli()
	result := make([]OpenAIAccountHealthSample, 0, len(samples))
	for _, sample := range samples {
		if sample.Valid() && sample.ObservedAtUnixMilli >= cutoff && sample.ObservedAtUnixMilli <= now.Add(time.Minute).UnixMilli() {
			result = append(result, sample)
		}
	}
	sort.SliceStable(result, func(i, j int) bool {
		return result[i].ObservedAtUnixMilli < result[j].ObservedAtUnixMilli
	})
	return result
}

func medianOpenAIHealthTTFT(samples []OpenAIAccountHealthSample) (float64, bool) {
	values := make([]int64, 0, len(samples))
	for _, sample := range samples {
		if sample.Success && sample.TTFTMS != nil {
			values = append(values, *sample.TTFTMS)
		}
	}
	if len(values) == 0 {
		return 0, false
	}
	sort.Slice(values, func(i, j int) bool { return values[i] < values[j] })
	middle := len(values) / 2
	if len(values)%2 == 1 {
		return float64(values[middle]), true
	}
	return float64(values[middle-1]+values[middle]) / 2, true
}

// AssessOpenAIAccountHealth applies the configured absolute threshold and the
// median of same-cohort peers. A TTFT is slow only when it exceeds the larger
// threshold, preventing a globally slow cohort from causing account churn.
func AssessOpenAIAccountHealth(
	window OpenAIAccountHealthWindow,
	peerWindows []OpenAIAccountHealthWindow,
	policy OpenAIAdmissionPolicySettings,
	hotSession bool,
	now time.Time,
) OpenAIAccountHealthAssessment {
	assessment := OpenAIAccountHealthAssessment{HealthRevision: window.State.Revision}
	futureCutoff := now.Add(time.Minute).UnixMilli()
	for _, sample := range window.Samples {
		if !sample.Valid() || sample.ObservedAtUnixMilli > futureCutoff {
			continue
		}
		assessment.RawValidSampleCount++
		if assessment.OldestObservedAtUnixMilli == 0 || sample.ObservedAtUnixMilli < assessment.OldestObservedAtUnixMilli {
			assessment.OldestObservedAtUnixMilli = sample.ObservedAtUnixMilli
		}
	}
	maxAge := time.Duration(policy.Sticky.SampleMaxAgeSeconds) * time.Second
	if maxAge <= 0 {
		maxAge = 30 * time.Minute
	}
	samples := freshOpenAIHealthSamples(window.Samples, maxAge, now)
	assessment.SampleCount = len(samples)
	if len(samples) < policy.Sticky.MinSamples {
		return assessment
	}

	peerMedians := make([]float64, 0, len(peerWindows))
	for _, peer := range peerWindows {
		fresh := freshOpenAIHealthSamples(peer.Samples, maxAge, now)
		if len(fresh) < policy.Migration.MinimumBackupHealthSamples {
			continue
		}
		if median, ok := medianOpenAIHealthTTFT(fresh); ok {
			peerMedians = append(peerMedians, median)
		}
	}
	if len(peerMedians) > 0 {
		sort.Float64s(peerMedians)
		middle := len(peerMedians) / 2
		if len(peerMedians)%2 == 1 {
			assessment.PeerMedianTTFT = peerMedians[middle]
		} else {
			assessment.PeerMedianTTFT = (peerMedians[middle-1] + peerMedians[middle]) / 2
		}
	}

	threshold := float64(policy.Sticky.AbsoluteTTFTMS)
	if assessment.PeerMedianTTFT > 0 {
		relative := assessment.PeerMedianTTFT * policy.Sticky.RelativeTTFTMultiplier
		threshold = math.Max(threshold, relative)
	}
	if hotSession && policy.CacheProtection.Enabled {
		threshold *= policy.CacheProtection.HotSessionTTFTMultiplier
	}
	assessment.TTFTThresholdMS = threshold

	slow := make([]bool, len(samples))
	for index, sample := range samples {
		if !sample.Success {
			assessment.FailureCount++
			continue
		}
		if sample.TTFTMS != nil && float64(*sample.TTFTMS) >= threshold {
			slow[index] = true
		}
	}
	assessment.ErrorRate = float64(assessment.FailureCount) / float64(len(samples))

	for index := len(slow) - 1; index >= 0 && slow[index]; index-- {
		assessment.ConsecutiveSlow++
	}
	slowWindow := policy.Sticky.SlowWindow
	if slowWindow > len(slow) {
		slowWindow = len(slow)
	}
	for _, isSlow := range slow[len(slow)-slowWindow:] {
		if isSlow {
			assessment.SlowCount++
		}
	}

	switch {
	case assessment.FailureCount > 0 && assessment.ErrorRate >= policy.Sticky.ErrorRateThreshold:
		assessment.Unhealthy = true
		assessment.Reason = "error_rate"
	case assessment.ConsecutiveSlow >= policy.Sticky.ConsecutiveSlow:
		assessment.Unhealthy = true
		assessment.Reason = "consecutive_slow_ttft"
	case assessment.SlowCount >= policy.Sticky.SlowCount:
		assessment.Unhealthy = true
		assessment.Reason = "slow_ttft_window"
	}
	return assessment
}

func assessOpenAIBackupAccountHealth(
	window OpenAIAccountHealthWindow,
	policy OpenAIAdmissionPolicySettings,
	now time.Time,
) (OpenAIAccountHealthAssessment, bool) {
	minimumSamples := policy.Migration.MinimumBackupHealthSamples
	if minimumSamples < 1 {
		minimumSamples = 1
	}
	backupPolicy := policy
	backupPolicy.Sticky.MinSamples = minimumSamples
	assessment := AssessOpenAIAccountHealth(window, nil, backupPolicy, false, now)
	return assessment, assessment.SampleCount >= minimumSamples
}

func openAIAccountHealthStateTTL(policy OpenAIAdmissionPolicySettings) time.Duration {
	ttl := time.Duration(policy.Sticky.SampleMaxAgeSeconds) * time.Second
	minimum := time.Duration(policy.Sticky.MaxCooldownSeconds+policy.Lease.FailClosedAfterSeconds) * time.Second
	if ttl < minimum {
		ttl = minimum
	}
	if ttl < time.Minute {
		ttl = time.Minute
	}
	return ttl
}

func newOpenAIAccountHealthProbeToken() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

func normalizeOpenAIAccountHealthContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

func (s *OpenAIGatewayService) tripOpenAIAccountHealthCircuit(
	ctx context.Context,
	accountID int64,
	cohort string,
	healthRevision int64,
	policy OpenAIAdmissionPolicySettings,
) error {
	if s == nil || s.cache == nil || policy.Mode != OpenAIAdmissionPolicyModeActive || healthRevision <= 0 {
		return nil
	}
	ctx = normalizeOpenAIAccountHealthContext(ctx)
	store, ok := s.cache.(OpenAIAccountHealthCircuitStore)
	if !ok {
		return nil
	}
	_, err := store.TripOpenAIAccountHealthCircuit(
		ctx,
		accountID,
		cohort,
		healthRevision,
		time.Duration(policy.Sticky.CooldownSeconds)*time.Second,
		time.Duration(policy.Sticky.MaxCooldownSeconds)*time.Second,
		openAIAccountHealthStateTTL(policy),
	)
	return err
}

// acquireOpenAIAccountHealthPermit fails open on storage errors. Routing must
// not lose all capacity because health telemetry is temporarily unavailable.
func (s *OpenAIGatewayService) acquireOpenAIAccountHealthPermit(
	ctx context.Context,
	req OpenAIAccountScheduleRequest,
	account *Account,
) (bool, *OpenAIAccountHealthProbe) {
	ctx = normalizeOpenAIAccountHealthContext(ctx)
	policy := s.OpenAIAdmissionPolicySnapshot(ctx)
	cohort := openAIAccountHealthCohortForScheduleRequest(req, account)
	return s.acquireOpenAIAccountHealthPermitForCohort(ctx, account, cohort, policy)
}

// AcquireOpenAIAccountHealthPermitForSelection applies the same half-open
// circuit ownership rule to a fixed-account follow-up turn, such as a long-lived
// Responses WebSocket connection that cannot re-run account selection in place.
func (s *OpenAIGatewayService) AcquireOpenAIAccountHealthPermitForSelection(
	ctx context.Context,
	selection *AccountSelectionResult,
	account *Account,
	policy OpenAIAdmissionPolicySettings,
) (bool, *OpenAIAccountHealthProbe) {
	ctx = normalizeOpenAIAccountHealthContext(ctx)
	if selection != nil && selection.HealthAvailabilityFallback {
		return true, nil
	}
	return s.acquireOpenAIAccountHealthPermitForCohort(ctx, account, OpenAIAccountHealthCohort(selection, account), policy)
}

// ConfirmOpenAIAccountHealthAfterAcquire closes the queueing race between the
// scheduler health decision and the instant a waiter finally owns an account
// slot. Existing half-open ownership is synchronously renewed; selections that
// did not previously need a probe re-enter the atomic permit path.
func (s *OpenAIGatewayService) ConfirmOpenAIAccountHealthAfterAcquire(
	ctx context.Context,
	selection *AccountSelectionResult,
	account *Account,
	policy OpenAIAdmissionPolicySettings,
) bool {
	ctx = normalizeOpenAIAccountHealthContext(ctx)
	if selection == nil || account == nil || selection.HealthAvailabilityFallback ||
		policy.Mode != OpenAIAdmissionPolicyModeActive || s == nil || s.cache == nil {
		return true
	}

	cohort := OpenAIAccountHealthCohort(selection, account)
	if probe := selection.HealthProbe; probe != nil {
		if !probe.Valid() || probe.AccountID != account.ID || probe.Cohort != cohort {
			return false
		}
		operationTO := time.Duration(policy.Lease.OperationTimeoutMS) * time.Millisecond
		if operationTO <= 0 {
			operationTO = 500 * time.Millisecond
		}
		opCtx, cancel := context.WithTimeout(ctx, operationTO)
		defer cancel()
		if renewer, ok := s.cache.(OpenAIAccountHealthProbeRenewalStore); ok {
			owned, err := renewer.RenewOpenAIAccountHealthProbe(
				opCtx,
				*probe,
				openAIAccountHealthProbeTTL(policy),
				openAIAccountHealthStateTTL(policy),
			)
			if err != nil {
				// Routing health reads are deliberately fail-open, but an already
				// minted half-open token is an exclusive capability. Once the
				// account slot has been acquired, inability to confirm that exact
				// owner must fail closed to avoid overlapping probes.
				return false
			}
			return owned
		}
		store, ok := s.cache.(OpenAIAccountHealthCircuitStore)
		if !ok {
			return true
		}
		state, err := store.GetOpenAIAccountHealthCircuit(opCtx, account.ID, cohort)
		if err != nil {
			return false
		}
		return state.Phase == OpenAIAccountHealthCircuitHalfOpen &&
			state.ProbeToken == probe.Token &&
			state.ProbeExpiresAtUnixMilli > time.Now().UnixMilli()
	}

	permit, probe := s.AcquireOpenAIAccountHealthPermitForSelection(ctx, selection, account, policy)
	if permit {
		selection.HealthProbe = probe
	}
	return permit
}

func (s *OpenAIGatewayService) acquireOpenAIAccountHealthPermitForCohort(
	ctx context.Context,
	account *Account,
	cohort string,
	policy OpenAIAdmissionPolicySettings,
) (bool, *OpenAIAccountHealthProbe) {
	ctx = normalizeOpenAIAccountHealthContext(ctx)
	if openAIHealthAvailabilityFallback(ctx) {
		return true, nil
	}
	if policy.Mode != OpenAIAdmissionPolicyModeActive || s == nil || s.cache == nil || account == nil {
		return true, nil
	}
	store, ok := s.cache.(OpenAIAccountHealthCircuitStore)
	if !ok {
		return true, nil
	}
	state, err := store.GetOpenAIAccountHealthCircuit(ctx, account.ID, cohort)
	if err != nil || state.Phase == OpenAIAccountHealthCircuitClosed {
		return true, nil
	}
	token, err := newOpenAIAccountHealthProbeToken()
	if err != nil {
		return false, nil
	}
	probeTTL := openAIAccountHealthProbeTTL(policy)
	state, acquired, err := store.TryAcquireOpenAIAccountHealthProbe(ctx, account.ID, cohort, token, probeTTL, openAIAccountHealthStateTTL(policy))
	if err != nil {
		return true, nil
	}
	if !acquired {
		return false, nil
	}
	return true, &OpenAIAccountHealthProbe{AccountID: account.ID, Cohort: cohort, Token: state.ProbeToken}
}

func (s *OpenAIGatewayService) openAIAccountHealthCircuitBlocks(
	ctx context.Context,
	req OpenAIAccountScheduleRequest,
	account *Account,
) (blocked bool, waitingForProbe bool) {
	ctx = normalizeOpenAIAccountHealthContext(ctx)
	if openAIHealthAvailabilityFallback(ctx) {
		return false, false
	}
	policy := s.OpenAIAdmissionPolicySnapshot(ctx)
	if policy.Mode != OpenAIAdmissionPolicyModeActive || s == nil || s.cache == nil || account == nil {
		return false, false
	}
	store, ok := s.cache.(OpenAIAccountHealthCircuitStore)
	if !ok {
		return false, false
	}
	cohort := openAIAccountHealthCohortForScheduleRequest(req, account)
	state, err := store.GetOpenAIAccountHealthCircuit(ctx, account.ID, cohort)
	if err != nil || state.Phase == OpenAIAccountHealthCircuitClosed {
		return false, false
	}
	nowUnixMilli := time.Now().UnixMilli()
	if state.Phase == OpenAIAccountHealthCircuitOpen && nowUnixMilli >= state.CooldownUntilUnixMilli {
		return false, true
	}
	if state.Phase == OpenAIAccountHealthCircuitHalfOpen && nowUnixMilli >= state.ProbeExpiresAtUnixMilli {
		// The former probe owner no longer excludes this process. Keep the
		// account eligible so the later atomic TryAcquire can replace the expired
		// token, just as it does after an open circuit's cooldown elapses.
		return false, true
	}
	return true, false
}

func (s *OpenAIGatewayService) CancelOpenAIAccountHealthProbe(ctx context.Context, probe *OpenAIAccountHealthProbe, policy OpenAIAdmissionPolicySettings) {
	if s == nil || s.cache == nil || !probe.Valid() {
		return
	}
	if store, ok := s.cache.(OpenAIAccountHealthCircuitStore); ok {
		base := context.Background()
		if ctx != nil {
			base = context.WithoutCancel(ctx)
		}
		timeout := time.Duration(policy.Lease.OperationTimeoutMS) * time.Millisecond
		if timeout <= 0 {
			timeout = 500 * time.Millisecond
		}
		opCtx, cancel := context.WithTimeout(base, timeout)
		defer cancel()
		_, _ = store.CancelOpenAIAccountHealthProbe(opCtx, *probe, openAIAccountHealthStateTTL(policy))
	}
}

func (s *OpenAIGatewayService) CompleteOpenAIAccountHealthProbe(ctx context.Context, probe *OpenAIAccountHealthProbe, success bool, policy OpenAIAdmissionPolicySettings) error {
	if s == nil || s.cache == nil || !probe.Valid() {
		return nil
	}
	ctx = normalizeOpenAIAccountHealthContext(ctx)
	store, ok := s.cache.(OpenAIAccountHealthCircuitStore)
	if !ok {
		return nil
	}
	_, _, err := store.CompleteOpenAIAccountHealthProbe(
		ctx,
		*probe,
		success,
		time.Duration(policy.Sticky.CooldownSeconds)*time.Second,
		time.Duration(policy.Sticky.MaxCooldownSeconds)*time.Second,
		openAIAccountHealthStateTTL(policy),
	)
	return err
}

func (s *OpenAIGatewayService) RecordOpenAIAccountHealth(
	ctx context.Context,
	accountID int64,
	cohort string,
	success bool,
	ttft *time.Duration,
	policy OpenAIAdmissionPolicySettings,
) error {
	if s == nil || s.cache == nil || accountID <= 0 || strings.TrimSpace(cohort) == "" {
		return nil
	}
	ctx = normalizeOpenAIAccountHealthContext(ctx)
	store, ok := s.cache.(OpenAIAccountHealthStore)
	if !ok {
		return nil
	}
	now := time.Now()
	sample := OpenAIAccountHealthSample{ObservedAtUnixMilli: now.UnixMilli(), Success: success}
	if ttft != nil {
		value := ttft.Milliseconds()
		if value < 0 {
			value = 0
		}
		sample.TTFTMS = &value
	}
	window := policy.Sticky.SampleWindow
	if window <= 0 {
		window = 16
	}
	ttl := time.Duration(policy.Sticky.SampleMaxAgeSeconds) * time.Second
	if ttl <= 0 {
		ttl = 30 * time.Minute
	}
	_, err := store.RecordOpenAIAccountHealthSample(ctx, accountID, cohort, sample, window, ttl)
	return err
}

func (s *OpenAIGatewayService) GetOpenAIAccountHealth(
	ctx context.Context,
	accountID int64,
	cohort string,
) (OpenAIAccountHealthWindow, bool, error) {
	if s == nil || s.cache == nil {
		return OpenAIAccountHealthWindow{}, false, nil
	}
	ctx = normalizeOpenAIAccountHealthContext(ctx)
	store, ok := s.cache.(OpenAIAccountHealthStore)
	if !ok {
		return OpenAIAccountHealthWindow{}, false, nil
	}
	window, err := store.GetOpenAIAccountHealthWindow(ctx, accountID, cohort)
	if errors.Is(err, ErrOpenAIAccountHealthNotFound) {
		return OpenAIAccountHealthWindow{}, false, nil
	}
	return window, err == nil, err
}

func (s *OpenAIGatewayService) GetOpenAIAccountHealthBatch(
	ctx context.Context,
	accountIDs []int64,
	cohort string,
) (map[int64]OpenAIAccountHealthWindow, error) {
	if s == nil || s.cache == nil || len(accountIDs) == 0 {
		return map[int64]OpenAIAccountHealthWindow{}, nil
	}
	ctx = normalizeOpenAIAccountHealthContext(ctx)
	if store, ok := s.cache.(OpenAIAccountHealthBatchStore); ok {
		return store.GetOpenAIAccountHealthWindows(ctx, accountIDs, cohort)
	}

	// Optional cache implementations used outside the Redis production path may
	// not expose batching. The caller bounds accountIDs, so this compatibility
	// fallback cannot grow with the full account fleet.
	windows := make(map[int64]OpenAIAccountHealthWindow, len(accountIDs))
	var readErrors []error
	for _, accountID := range accountIDs {
		window, found, err := s.GetOpenAIAccountHealth(ctx, accountID, cohort)
		if err != nil {
			readErrors = append(readErrors, err)
			continue
		}
		if found {
			windows[accountID] = window
		}
	}
	return windows, errors.Join(readErrors...)
}
