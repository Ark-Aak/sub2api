package handler

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestOpenAIAdmissionHealthSampleAfterColdFilter(t *testing.T) {
	observedTTFT := 250 * time.Millisecond

	record, ttft := openAIAdmissionHealthSampleAfterColdFilter(true, &observedTTFT, false)
	require.True(t, record)
	require.Same(t, &observedTTFT, ttft)

	record, ttft = openAIAdmissionHealthSampleAfterColdFilter(true, &observedTTFT, true)
	require.False(t, record, "a consumed successful cold sample must not dilute the health window")
	require.Nil(t, ttft)

	record, ttft = openAIAdmissionHealthSampleAfterColdFilter(false, &observedTTFT, true)
	require.True(t, record, "a failed cold attempt must remain visible to health routing")
	require.Nil(t, ttft)
}
