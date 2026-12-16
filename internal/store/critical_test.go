package store

import (
	"testing"
	"time"
)

func TestCriticalTaskAutoDueReminderLifecycle(t *testing.T) {
	st := newTestStore(t)
	now := msk(t, 2026, 12, 14, 10, 0)
	due := msk(t, 2026, 12, 14, 18, 0)
	manual := msk(t, 2026, 12, 14, 17, 0)
	task, err := st.CreateTask(TaskInput{
		Title: "Критичная", DueAt: &due, RemindAt: &manual, Priority: 2,
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	var pending int
	if err := st.db.QueryRow(`SELECT COUNT(1) FROM reminders WHERE kind=? AND task_id=? AND status=?`, KindTask, task.ID, ReminderPending).Scan(&pending); err != nil {
		t.Fatal(err)
	}
	if pending != 2 {
		t.Fatalf("pending reminders = %d, want 2 (manual + auto due)", pending)
	}
	first, _ := st.PendingTaskReminder(task.ID)
	if first == nil || !first.FireAt.Equal(manual) || first.TaskDue {
		t.Fatalf("first pending reminder = %+v", first)
	}
	var autoCount int
	if err := st.db.QueryRow(`SELECT COUNT(1) FROM reminders WHERE kind=? AND task_id=? AND status=? AND task_due=1 AND fire_at=?`,
		KindTask, task.ID, ReminderPending, fmtTime(due)).Scan(&autoCount); err != nil {
		t.Fatal(err)
	}
	if autoCount != 1 {
		t.Fatalf("auto due reminder count = %d, want 1", autoCount)
	}

	// Lowering priority cancels the auto due reminder, keeping the manual one.
	important := 1
	if _, err := st.UpdateTask(task.ID, TaskPatch{Priority: &important}, now); err != nil {
		t.Fatal(err)
	}
	if err := st.db.QueryRow(`SELECT COUNT(1) FROM reminders WHERE kind=? AND task_id=? AND status=?`, KindTask, task.ID, ReminderPending).Scan(&pending); err != nil {
		t.Fatal(err)
	}
	if pending != 1 {
		t.Fatalf("pending after lowering priority = %d, want 1", pending)
	}
	rem, _ := st.PendingTaskReminder(task.ID)
	if rem == nil || rem.TaskDue || !rem.FireAt.Equal(manual) {
		t.Fatalf("manual reminder after lowering priority = %+v", rem)
	}

	// Raising priority back creates the auto due reminder again.
	critical := 2
	if _, err := st.UpdateTask(task.ID, TaskPatch{Priority: &critical}, now); err != nil {
		t.Fatal(err)
	}
	if err := st.db.QueryRow(`SELECT COUNT(1) FROM reminders WHERE kind=? AND task_id=? AND status=? AND task_due=1`, KindTask, task.ID, ReminderPending).Scan(&autoCount); err != nil {
		t.Fatal(err)
	}
	if autoCount != 1 {
		t.Fatalf("auto due after raising priority = %d, want 1", autoCount)
	}

	// Moving the deadline moves the auto due reminder.
	newDue := msk(t, 2026, 12, 14, 19, 30)
	if _, err := st.UpdateTask(task.ID, TaskPatch{DueAt: OptionalTime{Set: true, Value: &newDue}}, now); err != nil {
		t.Fatal(err)
	}
	var moved int
	if err := st.db.QueryRow(`SELECT COUNT(1) FROM reminders WHERE kind=? AND task_id=? AND status=? AND task_due=1 AND fire_at=?`,
		KindTask, task.ID, ReminderPending, fmtTime(newDue)).Scan(&moved); err != nil {
		t.Fatal(err)
	}
	if moved != 1 {
		t.Fatalf("moved auto due reminder count = %d, want 1", moved)
	}

	// Completing the task cancels both pending reminders.
	if _, err := st.CompleteTask(task.ID, now); err != nil {
		t.Fatal(err)
	}
	if err := st.db.QueryRow(`SELECT COUNT(1) FROM reminders WHERE kind=? AND task_id=? AND status=?`, KindTask, task.ID, ReminderPending).Scan(&pending); err != nil {
		t.Fatal(err)
	}
	if pending != 0 {
		t.Fatalf("pending after complete = %d, want 0", pending)
	}
}

func TestCriticalTaskDateOnlyAndNoDueHaveNoAutoReminder(t *testing.T) {
	st := newTestStore(t)
	now := msk(t, 2026, 12, 14, 10, 0)
	dateDue := msk(t, 2026, 12, 15, 0, 0)
	dateTask, err := st.CreateTask(TaskInput{Title: "Дедлайн днём", DueAt: &dateDue, DueDateOnly: true, Priority: 2}, now)
	if err != nil {
		t.Fatal(err)
	}
	if rem, _ := st.PendingTaskReminder(dateTask.ID); rem != nil {
		t.Fatalf("date-only critical task got auto reminder: %+v", rem)
	}
	noDue, err := st.CreateTask(TaskInput{Title: "Без срока", Priority: 2}, now)
	if err != nil {
		t.Fatal(err)
	}
	if rem, _ := st.PendingTaskReminder(noDue.ID); rem != nil {
		t.Fatalf("undated critical task got auto reminder: %+v", rem)
	}
	// A timed critical task with a future due gets one.
	timedDue := msk(t, 2026, 12, 14, 18, 0)
	timed, err := st.CreateTask(TaskInput{Title: "Со сроком", DueAt: &timedDue, Priority: 2}, now)
	if err != nil {
		t.Fatal(err)
	}
	rem, _ := st.PendingTaskReminder(timed.ID)
	if rem == nil || !rem.TaskDue || !rem.FireAt.Equal(timedDue) {
		t.Fatalf("timed critical auto reminder = %+v", rem)
	}
}

func TestCriticalTaskSnoozeDoesNotChangeTaskRemindAt(t *testing.T) {
	st := newTestStore(t)
	now := msk(t, 2026, 12, 14, 10, 0)
	due := msk(t, 2026, 12, 14, 18, 0)
	task, err := st.CreateTask(TaskInput{Title: "Критичная", DueAt: &due, Priority: 2}, now)
	if err != nil {
		t.Fatal(err)
	}
	rem, _ := st.PendingTaskReminder(task.ID)
	if rem == nil || !rem.TaskDue {
		t.Fatalf("auto reminder = %+v", rem)
	}
	snoozedUntil := due.Add(10 * time.Minute)
	snoozed, err := st.SnoozeReminder(rem.ID, snoozedUntil)
	if err != nil {
		t.Fatal(err)
	}
	if !snoozed.TaskDue || !snoozed.FireAt.Equal(snoozedUntil) || snoozed.Status != ReminderPending {
		t.Fatalf("snoozed auto reminder = %+v", snoozed)
	}
	gotTask, _ := st.GetTask(task.ID)
	if gotTask.RemindAt != nil {
		t.Fatalf("snoozing auto reminder changed task.remind_at: %v", *gotTask.RemindAt)
	}
}

func TestCriticalRepeatingTaskNextCopyGetsAutoReminder(t *testing.T) {
	st := newTestStore(t)
	now := msk(t, 2026, 12, 14, 10, 0)
	due := msk(t, 2026, 12, 14, 18, 0)
	manual := msk(t, 2026, 12, 14, 17, 0)
	task, err := st.CreateTask(TaskInput{
		Title: "Ежедневный отчёт", DueAt: &due, RemindAt: &manual, Priority: 2, Repeat: "daily",
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CompleteTask(task.ID, now); err != nil {
		t.Fatal(err)
	}
	todos, _ := st.ListTodos()
	if len(todos) != 1 {
		t.Fatalf("next todos = %+v", todos)
	}
	next := todos[0]
	nextDue := msk(t, 2026, 12, 15, 18, 0)
	nextManual := msk(t, 2026, 12, 15, 17, 0)
	var autoCount, manualCount int
	if err := st.db.QueryRow(`SELECT COUNT(1) FROM reminders WHERE kind=? AND task_id=? AND status=? AND task_due=1 AND fire_at=?`,
		KindTask, next.ID, ReminderPending, fmtTime(nextDue)).Scan(&autoCount); err != nil {
		t.Fatal(err)
	}
	if err := st.db.QueryRow(`SELECT COUNT(1) FROM reminders WHERE kind=? AND task_id=? AND status=? AND task_due=0 AND fire_at=?`,
		KindTask, next.ID, ReminderPending, fmtTime(nextManual)).Scan(&manualCount); err != nil {
		t.Fatal(err)
	}
	if autoCount != 1 || manualCount != 1 {
		t.Fatalf("next reminders auto=%d manual=%d, want 1/1", autoCount, manualCount)
	}
}

func TestEnsureCriticalTaskRemindersBackfillAndSnooze(t *testing.T) {
	st := newTestStore(t)
	now := msk(t, 2026, 12, 14, 10, 0)
	due := msk(t, 2026, 12, 14, 18, 0)
	task, err := st.CreateTask(TaskInput{Title: "Старая критичная", DueAt: &due, Priority: 2}, now)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a legacy task without the auto reminder row.
	if _, err := st.db.Exec(`DELETE FROM reminders WHERE kind=? AND task_id=? AND task_due=1`, KindTask, task.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.EnsureCriticalTaskReminders(now); err != nil {
		t.Fatal(err)
	}
	if err := st.EnsureCriticalTaskReminders(now); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := st.db.QueryRow(`SELECT COUNT(1) FROM reminders WHERE kind=? AND task_id=? AND status=? AND task_due=1`, KindTask, task.ID, ReminderPending).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("auto reminders after backfill = %d, want 1", count)
	}
	rem, _ := st.PendingTaskReminder(task.ID)
	if rem == nil || !rem.TaskDue || !rem.FireAt.Equal(due) {
		t.Fatalf("backfilled auto reminder = %+v", rem)
	}
	// Snoozing the auto reminder must not make backfill create a duplicate.
	snoozedUntil := due.Add(15 * time.Minute)
	if _, err := st.SnoozeReminder(rem.ID, snoozedUntil); err != nil {
		t.Fatal(err)
	}
	if err := st.EnsureCriticalTaskReminders(now); err != nil {
		t.Fatal(err)
	}
	if err := st.db.QueryRow(`SELECT COUNT(1) FROM reminders WHERE kind=? AND task_id=? AND task_due=1`, KindTask, task.ID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("auto reminders after snooze+backfill = %d, want 1", count)
	}
	got, _ := st.GetReminder(rem.ID)
	if !got.FireAt.Equal(snoozedUntil) {
		t.Fatalf("snoozed auto reminder fire = %v, want %v", got.FireAt, snoozedUntil)
	}
}
