package scheduler

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/ignat/telegram-schedule/internal/store"
)

type sentCall struct {
	reminderID int64
	kind       string
	taskID     int64
	eventID    int64
	fireAt     time.Time
}

type fakeSender struct {
	mu        sync.Mutex
	calls     []sentCall
	failures  int // number of upcoming calls that should fail
	failError error
}

func (f *fakeSender) SendReminder(_ context.Context, rem *store.Reminder, task *store.Task, event *store.Event) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failures > 0 {
		f.failures--
		if f.failError != nil {
			return f.failError
		}
		return errors.New("telegram unavailable")
	}
	c := sentCall{reminderID: rem.ID, kind: rem.Kind, fireAt: rem.FireAt}
	if task != nil {
		c.taskID = task.ID
	}
	if event != nil {
		c.eventID = event.ID
	}
	f.calls = append(f.calls, c)
	return nil
}

func (f *fakeSender) Calls() []sentCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]sentCall, len(f.calls))
	copy(out, f.calls)
	return out
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func testLoc(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Moscow")
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func mskAt(t *testing.T, y int, mo time.Month, d, h, mi int) time.Time {
	t.Helper()
	return time.Date(y, mo, d, h, mi, 0, 0, testLoc(t)).UTC()
}

func newTestStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "schedule.db"), testLoc(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func TestTickSendsDueReminderOnce(t *testing.T) {
	st := newTestStore(t)
	now := mskAt(t, 2026, 12, 14, 10, 0)
	nowPtr := &now
	clock := func() time.Time { return *nowPtr }
	sender := &fakeSender{}
	sched := New(st, sender, clock, discardLogger())

	due := mskAt(t, 2026, 12, 14, 11, 0)
	task, err := st.CreateTask(store.TaskInput{Title: "Позвонить", DueAt: &due, RemindAt: &due}, now)
	if err != nil {
		t.Fatal(err)
	}

	if err := sched.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(sender.Calls()) != 0 {
		t.Fatalf("sent too early: %+v", sender.Calls())
	}

	*nowPtr = due
	if err := sched.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	calls := sender.Calls()
	if len(calls) != 1 || calls[0].taskID != task.ID || calls[0].kind != store.KindTask {
		t.Fatalf("calls = %+v", calls)
	}
	// Same time again: no duplicate delivery.
	if err := sched.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(sender.Calls()) != 1 {
		t.Fatalf("duplicate send: %+v", sender.Calls())
	}
	rem, _ := st.GetReminder(1)
	if rem.Status != store.ReminderSent || rem.SentAt == nil || !rem.SentAt.Equal(due) {
		t.Fatalf("reminder = %+v", rem)
	}
}

func TestTickRetriesWithBackoffThenSucceeds(t *testing.T) {
	st := newTestStore(t)
	fire := mskAt(t, 2026, 12, 14, 10, 0)
	rem, err := st.CreateReminder("выключить утюг", fire, fire.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	sender := &fakeSender{failures: 2}
	now := fire
	clock := func() time.Time { return now }
	sched := New(st, sender, clock, discardLogger())

	// Attempt 1 fails -> next attempt in 30s.
	if err := sched.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(sender.Calls()) != 0 {
		t.Fatalf("unexpected calls: %+v", sender.Calls())
	}
	got, _ := st.GetReminder(rem.ID)
	if got.Status != store.ReminderPending || got.Attempts != 1 || got.NextAttemptAt == nil || !got.NextAttemptAt.Equal(fire.Add(30*time.Second)) {
		t.Fatalf("after first failure: %+v", got)
	}
	// 29 seconds later: still not retried.
	now = fire.Add(29 * time.Second)
	if err := sched.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(sender.Calls()) != 0 {
		t.Fatalf("retried too early")
	}
	// At +30s attempt 2 fails -> next in 60s (at +90s).
	now = fire.Add(30 * time.Second)
	if err := sched.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, _ = st.GetReminder(rem.ID)
	if got.Attempts != 2 || got.NextAttemptAt == nil || !got.NextAttemptAt.Equal(fire.Add(90*time.Second)) {
		t.Fatalf("after second failure: %+v", got)
	}
	// At +90s attempt 3 succeeds.
	now = fire.Add(90 * time.Second)
	if err := sched.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	calls := sender.Calls()
	if len(calls) != 1 || calls[0].reminderID != rem.ID {
		t.Fatalf("calls = %+v", calls)
	}
	got, _ = st.GetReminder(rem.ID)
	if got.Status != store.ReminderSent || got.Attempts != 3 {
		t.Fatalf("final reminder = %+v", got)
	}
}

func TestTickFailsPermanentlyAfterMaxAttempts(t *testing.T) {
	st := newTestStore(t)
	fire := mskAt(t, 2026, 12, 14, 10, 0)
	rem, _ := st.CreateReminder("x", fire, fire)
	sender := &fakeSender{failures: 100}
	now := fire
	sched := New(st, sender, func() time.Time { return now }, discardLogger())

	// Drive five failing attempts: delays 30s, 60s, 120s, 240s, then failed.
	delays := []time.Duration{30 * time.Second, 60 * time.Second, 120 * time.Second, 240 * time.Second}
	for i, d := range delays {
		if err := sched.Tick(context.Background()); err != nil {
			t.Fatalf("tick %d: %v", i, err)
		}
		got, _ := st.GetReminder(rem.ID)
		if got.Attempts != i+1 || got.Status != store.ReminderPending {
			t.Fatalf("attempt %d: %+v", i+1, got)
		}
		now = now.Add(d)
	}
	if err := sched.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, _ := st.GetReminder(rem.ID)
	if got.Status != store.ReminderFailed || got.Attempts != store.MaxReminderAttempts {
		t.Fatalf("after max attempts: %+v", got)
	}
	if len(sender.Calls()) != 0 || len(sender.Calls()) != 0 {
		t.Fatal("unexpected successful calls")
	}
}

func TestCatchUpAfterRestart(t *testing.T) {
	st := newTestStore(t)
	// The reminder became due an hour ago while no scheduler was running.
	fire := mskAt(t, 2026, 12, 14, 10, 0)
	if _, err := st.CreateReminder("пропущенное", fire, fire.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	sender := &fakeSender{}
	restartedAt := fire.Add(time.Hour)
	sched := New(st, sender, func() time.Time { return restartedAt }, discardLogger())
	if err := sched.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(sender.Calls()) != 1 {
		t.Fatalf("overdue reminder not caught up: %+v", sender.Calls())
	}
}

func TestCompletedTaskReminderIsNotSent(t *testing.T) {
	st := newTestStore(t)
	now := mskAt(t, 2026, 12, 14, 10, 0)
	fire := mskAt(t, 2026, 12, 14, 11, 0)
	task, err := st.CreateTask(store.TaskInput{Title: "задача", DueAt: &fire, RemindAt: &fire}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CompleteTask(task.ID, now); err != nil {
		t.Fatal(err)
	}
	sender := &fakeSender{}
	sched := New(st, sender, func() time.Time { return fire }, discardLogger())
	if err := sched.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(sender.Calls()) != 0 {
		t.Fatalf("reminder sent for completed task: %+v", sender.Calls())
	}
	rem, _ := st.GetReminder(1)
	if rem.Status != store.ReminderCancelled {
		t.Fatalf("reminder status = %s", rem.Status)
	}
}

func TestSnoozeResendsReminder(t *testing.T) {
	st := newTestStore(t)
	fire := mskAt(t, 2026, 12, 14, 10, 0)
	rem, err := st.CreateReminder("позвонить", fire, fire.Add(-time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	sender := &fakeSender{}
	now := fire
	sched := New(st, sender, func() time.Time { return now }, discardLogger())

	if err := sched.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(sender.Calls()) != 1 {
		t.Fatalf("first send missing")
	}
	snoozeUntil := fire.Add(10 * time.Minute)
	if _, err := st.SnoozeReminder(rem.ID, snoozeUntil); err != nil {
		t.Fatal(err)
	}
	now = fire.Add(9 * time.Minute)
	if err := sched.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(sender.Calls()) != 1 {
		t.Fatalf("snoozed reminder sent early")
	}
	now = snoozeUntil
	if err := sched.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	calls := sender.Calls()
	if len(calls) != 2 || calls[1].reminderID != rem.ID || !calls[1].fireAt.Equal(snoozeUntil) {
		t.Fatalf("calls after snooze = %+v", calls)
	}
}

func TestRecurringEventReminderFlow(t *testing.T) {
	st := newTestStore(t)
	now := mskAt(t, 2026, 12, 14, 9, 0)
	start := mskAt(t, 2026, 12, 14, 10, 0)
	ev, err := st.CreateEvent(store.EventInput{Title: "Планёрка", StartAt: start, RemindBeforeMinutes: ptrInt(10), Repeat: "daily"}, now)
	if err != nil {
		t.Fatal(err)
	}
	sender := &fakeSender{}
	nowPtr := &now
	sched := New(st, sender, func() time.Time { return *nowPtr }, discardLogger())

	// At 09:50 the first occurrence reminder fires.
	*nowPtr = mskAt(t, 2026, 12, 14, 9, 50)
	if err := sched.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	calls := sender.Calls()
	if len(calls) != 1 || calls[0].eventID != ev.ID {
		t.Fatalf("first reminder calls = %+v", calls)
	}
	// At event start the next occurrence is generated.
	*nowPtr = start
	if err := sched.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	events, _ := st.ListEvents(start, mskAt(t, 2026, 12, 16, 0, 0))
	if len(events) != 2 {
		t.Fatalf("events = %+v", events)
	}
	nextID := events[1].ID
	if !events[1].StartAt.Equal(mskAt(t, 2026, 12, 15, 10, 0)) {
		t.Fatalf("next start = %v", events[1].StartAt)
	}
	// Next day at 09:50 the next occurrence reminder fires once.
	*nowPtr = mskAt(t, 2026, 12, 15, 9, 50)
	if err := sched.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	calls = sender.Calls()
	if len(calls) != 2 || calls[1].eventID != nextID {
		t.Fatalf("second reminder calls = %+v", calls)
	}
	// No extra occurrences or reminders on another tick.
	*nowPtr = mskAt(t, 2026, 12, 15, 9, 51)
	if err := sched.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(sender.Calls()) != 2 {
		t.Fatalf("duplicate reminder: %+v", sender.Calls())
	}
	events, _ = st.ListEvents(start, mskAt(t, 2026, 12, 17, 0, 0))
	if len(events) != 2 {
		t.Fatalf("duplicate occurrences: %+v", events)
	}
}

func ptrInt(v int) *int { return &v }
