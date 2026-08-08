package service

import (
	"context"
	"errors"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
)

// OnlineImageCostEstimate is an authorization-aware preview of the charge the
// regular usage recorder will apply after a successful generation.
type OnlineImageCostEstimate struct {
	EstimatedCost float64 `json:"estimated_cost"`
	Currency      string  `json:"currency"`
	BillingMode   string  `json:"billing_mode"`
	Anlas         *int    `json:"anlas,omitempty"`
	Conservative  bool    `json:"conservative"`
}

func (s *OpenAIGatewayService) EstimateOnlineImageCost(
	ctx context.Context,
	userID int64,
	apiKey *APIKey,
	parsed *OpenAIImagesRequest,
	sessionHash string,
) (*OnlineImageCostEstimate, error) {
	if s == nil || s.billingService == nil {
		return nil, errors.New("image billing service is unavailable")
	}
	if apiKey == nil || apiKey.Group == nil || apiKey.GroupID == nil || parsed == nil {
		return nil, errors.New("image billing context is incomplete")
	}

	baseMultiplier := 1.0
	if s.cfg != nil {
		baseMultiplier = s.cfg.Default.RateMultiplier
	}
	baseMultiplier = s.ResolveUserGroupRateMultiplier(ctx, userID, *apiKey.GroupID, apiKey.Group.RateMultiplier)

	if apiKey.Group.Platform == PlatformNovelAI {
		opusSubscription := false
		conservative := true
		selection, _, selectionErr := s.SelectAccountWithSchedulerForImages(
			WithOpenAIImageGenerationIntent(ctx),
			apiKey.GroupID,
			sessionHash,
			parsed.Model,
			nil,
			parsed.RequiredCapability,
			PlatformNovelAI,
		)
		if selectionErr == nil && selection != nil && selection.Account != nil {
			if selection.ReleaseFunc != nil {
				selection.ReleaseFunc()
			}
			opusSubscription = novelAIHasActiveOpusSubscription(selection.Account, timezone.Now())
			// A non-empty session hash binds the generation request to the same
			// account selected for this quote. Normal failover may still choose a
			// different account if that account becomes unavailable later.
			conservative = strings.TrimSpace(sessionHash) == "" || s.cache == nil
		}

		anlas, err := estimateNovelAIRequestAnlas(parsed, opusSubscription)
		if err != nil {
			return nil, err
		}
		pricePerAnlas, baseFee := novelAIPriceConfigFromAPIKey(apiKey)
		cost := s.billingService.CalculateNovelAIImageCost(anlas, pricePerAnlas, baseFee, baseMultiplier)
		return &OnlineImageCostEstimate{
			EstimatedCost: cost.ActualCost,
			Currency:      "USD",
			BillingMode:   cost.BillingMode,
			Anlas:         &anlas,
			Conservative:  conservative,
		}, nil
	}

	_, imageMultiplier := computePeakAwareMultipliers(apiKey, baseMultiplier, timezone.Now())
	result := &OpenAIForwardResult{
		Model:          strings.TrimSpace(parsed.Model),
		ImageCount:     parsed.N,
		ImageSize:      parsed.SizeTier,
		ImageInputSize: parsed.Size,
	}
	cost := s.calculateOpenAIImageCost(ctx, parsed.Model, apiKey, result, imageMultiplier)
	return &OnlineImageCostEstimate{
		EstimatedCost: cost.ActualCost,
		Currency:      "USD",
		BillingMode:   cost.BillingMode,
	}, nil
}

func estimateNovelAIRequestAnlas(parsed *OpenAIImagesRequest, opusSubscription bool) (int, error) {
	if parsed == nil {
		return 0, errors.New("image request is required")
	}
	width, height, err := parseNovelAIImageSize(parsed.Size)
	if err != nil {
		return 0, err
	}
	steps := novelAIDefaultSteps
	smea := false
	smeaDyn := false
	action := normalizedNovelAIRequestAction(parsed)
	strength := 1.0
	if parsed.NovelAI != nil {
		if parsed.NovelAI.Steps != nil {
			steps = *parsed.NovelAI.Steps
		}
		if parsed.NovelAI.SMEA != nil {
			smea = *parsed.NovelAI.SMEA
		}
		if parsed.NovelAI.SMEADyn != nil {
			smeaDyn = *parsed.NovelAI.SMEADyn
		}
		if action == novelAIActionImg2Img {
			strength = 0.7
			if parsed.NovelAI.Strength != nil {
				strength = *parsed.NovelAI.Strength
			}
		}
		if action == novelAIActionInfill && parsed.NovelAI.InpaintStrength != nil {
			strength = *parsed.NovelAI.InpaintStrength
		}
	}
	if action != novelAIActionGenerate {
		smea = false
		smeaDyn = false
	}
	referenceCount := 0
	if parsed.NovelAI != nil {
		referenceCount = len(parsed.NovelAI.References)
	}
	return calculateNovelAIAnlas(novelAIAnlasUsage{
		Width: width, Height: height, Steps: steps, Samples: parsed.N, SMEA: smea, SMEADyn: smeaDyn,
		Strength: strength, HasStrength: action != novelAIActionGenerate, ReferenceCount: referenceCount,
	}, opusSubscription), nil
}
