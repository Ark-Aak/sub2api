package service

import (
	"context"
	"errors"
	"time"
)

var ErrUpstreamAccountSlotLeaseInvalid = errors.New("upstream account slot lease invalid")

// UpstreamAccountSlotLease identifies one upstream attempt's ownership of an
// account concurrency slot. OwnerToken must be globally unique and must not be
// reused after release or expiry.
type UpstreamAccountSlotLease struct {
	AccountID  int64
	OwnerToken string
}

func (l UpstreamAccountSlotLease) Valid() bool {
	return l.AccountID > 0 && l.OwnerToken != ""
}

// UpstreamAccountSlotLeaseCache is an optional narrow capability implemented
// by ConcurrencyCache. Leases share the regular account slot set, so they count
// against the same hard concurrency limit. Renew never recreates a lost lease;
// Release removes only the exact owner token.
type UpstreamAccountSlotLeaseCache interface {
	TryAcquireUpstreamAccountSlotLease(ctx context.Context, accountID int64, maxConcurrency int, ownerToken string) (UpstreamAccountSlotLease, bool, error)
	RenewUpstreamAccountSlotLease(ctx context.Context, lease UpstreamAccountSlotLease) (bool, error)
	ReleaseUpstreamAccountSlotLease(ctx context.Context, lease UpstreamAccountSlotLease) (bool, error)
}

// UpstreamAccountSlotLeaseTTLProvider exposes the expiry window used by the
// shared Redis account-slot set. Lease managers use it to ensure their renew
// and fail-closed windows cannot outlive the underlying slot ownership.
type UpstreamAccountSlotLeaseTTLProvider interface {
	UpstreamAccountSlotLeaseTTL() time.Duration
}
