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

type stickyCompatCapabilityCache struct {
	scalarBindings  map[string]int64
	revisioned      map[string]StickySessionBinding
	revisionReadErr error

	scalarGets      int
	scalarSets      int
	scalarRefreshes int
	scalarDeletes   int
	revisionGets    int
	revisionInits   int
	revisionRefresh int
	revisionSwaps   int
	revisionDeletes int
}

func (c *stickyCompatCapabilityCache) GetSessionAccountID(_ context.Context, _ int64, key string) (int64, error) {
	c.scalarGets++
	if accountID := c.scalarBindings[key]; accountID > 0 {
		return accountID, nil
	}
	return 0, ErrStickySessionNotFound
}

func (c *stickyCompatCapabilityCache) SetSessionAccountID(_ context.Context, _ int64, key string, accountID int64, _ time.Duration) error {
	c.scalarSets++
	if c.scalarBindings == nil {
		c.scalarBindings = make(map[string]int64)
	}
	c.scalarBindings[key] = accountID
	return nil
}

func (c *stickyCompatCapabilityCache) RefreshSessionTTL(_ context.Context, _ int64, _ string, _ time.Duration) error {
	c.scalarRefreshes++
	return nil
}

func (c *stickyCompatCapabilityCache) DeleteSessionAccountID(_ context.Context, _ int64, key string) error {
	c.scalarDeletes++
	delete(c.scalarBindings, key)
	return nil
}

func (c *stickyCompatCapabilityCache) GetSessionBinding(_ context.Context, _ int64, key string) (StickySessionBinding, error) {
	c.revisionGets++
	if c.revisionReadErr != nil {
		return StickySessionBinding{}, c.revisionReadErr
	}
	if binding := c.revisioned[key]; binding.Valid() {
		return binding, nil
	}
	return StickySessionBinding{}, ErrStickySessionNotFound
}

func (c *stickyCompatCapabilityCache) InitializeSessionBinding(_ context.Context, _ int64, key string, accountID int64, _ time.Duration) (StickySessionBindingMutation, error) {
	c.revisionInits++
	if c.revisioned == nil {
		c.revisioned = make(map[string]StickySessionBinding)
	}
	binding := StickySessionBinding{AccountID: accountID, Revision: 1}
	c.revisioned[key] = binding
	return StickySessionBindingMutation{Applied: true, Current: binding}, nil
}

func (c *stickyCompatCapabilityCache) CompareAndRefreshSessionBinding(_ context.Context, _ int64, key string, expected StickySessionBinding, _ time.Duration) (StickySessionBindingMutation, error) {
	c.revisionRefresh++
	current := c.revisioned[key]
	return StickySessionBindingMutation{Applied: current == expected, Previous: current, Current: current}, nil
}

func (c *stickyCompatCapabilityCache) CompareAndSwapSessionBinding(_ context.Context, _ int64, key string, expected StickySessionBinding, accountID int64, _ time.Duration) (StickySessionBindingMutation, error) {
	c.revisionSwaps++
	current := c.revisioned[key]
	mutation := StickySessionBindingMutation{Previous: current, Current: current}
	if current == expected {
		mutation.Applied = true
		mutation.Current = StickySessionBinding{AccountID: accountID, Revision: current.Revision + 1}
		c.revisioned[key] = mutation.Current
	}
	return mutation, nil
}

func (c *stickyCompatCapabilityCache) CompareAndDeleteSessionBinding(_ context.Context, _ int64, key string, expected StickySessionBinding) (StickySessionBindingMutation, error) {
	c.revisionDeletes++
	current := c.revisioned[key]
	mutation := StickySessionBindingMutation{Previous: current, Current: current}
	if current == expected {
		mutation.Applied = true
		mutation.Current = StickySessionBinding{}
		delete(c.revisioned, key)
	}
	return mutation, nil
}

var _ GatewayCache = (*stickyCompatCapabilityCache)(nil)
var _ StickySessionBindingCache = (*stickyCompatCapabilityCache)(nil)

func stickyCompatPolicyContext(mode string) context.Context {
	policy := DefaultOpenAIAdmissionPolicySettings()
	policy.Mode = mode
	return WithOpenAIAdmissionPolicySnapshot(context.Background(), *policy)
}

func TestGetStickySessionAccountID_FallbackToLegacyKey(t *testing.T) {
	beforeFallbackTotal, beforeFallbackHit, _ := openAIStickyCompatStats()

	cache := &stubGatewayCache{
		sessionBindings: map[string]int64{
			"openai:legacy-hash": 42,
		},
	}
	svc := &OpenAIGatewayService{
		cache: cache,
		cfg: &config.Config{
			Gateway: config.GatewayConfig{
				OpenAIWS: config.GatewayOpenAIWSConfig{
					SessionHashReadOldFallback: true,
				},
			},
		},
	}

	ctx := withOpenAILegacySessionHash(context.Background(), "legacy-hash")
	accountID, err := svc.getStickySessionAccountID(ctx, nil, "new-hash")
	require.NoError(t, err)
	require.Equal(t, int64(42), accountID)

	afterFallbackTotal, afterFallbackHit, _ := openAIStickyCompatStats()
	require.Equal(t, beforeFallbackTotal+1, afterFallbackTotal)
	require.Equal(t, beforeFallbackHit+1, afterFallbackHit)
}

func TestSetStickySessionAccountID_DualWriteOldEnabled(t *testing.T) {
	_, _, beforeDualWriteTotal := openAIStickyCompatStats()

	cache := &stubGatewayCache{sessionBindings: map[string]int64{}}
	svc := &OpenAIGatewayService{
		cache: cache,
		cfg: &config.Config{
			Gateway: config.GatewayConfig{
				OpenAIWS: config.GatewayOpenAIWSConfig{
					SessionHashDualWriteOld: true,
				},
			},
		},
	}

	ctx := withOpenAILegacySessionHash(context.Background(), "legacy-hash")
	err := svc.setStickySessionAccountID(ctx, nil, "new-hash", 9, openaiStickySessionTTL)
	require.NoError(t, err)
	require.Equal(t, int64(9), cache.sessionBindings["openai:new-hash"])
	require.Equal(t, int64(9), cache.sessionBindings["openai:legacy-hash"])

	_, _, afterDualWriteTotal := openAIStickyCompatStats()
	require.Equal(t, beforeDualWriteTotal+1, afterDualWriteTotal)
}

func TestSetStickySessionAccountID_DualWriteOldDisabled(t *testing.T) {
	cache := &stubGatewayCache{sessionBindings: map[string]int64{}}
	svc := &OpenAIGatewayService{
		cache: cache,
		cfg: &config.Config{
			Gateway: config.GatewayConfig{
				OpenAIWS: config.GatewayOpenAIWSConfig{
					SessionHashDualWriteOld: false,
				},
			},
		},
	}

	ctx := withOpenAILegacySessionHash(context.Background(), "legacy-hash")
	err := svc.setStickySessionAccountID(ctx, nil, "new-hash", 9, openaiStickySessionTTL)
	require.NoError(t, err)
	require.Equal(t, int64(9), cache.sessionBindings["openai:new-hash"])
	_, exists := cache.sessionBindings["openai:legacy-hash"]
	require.False(t, exists)
}

func TestStickyCompatRevisionedCapabilityIsActiveOnly(t *testing.T) {
	for _, mode := range []string{OpenAIAdmissionPolicyModeOff, OpenAIAdmissionPolicyModeShadow} {
		t.Run(mode, func(t *testing.T) {
			cache := &stickyCompatCapabilityCache{
				scalarBindings:  map[string]int64{"openai:session": 42},
				revisionReadErr: ErrStickySessionBindingCorrupt,
			}
			svc := &OpenAIGatewayService{cache: cache}
			ctx := stickyCompatPolicyContext(mode)

			accountID, err := svc.getStickySessionAccountID(ctx, nil, "session")
			require.NoError(t, err)
			require.Equal(t, int64(42), accountID)
			require.NoError(t, svc.setStickySessionAccountID(ctx, nil, "session", 43, time.Minute))
			require.NoError(t, svc.refreshStickySessionTTL(ctx, nil, "session", time.Minute))
			require.NoError(t, svc.deleteStickySessionAccountID(ctx, nil, "session"))

			require.Equal(t, 1, cache.scalarGets)
			require.Equal(t, 1, cache.scalarSets)
			require.Equal(t, 1, cache.scalarRefreshes)
			require.Equal(t, 1, cache.scalarDeletes)
			require.Zero(t, cache.revisionGets)
			require.Zero(t, cache.revisionInits)
			require.Zero(t, cache.revisionRefresh)
			require.Zero(t, cache.revisionSwaps)
			require.Zero(t, cache.revisionDeletes)
		})
	}
}

func TestStickyCompatActiveUsesRevisionedCapability(t *testing.T) {
	cache := &stickyCompatCapabilityCache{
		scalarBindings: map[string]int64{"openai:session": 7},
		revisioned:     map[string]StickySessionBinding{},
	}
	svc := &OpenAIGatewayService{cache: cache}
	ctx := stickyCompatPolicyContext(OpenAIAdmissionPolicyModeActive)

	require.NoError(t, svc.setStickySessionAccountID(ctx, nil, "session", 43, time.Minute))
	accountID, err := svc.getStickySessionAccountID(ctx, nil, "session")
	require.NoError(t, err)
	require.Equal(t, int64(43), accountID)
	require.NoError(t, svc.refreshStickySessionTTL(ctx, nil, "session", time.Minute))
	require.NoError(t, svc.deleteStickySessionAccountID(ctx, nil, "session"))

	require.Zero(t, cache.scalarGets)
	require.Zero(t, cache.scalarSets)
	require.Zero(t, cache.scalarRefreshes)
	require.Zero(t, cache.scalarDeletes)
	require.Equal(t, 4, cache.revisionGets)
	require.Equal(t, 1, cache.revisionInits)
	require.Equal(t, 1, cache.revisionRefresh)
	require.Zero(t, cache.revisionSwaps)
	require.Equal(t, 1, cache.revisionDeletes)
}

func TestStickyCompatActiveSurfacesRevisionedReadCorruption(t *testing.T) {
	cache := &stickyCompatCapabilityCache{
		scalarBindings:  map[string]int64{"openai:session": 42},
		revisionReadErr: ErrStickySessionBindingCorrupt,
	}
	svc := &OpenAIGatewayService{cache: cache}

	accountID, err := svc.getStickySessionAccountID(stickyCompatPolicyContext(OpenAIAdmissionPolicyModeActive), nil, "session")

	require.Zero(t, accountID)
	require.True(t, errors.Is(err, ErrStickySessionBindingCorrupt))
	require.Equal(t, 1, cache.revisionGets)
	require.Zero(t, cache.scalarGets)
}

func TestSnapshotOpenAICompatibilityFallbackMetrics(t *testing.T) {
	before := SnapshotOpenAICompatibilityFallbackMetrics()

	ctx := context.WithValue(context.Background(), ctxkey.ThinkingEnabled, true)
	_, _ = ThinkingEnabledFromContext(ctx)

	after := SnapshotOpenAICompatibilityFallbackMetrics()
	require.GreaterOrEqual(t, after.MetadataLegacyFallbackTotal, before.MetadataLegacyFallbackTotal+1)
	require.GreaterOrEqual(t, after.MetadataLegacyFallbackThinkingEnabledTotal, before.MetadataLegacyFallbackThinkingEnabledTotal+1)
}
