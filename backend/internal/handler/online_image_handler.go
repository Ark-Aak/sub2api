package handler

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	pkghttputil "github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

const onlineImageMaxRequestBodyBytes int64 = 48 << 20

type OnlineImageHandler struct {
	service *service.OnlineImageService
	apiKeys *service.APIKeyService
	async   *AsyncImageHandler
}

type onlineImageModelResponse struct {
	Model     string `json:"model"`
	Platform  string `json:"platform"`
	GroupID   int64  `json:"group_id"`
	GroupName string `json:"group_name"`
}

func NewOnlineImageHandler(service *service.OnlineImageService, apiKeys *service.APIKeyService, async *AsyncImageHandler) *OnlineImageHandler {
	return &OnlineImageHandler{service: service, apiKeys: apiKeys, async: async}
}

func (h *OnlineImageHandler) Models(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	models, err := h.service.ListModels(c.Request.Context(), subject.UserID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	out := make([]onlineImageModelResponse, 0, len(models))
	for i := range models {
		out = append(out, onlineImageModelResponse{
			Model: models[i].Model, Platform: models[i].Platform,
			GroupID: models[i].GroupID, GroupName: models[i].GroupName,
		})
	}
	response.Success(c, out)
}

// Generate validates and authorizes the request synchronously, then runs the
// existing image gateway in the background. This keeps the browser request
// below reverse-proxy timeouts without creating a second billing path.
func (h *OnlineImageHandler) Generate(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	prepared, ok := h.prepare(c, subject.UserID, true)
	if !ok {
		return
	}
	if h.async == nil || h.async.tasks == nil || h.async.execute == nil || !h.async.tasks.Pollable() {
		response.InternalError(c, "online image task storage is unavailable")
		return
	}

	taskCtx, recorder, cancel := newAsyncImageContext(c, prepared.body, h.async.tasks.ExecutionTimeout())
	task, err := h.async.tasks.Create(c.Request.Context(), service.ImageTaskOwner{UserID: subject.UserID, APIKeyID: prepared.apiKey.ID})
	if err != nil {
		cancel()
		response.ErrorFrom(c, err)
		return
	}
	pollURL := strings.TrimSuffix(c.Request.URL.Path, "/generations") + "/tasks/" + task.ID
	c.Header("Cache-Control", "no-store")
	c.Header("Location", pollURL)
	c.Header("Retry-After", "2")
	response.Accepted(c, gin.H{
		"task_id": task.ID, "status": task.Status, "created_at": task.CreatedAt,
		"expires_at": task.ExpiresAt, "poll_url": pollURL,
	})

	go h.async.run(task.ID, prepared.authorized.Platform, taskCtx, recorder, cancel)
}

func (h *OnlineImageHandler) Task(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	if h.async == nil || h.async.tasks == nil || !h.async.tasks.Pollable() {
		response.InternalError(c, "online image task storage is unavailable")
		return
	}
	task, err := h.async.tasks.GetForUser(c.Request.Context(), subject.UserID, c.Param("task_id"))
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	if task.Status == service.ImageTaskStatusProcessing {
		c.Header("Retry-After", "2")
	}
	response.Success(c, task)
}

func (h *OnlineImageHandler) Estimate(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	prepared, ok := h.prepare(c, subject.UserID, false)
	if !ok {
		return
	}
	estimate, err := h.async.openAI.gatewayService.EstimateOnlineImageCost(
		c.Request.Context(),
		subject.UserID,
		prepared.apiKey,
		prepared.parsed,
		h.async.openAI.gatewayService.GenerateExplicitSessionHash(c, prepared.body),
	)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, estimate)
}

type preparedOnlineImageRequest struct {
	authorized *service.OnlineImageModel
	apiKey     *service.APIKey
	parsed     *service.OpenAIImagesRequest
	body       []byte
}

func (h *OnlineImageHandler) prepare(c *gin.Context, userID int64, requireBalance bool) (*preparedOnlineImageRequest, bool) {
	if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(c.GetHeader("Content-Type"))), "application/json") {
		response.BadRequest(c, "online image generation accepts application/json only")
		return nil, false
	}
	if h == nil || h.service == nil || h.apiKeys == nil || h.async == nil || h.async.openAI == nil || h.async.openAI.gatewayService == nil {
		response.InternalError(c, "online image gateway is unavailable")
		return nil, false
	}
	c.Request = c.Request.WithContext(service.WithChannelModelEndpoint(
		c.Request.Context(),
		service.ChannelModelEndpointOpenAIImagesGenerations,
	))
	body, err := readOnlineImageRequestBody(c)
	if err != nil {
		if maxErr, ok := extractMaxBytesError(err); ok {
			response.Error(c, http.StatusRequestEntityTooLarge, buildBodyTooLargeMessage(maxErr.Limit))
			return nil, false
		}
		response.BadRequest(c, "failed to read request body")
		return nil, false
	}
	var payload map[string]json.RawMessage
	if len(body) == 0 || json.Unmarshal(body, &payload) != nil {
		response.BadRequest(c, "invalid JSON request body")
		return nil, false
	}
	var groupID int64
	if raw, exists := payload["group_id"]; !exists || json.Unmarshal(raw, &groupID) != nil || groupID <= 0 {
		response.BadRequest(c, "group_id is required")
		return nil, false
	}
	var model string
	if raw, exists := payload["model"]; !exists || json.Unmarshal(raw, &model) != nil || strings.TrimSpace(model) == "" {
		response.BadRequest(c, "model is required")
		return nil, false
	}
	sessionID, err := takeOnlineImageSessionID(payload)
	if err != nil {
		response.BadRequest(c, err.Error())
		return nil, false
	}
	if sessionID != "" {
		c.Request.Header.Set("X-Session-Affinity", sessionID)
	}

	authorized, apiKey, err := h.service.AuthorizeGeneration(c.Request.Context(), userID, groupID, model)
	if err != nil {
		response.ErrorFrom(c, err)
		return nil, false
	}
	if requireBalance {
		hasBalance, err := h.apiKeys.HasSpendableBalance(c.Request.Context(), apiKey.User)
		if err != nil {
			response.InternalError(c, "billing service temporarily unavailable")
			return nil, false
		}
		if !hasBalance {
			response.Forbidden(c, "Insufficient account balance")
			return nil, false
		}
	}

	delete(payload, "group_id")
	body, err = json.Marshal(payload)
	if err != nil {
		response.BadRequest(c, "invalid image generation request")
		return nil, false
	}
	parsed, err := h.async.openAI.gatewayService.ParseImagesRequestForPlatform(c, body, authorized.Platform)
	if err != nil {
		response.BadRequest(c, err.Error())
		return nil, false
	}
	if !middleware2.SetOnlineImageAPIKeyContext(c, apiKey) {
		response.InternalError(c, "failed to initialize online image identity")
		return nil, false
	}
	c.Request.Body = io.NopCloser(bytes.NewReader(body))
	c.Request.ContentLength = int64(len(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Request = c.Request.WithContext(service.WithUsageSource(c.Request.Context(), service.UsageSourceOnlineImage))
	return &preparedOnlineImageRequest{authorized: authorized, apiKey: apiKey, parsed: parsed, body: body}, true
}

func readOnlineImageRequestBody(c *gin.Context) ([]byte, error) {
	if c == nil || c.Request == nil {
		return nil, nil
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, onlineImageMaxRequestBodyBytes)
	body, err := pkghttputil.ReadRequestBodyWithPrealloc(c.Request)
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > onlineImageMaxRequestBodyBytes {
		return nil, &http.MaxBytesError{Limit: onlineImageMaxRequestBodyBytes}
	}
	return body, nil
}

func takeOnlineImageSessionID(payload map[string]json.RawMessage) (string, error) {
	raw, exists := payload["online_image_session_id"]
	if !exists {
		return "", nil
	}
	delete(payload, "online_image_session_id")
	var sessionID string
	if json.Unmarshal(raw, &sessionID) != nil {
		return "", errors.New("online_image_session_id is invalid")
	}
	sessionID = strings.TrimSpace(sessionID)
	if len(sessionID) > 128 {
		return "", errors.New("online_image_session_id is invalid")
	}
	return sessionID, nil
}
