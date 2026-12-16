package mcpserver

import "testing"

func TestCriticalTaskAutoReminderViaMCP(t *testing.T) {
	e := newMCPEnv(t)
	var out struct {
		Task     TaskView      `json:"task"`
		Reminder *ReminderView `json:"reminder"`
	}
	decodeResult(t, e.call(t, "add_task", map[string]any{
		"title": "Критичная", "due_at": "2026-12-15 18:00", "priority": 2,
	}), &out)
	if out.Reminder == nil || out.Reminder.FireAt != "2026-12-15T18:00:00+03:00" || !out.Reminder.TaskDue {
		t.Fatalf("critical task auto reminder = %+v", out.Reminder)
	}
	// Lowering priority cancels the automatic deadline reminder.
	decodeResult(t, e.call(t, "update_task", map[string]any{"id": out.Task.ID, "priority": 1}), &out)
	if out.Reminder != nil {
		t.Fatalf("auto reminder after lowering priority = %+v", out.Reminder)
	}
	// Date-only critical task has no separate deadline reminder (it is in the digest).
	decodeResult(t, e.call(t, "add_task", map[string]any{
		"title": "Критичная без времени", "due_at": "2026-12-16", "priority": 2,
	}), &out)
	if out.Reminder != nil {
		t.Fatalf("date-only critical task got reminder: %+v", out.Reminder)
	}
}
