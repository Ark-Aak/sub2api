package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func usageRankingTestContext(rawQuery string) *gin.Context {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/usage/ranking?"+rawQuery, nil)
	return c
}

func TestParseUsageRankingTimeRangeUsesInclusiveDateInputs(t *testing.T) {
	c := usageRankingTestContext("start_date=2026-08-01&end_date=2026-08-03")
	now := time.Date(2026, 8, 9, 12, 0, 0, 0, time.UTC)

	start, end, err := parseUsageRankingTimeRange(c, now, "UTC")
	require.NoError(t, err)
	require.Equal(t, time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC), start)
	require.Equal(t, time.Date(2026, 8, 4, 0, 0, 0, 0, time.UTC), end)
	require.Equal(t, "2026-08-03", usageRankingDisplayEndDate(end))
}

func TestParseUsageRankingTimeRangeRejectsInvalidOrReversedRanges(t *testing.T) {
	now := time.Date(2026, 8, 9, 12, 0, 0, 0, time.UTC)
	_, _, err := parseUsageRankingTimeRange(usageRankingTestContext("start_date=invalid"), now, "UTC")
	require.Error(t, err)

	_, _, err = parseUsageRankingTimeRange(
		usageRankingTestContext("start_date=2026-08-03&end_date=2026-08-01"),
		now,
		"UTC",
	)
	require.Error(t, err)
}

func TestParseUsageRankingLimitDefaultsAndClamps(t *testing.T) {
	require.Equal(t, 20, parseUsageRankingLimit(usageRankingTestContext("")))
	require.Equal(t, 20, parseUsageRankingLimit(usageRankingTestContext("limit=invalid")))
	require.Equal(t, 100, parseUsageRankingLimit(usageRankingTestContext("limit=999")))
	require.Equal(t, 50, parseUsageRankingLimit(usageRankingTestContext("limit=50")))
}
