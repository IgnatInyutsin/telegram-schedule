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

type digestCall struct {
	taskIDs []int64
}

type fakeSender struct {
	mu             sync.Mutex
	calls          []sentCall
	failures       int // number of upcoming calls that should fail
	failError      error
	digests        []digestCall
	digestFailures int
}

func (f *fakeSender) SendCriticalDigest(_ context.Context, tasks []*store.Task) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.digestFailures > 0 {
		f.digestFailures--
		return errors.New("telegram unavailable")
	}
	ids := make([]int64, 0, len(tasks))
	for _, t := range tasks {
		ids = append(ids, t.ID)
	}
	f.digests = append(f.digests, digestCall{taskIDs: ids})
	return nil
}

func (f *fakeSender) Digests() []digestCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]digestCall, len(f.digests))
	for i, d := range f.digests {
		out[i] = digestCall{taskIDs: append([]int64(nil), d.taskIDs...)}
	}
	return out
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
	// At event start the start reminder fires and the next occurrence is generated.
	*nowPtr = start
	if err := sched.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	calls = sender.Calls()
	if len(calls) != 2 || calls[1].eventID != ev.ID || !calls[1].fireAt.Equal(start) {
		t.Fatalf("start reminder calls = %+v", calls)
	}
	events, _ := st.ListEvents(start, mskAt(t, 2026, 12, 16, 0, 0))
	if len(events) != 2 {
		t.Fatalf("events = %+v", events)
	}
	nextID := events[1].ID
	if !events[1].StartAt.Equal(mskAt(t, 2026, 12, 15, 10, 0)) {
		t.Fatalf("next start = %v", events[1].StartAt)
	}
	// Next day at 09:50 the next occurrence's advance reminder fires once.
	*nowPtr = mskAt(t, 2026, 12, 15, 9, 50)
	if err := sched.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	calls = sender.Calls()
	if len(calls) != 3 || calls[2].eventID != nextID || !calls[2].fireAt.Equal(mskAt(t, 2026, 12, 15, 9, 50)) {
		t.Fatalf("second reminder calls = %+v", calls)
	}
	// No extra occurrences or reminders on another tick.
	*nowPtr = mskAt(t, 2026, 12, 15, 9, 51)
	if err := sched.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(sender.Calls()) != 3 {
		t.Fatalf("duplicate reminder: %+v", sender.Calls())
	}
	// Next day's start reminder fires at its start moment too.
	*nowPtr = mskAt(t, 2026, 12, 15, 10, 0)
	if err := sched.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	calls = sender.Calls()
	if len(calls) != 4 || calls[3].eventID != nextID || !calls[3].fireAt.Equal(mskAt(t, 2026, 12, 15, 10, 0)) {
		t.Fatalf("next start reminder calls = %+v", calls)
	}
	events, _ = st.ListEvents(start, mskAt(t, 2026, 12, 17, 0, 0))
	if len(events) != 3 {
		t.Fatalf("occurrences after second start = %+v", events)
	}
}

func TestEventNotifiesAtReminderAndStart(t *testing.T) {
	st := newTestStore(t)
	now := mskAt(t, 2026, 12, 14, 9, 0)
	start := mskAt(t, 2026, 12, 14, 10, 0)
	end := mskAt(t, 2026, 12, 14, 11, 0)
	ev, err := st.CreateEvent(store.EventInput{Title: "Врач", StartAt: start, EndAt: &end, RemindBeforeMinutes: ptrInt(15)}, now)
	if err != nil {
		t.Fatal(err)
	}
	// An event without a configured reminder stays silent.
	if _, err := st.CreateEvent(store.EventInput{Title: "Тишина", StartAt: start}, now); err != nil {
		t.Fatal(err)
	}
	sender := &fakeSender{}
	nowPtr := &now
	sched := New(st, sender, func() time.Time { return *nowPtr }, discardLogger())

	*nowPtr = mskAt(t, 2026, 12, 14, 9, 45)
	if err := sched.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	calls := sender.Calls()
	if len(calls) != 1 || calls[0].eventID != ev.ID || !calls[0].fireAt.Equal(mskAt(t, 2026, 12, 14, 9, 45)) {
		t.Fatalf("advance reminder calls = %+v", calls)
	}

	*nowPtr = start
	if err := sched.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	calls = sender.Calls()
	if len(calls) != 2 || calls[1].eventID != ev.ID || !calls[1].fireAt.Equal(start) {
		t.Fatalf("start reminder calls = %+v", calls)
	}
	// Same tick again: no duplicates.
	if err := sched.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(sender.Calls()) != 2 {
		t.Fatalf("duplicate event notifications: %+v", sender.Calls())
	}
	// Clearing the reminder rule cancels both scheduled notifications.
	ev2, err := st.CreateEvent(store.EventInput{Title: "Встреча", StartAt: mskAt(t, 2026, 12, 14, 12, 0), RemindBeforeMinutes: ptrInt(10)}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateEvent(ev2.ID, store.EventPatch{RemindBeforeMinutes: store.OptionalInt{Set: true, Value: nil}}, now); err != nil {
		t.Fatal(err)
	}
	*nowPtr = mskAt(t, 2026, 12, 14, 12, 0)
	if err := sched.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, c := range sender.Calls() {
		if c.eventID == ev2.ID {
			t.Fatalf("notification sent after clearing reminder: %+v", sender.Calls())
		}
	}
}

func ptrInt(v int) *int { return &v }

func TestCriticalDigestDailyAt21(t *testing.T) {
	st := newTestStore(t)
	now := mskAt(t, 2026, 12, 14, 10, 0)
	nowPtr := &now
	sender := &fakeSender{}
	sched := New(st, sender, func() time.Time { return *nowPtr }, discardLogger())

	overdueDue := mskAt(t, 2026, 12, 13, 18, 0)
	todayDue := mskAt(t, 2026, 12, 14, 18, 0)
	dateOnlyDue := mskAt(t, 2026, 12, 15, 0, 0)
	overdue, _ := st.CreateTask(store.TaskInput{Title: "Просроченная критичная", DueAt: &overdueDue, Priority: 2}, now)
	today, _ := st.CreateTask(store.TaskInput{Title: "Сегодня критичная", DueAt: &todayDue, Priority: 2}, now)
	dateOnly, _ := st.CreateTask(store.TaskInput{Title: "Дедлайн днём", DueAt: &dateOnlyDue, DueDateOnly: true, Priority: 2}, now)
	noDue, _ := st.CreateTask(store.TaskInput{Title: "Без срока критичная", Priority: 2}, now)
	if _, err := st.CreateTask(store.TaskInput{Title: "Важная", DueAt: &todayDue, Priority: 1}, now); err != nil {
		t.Fatal(err)
	}
	done, _ := st.CreateTask(store.TaskInput{Title: "Выполненная критичная", DueAt: &todayDue, Priority: 2}, now)
	if _, err := st.CompleteTask(done.ID, now); err != nil {
		t.Fatal(err)
	}

	*nowPtr = mskAt(t, 2026, 12, 14, 20, 59)
	if err := sched.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(sender.Digests()) != 0 {
		t.Fatalf("digest sent before 21:00: %+v", sender.Digests())
	}

	*nowPtr = mskAt(t, 2026, 12, 14, 21, 0)
	if err := sched.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	digests := sender.Digests()
	if len(digests) != 1 {
		t.Fatalf("digests at 21:00 = %+v", digests)
	}
	want := []int64{overdue.ID, today.ID, dateOnly.ID, noDue.ID}
	if len(digests[0].taskIDs) != len(want) {
		t.Fatalf("digest ids = %v, want %v", digests[0].taskIDs, want)
	}
	for i := range want {
		if digests[0].taskIDs[i] != want[i] {
			t.Fatalf("digest ids = %v, want %v", digests[0].taskIDs, want)
		}
	}

	// No duplicate later the same day.
	*nowPtr = mskAt(t, 2026, 12, 14, 21, 1)
	if err := sched.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(sender.Digests()) != 1 {
		t.Fatalf("duplicate digest: %+v", sender.Digests())
	}

	// Next day before 21:00 nothing; at 21:00 a new digest is sent.
	*nowPtr = mskAt(t, 2026, 12, 15, 8, 0)
	if err := sched.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(sender.Digests()) != 1 {
		t.Fatalf("early next-day digest: %+v", sender.Digests())
	}
	*nowPtr = mskAt(t, 2026, 12, 15, 21, 0)
	if err := sched.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(sender.Digests()) != 2 {
		t.Fatalf("next-day digest count = %d, want 2", len(sender.Digests()))
	}
}

func TestCriticalDigestRetryAndEmptyDay(t *testing.T) {
	st := newTestStore(t)
	now := mskAt(t, 2026, 12, 14, 20, 50)
	nowPtr := &now
	sender := &fakeSender{}
	sched := New(st, sender, func() time.Time { return *nowPtr }, discardLogger())

	due := mskAt(t, 2026, 12, 15, 18, 0)
	if _, err := st.CreateTask(store.TaskInput{Title: "Критичная", DueAt: &due, Priority: 2}, now); err != nil {
		t.Fatal(err)
	}
	sender.digestFailures = 1
	*nowPtr = mskAt(t, 2026, 12, 14, 21, 0)
	if err := sched.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(sender.Digests()) != 0 {
		t.Fatalf("failed digest unexpectedly recorded: %+v", sender.Digests())
	}
	if day, _ := st.GetMeta(metaCriticalDigestDate); day != "" {
		t.Fatalf("digest date marked after failure: %q", day)
	}
	// Retry is waiting for one minute.
	*nowPtr = mskAt(t, 2026, 12, 14, 21, 0).Add(30 * time.Second)
	if err := sched.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(sender.Digests()) != 0 {
		t.Fatalf("digest retried too early: %+v", sender.Digests())
	}
	*nowPtr = mskAt(t, 2026, 12, 14, 21, 1)
	if err := sched.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(sender.Digests()) != 1 {
		t.Fatalf("digest not sent after retry delay: %+v", sender.Digests())
	}
	if day, _ := st.GetMeta(metaCriticalDigestDate); day != "2026-12-14" {
		t.Fatalf("digest date = %q, want 2026-12-14", day)
	}
	// Another tick does not resend on the same day.
	*nowPtr = mskAt(t, 2026, 12, 14, 21, 2)
	if err := sched.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(sender.Digests()) != 1 {
		t.Fatalf("duplicate digest after success: %+v", sender.Digests())
	}

	// Empty day: no message, and a task created after the digest time does not
	// trigger an immediate late-night digest.
	st2 := newTestStore(t)
	now2 := mskAt(t, 2026, 12, 16, 21, 0)
	sender2 := &fakeSender{}
	sched2 := New(st2, sender2, func() time.Time { return now2 }, discardLogger())
	if err := sched2.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(sender2.Digests()) != 0 {
		t.Fatalf("empty digest sent: %+v", sender2.Digests())
	}
	now2 = mskAt(t, 2026, 12, 16, 21, 5)
	due2 := mskAt(t, 2026, 12, 17, 18, 0)
	if _, err := st2.CreateTask(store.TaskInput{Title: "Поздняя критичная", DueAt: &due2, Priority: 2}, now2); err != nil {
		t.Fatal(err)
	}
	now2 = mskAt(t, 2026, 12, 16, 21, 6)
	if err := sched2.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(sender2.Digests()) != 0 {
		t.Fatalf("late-night digest sent after empty day: %+v", sender2.Digests())
	}

	// Custom digest time.
	st3 := newTestStore(t)
	now3 := mskAt(t, 2026, 12, 17, 9, 0)
	sender3 := &fakeSender{}
	sched3 := New(st3, sender3, func() time.Time { return now3 }, discardLogger())
	sched3.SetCriticalDigestMinutes(9 * 60)
	due3 := mskAt(t, 2026, 12, 17, 18, 0)
	if _, err := st3.CreateTask(store.TaskInput{Title: "Утренняя критичная", DueAt: &due3, Priority: 2}, now3); err != nil {
		t.Fatal(err)
	}
	if err := sched3.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(sender3.Digests()) != 1 {
		t.Fatalf("custom-time digest count = %d, want 1", len(sender3.Digests()))
	}
}
