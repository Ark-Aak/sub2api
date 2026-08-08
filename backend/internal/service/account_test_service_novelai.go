package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

const novelAISubscriptionPath = "/user/subscription"

type NovelAISubscriptionSnapshot struct {
	Tier                   int   `json:"tier"`
	ExpiresAt              int64 `json:"expiresAt"`
	FixedTrainingStepsLeft int64 `json:"fixedTrainingStepsLeft"`
	PurchasedTrainingSteps int64 `json:"purchasedTrainingSteps"`
}

func (s *AccountTestService) testNovelAIAccountConnection(c *gin.Context, account *Account) error {
	ctx := c.Request.Context()
	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache")
	c.Writer.Header().Set("Connection", "keep-alive")
	c.Writer.Header().Set("X-Accel-Buffering", "no")
	c.Writer.Flush()
	s.sendEvent(c, TestEvent{Type: "test_start", Model: novelAIDefaultModel})

	snapshot, err := s.refreshNovelAISubscription(ctx, account)
	if err != nil {
		return s.sendErrorAndEnd(c, err.Error())
	}
	summary, _ := json.Marshal(map[string]any{
		"tier":               snapshot.Tier,
		"expires_at":         snapshot.ExpiresAt,
		"subscription_anlas": snapshot.FixedTrainingStepsLeft,
		"purchased_anlas":    snapshot.PurchasedTrainingSteps,
		"total_anlas":        snapshot.FixedTrainingStepsLeft + snapshot.PurchasedTrainingSteps,
	})
	s.sendEvent(c, TestEvent{Type: "content", Text: string(summary)})
	s.sendEvent(c, TestEvent{Type: "test_complete", Success: true})
	return nil
}

// RefreshNovelAISubscription runs the same read-only subscription probe used by
// the admin account test. It is safe to call after account import because it
// never generates an image or consumes Anlas.
func (s *AccountTestService) RefreshNovelAISubscription(ctx context.Context, accountID int64) (*NovelAISubscriptionSnapshot, error) {
	if s == nil || s.accountRepo == nil {
		return nil, fmt.Errorf("NovelAI subscription probe is unavailable")
	}
	account, err := s.accountRepo.GetByID(ctx, accountID)
	if err != nil {
		return nil, fmt.Errorf("Failed to load NovelAI account: %w", err)
	}
	if account == nil {
		return nil, fmt.Errorf("NovelAI account was not found")
	}
	return s.refreshNovelAISubscription(ctx, account)
}

func (s *AccountTestService) refreshNovelAISubscription(ctx context.Context, account *Account) (*NovelAISubscriptionSnapshot, error) {
	if account == nil || !account.IsNovelAIAPIKey() {
		return nil, fmt.Errorf("NovelAI accounts must use the API key account type")
	}
	token := account.GetNovelAIToken()
	if token == "" {
		return nil, fmt.Errorf("NovelAI token is missing")
	}
	baseURL, err := s.validateUpstreamBaseURL(account.GetNovelAIBaseURL())
	if err != nil {
		return nil, fmt.Errorf("Invalid NovelAI base URL: %s", err.Error())
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(baseURL, "/")+novelAISubscriptionPath, nil)
	if err != nil {
		return nil, fmt.Errorf("Failed to create NovelAI subscription request")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "sub2api-novelai/1")
	proxyURL := ""
	if account.ProxyID != nil && account.Proxy != nil {
		proxyURL = account.Proxy.URL()
	}
	resp, err := s.doUpstreamModelsRequest(req, proxyURL, account)
	if err != nil {
		return nil, fmt.Errorf("NovelAI request failed: %s", err.Error())
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, novelAIMaxErrorBytes+1))
	if err != nil {
		return nil, fmt.Errorf("Failed to read NovelAI subscription response")
	}
	if len(body) > novelAIMaxErrorBytes {
		return nil, fmt.Errorf("NovelAI subscription response is too large")
	}
	if resp.StatusCode != http.StatusOK {
		message := sanitizeUpstreamErrorMessage(strings.TrimSpace(extractUpstreamErrorMessage(body)))
		if message == "" {
			message = http.StatusText(resp.StatusCode)
		}
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			_ = s.accountRepo.SetError(ctx, account.ID, "NovelAI authentication failed: "+message)
		}
		return nil, fmt.Errorf("NovelAI returned %d: %s", resp.StatusCode, message)
	}

	snapshot, err := decodeNovelAISubscriptionSnapshot(body)
	if err != nil {
		return nil, fmt.Errorf("Invalid NovelAI subscription response: %s", err.Error())
	}
	updates := map[string]any{
		"novelai_subscription_tier":       snapshot.Tier,
		"novelai_subscription_expires_at": snapshot.ExpiresAt,
		"novelai_fixed_anlas":             snapshot.FixedTrainingStepsLeft,
		"novelai_purchased_anlas":         snapshot.PurchasedTrainingSteps,
		"novelai_total_anlas":             snapshot.FixedTrainingStepsLeft + snapshot.PurchasedTrainingSteps,
		"novelai_subscription_checked_at": time.Now().UTC().Format(time.RFC3339),
	}
	if err := s.accountRepo.UpdateExtra(ctx, account.ID, updates); err != nil {
		return nil, fmt.Errorf("NovelAI subscription is valid, but its snapshot could not be saved")
	}
	_ = s.accountRepo.ClearError(ctx, account.ID)
	return &snapshot, nil
}

func decodeNovelAISubscriptionSnapshot(body []byte) (NovelAISubscriptionSnapshot, error) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var raw map[string]any
	if err := decoder.Decode(&raw); err != nil {
		return NovelAISubscriptionSnapshot{}, err
	}
	snapshot := NovelAISubscriptionSnapshot{
		Tier:      int(novelAIJSONInt64(raw["tier"])),
		ExpiresAt: novelAIJSONInt64(raw["expiresAt"]),
	}
	steps := raw["trainingStepsLeft"]
	if stepMap, ok := steps.(map[string]any); ok {
		snapshot.FixedTrainingStepsLeft = novelAIJSONInt64(stepMap["fixedTrainingStepsLeft"])
		snapshot.PurchasedTrainingSteps = novelAIJSONInt64(stepMap["purchasedTrainingSteps"])
	} else {
		snapshot.FixedTrainingStepsLeft = novelAIJSONInt64(raw["fixedTrainingStepsLeft"])
		snapshot.PurchasedTrainingSteps = novelAIJSONInt64(raw["purchasedTrainingSteps"])
		if snapshot.FixedTrainingStepsLeft == 0 && snapshot.PurchasedTrainingSteps == 0 {
			snapshot.FixedTrainingStepsLeft = novelAIJSONInt64(steps)
		}
	}
	return snapshot, nil
}

func novelAIJSONInt64(value any) int64 {
	switch typed := value.(type) {
	case json.Number:
		parsed, _ := typed.Int64()
		return parsed
	case float64:
		return int64(typed)
	case int64:
		return typed
	case int:
		return int64(typed)
	default:
		return 0
	}
}
