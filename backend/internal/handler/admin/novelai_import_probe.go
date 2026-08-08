package admin

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

const (
	novelAIImportProbeConcurrency = 3
	novelAIImportProbeTimeout     = 25 * time.Second
)

type novelAIImportProber interface {
	RefreshNovelAISubscription(ctx context.Context, accountID int64) (*service.NovelAISubscriptionSnapshot, error)
}

type novelAIImportProbeTask struct {
	prober    novelAIImportProber
	accountID int64
}

type novelAIImportProbeScheduler struct {
	mu          sync.Mutex
	queue       []novelAIImportProbeTask
	concurrency int
	workers     int
	timeout     time.Duration
}

var defaultNovelAIImportProbeScheduler = newNovelAIImportProbeScheduler(
	novelAIImportProbeConcurrency,
	novelAIImportProbeTimeout,
)

func newNovelAIImportProbeScheduler(concurrency int, timeout time.Duration) *novelAIImportProbeScheduler {
	if concurrency <= 0 {
		concurrency = 1
	}
	if timeout <= 0 {
		timeout = novelAIImportProbeTimeout
	}
	return &novelAIImportProbeScheduler{concurrency: concurrency, timeout: timeout}
}

func (s *novelAIImportProbeScheduler) schedule(prober novelAIImportProber, account *service.Account) {
	if s == nil || prober == nil || account == nil || account.ID <= 0 || !account.IsNovelAIAPIKey() {
		return
	}

	s.mu.Lock()
	s.queue = append(s.queue, novelAIImportProbeTask{prober: prober, accountID: account.ID})
	if s.workers < s.concurrency {
		s.workers++
		go s.worker()
	}
	s.mu.Unlock()
}

func (s *novelAIImportProbeScheduler) worker() {
	for {
		task, ok := s.nextTask()
		if !ok {
			return
		}
		s.run(task.prober, task.accountID)
	}
}

func (s *novelAIImportProbeScheduler) nextTask() (novelAIImportProbeTask, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.queue) == 0 {
		s.workers--
		return novelAIImportProbeTask{}, false
	}
	task := s.queue[0]
	s.queue[0] = novelAIImportProbeTask{}
	s.queue = s.queue[1:]
	if len(s.queue) == 0 {
		s.queue = nil
	}
	return task, true
}

func (s *novelAIImportProbeScheduler) run(prober novelAIImportProber, accountID int64) {
	defer func() {
		if recovered := recover(); recovered != nil {
			slog.Error(
				"novelai_import_subscription_probe_panic",
				"account_id", accountID,
				"recovery_type", panicType(recovered),
			)
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), s.timeout)
	defer cancel()
	snapshot, err := prober.RefreshNovelAISubscription(ctx, accountID)
	if err != nil {
		// Do not log the upstream error body: provider responses can contain
		// credential-adjacent diagnostics. The manual test endpoint remains the
		// place where an administrator can inspect the detailed failure.
		slog.Warn("novelai_import_subscription_probe_failed", "account_id", accountID)
		return
	}
	if snapshot == nil {
		slog.Warn("novelai_import_subscription_probe_failed", "account_id", accountID, "reason", "empty_snapshot")
		return
	}

	slog.Info(
		"novelai_import_subscription_probe_completed",
		"account_id", accountID,
		"tier", snapshot.Tier,
		"expires_at", snapshot.ExpiresAt,
	)
}

func (h *AccountHandler) scheduleNovelAIImportProbe(account *service.Account) {
	if h == nil {
		return
	}
	defaultNovelAIImportProbeScheduler.schedule(h.novelAIImportProber, account)
}
