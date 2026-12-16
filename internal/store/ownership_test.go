package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestOwnershipMigrationFromOldSchema(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "old.db")
	loc := testLoc(t)

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	oldSchema := []string{
		`CREATE TABLE tasks (id INTEGER PRIMARY KEY AUTOINCREMENT, title TEXT NOT NULL, notes TEXT NOT NULL DEFAULT '', due_at TEXT, due_date_only INTEGER NOT NULL DEFAULT 0, remind_at TEXT, priority INTEGER NOT NULL DEFAULT 0, status TEXT NOT NULL DEFAULT 'open', repeat TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL, completed_at TEXT)`,
		`CREATE TABLE events (id INTEGER PRIMARY KEY AUTOINCREMENT, title TEXT NOT NULL, notes TEXT NOT NULL DEFAULT '', start_at TEXT NOT NULL, end_at TEXT, all_day INTEGER NOT NULL DEFAULT 0, remind_before_minutes INTEGER, status TEXT NOT NULL DEFAULT 'scheduled', repeat TEXT NOT NULL DEFAULT '', series_id INTEGER NOT NULL DEFAULT 0, created_at TEXT NOT NULL)`,
		`CREATE TABLE reminders (id INTEGER PRIMARY KEY AUTOINCREMENT, text TEXT NOT NULL, fire_at TEXT NOT NULL, kind TEXT NOT NULL DEFAULT 'standalone', task_id INTEGER, event_id INTEGER, status TEXT NOT NULL DEFAULT 'pending', attempts INTEGER NOT NULL DEFAULT 0, next_attempt_at TEXT, sent_at TEXT, created_at TEXT NOT NULL)`,
		`CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`,
		`INSERT INTO tasks(title, due_at, status, created_at) VALUES('старая задача', '2026-12-15T20:59:59Z', 'open', '2026-12-14T07:00:00Z')`,
		`INSERT INTO reminders(text, fire_at, kind, status, created_at) VALUES('старое напоминание', '2026-12-15T10:00:00Z', 'standalone', 'pending', '2026-12-14T07:00:00Z')`,
	}
	for _, s := range oldSchema {
		if _, err := db.Exec(s); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()

	st, err := Open(path, loc)
	if err != nil {
		t.Fatalf("open old db: %v", err)
	}
	tasks, err := st.ListTasks("")
	if err != nil || len(tasks) != 1 {
		t.Fatalf("tasks = %+v, %v", tasks, err)
	}
	if tasks[0].Owner != OwnerUser || tasks[0].OwnerLabel != "" {
		t.Fatalf("migrated owner = %q/%q", tasks[0].Owner, tasks[0].OwnerLabel)
	}
	rems, err := st.DueReminders(msk(t, 2026, 12, 16, 0, 0))
	if err != nil || len(rems) != 1 || rems[0].Owner != OwnerUser || rems[0].OwnerLabel != "" {
		t.Fatalf("migrated reminder = %+v, %v", rems, err)
	}
	st.Close()

	// Reopening must be idempotent.
	st, err = Open(path, loc)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if tasks, err := st.ListTasks(""); err != nil || len(tasks) != 1 {
		t.Fatalf("after reopen = %+v, %v", tasks, err)
	}
}

func TestOwnershipInheritanceAndSnoozeSync(t *testing.T) {
	st := newTestStore(t)
	now := msk(t, 2026, 12, 14, 10, 0)
	due := msk(t, 2026, 12, 14, 18, 0)
	remind := msk(t, 2026, 12, 14, 17, 0)
	task, err := st.CreateTask(TaskInput{
		Title: "Агентская задача", DueAt: &due, RemindAt: &remind, Repeat: "daily",
		Owner: "agent:oc:ses_a", OwnerLabel: "Сессия А",
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if task.Owner != "agent:oc:ses_a" || task.OwnerLabel != "Сессия А" {
		t.Fatalf("task owner = %q/%q", task.Owner, task.OwnerLabel)
	}
	rem, _ := st.GetReminder(1)
	if rem.Owner != "agent:oc:ses_a" || rem.OwnerLabel != "Сессия А" {
		t.Fatalf("reminder owner = %q/%q", rem.Owner, rem.OwnerLabel)
	}

	// Snoozing a task reminder keeps task.remind_at in sync.
	snoozedUntil := remind.Add(30 * time.Minute)
	if _, err := st.SnoozeReminder(rem.ID, snoozedUntil); err != nil {
		t.Fatal(err)
	}
	gotTask, _ := st.GetTask(task.ID)
	if gotTask.RemindAt == nil || !gotTask.RemindAt.Equal(snoozedUntil) {
		t.Fatalf("task remind_at after snooze = %v, want %v", gotTask.RemindAt, snoozedUntil)
	}

	// Completing the repeating task copies owner and label to the next occurrence and its reminder.
	if _, err := st.CompleteTask(task.ID, now); err != nil {
		t.Fatal(err)
	}
	todos, _ := st.ListTodos()
	if len(todos) != 1 || todos[0].Owner != "agent:oc:ses_a" || todos[0].OwnerLabel != "Сессия А" {
		t.Fatalf("next occurrence = %+v", todos)
	}
	nextRem, err := st.PendingTaskReminder(todos[0].ID)
	if err != nil || nextRem == nil || nextRem.Owner != "agent:oc:ses_a" || nextRem.OwnerLabel != "Сессия А" {
		t.Fatalf("next reminder = %+v, %v", nextRem, err)
	}
	// Snoozing the current firing must not change the reminder's rule for the
	// next occurrence: it stays one hour before the 18:00 deadline.
	wantNextRemind := remind.AddDate(0, 0, 1)
	if !nextRem.FireAt.Equal(wantNextRemind) {
		t.Fatalf("next reminder fire = %v, want %v", nextRem.FireAt, wantNextRemind)
	}
}

func TestOwnershipRepeatingEventAndEventReminderUpdates(t *testing.T) {
	st := newTestStore(t)
	now := msk(t, 2026, 12, 14, 9, 0)
	start := msk(t, 2026, 12, 14, 10, 0)
	ev, err := st.CreateEvent(EventInput{
		Title: "Планёрка", StartAt: start, RemindBeforeMinutes: ptrInt(10), Repeat: "daily",
		Owner: "agent:oc:ses_a", OwnerLabel: "Сессия А",
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if ev.Owner != "agent:oc:ses_a" || ev.OwnerLabel != "Сессия А" {
		t.Fatalf("event owner = %q/%q", ev.Owner, ev.OwnerLabel)
	}
	created, err := st.GenerateNextOccurrences(start)
	if err != nil || len(created) != 1 {
		t.Fatalf("generated = %+v, %v", created, err)
	}
	next := created[0]
	if next.Owner != "agent:oc:ses_a" || next.OwnerLabel != "Сессия А" {
		t.Fatalf("next event owner = %q/%q", next.Owner, next.OwnerLabel)
	}
	nextRem, err := st.PendingEventReminder(next.ID)
	if err != nil || nextRem == nil || nextRem.Owner != "agent:oc:ses_a" || nextRem.OwnerLabel != "Сессия А" {
		t.Fatalf("next event reminder = %+v, %v", nextRem, err)
	}

	// UpdateReminder on an event reminder must be before start and syncs remind_before_minutes.
	rem, _ := st.PendingEventReminder(ev.ID)
	newFire := start.Add(-30 * time.Minute)
	updated, err := st.UpdateReminder(rem.ID, ReminderPatch{FireAt: &newFire}, now)
	if err != nil {
		t.Fatal(err)
	}
	if !updated.FireAt.Equal(newFire) || updated.Status != ReminderPending {
		t.Fatalf("updated reminder = %+v", updated)
	}
	gotEv, _ := st.GetEvent(ev.ID)
	if gotEv.RemindBeforeMinutes == nil || *gotEv.RemindBeforeMinutes != 30 {
		t.Fatalf("event remind_before = %v", gotEv.RemindBeforeMinutes)
	}
	if _, err := st.UpdateReminder(rem.ID, ReminderPatch{FireAt: ptrTime(start.Add(time.Minute))}, now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("event reminder after start err = %v", err)
	}
	if _, err := st.UpdateReminder(rem.ID, ReminderPatch{Text: ptrStr("нельзя")}, now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("attached reminder text err = %v", err)
	}
	if _, err := st.UpdateReminder(rem.ID, ReminderPatch{FireAt: ptrTime(now.Add(-time.Hour))}, now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("past reminder err = %v", err)
	}

	// CancelReminder clears the parent field.
	if err := st.CancelReminder(rem.ID); err != nil {
		t.Fatal(err)
	}
	gotEv, _ = st.GetEvent(ev.ID)
	if gotEv.RemindBeforeMinutes != nil {
		t.Fatalf("event remind_before not cleared: %v", *gotEv.RemindBeforeMinutes)
	}
	if _, err := st.UpdateReminder(rem.ID, ReminderPatch{FireAt: &newFire}, now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("cancelled update err = %v", err)
	}

	// UpdateEvent can change repeat.
	weekly := "weekly"
	gotEv, err = st.UpdateEvent(ev.ID, EventPatch{Repeat: &weekly}, now)
	if err != nil || gotEv.Repeat != "weekly" {
		t.Fatalf("event repeat = %+v, %v", gotEv, err)
	}
	bad := "hourly"
	if _, err := st.UpdateEvent(ev.ID, EventPatch{Repeat: &bad}, now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad repeat err = %v", err)
	}
	if _, err := st.UpdateEvent(999, EventPatch{Repeat: &weekly}, now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing event err = %v", err)
	}
}

func TestOwnershipStandaloneReminderAndTaskReminderUpdates(t *testing.T) {
	st := newTestStore(t)
	now := msk(t, 2026, 12, 14, 10, 0)

	rem, err := st.CreateReminderOwned("напомнить", now.Add(time.Hour), "agent:oc:ses_a", "Сессия А", now)
	if err != nil {
		t.Fatal(err)
	}
	if rem.Owner != "agent:oc:ses_a" || rem.OwnerLabel != "Сессия А" {
		t.Fatalf("standalone owner = %q/%q", rem.Owner, rem.OwnerLabel)
	}
	// A sent standalone reminder edited to a new time becomes pending again.
	if err := st.MarkReminderSent(rem.ID, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	newText := "  новое напоминание "
	newTime := now.Add(2 * time.Hour)
	updated, err := st.UpdateReminder(rem.ID, ReminderPatch{Text: &newText, FireAt: &newTime}, now)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Text != "новое напоминание" || !updated.FireAt.Equal(newTime) || updated.Status != ReminderPending || updated.SentAt != nil || updated.Attempts != 0 {
		t.Fatalf("updated standalone = %+v", updated)
	}
	if updated.Owner != "agent:oc:ses_a" || updated.OwnerLabel != "Сессия А" {
		t.Fatalf("owner changed: %+v", updated)
	}
	if _, err := st.UpdateReminder(rem.ID, ReminderPatch{Text: ptrStr("  ")}, now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty text err = %v", err)
	}
	if _, err := st.UpdateReminder(rem.ID, ReminderPatch{}, now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty patch err = %v", err)
	}
	if _, err := st.UpdateReminder(999, ReminderPatch{Text: ptrStr("x")}, now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing reminder err = %v", err)
	}

	// A task reminder keeps tasks.remind_at in sync; cancelling clears it; texts cannot be edited.
	due := now.Add(3 * time.Hour)
	remind := now.Add(2*time.Hour + 30*time.Minute)
	task, _ := st.CreateTask(TaskInput{Title: "Задача", DueAt: &due, RemindAt: &remind, Owner: "agent:oc:ses_a", OwnerLabel: "Сессия А"}, now)
	taskRem, _ := st.PendingTaskReminder(task.ID)
	moved := now.Add(90 * time.Minute)
	if _, err := st.UpdateReminder(taskRem.ID, ReminderPatch{FireAt: &moved}, now); err != nil {
		t.Fatal(err)
	}
	gotTask, _ := st.GetTask(task.ID)
	if gotTask.RemindAt == nil || !gotTask.RemindAt.Equal(moved) {
		t.Fatalf("task remind_at = %v, want %v", gotTask.RemindAt, moved)
	}
	if _, err := st.UpdateReminder(taskRem.ID, ReminderPatch{Text: ptrStr("нельзя")}, now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("task reminder text err = %v", err)
	}
	if err := st.CancelReminder(taskRem.ID); err != nil {
		t.Fatal(err)
	}
	gotTask, _ = st.GetTask(task.ID)
	if gotTask.RemindAt != nil {
		t.Fatalf("task remind_at not cleared: %v", *gotTask.RemindAt)
	}
}
