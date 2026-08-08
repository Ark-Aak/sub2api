//go:build unit

package admin

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

type novelAIImportProbeStub struct {
	mu           sync.Mutex
	calls        map[int64]int
	active       int
	maxActive    int
	deadlineSeen bool
	block        <-chan struct{}
	started      chan int64
	done         chan int64
}

func newNovelAIImportProbeStub(buffer int) *novelAIImportProbeStub {
	return &novelAIImportProbeStub{
		calls:   make(map[int64]int),
		started: make(chan int64, buffer),
		done:    make(chan int64, buffer),
	}
}

func (s *novelAIImportProbeStub) RefreshNovelAISubscription(ctx context.Context, accountID int64) (*service.NovelAISubscriptionSnapshot, error) {
	_, deadlineSeen := ctx.Deadline()
	s.mu.Lock()
	s.calls[accountID]++
	s.active++
	if s.active > s.maxActive {
		s.maxActive = s.active
	}
	s.deadlineSeen = s.deadlineSeen || deadlineSeen
	s.mu.Unlock()

	s.started <- accountID
	if s.block != nil {
		select {
		case <-s.block:
		case <-ctx.Done():
			s.mu.Lock()
			s.active--
			s.mu.Unlock()
			s.done <- accountID
			return nil, ctx.Err()
		}
	}

	s.mu.Lock()
	s.active--
	s.mu.Unlock()
	s.done <- accountID
	return &service.NovelAISubscriptionSnapshot{Tier: 3, ExpiresAt: time.Now().Add(time.Hour).Unix()}, nil
}

func newNovelAIImportedAccount(id int64) *service.Account {
	return &service.Account{
		ID:          id,
		Platform:    service.PlatformNovelAI,
		Type:        service.AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "token"},
	}
}

func awaitNovelAIProbeSignal(t *testing.T, signals <-chan int64) int64 {
	t.Helper()
	select {
	case id := <-signals:
		return id
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for NovelAI import probe")
		return 0
	}
}

func TestNovelAIImportProbeSchedulerRunsOnceWithDeadline(t *testing.T) {
	scheduler := newNovelAIImportProbeScheduler(1, time.Second)
	prober := newNovelAIImportProbeStub(1)

	scheduler.schedule(prober, newNovelAIImportedAccount(101))
	require.Equal(t, int64(101), awaitNovelAIProbeSignal(t, prober.done))

	prober.mu.Lock()
	defer prober.mu.Unlock()
	require.Equal(t, map[int64]int{101: 1}, prober.calls)
	require.True(t, prober.deadlineSeen)
}

func TestNovelAIImportProbeSchedulerBoundsBatchConcurrency(t *testing.T) {
	const taskCount = 12
	release := make(chan struct{})
	scheduler := newNovelAIImportProbeScheduler(2, time.Second)
	prober := newNovelAIImportProbeStub(taskCount)
	prober.block = release

	for id := int64(1); id <= taskCount; id++ {
		scheduler.schedule(prober, newNovelAIImportedAccount(id))
	}
	awaitNovelAIProbeSignal(t, prober.started)
	awaitNovelAIProbeSignal(t, prober.started)
	select {
	case id := <-prober.started:
		t.Fatalf("probe %d started before a concurrency slot was released", id)
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	for i := 0; i < taskCount; i++ {
		awaitNovelAIProbeSignal(t, prober.done)
	}

	prober.mu.Lock()
	defer prober.mu.Unlock()
	require.Len(t, prober.calls, taskCount)
	require.Equal(t, 2, prober.maxActive)
}

func TestNovelAIImportProbeSchedulerSkipsOtherAccounts(t *testing.T) {
	scheduler := newNovelAIImportProbeScheduler(1, time.Second)
	prober := newNovelAIImportProbeStub(1)

	scheduler.schedule(nil, newNovelAIImportedAccount(201))
	scheduler.schedule(prober, &service.Account{ID: 202, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey})
	scheduler.schedule(prober, &service.Account{ID: 203, Platform: service.PlatformNovelAI, Type: service.AccountTypeOAuth})

	select {
	case id := <-prober.started:
		t.Fatalf("unexpected probe for account %d", id)
	case <-time.After(50 * time.Millisecond):
	}
}
