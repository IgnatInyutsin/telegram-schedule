package store

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func testLoc(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Moscow")
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func newTestStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "schedule.db"), testLoc(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func msk(t *testing.T, y int, mo time.Month, d, h, mi int) time.Time {
	t.Helper()
	return time.Date(y, mo, d, h, mi, 0, 0, testLoc(t)).UTC()
}

func ptrTime(t time.Time) *time.Time { return &t }
func ptrInt(v int) *int              { return &v }

func TestOpenMigrationsIdempotentAndPersistence(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sub", "schedule.db")
	loc := testLoc(t)

	st, err := Open(path, loc)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetMeta("chat_id", "42"); err != nil {
		t.Fatal(err)
	}
	now := msk(t, 2026, 12, 14, 10, 0)
	if _, err := st.CreateTask(TaskInput{Title: "persist me"}, now); err != nil {
		t.Fatal(err)
	}
	st.Close()

	// Reopen runs migrations again; existing data must survive.
	st, err = Open(path, loc)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	v, err := st.GetMeta("chat_id")
	if err != nil || v != "42" {
		t.Fatalf("meta = %q, %v", v, err)
	}
	tasks, err := st.ListTodos()
	if err != nil || len(tasks) != 1 || tasks[0].Title != "persist me" {
		t.Fatalf("tasks = %+v, %v", tasks, err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := fi.Mode().Perm(); perm != 0o600 {
		t.Fatalf("db permissions = %o, want 600", perm)
	}
	missing, err := st.GetMeta("nope")
	if err != nil || missing != "" {
		t.Fatalf("missing meta = %q, %v", missing, err)
	}
}

func TestCreateTaskValidationAndDeadline(t *testing.T) {
	st := newTestStore(t)
	now := msk(t, 2026, 12, 14, 10, 0)

	for _, in := range []TaskInput{
		{Title: "   "},
		{Title: "x", Priority: 3},
		{Title: "x", Priority: -1},
		{Title: "x", Repeat: "hourly"},
		{Title: "x", Repeat: "daily"}, // no due
	} {
		if _, err := st.CreateTask(in, now); !errors.Is(err, ErrInvalid) {
			t.Fatalf("CreateTask(%+v) err = %v, want ErrInvalid", in, err)
		}
	}

	// Date-only deadline becomes end of the Moscow day.
	due := msk(t, 2026, 12, 15, 0, 0)
	remind := msk(t, 2026, 12, 15, 9, 0)
	task, err := st.CreateTask(TaskInput{
		Title: "  Сдать отчёт  ", Notes: " подробности ", DueAt: &due, DueDateOnly: true, RemindAt: &remind, Priority: 2,
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if task.Title != "Сдать отчёт" || task.Notes != "подробности" || task.Status != TaskOpen {
		t.Fatalf("unexpected task: %+v", task)
	}
	wantDue := time.Date(2026, 12, 15, 23, 59, 59, 0, testLoc(t)).UTC()
	if task.DueAt == nil || !task.DueAt.Equal(wantDue) || !task.DueDateOnly {
		t.Fatalf("due = %v dateOnly=%v, want %v", task.DueAt, task.DueDateOnly, wantDue)
	}

	rem, err := st.GetReminder(1)
	if err != nil {
		t.Fatal(err)
	}
	if rem.Kind != KindTask || rem.TaskID == nil || *rem.TaskID != task.ID || !rem.FireAt.Equal(remind) || rem.Status != ReminderPending {
		t.Fatalf("unexpected reminder: %+v", rem)
	}

	// Not due before the reminder time, due exactly at it.
	dueBefore, _ := st.DueReminders(remind.Add(-time.Second))
	if len(dueBefore) != 0 {
		t.Fatalf("due early: %+v", dueBefore)
	}
	dueNow, _ := st.DueReminders(remind)
	if len(dueNow) != 1 || dueNow[0].ID != rem.ID {
		t.Fatalf("not due at fire time: %+v", dueNow)
	}
}

func TestUpdateTaskReconcilesReminder(t *testing.T) {
	st := newTestStore(t)
	now := msk(t, 2026, 12, 14, 10, 0)
	due := msk(t, 2026, 12, 15, 18, 0)
	remind := msk(t, 2026, 12, 15, 17, 0)
	task, err := st.CreateTask(TaskInput{Title: "Позвонить", DueAt: &due, RemindAt: &remind}, now)
	if err != nil {
		t.Fatal(err)
	}
	rem, _ := st.GetReminder(1)

	// Move reminder time.
	newRemind := msk(t, 2026, 12, 15, 16, 30)
	title := "Позвонить маме"
	updated, err := st.UpdateTask(task.ID, TaskPatch{Title: &title, RemindAt: OptionalTime{Set: true, Value: &newRemind}}, now)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Title != "Позвонить маме" || !updated.RemindAt.Equal(newRemind) {
		t.Fatalf("updated = %+v", updated)
	}
	rem2, _ := st.GetReminder(rem.ID)
	if !rem2.FireAt.Equal(newRemind) || rem2.Status != ReminderPending {
		t.Fatalf("reminder not moved: %+v", rem2)
	}
	if got, _ := st.GetReminder(2); got != nil {
		t.Fatalf("duplicate reminder created: %+v", got)
	}

	// Change only the title: reminder stays pending.
	updated, err = st.UpdateTask(task.ID, TaskPatch{Title: ptrStr("Позвонить вечером")}, now)
	if err != nil || updated.Title != "Позвонить вечером" {
		t.Fatalf("retitle: %+v %v", updated, err)
	}
	rem3, _ := st.GetReminder(rem.ID)
	if rem3.Status != ReminderPending || !rem3.FireAt.Equal(newRemind) {
		t.Fatalf("reminder changed on title update: %+v", rem3)
	}

	// Cancel via status.
	cancelled := TaskCancelled
	if _, err := st.UpdateTask(task.ID, TaskPatch{Status: &cancelled}, now); err != nil {
		t.Fatal(err)
	}
	rem4, _ := st.GetReminder(rem.ID)
	if rem4.Status != ReminderCancelled {
		t.Fatalf("reminder not cancelled: %+v", rem4)
	}

	// Reopen and set a new reminder: a fresh pending row is created.
	open := TaskOpen
	reopened, err := st.UpdateTask(task.ID, TaskPatch{Status: &open, RemindAt: OptionalTime{Set: true, Value: &remind}}, now)
	if err != nil || reopened.Status != TaskOpen {
		t.Fatalf("reopen: %+v %v", reopened, err)
	}
	pending, _ := st.DueReminders(remind)
	if len(pending) != 1 || !pending[0].FireAt.Equal(remind) {
		t.Fatalf("new reminder missing: %+v", pending)
	}

	// Clear reminder explicitly.
	cleared, err := st.UpdateTask(task.ID, TaskPatch{RemindAt: OptionalTime{Set: true, Value: nil}}, now)
	if err != nil || cleared.RemindAt != nil {
		t.Fatalf("clear remind: %+v %v", cleared, err)
	}
	if pending, _ := st.DueReminders(remind.Add(24 * time.Hour)); len(pending) != 0 {
		t.Fatalf("cleared reminder still due: %+v", pending)
	}

	// Completing through UpdateTask is rejected; cancelling a done task is not required.
	done := TaskDone
	if _, err := st.UpdateTask(task.ID, TaskPatch{Status: &done}, now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("status done err = %v, want ErrInvalid", err)
	}
	// Repeat requires a deadline.
	undated, err := st.CreateTask(TaskInput{Title: "без срока"}, now)
	if err != nil {
		t.Fatal(err)
	}
	daily := "daily"
	if _, err := st.UpdateTask(undated.ID, TaskPatch{Repeat: &daily}, now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("repeat without due err = %v, want ErrInvalid", err)
	}
}

func ptrStr(s string) *string { return &s }

func TestCompleteTaskCancelsReminderAndIsIdempotent(t *testing.T) {
	st := newTestStore(t)
	now := msk(t, 2026, 12, 14, 10, 0)
	due := msk(t, 2026, 12, 14, 18, 0)
	task, err := st.CreateTask(TaskInput{Title: "Купить хлеб", DueAt: &due, RemindAt: &due}, now)
	if err != nil {
		t.Fatal(err)
	}
	done, err := st.CompleteTask(task.ID, now)
	if err != nil {
		t.Fatal(err)
	}
	if done.Status != TaskDone || done.CompletedAt == nil || !done.CompletedAt.Equal(now) {
		t.Fatalf("done = %+v", done)
	}
	rem, _ := st.GetReminder(1)
	if rem.Status != ReminderCancelled {
		t.Fatalf("reminder status = %s", rem.Status)
	}
	// Second completion is a no-op.
	done2, err := st.CompleteTask(task.ID, now.Add(time.Hour))
	if err != nil || !done2.CompletedAt.Equal(now) {
		t.Fatalf("second complete: %+v %v", done2, err)
	}
	if due, _ := st.DueReminders(due); len(due) != 0 {
		t.Fatalf("cancelled reminder fired: %+v", due)
	}
	if todos, _ := st.ListTodos(); len(todos) != 0 {
		t.Fatalf("done task still in todos: %+v", todos)
	}
	if _, err := st.GetReminder(999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing reminder err = %v", err)
	}
	if _, err := st.CompleteTask(999, now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing task err = %v", err)
	}
}

func TestRepeatingTaskSpawnsNextOnComplete(t *testing.T) {
	st := newTestStore(t)
	now := msk(t, 2026, 12, 14, 10, 0)
	due := msk(t, 2026, 12, 14, 18, 0)
	remind := msk(t, 2026, 12, 14, 17, 0)
	task, err := st.CreateTask(TaskInput{Title: "Зарядка", DueAt: &due, RemindAt: &remind, Repeat: "daily", Priority: 1}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CompleteTask(task.ID, now); err != nil {
		t.Fatal(err)
	}
	todos, err := st.ListTodos()
	if err != nil || len(todos) != 1 {
		t.Fatalf("todos = %+v, %v", todos, err)
	}
	next := todos[0]
	if next.ID == task.ID || next.Title != "Зарядка" || next.Repeat != "daily" || next.Priority != 1 {
		t.Fatalf("next = %+v", next)
	}
	if !next.DueAt.Equal(due.AddDate(0, 0, 1)) || !next.RemindAt.Equal(remind.AddDate(0, 0, 1)) {
		t.Fatalf("next times due=%v remind=%v", next.DueAt, next.RemindAt)
	}
	dueSoon, err := st.DueReminders(remind.AddDate(0, 0, 1))
	if err != nil || len(dueSoon) != 1 || dueSoon[0].TaskID == nil || *dueSoon[0].TaskID != next.ID {
		t.Fatalf("next reminder = %+v, %v", dueSoon, err)
	}
	old, _ := st.GetTask(task.ID)
	if old.Status != TaskDone {
		t.Fatalf("old status = %s", old.Status)
	}
}

func TestAddPeriodMonthlyClampsDay(t *testing.T) {
	loc := testLoc(t)
	jan31 := msk(t, 2027, 1, 31, 9, 30)
	got, err := AddPeriod(jan31, "monthly", loc)
	if err != nil {
		t.Fatal(err)
	}
	want := msk(t, 2027, 2, 28, 9, 30)
	if !got.Equal(want) {
		t.Fatalf("monthly = %v, want %v", got, want)
	}
	next, _ := AddPeriod(got, "monthly", loc)
	if !next.Equal(msk(t, 2027, 3, 28, 9, 30)) {
		t.Fatalf("next monthly = %v", next)
	}
	// A leap year keeps Feb 29.
	leap, _ := AddPeriod(msk(t, 2028, 1, 31, 9, 30), "monthly", loc)
	if !leap.Equal(msk(t, 2028, 2, 29, 9, 30)) {
		t.Fatalf("leap monthly = %v", leap)
	}
	if y, _ := AddPeriod(msk(t, 2028, 2, 29, 9, 30), "yearly", loc); !y.Equal(msk(t, 2029, 2, 28, 9, 30)) {
		t.Fatalf("yearly clamp = %v", y)
	}
	if _, err := AddPeriod(jan31, "hourly", loc); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown period err = %v", err)
	}
}

func TestDeleteTaskRemovesReminders(t *testing.T) {
	st := newTestStore(t)
	now := msk(t, 2026, 12, 14, 10, 0)
	due := now.Add(time.Hour)
	task, _ := st.CreateTask(TaskInput{Title: "Удалить", DueAt: &due, RemindAt: &due}, now)
	if err := st.DeleteTask(task.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetTask(task.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("task still exists: %v", err)
	}
	if _, err := st.GetReminder(1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("reminder still exists: %v", err)
	}
	if err := st.DeleteTask(task.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second delete err = %v", err)
	}
}

func TestEventLifecycleAndReminderReconciliation(t *testing.T) {
	st := newTestStore(t)
	now := msk(t, 2026, 12, 14, 10, 0)

	// All-day event start is normalized to local midnight.
	start := msk(t, 2026, 12, 20, 15, 0)
	ev, err := st.CreateEvent(EventInput{Title: "Отпуск", StartAt: start, EndAt: ptrTime(msk(t, 2026, 12, 22, 15, 0)), AllDay: true, RemindBeforeMinutes: ptrInt(30)}, now)
	if err != nil {
		t.Fatal(err)
	}
	wantStart := msk(t, 2026, 12, 20, 0, 0)
	wantEnd := msk(t, 2026, 12, 22, 0, 0)
	if !ev.StartAt.Equal(wantStart) || !ev.EndAt.Equal(wantEnd) || ev.SeriesID != ev.ID || !ev.AllDay {
		t.Fatalf("event = %+v", ev)
	}
	rem, _ := st.GetReminder(1)
	if rem.Kind != KindEvent || rem.EventID == nil || *rem.EventID != ev.ID || !rem.FireAt.Equal(wantStart.Add(-30*time.Minute)) {
		t.Fatalf("event reminder = %+v", rem)
	}

	// Validation.
	if _, err := st.CreateEvent(EventInput{Title: "x", StartAt: start, EndAt: ptrTime(start)}, now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("end<=start err = %v", err)
	}
	if _, err := st.CreateEvent(EventInput{Title: "x", StartAt: start, Repeat: "hourly"}, now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad repeat err = %v", err)
	}
	if _, err := st.CreateEvent(EventInput{Title: "x", StartAt: start, RemindBeforeMinutes: ptrInt(-1)}, now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad remind minutes err = %v", err)
	}

	// Moving the event shifts its pending reminder.
	newStart := msk(t, 2026, 12, 21, 10, 0)
	ev, err = st.UpdateEvent(ev.ID, EventPatch{StartAt: &newStart, AllDay: func() *bool { b := false; return &b }()}, now)
	if err != nil {
		t.Fatal(err)
	}
	rem2, _ := st.GetReminder(rem.ID)
	if !rem2.FireAt.Equal(newStart.Add(-30*time.Minute)) || rem2.Status != ReminderPending {
		t.Fatalf("reminder not shifted: %+v fire=%v", rem2, rem2.FireAt)
	}

	// Clearing "remind before" cancels the pending reminder.
	cleared, err := st.UpdateEvent(ev.ID, EventPatch{RemindBeforeMinutes: OptionalInt{Set: true, Value: nil}}, now)
	if err != nil || cleared.RemindBeforeMinutes != nil {
		t.Fatalf("clear remind: %+v %v", cleared, err)
	}
	rem3, _ := st.GetReminder(rem.ID)
	if rem3.Status != ReminderCancelled {
		t.Fatalf("reminder status = %s", rem3.Status)
	}

	// Setting it again creates fresh pending reminders: advance + at start.
	setAgain := ptrInt(10)
	if _, err := st.UpdateEvent(ev.ID, EventPatch{RemindBeforeMinutes: OptionalInt{Set: true, Value: setAgain}}, now); err != nil {
		t.Fatal(err)
	}
	due, _ := st.DueReminders(newStart)
	if len(due) != 2 || !due[0].FireAt.Equal(newStart.Add(-10*time.Minute)) || !due[1].FireAt.Equal(newStart) {
		t.Fatalf("new event reminders = %+v", due)
	}

	// Cancel cancels the reminder and prevents further updates.
	cancelled, err := st.CancelEvent(ev.ID, now)
	if err != nil || cancelled.Status != EventCancelled {
		t.Fatalf("cancel: %+v %v", cancelled, err)
	}
	rem4, _ := st.GetReminder(rem.ID)
	if rem4.Status != ReminderCancelled {
		t.Fatalf("reminder after cancel = %s", rem4.Status)
	}
	if _, err := st.UpdateEvent(ev.ID, EventPatch{Title: ptrStr("нельзя")}, now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("update cancelled err = %v", err)
	}
	if got, err := st.CancelEvent(ev.ID, now); err != nil || got.Status != EventCancelled {
		t.Fatalf("second cancel: %+v %v", got, err)
	}
}

func TestReminderRetryBackoffAndSnooze(t *testing.T) {
	st := newTestStore(t)
	now := msk(t, 2026, 12, 14, 10, 0)
	fire := now
	rem, err := st.CreateReminder("  выключить духовку ", fire, now)
	if err != nil {
		t.Fatal(err)
	}
	if rem.Text != "выключить духовку" || rem.Kind != KindStandalone {
		t.Fatalf("rem = %+v", rem)
	}
	if _, err := st.CreateReminder("  ", fire, now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty text err = %v", err)
	}
	if _, err := st.CreateReminder("x", time.Time{}, now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("zero fire err = %v", err)
	}

	// Failure 1: retry after 30s.
	if err := st.MarkReminderFailed(rem.ID, now); err != nil {
		t.Fatal(err)
	}
	if due, _ := st.DueReminders(now.Add(29 * time.Second)); len(due) != 0 {
		t.Fatalf("early retry: %+v", due)
	}
	retryAt := now.Add(30 * time.Second)
	if due, _ := st.DueReminders(retryAt); len(due) != 1 || due[0].Attempts != 1 {
		t.Fatalf("retry not due: %+v", due)
	}
	// Failure 2: retry after 60s.
	if err := st.MarkReminderFailed(rem.ID, retryAt); err != nil {
		t.Fatal(err)
	}
	if due, _ := st.DueReminders(retryAt.Add(59 * time.Second)); len(due) != 0 {
		t.Fatalf("second early retry: %+v", due)
	}
	secondRetry := retryAt.Add(60 * time.Second)
	// Failures 3,4,5 exhaust attempts.
	cur := secondRetry
	for i := 0; i < 3; i++ {
		if err := st.MarkReminderFailed(rem.ID, cur); err != nil {
			t.Fatal(err)
		}
		cur = cur.Add(time.Duration(120<<i) * time.Second)
	}
	got, _ := st.GetReminder(rem.ID)
	if got.Status != ReminderFailed || got.Attempts != MaxReminderAttempts {
		t.Fatalf("after max failures: %+v", got)
	}
	if due, _ := st.DueReminders(cur.Add(24 * time.Hour)); len(due) != 0 {
		t.Fatalf("failed reminder still due: %+v", due)
	}

	// Snooze a sent reminder.
	sentAt := now.Add(time.Hour)
	if err := st.MarkReminderSent(rem.ID, sentAt); err != nil {
		t.Fatal(err)
	}
	got, _ = st.GetReminder(rem.ID)
	if got.Status != ReminderSent || got.SentAt == nil || !got.SentAt.Equal(sentAt) {
		t.Fatalf("sent = %+v", got)
	}
	snoozedUntil := sentAt.Add(10 * time.Minute)
	snoozed, err := st.SnoozeReminder(rem.ID, snoozedUntil)
	if err != nil {
		t.Fatal(err)
	}
	if snoozed.Status != ReminderPending || snoozed.SentAt != nil || snoozed.Attempts != 0 || !snoozed.FireAt.Equal(snoozedUntil) {
		t.Fatalf("snoozed = %+v", snoozed)
	}
	if due, _ := st.DueReminders(snoozedUntil); len(due) != 1 {
		t.Fatalf("snoozed not due: %+v", due)
	}

	// Cancel forbids snoozing.
	if err := st.CancelReminder(rem.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SnoozeReminder(rem.ID, snoozedUntil.Add(time.Hour)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("snooze cancelled err = %v", err)
	}
	if err := st.CancelReminder(999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cancel missing err = %v", err)
	}
}

func TestViewsAndMoscowDayBoundaries(t *testing.T) {
	st := newTestStore(t)
	now := msk(t, 2026, 12, 14, 12, 0)

	mustTask := func(in TaskInput) *Task {
		t.Helper()
		task, err := st.CreateTask(in, now)
		if err != nil {
			t.Fatal(err)
		}
		return task
	}
	overdueDue := msk(t, 2026, 12, 13, 18, 0)
	todayDue := msk(t, 2026, 12, 14, 18, 0)
	tomorrowDue := msk(t, 2026, 12, 15, 0, 0) // exactly midnight MSK
	yesterdayTask := mustTask(TaskInput{Title: "вчера", DueAt: &overdueDue})
	todayTask := mustTask(TaskInput{Title: "сегодня", DueAt: &todayDue, Priority: 1})
	tomorrowTask := mustTask(TaskInput{Title: "завтра", DueAt: &tomorrowDue})
	undated := mustTask(TaskInput{Title: "когда-нибудь"})
	doneDue := todayDue
	doneTask := mustTask(TaskInput{Title: "сделано", DueAt: &doneDue})
	if _, err := st.CompleteTask(doneTask.ID, now); err != nil {
		t.Fatal(err)
	}

	todayEvent, _ := st.CreateEvent(EventInput{Title: "врач", StartAt: msk(t, 2026, 12, 14, 15, 0)}, now)
	tomorrowEvent, _ := st.CreateEvent(EventInput{Title: "созвон", StartAt: msk(t, 2026, 12, 15, 10, 0)}, now)
	yesterdayEvent, _ := st.CreateEvent(EventInput{Title: "прошло", StartAt: msk(t, 2026, 12, 13, 10, 0)}, now)
	cancelledEvent, _ := st.CreateEvent(EventInput{Title: "отменено", StartAt: msk(t, 2026, 12, 14, 16, 0)}, now)
	if _, err := st.CancelEvent(cancelledEvent.ID, now); err != nil {
		t.Fatal(err)
	}

	remToday, _ := st.CreateReminder("сегодня напомнить", msk(t, 2026, 12, 14, 20, 0), now)
	remTomorrow, _ := st.CreateReminder("завтра напомнить", msk(t, 2026, 12, 15, 9, 0), now)
	remYesterday, _ := st.CreateReminder("вчера напомнить", msk(t, 2026, 12, 13, 9, 0), now)

	// Todos: overdue and dated by due_at, undated last.
	todos, err := st.ListTodos()
	if err != nil {
		t.Fatal(err)
	}
	gotIDs := []int64{}
	for _, x := range todos {
		gotIDs = append(gotIDs, x.ID)
	}
	wantIDs := []int64{yesterdayTask.ID, todayTask.ID, tomorrowTask.ID, undated.ID}
	if len(gotIDs) != len(wantIDs) {
		t.Fatalf("todo ids = %v, want %v", gotIDs, wantIDs)
	}
	for i := range wantIDs {
		if gotIDs[i] != wantIDs[i] {
			t.Fatalf("todo ids = %v, want %v", gotIDs, wantIDs)
		}
	}
	if IsOverdue(todayTask, now) || !IsOverdue(yesterdayTask, now) || IsOverdue(undated, now) || IsOverdue(doneTask, now) {
		t.Fatalf("IsOverdue mismatch")
	}
	if all, _ := st.ListTasks(""); len(all) != 5 {
		t.Fatalf("all tasks = %d", len(all))
	}
	if done, _ := st.ListTasks(TaskDone); len(done) != 1 || done[0].ID != doneTask.ID {
		t.Fatalf("done tasks = %+v", done)
	}

	today, err := st.Today(now)
	if err != nil {
		t.Fatal(err)
	}
	if len(today.Overdue) != 1 || today.Overdue[0].ID != yesterdayTask.ID {
		t.Fatalf("today overdue = %+v", today.Overdue)
	}
	if len(today.Tasks) != 1 || today.Tasks[0].ID != todayTask.ID {
		t.Fatalf("today tasks = %+v", today.Tasks)
	}
	if len(today.Events) != 1 || today.Events[0].ID != todayEvent.ID {
		t.Fatalf("today events = %+v", today.Events)
	}
	if len(today.Reminders) != 1 || today.Reminders[0].ID != remToday.ID {
		t.Fatalf("today reminders = %+v", today.Reminders)
	}

	week, err := st.Upcoming(now, 7)
	if err != nil {
		t.Fatal(err)
	}
	if len(week.Tasks) != 2 || week.Tasks[0].ID != todayTask.ID || week.Tasks[1].ID != tomorrowTask.ID {
		t.Fatalf("week tasks = %+v", week.Tasks)
	}
	if len(week.Events) != 2 || week.Events[0].ID != todayEvent.ID || week.Events[1].ID != tomorrowEvent.ID {
		t.Fatalf("week events = %+v", week.Events)
	}
	if len(week.Reminders) != 2 || week.Reminders[0].ID != remToday.ID || week.Reminders[1].ID != remTomorrow.ID {
		t.Fatalf("week reminders = %+v", week.Reminders)
	}
	if len(week.Overdue) != 1 || week.Overdue[0].ID != yesterdayTask.ID {
		t.Fatalf("week overdue = %+v", week.Overdue)
	}
	_ = yesterdayEvent
	_ = remYesterday

	// A task due at 00:00 MSK belongs to that day, not the previous UTC day.
	from, to := st.DayBounds(tomorrowDue)
	if !from.Equal(tomorrowDue) || !to.Equal(msk(t, 2026, 12, 16, 0, 0)) {
		t.Fatalf("day bounds = %v..%v", from, to)
	}
}

func TestRecurringEventGenerationAndCatchUp(t *testing.T) {
	st := newTestStore(t)
	now := msk(t, 2026, 12, 14, 9, 0)
	start := msk(t, 2026, 12, 14, 10, 0)
	ev, err := st.CreateEvent(EventInput{Title: "Планёрка", StartAt: start, EndAt: ptrTime(start.Add(time.Hour)), RemindBeforeMinutes: ptrInt(10), Repeat: "daily"}, now)
	if err != nil {
		t.Fatal(err)
	}
	// Before the occurrence starts no next occurrence is created.
	created, err := st.GenerateNextOccurrences(now)
	if err != nil || len(created) != 0 {
		t.Fatalf("early generation = %+v, %v", created, err)
	}
	// At start time the next day's occurrence is created with its reminder.
	created, err = st.GenerateNextOccurrences(start)
	if err != nil || len(created) != 1 {
		t.Fatalf("generation = %+v, %v", created, err)
	}
	next := created[0]
	if !next.StartAt.Equal(msk(t, 2026, 12, 15, 10, 0)) || next.SeriesID != ev.SeriesID || next.Title != "Планёрка" || next.Repeat != "daily" {
		t.Fatalf("next = %+v", next)
	}
	if next.EndAt == nil || !next.EndAt.Equal(next.StartAt.Add(time.Hour)) {
		t.Fatalf("next end = %v", next.EndAt)
	}
	rem, err := st.DueReminders(msk(t, 2026, 12, 15, 9, 50))
	if err != nil || len(rem) < 1 {
		t.Fatalf("next reminder missing: %+v %v", rem, err)
	}
	found := false
	for _, r := range rem {
		if r.EventID != nil && *r.EventID == next.ID {
			found = true
			if !r.FireAt.Equal(msk(t, 2026, 12, 15, 9, 50)) {
				t.Fatalf("reminder fire = %v", r.FireAt)
			}
		}
	}
	if !found {
		t.Fatalf("reminder for next occurrence not found: %+v", rem)
	}
	// Repeated tick must not duplicate the next occurrence.
	created, err = st.GenerateNextOccurrences(start.Add(time.Minute))
	if err != nil || len(created) != 0 {
		t.Fatalf("duplicate generation = %+v, %v", created, err)
	}

	// Simulate downtime: resume on Dec 18 12:00, missed occurrences are skipped
	// and only the next upcoming one is created.
	resume := msk(t, 2026, 12, 18, 12, 0)
	created, err = st.GenerateNextOccurrences(resume)
	if err != nil || len(created) != 1 {
		t.Fatalf("catch-up generation = %+v, %v", created, err)
	}
	if !created[0].StartAt.Equal(msk(t, 2026, 12, 19, 10, 0)) {
		t.Fatalf("catch-up next = %v", created[0].StartAt)
	}
	week, _ := st.Upcoming(resume, 7)
	count := 0
	for _, e := range week.Events {
		if e.SeriesID == ev.SeriesID {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("series events in next 7 days = %d, want 1", count)
	}
}
