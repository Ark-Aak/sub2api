package repository

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// GetUsageRanking returns the global user ranking by token volume. Identity
// fields are reduced to a display name and avatar before leaving the repo.
func (r *usageLogRepository) GetUsageRanking(ctx context.Context, startTime, endTime time.Time, limit int) (result *usagestats.UsageRankingResponse, err error) {
	if limit <= 0 {
		limit = service.DefaultUsageRankingLimit
	}
	if limit > service.MaxUsageRankingLimit {
		limit = service.MaxUsageRankingLimit
	}

	query := `
		WITH user_usage AS (
			SELECT
				u.user_id,
				COUNT(*) AS requests,
				COALESCE(SUM(u.input_tokens), 0) AS input_tokens,
				COALESCE(SUM(u.output_tokens), 0) AS output_tokens,
				COALESCE(SUM(u.cache_creation_tokens), 0) AS cache_creation_tokens,
				COALESCE(SUM(u.cache_read_tokens), 0) AS cache_read_tokens,
				COALESCE(SUM(u.input_tokens + u.output_tokens + u.cache_creation_tokens + u.cache_read_tokens), 0) AS total_tokens,
				COALESCE(SUM(u.actual_cost), 0) AS actual_cost
			FROM usage_logs u
			WHERE u.created_at >= $1 AND u.created_at < $2
			GROUP BY u.user_id
			HAVING COALESCE(SUM(u.input_tokens + u.output_tokens + u.cache_creation_tokens + u.cache_read_tokens), 0) > 0
		),
		ranked AS (
			SELECT
				ROW_NUMBER() OVER (ORDER BY total_tokens DESC, requests DESC, user_id ASC) AS rank,
				user_id,
				requests,
				input_tokens,
				output_tokens,
				cache_creation_tokens,
				cache_read_tokens,
				total_tokens,
				actual_cost,
				COALESCE(SUM(requests) OVER (), 0) AS total_requests,
				COALESCE(SUM(total_tokens) OVER (), 0) AS ranking_total_tokens,
				COALESCE(SUM(actual_cost) OVER (), 0) AS total_actual_cost
			FROM user_usage
			ORDER BY total_tokens DESC, requests DESC, user_id ASC
			LIMIT $3
		)
		SELECT
			r.rank,
			r.user_id,
			COALESCE(us.email, '') AS email,
			COALESCE(us.username, '') AS username,
			COALESCE(ua.url, '') AS avatar_url,
			r.requests,
			r.input_tokens,
			r.output_tokens,
			r.cache_creation_tokens,
			r.cache_read_tokens,
			r.total_tokens,
			r.actual_cost,
			r.total_requests,
			r.ranking_total_tokens,
			r.total_actual_cost
		FROM ranked r
		LEFT JOIN users us ON r.user_id = us.id
		LEFT JOIN user_avatars ua ON ua.user_id = r.user_id
		ORDER BY r.rank ASC
	`

	rows, err := r.sql.QueryContext(ctx, query, startTime, endTime, limit)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && err == nil {
			err = closeErr
			result = nil
		}
	}()

	ranking := make([]usagestats.UsageRankingItem, 0)
	var totalRequests, totalTokens int64
	var totalActualCost float64
	for rows.Next() {
		var row usagestats.UsageRankingItem
		var email, username string
		if err = rows.Scan(
			&row.Rank,
			&row.UserID,
			&email,
			&username,
			&row.AvatarURL,
			&row.Requests,
			&row.InputTokens,
			&row.OutputTokens,
			&row.CacheCreationTokens,
			&row.CacheReadTokens,
			&row.TotalTokens,
			&row.ActualCost,
			&totalRequests,
			&totalTokens,
			&totalActualCost,
		); err != nil {
			return nil, err
		}
		row.DisplayName = usageRankingDisplayName(username, email, row.UserID)
		ranking = append(ranking, row)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}

	return &usagestats.UsageRankingResponse{
		Ranking:         ranking,
		TotalRequests:   totalRequests,
		TotalTokens:     totalTokens,
		TotalActualCost: totalActualCost,
	}, nil
}

func usageRankingDisplayName(username, email string, userID int64) string {
	if username = strings.TrimSpace(username); username != "" {
		return username
	}
	if email = strings.TrimSpace(email); email != "" {
		return service.MaskEmail(email)
	}
	return fmt.Sprintf("User #%d", userID)
}
