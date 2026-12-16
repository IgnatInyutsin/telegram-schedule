package scheduler

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/ignat/telegram-schedule/internal/store"
)

const (
	metaCriticalDigestDate  = "critical_digest_date"
	metaCriticalDigestRetry = "critical_digest_retry_at"
	criticalDigestRetryWait = time.Minute
)

// Sender delivers rendered reminders and the critical tasks digest to the user.
type Sender interface {
	SendReminder(ctx context.Context, rem *store.Reminder, task *store.Task, event *store.Event) error
	SendCriticalDigest(ctx context.Context, tasks []*store.Task) error
}

// Scheduler turns stored reminders into deliveries and materializes recurring events.
type Scheduler struct {
	store         *store.Store
	sender        Sender
	now           func() time.Time
	logger        *slog.Logger
	digestMinutes int
}

func New(st *store.Store, sender Sender, now func() time.Time, logger *slog.Logger) *Scheduler {
	if now == nil {
		now = time.Now
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Scheduler{store: st, sender: sender, now: now, logger: logger, digestMinutes: 21 * 60}
}

// SetCriticalDigestMinutes sets the local time of day (minutes since midnight)
// when the daily critical tasks digest is sent.
func (s *Scheduler) SetCriticalDigestMinutes(minutes int) {
	if minutes >= 0 && minutes < 24*60 {
		s.digestMinutes = minutes
	}
}

// Tick performs one scheduler pass. Handled delivery failures are retried later
// and do not fail the tick.
func (s *Scheduler) Tick(ctx context.Context) error {
	now := s.now().UTC().Truncate(time.Second)

	if err := s.store.CancelOrphanReminders(); err != nil {
		return err
	}
	if err := s.store.EnsureEventStartReminders(now); err != nil {
		return err
	}
	if err := s.store.EnsureCriticalTaskReminders(now); err != nil {
		return err
	}
	if _, err := s.store.GenerateNextOccurrences(now); err != nil {
		return err
	}

	due, err := s.store.DueReminders(now)
	if err != nil {
		return err
	}
	for _, rem := range due {
		if err := ctx.Err(); err != nil {
			return err
		}
		var task *store.Task
		var event *store.Event
		switch rem.Kind {
		case store.KindTask:
			if rem.TaskID == nil {
				_ = s.store.CancelReminder(rem.ID)
				continue
			}
			t, err := s.store.GetTask(*rem.TaskID)
			if errors.Is(err, store.ErrNotFound) || (err == nil && t.Status != store.TaskOpen) {
				_ = s.store.CancelReminder(rem.ID)
				continue
			}
			if err != nil {
				return err
			}
			task = t
		case store.KindEvent:
			if rem.EventID == nil {
				_ = s.store.CancelReminder(rem.ID)
				continue
			}
			e, err := s.store.GetEvent(*rem.EventID)
			if errors.Is(err, store.ErrNotFound) || (err == nil && e.Status != store.EventScheduled) {
				_ = s.store.CancelReminder(rem.ID)
				continue
			}
			if err != nil {
				return err
			}
			event = e
		}

		if err := s.sender.SendReminder(ctx, rem, task, event); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			s.logger.Error("send reminder failed", "reminder_id", rem.ID, "error", err)
			if merr := s.store.MarkReminderFailed(rem.ID, now); merr != nil {
				return merr
			}
			continue
		}
		if err := s.store.MarkReminderSent(rem.ID, now); err != nil {
			return err
		}
		s.logger.Info("reminder sent", "reminder_id", rem.ID, "kind", rem.Kind)
	}
	if err := s.maybeSendCriticalDigest(ctx, now); err != nil {
		return err
	}
	return nil
}

func (s *Scheduler) maybeSendCriticalDigest(ctx context.Context, now time.Time) error {
	local := now.In(s.store.Location())
	if local.Hour()*60+local.Minute() < s.digestMinutes {
		return nil
	}
	day := local.Format("2006-01-02")
	sentDay, err := s.store.GetMeta(metaCriticalDigestDate)
	if err != nil {
		return err
	}
	if sentDay == day {
		return nil
	}
	retryRaw, err := s.store.GetMeta(metaCriticalDigestRetry)
	if err != nil {
		return err
	}
	if retryRaw != "" {
		if retryAt, err := time.Parse(time.RFC3339, retryRaw); err == nil && now.Before(retryAt) {
			return nil
		}
	}
	all, err := s.store.ListTasks(store.TaskOpen)
	if err != nil {
		return err
	}
	critical := make([]*store.Task, 0)
	for _, t := range all {
		if t.Priority == 2 {
			critical = append(critical, t)
		}
	}
	if len(critical) == 0 {
		if err := s.store.SetMeta(metaCriticalDigestDate, day); err != nil {
			return err
		}
		_ = s.store.SetMeta(metaCriticalDigestRetry, "")
		return nil
	}
	if err := s.sender.SendCriticalDigest(ctx, critical); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		s.logger.Error("send critical digest failed", "error", err)
		_ = s.store.SetMeta(metaCriticalDigestRetry, now.Add(criticalDigestRetryWait).UTC().Format(time.RFC3339))
		return nil
	}
	if err := s.store.SetMeta(metaCriticalDigestDate, day); err != nil {
		return err
	}
	_ = s.store.SetMeta(metaCriticalDigestRetry, "")
	s.logger.Info("critical digest sent", "tasks", len(critical))
	return nil
}

// Run calls Tick immediately and then on every interval until ctx is done.
func (s *Scheduler) Run(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 5 * time.Second
	}
	if err := s.Tick(ctx); err != nil && ctx.Err() == nil {
		s.logger.Error("scheduler tick failed", "error", err)
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := s.Tick(ctx); err != nil && ctx.Err() == nil {
				s.logger.Error("scheduler tick failed", "error", err)
			}
		}
	}
}
