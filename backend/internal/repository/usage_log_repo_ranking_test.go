//go:build unit

package repository

import (
	"context"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestGetUsageRankingReturnsOrderedPrivacySafeRowsAndGlobalTotals(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &usageLogRepository{sql: db}
	start := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(24 * time.Hour)
	columns := []string{
		"rank", "user_id", "email", "username", "avatar_url", "requests",
		"input_tokens", "output_tokens", "cache_creation_tokens", "cache_read_tokens",
		"total_tokens", "actual_cost", "total_requests", "ranking_total_tokens", "total_actual_cost",
	}
	mock.ExpectQuery(regexp.QuoteMeta("WITH user_usage AS (")).
		WithArgs(start, end, 100).
		WillReturnRows(sqlmock.NewRows(columns).
			AddRow(1, 10, "private@example.com", "Visible Name", "https://example.invalid/avatar.png", 3, 100, 50, 20, 10, 180, 1.25, 7, 300, 2.5).
			AddRow(2, 11, "second@example.com", "", "", 4, 60, 40, 10, 10, 120, 1.25, 7, 300, 2.5))

	result, err := repo.GetUsageRanking(context.Background(), start, end, 999)
	require.NoError(t, err)
	require.Len(t, result.Ranking, 2)
	require.Equal(t, "Visible Name", result.Ranking[0].DisplayName)
	require.Equal(t, "s***d@example.com", result.Ranking[1].DisplayName)
	require.Equal(t, "https://example.invalid/avatar.png", result.Ranking[0].AvatarURL)
	require.EqualValues(t, 7, result.TotalRequests)
	require.EqualValues(t, 300, result.TotalTokens)
	require.InDelta(t, 2.5, result.TotalActualCost, 1e-9)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageRankingDisplayNameFallbacks(t *testing.T) {
	require.Equal(t, "name", usageRankingDisplayName(" name ", "private@example.com", 5))
	require.Equal(t, "p***e@example.com", usageRankingDisplayName("", "private@example.com", 5))
	require.Equal(t, "User #5", usageRankingDisplayName("", "", 5))
}
