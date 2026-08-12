package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

type onlineImageUserRepoStub struct {
	UserRepository
	user *User
}

func (s *onlineImageUserRepoStub) GetByID(context.Context, int64) (*User, error) {
	copy := *s.user
	return &copy, nil
}

type onlineImageGroupRepoStub struct {
	GroupRepository
	groups []Group
}

func (s *onlineImageGroupRepoStub) ListActive(context.Context) ([]Group, error) {
	return append([]Group(nil), s.groups...), nil
}

type onlineImageAccountRepoStub struct {
	AccountRepository
	byGroup map[int64][]Account
}

type onlineImageChannelRepoStub struct {
	ChannelRepository
	channels       []Channel
	groupPlatforms map[int64]string
}

type onlineImageAPIKeyRepoStub struct {
	APIKeyRepository
	key *APIKey
}

func (s *onlineImageAPIKeyRepoStub) GetByID(context.Context, int64) (*APIKey, error) {
	copy := *s.key
	return &copy, nil
}

func (s *onlineImageAccountRepoStub) ListSchedulableByGroupID(_ context.Context, groupID int64) ([]Account, error) {
	return append([]Account(nil), s.byGroup[groupID]...), nil
}

func (s *onlineImageChannelRepoStub) ListAll(context.Context) ([]Channel, error) {
	return append([]Channel(nil), s.channels...), nil
}

func (s *onlineImageChannelRepoStub) GetGroupPlatforms(context.Context, []int64) (map[int64]string, error) {
	platforms := make(map[int64]string, len(s.groupPlatforms))
	for groupID, platform := range s.groupPlatforms {
		platforms[groupID] = platform
	}
	return platforms, nil
}

func TestOnlineImageListModelsReturnsOnlyBindableEnabledImageModels(t *testing.T) {
	groups := []Group{
		{ID: 1, Name: "OpenAI", Platform: PlatformOpenAI, Status: StatusActive, SubscriptionType: SubscriptionTypeStandard, AllowImageGeneration: true},
		{ID: 2, Name: "Images disabled", Platform: PlatformOpenAI, Status: StatusActive, SubscriptionType: SubscriptionTypeStandard, AllowImageGeneration: false},
		{ID: 3, Name: "Exclusive", Platform: PlatformGrok, Status: StatusActive, SubscriptionType: SubscriptionTypeStandard, IsExclusive: true, AllowImageGeneration: true},
		{ID: 4, Name: "NovelAI", Platform: PlatformNovelAI, Status: StatusActive, SubscriptionType: SubscriptionTypeStandard, AllowImageGeneration: true},
	}
	accounts := map[int64][]Account{
		1: {{ID: 101, Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true}},
		2: {{ID: 102, Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true}},
		3: {{ID: 103, Platform: PlatformGrok, Status: StatusActive, Schedulable: true}},
		4: {{ID: 104, Platform: PlatformNovelAI, Status: StatusActive, Schedulable: true}},
	}
	apiKeys := &APIKeyService{
		userRepo:  &onlineImageUserRepoStub{user: &User{ID: 9, Status: StatusActive}},
		groupRepo: &onlineImageGroupRepoStub{groups: groups},
	}
	gateway := &GatewayService{accountRepo: &onlineImageAccountRepoStub{byGroup: accounts}}
	svc := NewOnlineImageService(apiKeys, gateway, nil)

	models, err := svc.ListModels(context.Background(), 9)
	require.NoError(t, err)
	require.NotEmpty(t, models)

	for _, model := range models {
		require.Contains(t, []int64{1, 4}, model.GroupID)
		require.True(t, onlineImageModelMatchesPlatform(model.Model, model.Platform))
	}
	require.True(t, containsOnlineImageModel(models, 1, "gpt-image-2"))
	require.True(t, containsOnlineImageModel(models, 4, "nai-diffusion-4-5-full"))
	require.False(t, containsOnlineImageGroup(models, 2))
	require.False(t, containsOnlineImageGroup(models, 3))
}

func TestOnlineImageListModelsAppliesGenerationEndpointRestriction(t *testing.T) {
	groups := []Group{{
		ID:                   1,
		Name:                 "OpenAI",
		Platform:             PlatformOpenAI,
		Status:               StatusActive,
		SubscriptionType:     SubscriptionTypeStandard,
		AllowImageGeneration: true,
	}}
	accounts := map[int64][]Account{
		1: {{ID: 101, Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true}},
	}
	apiKeys := &APIKeyService{
		userRepo:  &onlineImageUserRepoStub{user: &User{ID: 9, Status: StatusActive}},
		groupRepo: &onlineImageGroupRepoStub{groups: groups},
	}
	gateway := &GatewayService{accountRepo: &onlineImageAccountRepoStub{byGroup: accounts}}
	channelSvc := NewChannelService(&onlineImageChannelRepoStub{channels: []Channel{{
		ID:                 1,
		Status:             StatusActive,
		GroupIDs:           []int64{1},
		RestrictModels:     false,
		BillingModelSource: BillingModelSourceRequested,
		ModelPricing: []ChannelModelPricing{{
			Platform:         PlatformOpenAI,
			Models:           []string{"gpt-image-2"},
			AllowedEndpoints: []ChannelModelEndpoint{ChannelModelEndpointOpenAIImagesEdits},
		}},
	}}, groupPlatforms: map[int64]string{1: PlatformOpenAI}}, nil, nil, nil)
	svc := NewOnlineImageService(apiKeys, gateway, channelSvc)

	models, err := svc.ListModels(context.Background(), 9)
	require.NoError(t, err)
	require.False(t, containsOnlineImageModel(models, 1, "gpt-image-2"))
}

func TestOnlineImageModelPatternExpansionDoesNotExposeChatOrVideoModels(t *testing.T) {
	expanded := expandOnlineImageModelPatterns([]string{"gpt-*"}, onlineImageDefaultModels(PlatformOpenAI))
	openAIImages := make([]string, 0, len(expanded))
	for _, model := range expanded {
		if onlineImageModelMatchesPlatform(model, PlatformOpenAI) {
			openAIImages = append(openAIImages, model)
		}
	}
	require.Contains(t, openAIImages, "gpt-image-2")
	require.NotContains(t, openAIImages, "gpt-5.6")

	require.True(t, onlineImageModelMatchesPlatform("grok-imagine", PlatformGrok))
	require.False(t, onlineImageModelMatchesPlatform("grok-imagine-video", PlatformGrok))
	require.False(t, onlineImageModelMatchesPlatform("gpt-5.6", PlatformOpenAI))

	custom := filterOnlineImageCustomModels(
		[]string{"gpt-*"},
		onlineImageDefaultModels(PlatformOpenAI),
		[]string{"gpt-image-*"},
	)
	require.Contains(t, custom, "gpt-image-2")
	require.NotContains(t, custom, "gpt-image-*")
	require.NotContains(t, custom, "gpt-5.6")
}

func TestManagedOnlineImageIdentityIsHiddenFromPublicGetByID(t *testing.T) {
	svc := &APIKeyService{apiKeyRepo: &onlineImageAPIKeyRepoStub{key: &APIKey{
		ID: 12, UserID: 9, Name: "在线生图", Purpose: APIKeyPurposeOnlineImage,
	}}}

	key, err := svc.GetByID(context.Background(), 12)
	require.Nil(t, key)
	require.ErrorIs(t, err, ErrAPIKeyNotFound)
}

func TestUsageSourceDefaultsToAPIAndAcceptsOnlyServerOnlineValue(t *testing.T) {
	require.Equal(t, UsageSourceAPI, UsageSourceFromContext(context.Background()))
	require.Equal(t, UsageSourceOnlineImage, UsageSourceFromContext(WithUsageSource(context.Background(), UsageSourceOnlineImage)))
	require.Equal(t, UsageSourceAPI, UsageSourceFromContext(WithUsageSource(context.Background(), "在线生图")))
}

func containsOnlineImageModel(models []OnlineImageModel, groupID int64, name string) bool {
	for _, model := range models {
		if model.GroupID == groupID && model.Model == name {
			return true
		}
	}
	return false
}

func containsOnlineImageGroup(models []OnlineImageModel, groupID int64) bool {
	for _, model := range models {
		if model.GroupID == groupID {
			return true
		}
	}
	return false
}
