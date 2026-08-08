package handler

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestTakeOnlineImageSessionIDRemovesInternalField(t *testing.T) {
	payload := map[string]json.RawMessage{
		"model":                   json.RawMessage(`"nai-diffusion-4-5-full"`),
		"online_image_session_id": json.RawMessage(`" online-image-test "`),
	}

	sessionID, err := takeOnlineImageSessionID(payload)
	require.NoError(t, err)
	require.Equal(t, "online-image-test", sessionID)
	require.NotContains(t, payload, "online_image_session_id")
	require.Contains(t, payload, "model")
}

func TestTakeOnlineImageSessionIDRejectsOversizedValue(t *testing.T) {
	raw, err := json.Marshal(strings.Repeat("x", 129))
	require.NoError(t, err)
	payload := map[string]json.RawMessage{
		"online_image_session_id": raw,
	}

	_, err = takeOnlineImageSessionID(payload)
	require.Error(t, err)
	require.NotContains(t, payload, "online_image_session_id")
}

func TestReadOnlineImageRequestBodyEnforcesFeatureLimit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/online-images/generations", strings.NewReader(strings.Repeat("x", int(onlineImageMaxRequestBodyBytes+1))))

	_, err := readOnlineImageRequestBody(c)
	var maxErr *http.MaxBytesError
	require.Error(t, err)
	require.True(t, errors.As(err, &maxErr))
	require.Equal(t, onlineImageMaxRequestBodyBytes, maxErr.Limit)
}
