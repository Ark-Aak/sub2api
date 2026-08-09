package service

import (
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const (
	MaxAPIKeyModelMappingRules = 100
	MaxAPIKeyModelNameRunes    = 100
)

var ErrInvalidAPIKeyModelMapping = infraerrors.BadRequest(
	"INVALID_API_KEY_MODEL_MAPPING",
	"invalid API key model mapping",
)

// NormalizeAPIKeyModelMapping validates aliases and returns an independent,
// trimmed copy. Source patterns may contain one trailing wildcard; targets may not.
func NormalizeAPIKeyModelMapping(mapping map[string]string) (map[string]string, error) {
	if len(mapping) > MaxAPIKeyModelMappingRules {
		return nil, fmt.Errorf("%w: at most %d rules are allowed", ErrInvalidAPIKeyModelMapping, MaxAPIKeyModelMappingRules)
	}
	normalized := make(map[string]string, len(mapping))
	for rawSource, rawTarget := range mapping {
		source := strings.TrimSpace(rawSource)
		target := strings.TrimSpace(rawTarget)
		if source == "" || target == "" {
			return nil, fmt.Errorf("%w: source and target are required", ErrInvalidAPIKeyModelMapping)
		}
		if utf8.RuneCountInString(source) > MaxAPIKeyModelNameRunes || utf8.RuneCountInString(target) > MaxAPIKeyModelNameRunes {
			return nil, fmt.Errorf("%w: model names must not exceed %d characters", ErrInvalidAPIKeyModelMapping, MaxAPIKeyModelNameRunes)
		}
		if strings.Count(source, "*") > 1 || (strings.Contains(source, "*") && !strings.HasSuffix(source, "*")) {
			return nil, fmt.Errorf("%w: source wildcard is only allowed once at the end", ErrInvalidAPIKeyModelMapping)
		}
		if strings.Contains(target, "*") {
			return nil, fmt.Errorf("%w: target wildcard is not allowed", ErrInvalidAPIKeyModelMapping)
		}
		if source == target {
			return nil, fmt.Errorf("%w: source and target must differ", ErrInvalidAPIKeyModelMapping)
		}
		if _, exists := normalized[source]; exists {
			return nil, fmt.Errorf("%w: duplicate source after trimming", ErrInvalidAPIKeyModelMapping)
		}
		normalized[source] = target
	}
	return normalized, nil
}

// ResolveModelMapping performs exactly one mapping hop. Exact aliases win;
// wildcard aliases use the longest matching prefix.
func ResolveModelMapping(mapping map[string]string, requestedModel string) (string, bool) {
	requestedModel = strings.TrimSpace(requestedModel)
	if requestedModel == "" || len(mapping) == 0 {
		return requestedModel, false
	}
	if target, ok := mapping[requestedModel]; ok {
		return target, true
	}
	bestPrefix := ""
	bestTarget := ""
	for source, target := range mapping {
		if !strings.HasSuffix(source, "*") {
			continue
		}
		prefix := strings.TrimSuffix(source, "*")
		if strings.HasPrefix(requestedModel, prefix) && len(prefix) > len(bestPrefix) {
			bestPrefix = prefix
			bestTarget = target
		}
	}
	if bestTarget == "" {
		return requestedModel, false
	}
	return bestTarget, true
}

func (k *APIKey) ResolveModelMapping(requestedModel string) (string, bool) {
	if k == nil {
		return strings.TrimSpace(requestedModel), false
	}
	return ResolveModelMapping(k.ModelMapping, requestedModel)
}

func CloneModelMapping(mapping map[string]string) map[string]string {
	cloned := make(map[string]string, len(mapping))
	for source, target := range mapping {
		cloned[source] = target
	}
	return cloned
}

// AppendAPIKeyModelAliases exposes exact aliases whose target is available.
func AppendAPIKeyModelAliases(models []string, mapping map[string]string) []string {
	available := make(map[string]struct{}, len(models))
	seen := make(map[string]struct{}, len(models)+len(mapping))
	result := make([]string, 0, len(models)+len(mapping))
	for _, model := range models {
		model = strings.TrimSpace(model)
		if model == "" {
			continue
		}
		available[model] = struct{}{}
		if _, ok := seen[model]; ok {
			continue
		}
		seen[model] = struct{}{}
		result = append(result, model)
	}
	aliases := make([]string, 0, len(mapping))
	for source, target := range mapping {
		if strings.Contains(source, "*") {
			continue
		}
		if _, ok := available[target]; !ok {
			continue
		}
		if _, ok := seen[source]; ok {
			continue
		}
		aliases = append(aliases, source)
	}
	sort.Strings(aliases)
	return append(result, aliases...)
}

// RewriteAPIKeyAdditionalModels rewrites Responses tool-level model fields.
func RewriteAPIKeyAdditionalModels(body []byte, mapping map[string]string) ([]byte, error) {
	if len(body) == 0 || len(mapping) == 0 || !gjson.ValidBytes(body) {
		return body, nil
	}
	rewritten := body
	for index, tool := range gjson.GetBytes(body, "tools").Array() {
		model := strings.TrimSpace(tool.Get("model").String())
		mappedModel, matched := ResolveModelMapping(mapping, model)
		if !matched {
			continue
		}
		var err error
		rewritten, err = sjson.SetBytes(rewritten, fmt.Sprintf("tools.%d.model", index), mappedModel)
		if err != nil {
			return body, err
		}
	}
	return rewritten, nil
}
