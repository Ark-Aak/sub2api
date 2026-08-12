package handler

import (
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestRecordOpenAIAdmissionReacquireBoundedPerRequest(t *testing.T) {
	c := &gin.Context{}

	for attempt := 1; attempt < maxOpenAIAdmissionReacquireAttempts; attempt++ {
		count, allowed := recordOpenAIAdmissionReacquire(c)
		require.Equal(t, attempt, count)
		require.True(t, allowed)
	}

	count, allowed := recordOpenAIAdmissionReacquire(c)
	require.Equal(t, maxOpenAIAdmissionReacquireAttempts, count)
	require.False(t, allowed)
}

func TestRecordOpenAIAdmissionReacquireFailsClosedWithoutRequestContext(t *testing.T) {
	count, allowed := recordOpenAIAdmissionReacquire(nil)

	require.Equal(t, maxOpenAIAdmissionReacquireAttempts, count)
	require.False(t, allowed)
}
