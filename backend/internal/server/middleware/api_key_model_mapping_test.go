package middleware

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func apiKeyModelMappingTestContext(t *testing.T, path, body string) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	return c, recorder
}

func readAPIKeyModelMappingTestBody(t *testing.T, request *http.Request) []byte {
	t.Helper()
	body, err := io.ReadAll(request.Body)
	require.NoError(t, err)
	return body
}

func TestApplyAPIKeyModelRedirectRewritesRequestAndRestoresResponse(t *testing.T) {
	c, recorder := apiKeyModelMappingTestContext(t, "/v1/responses", `{"model":"public-model","tools":[{"model":"tool-public"}]}`)
	apiKey := &service.APIKey{ModelMapping: map[string]string{
		"public-model": "internal-model",
		"tool-public":  "tool-internal",
	}}

	applyAPIKeyModelRedirect(c, apiKey)
	body := readAPIKeyModelMappingTestBody(t, c.Request)
	require.Equal(t, "internal-model", gjson.GetBytes(body, "model").String())
	require.Equal(t, "tool-internal", gjson.GetBytes(body, "tools.0.model").String())
	require.Equal(t, "public-model", c.Request.Context().Value(ctxkey.ClientModel))
	trace, ok := service.APIKeyModelRedirectTraceFromContext(c.Request.Context())
	require.True(t, ok)
	require.Equal(t, "public-model", trace.ClientModel)

	_, err := c.Writer.Write([]byte(`{"id":"response","model":"internal-model"}`))
	require.NoError(t, err)
	require.Equal(t, "public-model", gjson.GetBytes(recorder.Body.Bytes(), "model").String())
}

func TestAPIKeyModelResponseWriterRemovesContentLengthBeforeExplicitWriteHeader(t *testing.T) {
	c, recorder := apiKeyModelMappingTestContext(t, "/v1/responses", `{"model":"public-model"}`)
	applyAPIKeyModelRedirect(c, &service.APIKey{ModelMapping: map[string]string{"public-model": "internal-model"}})
	c.Header("Content-Length", "999")

	c.Writer.WriteHeader(http.StatusAccepted)
	_, err := c.Writer.Write([]byte(`{"model":"internal-model"}`))

	require.NoError(t, err)
	require.Equal(t, http.StatusAccepted, recorder.Code)
	require.Empty(t, recorder.Header().Get("Content-Length"))
	require.Equal(t, "public-model", gjson.GetBytes(recorder.Body.Bytes(), "model").String())
}

func TestAPIKeyModelResponseWriterRemovesContentLengthBeforeWriteHeaderNowAndFlush(t *testing.T) {
	tests := []struct {
		name   string
		commit func(gin.ResponseWriter)
	}{
		{name: "write header now", commit: func(writer gin.ResponseWriter) { writer.WriteHeaderNow() }},
		{name: "flush", commit: func(writer gin.ResponseWriter) { writer.Flush() }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, recorder := apiKeyModelMappingTestContext(t, "/v1/responses", `{"model":"public-model"}`)
			applyAPIKeyModelRedirect(c, &service.APIKey{ModelMapping: map[string]string{"public-model": "internal-model"}})
			c.Header("Content-Length", "999")

			tt.commit(c.Writer)

			require.Empty(t, recorder.Header().Get("Content-Length"))
		})
	}
}

func TestAPIKeyModelResponseWriterRestoresModelAcrossSSEWrites(t *testing.T) {
	c, recorder := apiKeyModelMappingTestContext(t, "/v1/responses", `{"model":"public-model"}`)
	writer := applyAPIKeyModelRedirect(c, &service.APIKey{ModelMapping: map[string]string{"public-model": "internal-model"}})
	require.NotNil(t, writer)
	c.Header("Content-Type", "text/event-stream")

	_, err := c.Writer.WriteString(`data: {"id":"response","mo`)
	require.NoError(t, err)
	c.Writer.Flush()
	_, err = c.Writer.WriteString(`del":"inter`)
	require.NoError(t, err)
	c.Writer.Flush()
	_, err = c.Writer.WriteString("nal-model" + `"}` + "\n\n")
	require.NoError(t, err)

	require.Contains(t, recorder.Body.String(), `"model":"public-model"`)
	require.NotContains(t, recorder.Body.String(), "internal-model")
}

func TestAPIKeyModelResponseWriterFinalizesSSETail(t *testing.T) {
	c, recorder := apiKeyModelMappingTestContext(t, "/v1/responses", `{"model":"public-model"}`)
	writer := applyAPIKeyModelRedirect(c, &service.APIKey{ModelMapping: map[string]string{"public-model": "internal-model"}})
	require.NotNil(t, writer)
	c.Header("Content-Type", "text/event-stream")

	_, err := c.Writer.WriteString(`data: {"model":"internal-model"}`)
	require.NoError(t, err)
	require.Empty(t, recorder.Body.String())

	writer.finalize()
	require.Equal(t, `data: {"model":"public-model"}`, recorder.Body.String())
}

func TestApplyAPIKeyModelRedirectRewritesAdditionalModelsWithoutMainAlias(t *testing.T) {
	c, _ := apiKeyModelMappingTestContext(t, "/v1/responses", `{"model":"unchanged","tools":[{"model":"tool-public"}]}`)
	apiKey := &service.APIKey{ModelMapping: map[string]string{"tool-public": "tool-internal"}}

	applyAPIKeyModelRedirect(c, apiKey)
	body := readAPIKeyModelMappingTestBody(t, c.Request)
	require.Equal(t, "unchanged", gjson.GetBytes(body, "model").String())
	require.Equal(t, "tool-internal", gjson.GetBytes(body, "tools.0.model").String())
	_, ok := service.APIKeyModelRedirectTraceFromContext(c.Request.Context())
	require.False(t, ok)
}

func TestApplyAPIKeyModelRedirectRewritesGeminiPathParams(t *testing.T) {
	c, _ := apiKeyModelMappingTestContext(t, "/v1beta/models/public-model:generateContent", `{}`)
	c.Params = gin.Params{{Key: "modelAction", Value: "/public-model:generateContent"}}
	apiKey := &service.APIKey{ModelMapping: map[string]string{"public-model": "internal-model"}}

	applyAPIKeyModelRedirect(c, apiKey)
	require.Equal(t, "/internal-model:generateContent", c.Param("modelAction"))
}
