package service

import (
	"context"
	"sort"
	"strings"
	"sync"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
)

type apiKeyModelRedirectContextKey struct{}

// APIKeyModelRedirectTrace tracks client-visible and internal model stages for one request.
type APIKeyModelRedirectTrace struct {
	ClientModel string
	SourceModel string
	TargetModel string

	mu             sync.RWMutex
	responseModels map[string]struct{}
}

func NewAPIKeyModelRedirectTrace(clientModel, sourceModel, targetModel string) *APIKeyModelRedirectTrace {
	trace := &APIKeyModelRedirectTrace{
		ClientModel:    strings.TrimSpace(clientModel),
		SourceModel:    strings.TrimSpace(sourceModel),
		TargetModel:    strings.TrimSpace(targetModel),
		responseModels: make(map[string]struct{}),
	}
	trace.addResponseModel(targetModel)
	return trace
}

func WithAPIKeyModelRedirectTrace(ctx context.Context, trace *APIKeyModelRedirectTrace) context.Context {
	if trace == nil {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, apiKeyModelRedirectContextKey{}, trace)
}

func APIKeyModelRedirectTraceFromContext(ctx context.Context) (*APIKeyModelRedirectTrace, bool) {
	if ctx == nil {
		return nil, false
	}
	trace, ok := ctx.Value(apiKeyModelRedirectContextKey{}).(*APIKeyModelRedirectTrace)
	return trace, ok && trace != nil
}

func PropagateAPIKeyModelRedirectTrace(dst, src context.Context) context.Context {
	trace, ok := APIKeyModelRedirectTraceFromContext(src)
	if !ok {
		return dst
	}
	if dst == nil {
		dst = context.Background()
	}
	dst = WithAPIKeyModelRedirectTrace(dst, trace)
	if trace.ClientModel != "" {
		dst = context.WithValue(dst, ctxkey.ClientModel, trace.ClientModel)
	}
	return dst
}

func RegisterAPIKeyModelRedirectStage(ctx context.Context, model string) {
	trace, ok := APIKeyModelRedirectTraceFromContext(ctx)
	if ok {
		trace.addResponseModel(model)
	}
}

func (t *APIKeyModelRedirectTrace) addResponseModel(model string) {
	if t == nil {
		return
	}
	model = strings.TrimSpace(model)
	if model == "" || model == t.SourceModel || model == t.ClientModel {
		return
	}
	t.mu.Lock()
	t.responseModels[model] = struct{}{}
	t.mu.Unlock()
}

func (t *APIKeyModelRedirectTrace) ResponseModels() []string {
	if t == nil {
		return nil
	}
	t.mu.RLock()
	models := make([]string, 0, len(t.responseModels))
	for model := range t.responseModels {
		models = append(models, model)
	}
	t.mu.RUnlock()
	sort.Strings(models)
	return models
}

func buildModelMappingChain(models ...string) string {
	stages := make([]string, 0, len(models))
	seen := make(map[string]struct{}, len(models))
	for _, model := range models {
		model = strings.TrimSpace(model)
		if model == "" {
			continue
		}
		if _, ok := seen[model]; ok {
			continue
		}
		seen[model] = struct{}{}
		stages = append(stages, model)
	}
	if len(stages) < 2 {
		return ""
	}
	return strings.Join(stages, "→")
}
