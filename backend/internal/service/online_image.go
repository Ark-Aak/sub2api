package service

import (
	"context"
	"sort"
	"strings"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	openaiapi "github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/pkg/xai"
)

var ErrOnlineImageModelNotAllowed = infraerrors.Forbidden(
	"ONLINE_IMAGE_MODEL_NOT_ALLOWED",
	"the selected image model is not available to this user",
)

type OnlineImageModel struct {
	Model     string
	Platform  string
	GroupID   int64
	GroupName string
}

type OnlineImageService struct {
	apiKeyService  *APIKeyService
	gatewayService *GatewayService
	channelService *ChannelService
}

func NewOnlineImageService(apiKeyService *APIKeyService, gatewayService *GatewayService, channelService *ChannelService) *OnlineImageService {
	return &OnlineImageService{
		apiKeyService:  apiKeyService,
		gatewayService: gatewayService,
		channelService: channelService,
	}
}

func (s *OnlineImageService) ListModels(ctx context.Context, userID int64) ([]OnlineImageModel, error) {
	ctx = WithChannelModelEndpoint(ctx, ChannelModelEndpointOpenAIImagesGenerations)
	groups, err := s.apiKeyService.GetAvailableGroups(ctx, userID)
	if err != nil {
		return nil, err
	}

	out := make([]OnlineImageModel, 0)
	for i := range groups {
		group := &groups[i]
		if !group.IsActive() || !group.AllowImageGeneration || !onlineImagePlatformSupported(group.Platform) {
			continue
		}
		groupID := group.ID
		if _, ok := s.gatewayService.GetSchedulablePlatforms(ctx, &groupID)[group.Platform]; !ok {
			continue
		}

		availablePatterns := s.gatewayService.GetAvailableModels(ctx, &groupID, group.Platform)
		fallback := onlineImageDefaultModels(group.Platform)
		candidates := expandOnlineImageModelPatterns(availablePatterns, fallback)
		if len(availablePatterns) == 0 {
			candidates = fallback
		}
		if group.CustomModelsListEnabled() {
			candidates = filterOnlineImageCustomModels(availablePatterns, fallback, group.ModelsListConfig.Models)
		}

		seen := make(map[string]struct{}, len(candidates))
		for _, model := range candidates {
			model = strings.TrimSpace(model)
			if model == "" || !onlineImageModelMatchesPlatform(model, group.Platform) {
				continue
			}
			if s.channelService != nil && s.channelService.CheckModelEndpointAccess(ctx, group.ID, model) != ChannelModelAccessAllowed {
				continue
			}
			key := strings.ToLower(model)
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			out = append(out, OnlineImageModel{
				Model: model, Platform: group.Platform, GroupID: group.ID, GroupName: group.Name,
			})
		}
	}

	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Platform != out[j].Platform {
			return out[i].Platform < out[j].Platform
		}
		if out[i].GroupName != out[j].GroupName {
			return out[i].GroupName < out[j].GroupName
		}
		return out[i].Model < out[j].Model
	})
	return out, nil
}

func (s *OnlineImageService) AuthorizeGeneration(ctx context.Context, userID, groupID int64, model string) (*OnlineImageModel, *APIKey, error) {
	models, err := s.ListModels(ctx, userID)
	if err != nil {
		return nil, nil, err
	}
	model = strings.TrimSpace(model)
	for i := range models {
		if models[i].GroupID != groupID || models[i].Model != model {
			continue
		}
		key, err := s.apiKeyService.GetOrCreateOnlineImageAPIKey(ctx, userID, groupID)
		if err != nil {
			return nil, nil, err
		}
		return &models[i], key, nil
	}
	return nil, nil, ErrOnlineImageModelNotAllowed
}

func onlineImagePlatformSupported(platform string) bool {
	switch platform {
	case PlatformOpenAI, PlatformGrok, PlatformNovelAI:
		return true
	default:
		return false
	}
}

func onlineImageModelMatchesPlatform(model, platform string) bool {
	switch platform {
	case PlatformOpenAI:
		return IsGPTImageGenerationModel(model)
	case PlatformGrok:
		return isGrokImageGenerationModel(model)
	case PlatformNovelAI:
		return IsNovelAIImageModel(model)
	default:
		return false
	}
}

func onlineImageDefaultModels(platform string) []string {
	switch platform {
	case PlatformOpenAI:
		return openaiapi.DefaultModelIDs()
	case PlatformGrok:
		return xai.DefaultModelIDs()
	case PlatformNovelAI:
		return NovelAIModelIDs()
	default:
		return nil
	}
}

func expandOnlineImageModelPatterns(patterns, defaults []string) []string {
	out := make([]string, 0, len(patterns)+len(defaults))
	for _, pattern := range patterns {
		pattern = strings.TrimSpace(pattern)
		if pattern == "" || strings.HasSuffix(pattern, "*") {
			continue
		}
		out = append(out, pattern)
	}
	for _, model := range defaults {
		if modelAllowedByPatterns(patterns, model) {
			out = append(out, model)
		}
	}
	return out
}

func filterOnlineImageCustomModels(availablePatterns, fallback, selected []string) []string {
	patterns := availablePatterns
	if len(patterns) == 0 {
		patterns = fallback
	}
	candidates := expandOnlineImageModelPatterns(patterns, fallback)
	if len(availablePatterns) == 0 {
		candidates = append([]string(nil), fallback...)
	}
	out := make([]string, 0, len(candidates))
	for _, model := range candidates {
		model = strings.TrimSpace(model)
		if model != "" && modelAllowedByPatterns(selected, model) {
			out = append(out, model)
		}
	}
	return out
}

func modelAllowedByPatterns(patterns []string, model string) bool {
	for _, pattern := range patterns {
		pattern = strings.TrimSpace(pattern)
		if pattern == model {
			return true
		}
		if strings.HasSuffix(pattern, "*") && strings.HasPrefix(model, strings.TrimSuffix(pattern, "*")) {
			return true
		}
	}
	return false
}
