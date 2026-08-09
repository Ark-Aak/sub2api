//go:build integration

package repository

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func insertAPIKeyLimitTestUser(t *testing.T, limit int) int64 {
	t.Helper()
	var userID int64
	email := fmt.Sprintf("api-key-limit-%d@example.invalid", time.Now().UnixNano())
	err := integrationDB.QueryRowContext(context.Background(), `
		INSERT INTO users (email, password_hash, role, balance, concurrency, status, api_key_limit, created_at, updated_at)
		VALUES ($1, 'hash', 'user', 0, 5, 'active', $2, NOW(), NOW())
		RETURNING id`, email, limit).Scan(&userID)
	require.NoError(t, err)
	return userID
}

func apiKeyLimitTestKey(userID int64, suffix string) *service.APIKey {
	return &service.APIKey{
		UserID:         userID,
		Key:            "sk-limit-" + suffix,
		Name:           "limit-" + suffix,
		Status:         service.StatusActive,
		FastModePolicy: service.APIKeyFastModePolicyFollowRequest,
		ModelMapping:   map[string]string{},
	}
}

func TestAPIKeyRepositoryCreateEnforcesLimitUnderConcurrency(t *testing.T) {
	ctx := context.Background()
	userID := insertAPIKeyLimitTestUser(t, 3)
	repo := NewAPIKeyRepository(integrationEntClient, integrationDB)

	const attempts = 24
	start := make(chan struct{})
	var wg sync.WaitGroup
	var created atomic.Int64
	var limited atomic.Int64
	errorsCh := make(chan error, attempts)
	for i := 0; i < attempts; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			err := repo.Create(ctx, apiKeyLimitTestKey(userID, fmt.Sprintf("%d-%d", time.Now().UnixNano(), i)))
			switch {
			case err == nil:
				created.Add(1)
			case errors.Is(err, service.ErrAPIKeyLimitReached):
				limited.Add(1)
			default:
				errorsCh <- err
			}
		}()
	}
	close(start)
	wg.Wait()
	close(errorsCh)
	for err := range errorsCh {
		require.NoError(t, err)
	}
	require.EqualValues(t, 3, created.Load())
	require.EqualValues(t, attempts-3, limited.Load())

	var count int
	require.NoError(t, integrationDB.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM api_keys
		WHERE user_id = $1 AND deleted_at IS NULL AND purpose = 'user'`, userID).Scan(&count))
	require.Equal(t, 3, count)
}

func TestAPIKeyRepositoryLimitExcludesManagedAndSoftDeletedKeys(t *testing.T) {
	ctx := context.Background()
	userID := insertAPIKeyLimitTestUser(t, 1)
	var groupID int64
	require.NoError(t, integrationDB.QueryRowContext(ctx, `
		INSERT INTO groups (name, platform, status, subscription_type, rate_multiplier, created_at, updated_at)
		VALUES ($1, 'openai', 'active', 'standard', 1, NOW(), NOW())
		RETURNING id`, fmt.Sprintf("api-key-limit-group-%d", time.Now().UnixNano())).Scan(&groupID))

	repo := NewAPIKeyRepository(integrationEntClient, integrationDB)
	managed := apiKeyLimitTestKey(userID, fmt.Sprintf("managed-%d", time.Now().UnixNano()))
	managed.GroupID = &groupID
	require.NoError(t, repo.(interface {
		CreateOnlineImageManagedAPIKey(context.Context, *service.APIKey) error
	}).CreateOnlineImageManagedAPIKey(ctx, managed))

	first := apiKeyLimitTestKey(userID, fmt.Sprintf("first-%d", time.Now().UnixNano()))
	require.NoError(t, repo.Create(ctx, first))
	require.ErrorIs(t, repo.Create(ctx, apiKeyLimitTestKey(userID, fmt.Sprintf("blocked-%d", time.Now().UnixNano()))), service.ErrAPIKeyLimitReached)

	_, err := integrationDB.ExecContext(ctx, `UPDATE api_keys SET deleted_at = NOW() WHERE id = $1`, first.ID)
	require.NoError(t, err)
	require.NoError(t, repo.Create(ctx, apiKeyLimitTestKey(userID, fmt.Sprintf("replacement-%d", time.Now().UnixNano()))))
}
