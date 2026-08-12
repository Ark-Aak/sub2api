package service

import (
	"context"
	"errors"
	"time"
)

var (
	ErrStickySessionBindingInvalid = errors.New("sticky session binding invalid")
	ErrStickySessionBindingCorrupt = errors.New("sticky session binding corrupt")
)

// StickySessionBinding is an optimistic-concurrency token for a session's
// account binding. Revision changes whenever ownership changes, preventing a
// delayed request from committing after an A -> B -> A ABA transition.
type StickySessionBinding struct {
	AccountID int64
	Revision  int64
}

func (b StickySessionBinding) Valid() bool {
	return b.AccountID > 0 && b.Revision > 0
}

// StickySessionBindingMutation describes one conditional binding operation.
// Previous and Current are the authoritative revisioned values before and
// after the operation. LegacyConflict means the compatibility scalar contained
// another account and was deliberately preserved instead of overwritten.
type StickySessionBindingMutation struct {
	Applied        bool
	Previous       StickySessionBinding
	Current        StickySessionBinding
	LegacyConflict bool
}

// StickySessionBindingCache is an optional narrow capability implemented by
// GatewayCache. Keeping it separate avoids widening the legacy cache contract
// while OpenAI sticky routing migrates to revisioned conditional writes.
type StickySessionBindingCache interface {
	GetSessionBinding(ctx context.Context, groupID int64, sessionHash string) (StickySessionBinding, error)
	InitializeSessionBinding(ctx context.Context, groupID int64, sessionHash string, accountID int64, ttl time.Duration) (StickySessionBindingMutation, error)
	CompareAndRefreshSessionBinding(ctx context.Context, groupID int64, sessionHash string, expected StickySessionBinding, ttl time.Duration) (StickySessionBindingMutation, error)
	CompareAndSwapSessionBinding(ctx context.Context, groupID int64, sessionHash string, expected StickySessionBinding, newAccountID int64, ttl time.Duration) (StickySessionBindingMutation, error)
	CompareAndDeleteSessionBinding(ctx context.Context, groupID int64, sessionHash string, expected StickySessionBinding) (StickySessionBindingMutation, error)
}
