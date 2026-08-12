package admin

import (
	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

// GetAccountQuotaEstimateSettings returns the quality-label thresholds used by
// the account management page.
// GET /api/v1/admin/settings/account-quota-estimate
func (h *SettingHandler) GetAccountQuotaEstimateSettings(c *gin.Context) {
	settings, err := h.settingService.GetAccountQuotaEstimateSettings(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, dto.AccountQuotaEstimateSettings{
		LowQualityThresholdUSD:  settings.LowQualityThresholdUSD,
		HighQualityThresholdUSD: settings.HighQualityThresholdUSD,
	})
}

// UpdateAccountQuotaEstimateSettingsRequest uses pointers so omitted or null
// thresholds are rejected instead of silently becoming zero.
type UpdateAccountQuotaEstimateSettingsRequest struct {
	LowQualityThresholdUSD  *float64 `json:"low_quality_threshold_usd"`
	HighQualityThresholdUSD *float64 `json:"high_quality_threshold_usd"`
}

// UpdateAccountQuotaEstimateSettings validates and updates the quality-label
// thresholds used by the account management page.
// PUT /api/v1/admin/settings/account-quota-estimate
func (h *SettingHandler) UpdateAccountQuotaEstimateSettings(c *gin.Context) {
	var req UpdateAccountQuotaEstimateSettingsRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	if req.LowQualityThresholdUSD == nil || req.HighQualityThresholdUSD == nil {
		response.BadRequest(c, "low_quality_threshold_usd and high_quality_threshold_usd are required")
		return
	}

	settings := &service.AccountQuotaEstimateSettings{
		LowQualityThresholdUSD:  *req.LowQualityThresholdUSD,
		HighQualityThresholdUSD: *req.HighQualityThresholdUSD,
	}
	if err := h.settingService.SetAccountQuotaEstimateSettings(c.Request.Context(), settings); err != nil {
		response.BadRequest(c, err.Error())
		return
	}

	response.Success(c, dto.AccountQuotaEstimateSettings{
		LowQualityThresholdUSD:  settings.LowQualityThresholdUSD,
		HighQualityThresholdUSD: settings.HighQualityThresholdUSD,
	})
}
