package service

import (
	"errors"
	"net/http"
)

const (
	GatewayFailureStageAdmissionCapacity GatewayFailureStage = "admission_capacity"

	OpenAIAdmissionCapacityLostClientMessage = "Request capacity changed before output; please retry"

	OpenAIAdmissionUpstreamAccountLeaseLostReason GatewayFailureReason = "openai_upstream_account_slot_lease_lost"
	OpenAIAdmissionUserSlotLeaseLostReason        GatewayFailureReason = "openai_user_slot_lease_lost"
	OpenAIAdmissionHealthProbeLeaseLostReason     GatewayFailureReason = "openai_account_health_probe_ownership_lost"
)

// IsOpenAIAdmissionCapacityLoss classifies the owner-checked leases that may
// abort an active OpenAI attempt before its first semantic downstream output.
// Ingress WebSocket connection leases are intentionally excluded because they
// belong to the whole client session rather than one HTTP/account attempt.
func IsOpenAIAdmissionCapacityLoss(err error) bool {
	return errors.Is(err, ErrUpstreamAccountSlotLeaseLost) ||
		errors.Is(err, ErrUserSlotLeaseLost) ||
		errors.Is(err, ErrOpenAIAccountHealthProbeOwnershipLost)
}

// NewOpenAIAdmissionCapacityFailoverError converts a pre-output ownership loss
// into the ordinary bounded failover contract without attributing it to
// upstream account health. User-slot ownership is request-wide and therefore
// cannot be repaired by selecting another account in the same request.
func NewOpenAIAdmissionCapacityFailoverError(cause error) *UpstreamFailoverError {
	if !IsOpenAIAdmissionCapacityLoss(cause) {
		return nil
	}

	reason := OpenAIAdmissionUpstreamAccountLeaseLostReason
	scope := GatewayFailureScopeAccount
	action := NextAccountRetry
	switch {
	case errors.Is(cause, ErrUserSlotLeaseLost):
		reason = OpenAIAdmissionUserSlotLeaseLostReason
		scope = GatewayFailureScopeRequest
		action = NextAccountStop
	case errors.Is(cause, ErrOpenAIAccountHealthProbeOwnershipLost):
		reason = OpenAIAdmissionHealthProbeLeaseLostReason
	}

	return &UpstreamFailoverError{
		StatusCode:               http.StatusServiceUnavailable,
		RequestScopedTransient:   true,
		SafeToFailoverAfterWrite: true,
		Stage:                    GatewayFailureStageAdmissionCapacity,
		Scope:                    scope,
		Reason:                   reason,
		NextAccountAction:        action,
		ClientStatusCode:         http.StatusServiceUnavailable,
		ClientMessage:            OpenAIAdmissionCapacityLostClientMessage,
		Cause:                    cause,
	}
}
