package service

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestNormalizeAPIKeyModelMappingTrimsAndClones(t *testing.T) {
	original := map[string]string{
		" public-model ": " internal-model ",
		"family-*":       "family-target",
	}

	normalized, err := NormalizeAPIKeyModelMapping(original)
	require.NoError(t, err)
	require.Equal(t, map[string]string{
		"public-model": "internal-model",
		"family-*":     "family-target",
	}, normalized)

	original[" public-model "] = "changed"
	require.Equal(t, "internal-model", normalized["public-model"])
}

func TestNormalizeAPIKeyModelMappingRejectsInvalidRules(t *testing.T) {
	tests := []map[string]string{
		{"": "target"},
		{"source": ""},
		{"source*middle": "target"},
		{"source**": "target"},
		{"source": "target*"},
		{"same": "same"},
		{" source ": "target", "source": "other"},
	}
	for _, mapping := range tests {
		_, err := NormalizeAPIKeyModelMapping(mapping)
		require.ErrorIs(t, err, ErrInvalidAPIKeyModelMapping, "mapping=%v", mapping)
	}
}

func TestResolveModelMappingUsesExactThenLongestWildcardAndOneHop(t *testing.T) {
	mapping := map[string]string{
		"client-exact":   "family-special",
		"client-*":       "family-general",
		"client-long-*":  "family-long",
		"family-special": "must-not-chain",
	}

	resolved, matched := ResolveModelMapping(mapping, " client-exact ")
	require.True(t, matched)
	require.Equal(t, "family-special", resolved)

	resolved, matched = ResolveModelMapping(mapping, "client-long-v2")
	require.True(t, matched)
	require.Equal(t, "family-long", resolved)

	resolved, matched = ResolveModelMapping(mapping, "unmapped")
	require.False(t, matched)
	require.Equal(t, "unmapped", resolved)
}

func TestAppendAPIKeyModelAliasesOnlyExposesAvailableExactTargets(t *testing.T) {
	models := AppendAPIKeyModelAliases([]string{"gpt-internal", "gpt-internal"}, map[string]string{
		"z-alias": "gpt-internal",
		"a-alias": "gpt-internal",
		"hidden":  "missing-target",
		"wild-*":  "gpt-internal",
	})

	require.Equal(t, []string{"gpt-internal", "a-alias", "z-alias"}, models)
}

func TestRewriteAPIKeyAdditionalModelsUsesAliasRules(t *testing.T) {
	body := []byte(`{"model":"main","tools":[{"type":"computer","model":"tool-public"},{"type":"computer","model":"other"}]}`)
	rewritten, err := RewriteAPIKeyAdditionalModels(body, map[string]string{"tool-public": "tool-internal"})
	require.NoError(t, err)
	require.Equal(t, "tool-internal", gjson.GetBytes(rewritten, "tools.0.model").String())
	require.Equal(t, "other", gjson.GetBytes(rewritten, "tools.1.model").String())
	require.Equal(t, "main", gjson.GetBytes(rewritten, "model").String())
}
