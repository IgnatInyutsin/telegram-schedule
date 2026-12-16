package store

import (
	"errors"
	"testing"
	"time"
)

func TestRepeatingTaskCatchesUpAndKeepsFutureReminder(t *testing.T) {
	st := newTestStore(t)
	due := msk(t, 2026, 12, 10, 18, 0)
	remind := msk(t, 2026, 12, 10, 17, 0)
	now := msk(t, 2026, 12, 14, 10, 0)
	task, err := st.CreateTask(TaskInput{Title: "Зарядка", DueAt: &due, RemindAt: &remind, Repeat: "daily"}, now)
	if err != nil {
		t.Fatal(err)
	}
	// Complete an overdue occurrence: the next one is today (future),
	// not another occurrence in the past.
	completeAt := msk(t, 2026, 12, 14, 12, 0)
	if _, err := st.CompleteTask(task.ID, completeAt); err != nil {
		t.Fatal(err)
	}
	todos, _ := st.ListTodos()
	if len(todos) != 1 {
		t.Fatalf("todos = %+v", todos)
	}
	next := todos[0]
	if next.DueAt == nil || !next.DueAt.Equal(msk(t, 2026, 12, 14, 18, 0)) {
		t.Fatalf("next due = %v, want 14.12 18:00", next.DueAt)
	}
	if next.RemindAt == nil || !next.RemindAt.Equal(msk(t, 2026, 12, 14, 17, 0)) {
		t.Fatalf("next remind = %v, want 14.12 17:00", next.RemindAt)
	}
	dueRem, err := st.DueReminders(msk(t, 2026, 12, 14, 17, 0))
	if err != nil || len(dueRem) != 1 || dueRem[0].TaskID == nil || *dueRem[0].TaskID != next.ID {
		t.Fatalf("next reminder = %+v, %v", dueRem, err)
	}

	// Date-only deadline with a morning reminder: completing after the reminder
	// time must not create a new pending reminder in the past.
	dueDate := msk(t, 2026, 12, 10, 0, 0)
	remAt := msk(t, 2026, 12, 10, 9, 0)
	dateTask, err := st.CreateTask(TaskInput{Title: "Отчёт", DueAt: &dueDate, DueDateOnly: true, RemindAt: &remAt, Repeat: "daily"}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CompleteTask(dateTask.ID, completeAt); err != nil {
		t.Fatal(err)
	}
	nextRem, err := st.PendingTaskReminder(dateTask.ID + 1)
	if err != nil || nextRem == nil {
		t.Fatalf("date task next reminder = %+v, %v", nextRem, err)
	}
	if !nextRem.FireAt.After(completeAt) {
		t.Fatalf("next reminder fire %v is in the past (now %v)", nextRem.FireAt, completeAt)
	}
}

func TestCompleteTaskRejectsCancelledAndDoesNotCloneSeries(t *testing.T) {
	st := newTestStore(t)
	now := msk(t, 2026, 12, 14, 10, 0)
	due := msk(t, 2026, 12, 14, 18, 0)
	task, err := st.CreateTask(TaskInput{Title: "Серия", DueAt: &due, Repeat: "daily"}, now)
	if err != nil {
		t.Fatal(err)
	}
	cancelled := TaskCancelled
	if _, err := st.UpdateTask(task.ID, TaskPatch{Status: &cancelled}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CompleteTask(task.ID, now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("complete cancelled err = %v, want ErrInvalid", err)
	}
	todos, _ := st.ListTodos()
	if len(todos) != 0 {
		t.Fatalf("cancelled task spawned next occurrence: %+v", todos)
	}
	got, _ := st.GetTask(task.ID)
	if got.Status != TaskCancelled {
		t.Fatalf("status changed to %q", got.Status)
	}
}

func TestClosedParentRejectsReminderOperationsAndOrphansAreCleaned(t *testing.T) {
	st := newTestStore(t)
	now := msk(t, 2026, 12, 14, 10, 0)
	due := msk(t, 2026, 12, 14, 18, 0)
	remind := msk(t, 2026, 12, 14, 17, 0)
	task, err := st.CreateTask(TaskInput{Title: "Позвонить", DueAt: &due, RemindAt: &remind}, now)
	if err != nil {
		t.Fatal(err)
	}
	rem, _ := st.PendingTaskReminder(task.ID)
	if _, err := st.CompleteTask(task.ID, now); err != nil {
		t.Fatal(err)
	}
	// Completed task cannot get a new reminder, and old reminders cannot be edited/snoozed.
	if _, err := st.UpdateTask(task.ID, TaskPatch{RemindAt: OptionalTime{Set: true, Value: &remind}}, now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("closed task remind err = %v, want ErrInvalid", err)
	}
	if _, err := st.UpdateReminder(rem.ID, ReminderPatch{FireAt: ptrTime(remind.Add(time.Hour))}, now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("closed task reminder update err = %v, want ErrInvalid", err)
	}
	if _, err := st.SnoozeReminder(rem.ID, remind.Add(time.Hour)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("closed task snooze err = %v, want ErrInvalid", err)
	}
	gotTask, _ := st.GetTask(task.ID)
	if gotTask.RemindAt != nil {
		t.Fatalf("completed task still has remind_at: %v", *gotTask.RemindAt)
	}

	// Event reminders behave the same after cancellation.
	start := msk(t, 2026, 12, 15, 10, 0)
	ev, err := st.CreateEvent(EventInput{Title: "Встреча", StartAt: start, RemindBeforeMinutes: ptrInt(15)}, now)
	if err != nil {
		t.Fatal(err)
	}
	evRem, _ := st.PendingEventReminder(ev.ID)
	if _, err := st.CancelEvent(ev.ID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateReminder(evRem.ID, ReminderPatch{FireAt: ptrTime(start.Add(-time.Hour))}, now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("cancelled event reminder update err = %v, want ErrInvalid", err)
	}
	if _, err := st.SnoozeReminder(evRem.ID, remNow(now)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("cancelled event snooze err = %v, want ErrInvalid", err)
	}

	// Simulate a legacy orphan pending reminder; the cleanup cancels it.
	orphanTask, err := st.CreateTask(TaskInput{Title: "Старая", DueAt: &due, RemindAt: &remind}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`UPDATE tasks SET status=? WHERE id=?`, TaskDone, orphanTask.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.CancelOrphanReminders(); err != nil {
		t.Fatal(err)
	}
	orphan, _ := st.PendingTaskReminder(orphanTask.ID)
	if orphan != nil {
		t.Fatalf("orphan reminder still pending: %+v", orphan)
	}
	gotOrphanTask, _ := st.GetTask(orphanTask.ID)
	if gotOrphanTask.RemindAt != nil {
		t.Fatalf("orphan task remind_at not cleared: %v", *gotOrphanTask.RemindAt)
	}
}

func remNow(now time.Time) time.Time { return now.Add(time.Hour) }

func TestEventReminderResyncPolicyAndTitleSync(t *testing.T) {
	st := newTestStore(t)
	now := msk(t, 2026, 12, 14, 10, 0)
	start := msk(t, 2026, 12, 20, 10, 0)
	ev, err := st.CreateEvent(EventInput{Title: "Старое имя", StartAt: start, RemindBeforeMinutes: ptrInt(15)}, now)
	if err != nil {
		t.Fatal(err)
	}
	rem, _ := st.PendingEventReminder(ev.ID)
	if rem == nil || rem.Text != "Старое имя" {
		t.Fatalf("initial reminder = %+v", rem)
	}

	// Rename updates reminder text.
	newTitle := "Новое имя"
	if _, err := st.UpdateEvent(ev.ID, EventPatch{Title: &newTitle}, now); err != nil {
		t.Fatal(err)
	}
	rem, _ = st.PendingEventReminder(ev.ID)
	if rem.Text != newTitle {
		t.Fatalf("reminder text after rename = %q", rem.Text)
	}

	// A failed reminder rescheduled by moving the event gets a clean attempt counter.
	if err := st.MarkReminderFailed(rem.ID, now); err != nil {
		t.Fatal(err)
	}
	newStart := msk(t, 2026, 12, 20, 12, 0)
	if _, err := st.UpdateEvent(ev.ID, EventPatch{StartAt: &newStart}, now); err != nil {
		t.Fatal(err)
	}
	rem, _ = st.PendingEventReminder(ev.ID)
	if rem == nil || rem.Attempts != 0 || rem.NextAttemptAt != nil || !rem.FireAt.Equal(newStart.Add(-15*time.Minute)) {
		t.Fatalf("resynced reminder = %+v", rem)
	}

	// Moving the event into its reminder window skips the already-past advance
	// reminder, but keeps the reminder at the event start.
	soon := now.Add(5 * time.Minute)
	if _, err := st.UpdateEvent(ev.ID, EventPatch{StartAt: &soon}, now); err != nil {
		t.Fatal(err)
	}
	rem, _ = st.PendingEventReminder(ev.ID)
	if rem == nil || !rem.FireAt.Equal(soon) {
		t.Fatalf("start reminder after moving event = %+v", rem)
	}

	// A past advance reminder is not created, but the start reminder is.
	start2 := now.Add(5 * time.Minute)
	ev2, err := st.CreateEvent(EventInput{Title: "Скоро", StartAt: start2, RemindBeforeMinutes: ptrInt(60)}, now)
	if err != nil {
		t.Fatal(err)
	}
	rem2, _ := st.PendingEventReminder(ev2.ID)
	if rem2 == nil || !rem2.FireAt.Equal(start2) {
		t.Fatalf("create with past advance reminder = %+v", rem2)
	}
}

func TestEventNotifiesAtReminderAndStartAndBackfillKeepsSnooze(t *testing.T) {
	st := newTestStore(t)
	now := msk(t, 2026, 12, 14, 9, 0)
	start := msk(t, 2026, 12, 14, 10, 0)
	ev, err := st.CreateEvent(EventInput{Title: "Врач", StartAt: start, RemindBeforeMinutes: ptrInt(15)}, now)
	if err != nil {
		t.Fatal(err)
	}
	var pending int
	if err := st.db.QueryRow(`SELECT COUNT(1) FROM reminders WHERE kind=? AND event_id=? AND status=?`, KindEvent, ev.ID, ReminderPending).Scan(&pending); err != nil {
		t.Fatal(err)
	}
	if pending != 2 {
		t.Fatalf("pending event reminders = %d, want 2 (advance + start)", pending)
	}
	// PendingEventReminder returns the advance reminder first.
	first, _ := st.PendingEventReminder(ev.ID)
	if first == nil || !first.FireAt.Equal(start.Add(-15*time.Minute)) || first.EventStart {
		t.Fatalf("advance reminder = %+v", first)
	}

	// Simulate a legacy event that only has the advance reminder.
	if _, err := st.db.Exec(`DELETE FROM reminders WHERE kind=? AND event_id=? AND event_start=1`, KindEvent, ev.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.EnsureEventStartReminders(now); err != nil {
		t.Fatal(err)
	}
	if err := st.EnsureEventStartReminders(now); err != nil {
		t.Fatal(err)
	}
	due, err := st.DueReminders(start)
	if err != nil || len(due) != 2 {
		t.Fatalf("due at start after backfill = %+v, %v", due, err)
	}
	var startRem *Reminder
	for _, r := range due {
		if r.EventStart {
			startRem = r
		}
	}
	if startRem == nil || !startRem.FireAt.Equal(start) {
		t.Fatalf("start reminder after backfill = %+v", startRem)
	}

	// Snoozing the start reminder must not cause the backfill to recreate it.
	snoozedUntil := start.Add(10 * time.Minute)
	if _, err := st.SnoozeReminder(startRem.ID, snoozedUntil); err != nil {
		t.Fatal(err)
	}
	if err := st.EnsureEventStartReminders(now); err != nil {
		t.Fatal(err)
	}
	if err := st.db.QueryRow(`SELECT COUNT(1) FROM reminders WHERE kind=? AND event_id=? AND status=?`, KindEvent, ev.ID, ReminderPending).Scan(&pending); err != nil {
		t.Fatal(err)
	}
	if pending != 2 {
		t.Fatalf("pending event reminders after snooze+backfill = %d, want 2", pending)
	}
	dueSnoozed, _ := st.DueReminders(snoozedUntil)
	foundSnoozed := false
	for _, r := range dueSnoozed {
		if r.ID == startRem.ID && r.FireAt.Equal(snoozedUntil) {
			foundSnoozed = true
		}
	}
	if !foundSnoozed {
		t.Fatalf("snoozed start reminder missing: %+v", dueSnoozed)
	}

	// Clearing the reminder rule cancels both pending rows.
	if _, err := st.UpdateEvent(ev.ID, EventPatch{RemindBeforeMinutes: OptionalInt{Set: true, Value: nil}}, now); err != nil {
		t.Fatal(err)
	}
	if err := st.db.QueryRow(`SELECT COUNT(1) FROM reminders WHERE kind=? AND event_id=? AND status=?`, KindEvent, ev.ID, ReminderPending).Scan(&pending); err != nil {
		t.Fatal(err)
	}
	if pending != 0 {
		t.Fatalf("pending event reminders after clearing rule = %d", pending)
	}
}

func TestRecurringEventAnchorMonthEndAndDST(t *testing.T) {
	st := newTestStore(t)
	anchor := msk(t, 2027, 1, 31, 10, 0)
	now := msk(t, 2027, 1, 31, 9, 0)
	ev, err := st.CreateEvent(EventInput{Title: "Отчёт", StartAt: anchor, Repeat: "monthly"}, now)
	if err != nil {
		t.Fatal(err)
	}
	wantStarts := []time.Time{
		msk(t, 2027, 2, 28, 10, 0),
		msk(t, 2027, 3, 31, 10, 0),
		msk(t, 2027, 4, 30, 10, 0),
		msk(t, 2027, 5, 31, 10, 0),
	}
	cur := anchor
	for i, want := range wantStarts {
		created, err := st.GenerateNextOccurrences(cur)
		if err != nil || len(created) != 1 {
			t.Fatalf("step %d created = %+v, %v", i, created, err)
		}
		if !created[0].StartAt.Equal(want) {
			t.Fatalf("step %d start = %v, want %v", i, created[0].StartAt, want)
		}
		cur = created[0].StartAt
	}
	_ = ev

	locNY, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	beforeDST := time.Date(2026, 3, 7, 10, 0, 0, 0, locNY).UTC()
	afterDST, err := AddPeriodAnchored(beforeDST, beforeDST, "daily", locNY)
	if err != nil {
		t.Fatal(err)
	}
	gotLocal := afterDST.In(locNY)
	if gotLocal.Year() != 2026 || gotLocal.Month() != time.March || gotLocal.Day() != 8 || gotLocal.Hour() != 10 {
		t.Fatalf("DST daily local = %v, want 2026-03-08 10:00 local", gotLocal)
	}

	// Yearly Feb 29 keeps the anchor and returns to Feb 29 on the next leap year.
	leapAnchor := msk(t, 2028, 2, 29, 10, 0)
	y1, _ := AddPeriodAnchored(leapAnchor, leapAnchor, "yearly", testLoc(t))
	y2, _ := AddPeriodAnchored(y1, leapAnchor, "yearly", testLoc(t))
	y3, _ := AddPeriodAnchored(y2, leapAnchor, "yearly", testLoc(t))
	y4, _ := AddPeriodAnchored(y3, leapAnchor, "yearly", testLoc(t))
	if !y1.Equal(msk(t, 2029, 2, 28, 10, 0)) || !y2.Equal(msk(t, 2030, 2, 28, 10, 0)) || !y3.Equal(msk(t, 2031, 2, 28, 10, 0)) || !y4.Equal(msk(t, 2032, 2, 29, 10, 0)) {
		t.Fatalf("yearly leap sequence = %v, %v, %v, %v", y1, y2, y3, y4)
	}
}

func TestRecurringEventStopAndCancelSeriesSemantics(t *testing.T) {
	st := newTestStore(t)
	now := msk(t, 2026, 12, 14, 9, 0)
	start := msk(t, 2026, 12, 14, 10, 0)
	ev, err := st.CreateEvent(EventInput{Title: "Планёрка", StartAt: start, Repeat: "daily", RemindBeforeMinutes: ptrInt(10)}, now)
	if err != nil {
		t.Fatal(err)
	}
	created, err := st.GenerateNextOccurrences(start)
	if err != nil || len(created) != 1 {
		t.Fatalf("generation = %+v, %v", created, err)
	}
	next := created[0]

	// Cancelling the current occurrence also cancels the already materialized
	// next occurrence, and no further occurrence is generated.
	if _, err := st.CancelEvent(ev.ID, start); err != nil {
		t.Fatal(err)
	}
	gotNext, _ := st.GetEvent(next.ID)
	if gotNext.Status != EventCancelled {
		t.Fatalf("next occurrence status = %q, want cancelled", gotNext.Status)
	}
	if rem, _ := st.PendingEventReminder(next.ID); rem != nil {
		t.Fatalf("next occurrence reminder still pending: %+v", rem)
	}
	created, err = st.GenerateNextOccurrences(start.Add(24 * time.Hour))
	if err != nil || len(created) != 0 {
		t.Fatalf("series continued after cancel: %+v, %v", created, err)
	}

	// Clearing repeat on the latest occurrence and moving it must not revive
	// the series from an older occurrence.
	now2 := msk(t, 2026, 12, 14, 9, 0)
	ev2, err := st.CreateEvent(EventInput{Title: "Серия 2", StartAt: start, Repeat: "daily"}, now2)
	if err != nil {
		t.Fatal(err)
	}
	created, err = st.GenerateNextOccurrences(start)
	if err != nil || len(created) != 1 {
		t.Fatalf("series2 next = %+v, %v", created, err)
	}
	latest := created[0]
	empty := ""
	moved := msk(t, 2026, 12, 14, 12, 0)
	if _, err := st.UpdateEvent(latest.ID, EventPatch{Repeat: &empty, StartAt: &moved}, now2); err != nil {
		t.Fatal(err)
	}
	created, err = st.GenerateNextOccurrences(msk(t, 2026, 12, 14, 13, 0))
	if err != nil || len(created) != 0 {
		t.Fatalf("cleared repeat revived series: %+v, %v", created, err)
	}
	_ = ev2
}

func TestListEventsOverlapMultiDay(t *testing.T) {
	st := newTestStore(t)
	now := msk(t, 2026, 12, 14, 12, 0)
	start := msk(t, 2026, 12, 20, 0, 0)
	end := msk(t, 2026, 12, 23, 0, 0) // 20-22 Dec inclusive
	ev, err := st.CreateEvent(EventInput{Title: "Конференция", StartAt: start, EndAt: &end, AllDay: true}, now)
	if err != nil {
		t.Fatal(err)
	}
	// On 21 Dec the ongoing multi-day event is still returned by Today.
	today, err := st.Today(msk(t, 2026, 12, 21, 12, 0))
	if err != nil {
		t.Fatal(err)
	}
	if len(today.Events) != 1 || today.Events[0].ID != ev.ID {
		t.Fatalf("today events on second day = %+v", today.Events)
	}
	// After the exclusive end (23 Dec) it is no longer shown.
	after, _ := st.Today(msk(t, 2026, 12, 23, 0, 1))
	if len(after.Events) != 0 {
		t.Fatalf("events after end = %+v", after.Events)
	}
	// Plain timed event ending before the range is not included.
	timedStart := msk(t, 2026, 12, 19, 9, 0)
	timedEnd := msk(t, 2026, 12, 19, 10, 0)
	if _, err := st.CreateEvent(EventInput{Title: "Прошлое", StartAt: timedStart, EndAt: &timedEnd}, now); err != nil {
		t.Fatal(err)
	}
	list, err := st.ListEvents(msk(t, 2026, 12, 20, 0, 0), msk(t, 2026, 12, 21, 0, 0))
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != ev.ID {
		t.Fatalf("ListEvents overlap = %+v", list)
	}
}
