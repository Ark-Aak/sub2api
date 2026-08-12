package service

import "context"

type openAIAdmissionUpstreamContextKey struct{}

// WithOpenAIAdmissionUpstreamContext marks a context whose client lifecycle
// has already been detached while admission lease cancellation remains live.
// Generic upstream helpers must not call context.WithoutCancel on it again.
func WithOpenAIAdmissionUpstreamContext(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, openAIAdmissionUpstreamContextKey{}, true)
}

func isOpenAIAdmissionUpstreamContext(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	marked, _ := ctx.Value(openAIAdmissionUpstreamContextKey{}).(bool)
	return marked
}
