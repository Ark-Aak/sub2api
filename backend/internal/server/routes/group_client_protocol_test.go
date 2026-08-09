package routes

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func clientProtocolTestContext(t *testing.T, group *service.Group, ctx context.Context) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	if ctx == nil {
		ctx = context.Background()
	}
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/test", nil).WithContext(ctx)
	groupID := group.ID
	c.Set(string(servermiddleware.ContextKeyAPIKey), &service.APIKey{GroupID: &groupID, Group: group})
	return c, recorder
}

func TestEnforceGroupClientProtocolAllowsConfiguredProtocol(t *testing.T) {
	c, recorder := clientProtocolTestContext(t, &service.Group{
		ID:                     1,
		Platform:               service.PlatformOpenAI,
		AllowedClientProtocols: []service.GroupClientProtocol{service.GroupClientProtocolOpenAIResponses},
	}, nil)

	require.True(t, enforceGroupClientProtocol(c, service.GroupClientProtocolOpenAIResponses, groupClientProtocolErrorOpenAI))
	require.False(t, c.IsAborted())
	require.Equal(t, http.StatusOK, recorder.Code)
}

func TestEnforceGroupClientProtocolReturnsProviderShapedForbiddenErrors(t *testing.T) {
	tests := []struct {
		name       string
		format     groupClientProtocolErrorFormat
		protocol   service.GroupClientProtocol
		bodyMarker string
	}{
		{name: "anthropic", format: groupClientProtocolErrorAnthropic, protocol: service.GroupClientProtocolAnthropicMessages, bodyMarker: `"type":"permission_error"`},
		{name: "openai", format: groupClientProtocolErrorOpenAI, protocol: service.GroupClientProtocolOpenAIResponses, bodyMarker: `"code":"protocol_not_allowed"`},
		{name: "google", format: groupClientProtocolErrorGoogle, protocol: service.GroupClientProtocolGeminiGenerateContent, bodyMarker: `"status":"PERMISSION_DENIED"`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			c, recorder := clientProtocolTestContext(t, &service.Group{
				ID:                     2,
				Platform:               service.PlatformGemini,
				AllowedClientProtocols: []service.GroupClientProtocol{},
			}, nil)

			require.False(t, enforceGroupClientProtocol(c, test.protocol, test.format))
			require.True(t, c.IsAborted())
			require.Equal(t, http.StatusForbidden, recorder.Code)
			require.Contains(t, recorder.Body.String(), test.bodyMarker)
		})
	}
}

func TestEnforceGroupClientProtocolChecksResolvedCompositePlatform(t *testing.T) {
	ctx := service.WithResolvedTargetPlatform(context.Background(), service.PlatformOpenAI)
	c, recorder := clientProtocolTestContext(t, &service.Group{
		ID:                     3,
		Platform:               service.PlatformComposite,
		AllowedClientProtocols: []service.GroupClientProtocol{service.GroupClientProtocolGeminiGenerateContent},
	}, ctx)

	require.False(t, enforceGroupClientProtocol(c, service.GroupClientProtocolGeminiGenerateContent, groupClientProtocolErrorGoogle))
	require.Equal(t, http.StatusForbidden, recorder.Code)
}
