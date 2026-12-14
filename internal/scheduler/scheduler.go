package scheduler

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/ignat/telegram-schedule/internal/store"
)

// Sender delivers a rendered reminder to the user.
type Sender interface {
	SendReminder(ctx context.Context, rem *store.Reminder, task *store.Task, event *store.Event) error
}

// Scheduler turns stored reminders into deliveries and materializes recurring events.
type Scheduler struct {
	store  *store.Store
	sender Sender
	now    func() time.Time
	logger *slog.Logger
}

func New(st *store.Store, sender Sender, now func() time.Time, logger *slog.Logger) *Scheduler {
	if now == nil {
		now = time.Now
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Scheduler{store: st, sender: sender, now: now, logger: logger}
}

// Tick performs one scheduler pass. Handled delivery failures are retried later
// and do not fail the tick.
func (s *Scheduler) Tick(ctx context.Context) error {
	now := s.now().UTC().Truncate(time.Second)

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
