package mcpserver

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ignat/telegram-schedule/internal/opencode/opencodetest"
	"github.com/ignat/telegram-schedule/internal/store"
)

func ptrInt(v int) *int { return &v }

func callAs(t *testing.T, e *mcpEnv, sessionID, name string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var params *mcp.CallToolParams
	if sessionID == "" {
		params = &mcp.CallToolParams{Name: name, Arguments: args}
	} else {
		params = &mcp.CallToolParams{Name: name, Arguments: args, Meta: mcp.Meta{"ai.opencode/sessionID": sessionID}}
	}
	res, err := e.session.CallTool(ctx, params)
	if err != nil {
		t.Fatalf("CallTool(%s): %v", name, err)
	}
	return res
}

func newOwnershipEnv(t *testing.T) (*mcpEnv, *opencodetest.FakeResolver) {
	t.Helper()
	resolver := opencodetest.NewFakeResolver()
	resolver.Set("ses_a", "Агент А — напоминания")
	resolver.Set("ses_b", "Агент Б — учёба")
	e := newMCPEnvWithResolver(t, resolver)
	return e, resolver
}

func TestOwnershipSessionOwnerAndLabel(t *testing.T) {
	e, resolver := newOwnershipEnv(t)

	var out struct {
		Task     TaskView      `json:"task"`
		Reminder *ReminderView `json:"reminder"`
	}
	decodeResult(t, callAs(t, e, "ses_a", "add_task", map[string]any{
		"title": "Задача агента А", "due_at": "2026-12-15", "remind_at": "2026-12-15 09:00",
	}), &out)
	if out.Task.OwnerType != "agent" || out.Task.OwnerLabel != "Агент А — напоминания" || !out.Task.CanEdit {
		t.Fatalf("task view = %+v", out.Task)
	}
	if out.Reminder == nil || out.Reminder.OwnerType != "agent" || out.Reminder.OwnerLabel != "Агент А — напоминания" || !out.Reminder.CanEdit {
		t.Fatalf("reminder view = %+v", out.Reminder)
	}
	stored, err := e.st.GetTask(out.Task.ID)
	if err != nil || stored.Owner != "agent:oc:ses_a" || stored.OwnerLabel != "Агент А — напоминания" {
		t.Fatalf("stored task = %+v, %v", stored, err)
	}
	if resolver.Calls() == 0 {
		t.Fatal("resolver was not called for owner label")
	}

	// Agent B sees the card but cannot edit it.
	var todos todosResult
	decodeResult(t, callAs(t, e, "ses_b", "list_todos", nil), &todos)
	if len(todos.Tasks) != 1 || todos.Tasks[0].OwnerLabel != "Агент А — напоминания" || todos.Tasks[0].CanEdit {
		t.Fatalf("todos as B = %+v", todos.Tasks)
	}
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"update_task", map[string]any{"id": 1, "title": "чужое"}},
		{"complete_task", map[string]any{"id": 1}},
		{"delete_task", map[string]any{"id": 1}},
		{"snooze_reminder", map[string]any{"id": 1, "minutes": 5}},
		{"update_reminder", map[string]any{"id": 1, "at": "2026-12-15 10:00"}},
		{"cancel_reminder", map[string]any{"id": 1}},
	} {
		res := callAs(t, e, "ses_b", tc.name, tc.args)
		if !res.IsError || !strings.Contains(resultText(t, res), "access denied") {
			t.Fatalf("%s as B = IsError %v: %s", tc.name, res.IsError, resultText(t, res))
		}
	}
	// The card is unchanged.
	after, _ := e.st.GetTask(1)
	if after.Title != "Задача агента А" || after.Status != store.TaskOpen {
		t.Fatalf("card modified by B: %+v", after)
	}
	remAfter, _ := e.st.GetReminder(1)
	if remAfter.Status != store.ReminderPending {
		t.Fatalf("reminder modified by B: %+v", remAfter)
	}

	// Owner A can edit, snooze and complete own card.
	decodeResult(t, callAs(t, e, "ses_a", "update_task", map[string]any{"id": 1, "title": "Задача агента А (обновлено)", "priority": 2}), &out)
	if out.Task.Title != "Задача агента А (обновлено)" || out.Task.Priority != 2 || !out.Task.CanEdit {
		t.Fatalf("updated by A = %+v", out.Task)
	}
	var remOut struct {
		Reminder ReminderView `json:"reminder"`
	}
	decodeResult(t, callAs(t, e, "ses_a", "update_reminder", map[string]any{"id": 1, "at": "2026-12-15 11:00"}), &remOut)
	if remOut.Reminder.FireAt != "2026-12-15T11:00:00+03:00" || !remOut.Reminder.CanEdit {
		t.Fatalf("updated reminder = %+v", remOut.Reminder)
	}
	gotTask, _ := e.st.GetTask(1)
	if gotTask.RemindAt == nil || gotTask.RemindAt.In(e.loc).Format("15:04") != "11:00" {
		t.Fatalf("task remind_at not synced: %+v", gotTask)
	}
	decodeResult(t, callAs(t, e, "ses_a", "snooze_reminder", map[string]any{"id": 1, "minutes": 15}), &remOut)
	if remOut.Reminder.Status != "pending" || remOut.Reminder.FireAt != "2026-12-14T10:15:00+03:00" {
		t.Fatalf("snoozed reminder = %+v", remOut.Reminder)
	}
	decodeResult(t, callAs(t, e, "ses_a", "complete_task", map[string]any{"id": 1}), &out)
	if out.Task.Status != "done" || !out.Task.CanEdit {
		t.Fatalf("completed by A = %+v", out.Task)
	}
}

func TestAgentCannotModifyUserCards(t *testing.T) {
	e, _ := newOwnershipEnv(t)
	// Cards created without an owner are user-owned (as if created in Telegram).
	due := mskAt(t, 2026, 12, 15, 18, 0)
	task, err := e.st.CreateTask(store.TaskInput{Title: "Задача пользователя", DueAt: &due, RemindAt: &due}, e.now)
	if err != nil {
		t.Fatal(err)
	}
	ev, err := e.st.CreateEvent(store.EventInput{Title: "Событие пользователя", StartAt: mskAt(t, 2026, 12, 15, 10, 0), RemindBeforeMinutes: ptrInt(10)}, e.now)
	if err != nil {
		t.Fatal(err)
	}
	rem, err := e.st.CreateReminder("Напоминание пользователя", mskAt(t, 2026, 12, 15, 12, 0), e.now)
	if err != nil {
		t.Fatal(err)
	}
	taskRem, _ := e.st.PendingTaskReminder(task.ID)
	eventRem, _ := e.st.PendingEventReminder(ev.ID)

	var todos todosResult
	decodeResult(t, callAs(t, e, "ses_a", "list_todos", nil), &todos)
	if len(todos.Tasks) != 1 || todos.Tasks[0].OwnerType != "user" || todos.Tasks[0].OwnerLabel != "" || todos.Tasks[0].CanEdit {
		t.Fatalf("user task view = %+v", todos.Tasks)
	}
	var ag agendaResult
	decodeResult(t, callAs(t, e, "ses_a", "list_agenda", nil), &ag)
	if len(ag.Events) != 1 || ag.Events[0].OwnerType != "user" || ag.Events[0].CanEdit {
		t.Fatalf("user event view = %+v", ag.Events)
	}
	if len(ag.StandaloneReminders) != 1 || ag.StandaloneReminders[0].OwnerType != "user" || ag.StandaloneReminders[0].CanEdit {
		t.Fatalf("user reminder view = %+v", ag.StandaloneReminders)
	}

	attempts := []struct {
		name string
		args map[string]any
	}{
		{"update_task", map[string]any{"id": task.ID, "title": "нельзя"}},
		{"complete_task", map[string]any{"id": task.ID}},
		{"delete_task", map[string]any{"id": task.ID}},
		{"update_event", map[string]any{"id": ev.ID, "title": "нельзя"}},
		{"cancel_event", map[string]any{"id": ev.ID}},
		{"snooze_reminder", map[string]any{"id": rem.ID, "minutes": 5}},
		{"update_reminder", map[string]any{"id": rem.ID, "text": "нельзя"}},
		{"cancel_reminder", map[string]any{"id": rem.ID}},
		{"snooze_reminder", map[string]any{"id": taskRem.ID, "minutes": 5}},
		{"cancel_reminder", map[string]any{"id": eventRem.ID}},
	}
	for _, tc := range attempts {
		res := callAs(t, e, "ses_a", tc.name, tc.args)
		if !res.IsError || !strings.Contains(resultText(t, res), "created by the user") {
			t.Fatalf("%s on user card = IsError %v: %s", tc.name, res.IsError, resultText(t, res))
		}
	}
	// Nothing changed.
	gotTask, _ := e.st.GetTask(task.ID)
	gotEv, _ := e.st.GetEvent(ev.ID)
	gotRem, _ := e.st.GetReminder(rem.ID)
	if gotTask.Status != store.TaskOpen || gotTask.Title != "Задача пользователя" || gotEv.Status != store.EventScheduled || gotEv.Title != "Событие пользователя" || gotRem.Status != store.ReminderPending || gotRem.Text != "Напоминание пользователя" {
		t.Fatalf("user cards changed: %+v %+v %+v", gotTask, gotEv, gotRem)
	}
}

func TestUpdateEventToolAndOwnership(t *testing.T) {
	e, _ := newOwnershipEnv(t)
	var evOut struct {
		Event    EventView     `json:"event"`
		Reminder *ReminderView `json:"reminder"`
	}
	decodeResult(t, callAs(t, e, "ses_a", "add_event", map[string]any{
		"title": "Врач", "start_at": "2026-12-15 10:00", "end_at": "2026-12-15 11:00", "remind_before_minutes": 15,
	}), &evOut)
	if evOut.Event.OwnerLabel != "Агент А — напоминания" || !evOut.Event.CanEdit {
		t.Fatalf("created event = %+v", evOut.Event)
	}
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"update_event", map[string]any{"id": 1, "title": "чужое"}},
		{"cancel_event", map[string]any{"id": 1}},
	} {
		res := callAs(t, e, "ses_b", tc.name, tc.args)
		if !res.IsError || !strings.Contains(resultText(t, res), "access denied") {
			t.Fatalf("%s as B: %v %s", tc.name, res.IsError, resultText(t, res))
		}
	}

	// Update every field as the owner.
	decodeResult(t, callAs(t, e, "ses_a", "update_event", map[string]any{
		"id": 1, "title": "Врач (перенос)", "notes": "взять полис",
		"start_at": "2026-12-16 12:00", "end_at": "2026-12-16 13:30",
		"remind_before_minutes": 60, "repeat": "weekly",
	}), &evOut)
	ev := evOut.Event
	if ev.Title != "Врач (перенос)" || ev.Notes != "взять полис" || ev.StartAt != "2026-12-16T12:00:00+03:00" || ev.EndAt != "2026-12-16T13:30:00+03:00" || ev.RemindBeforeMinutes == nil || *ev.RemindBeforeMinutes != 60 || ev.Repeat != "weekly" || ev.AllDay {
		t.Fatalf("updated event = %+v", ev)
	}
	if evOut.Reminder == nil || evOut.Reminder.FireAt != "2026-12-16T11:00:00+03:00" {
		t.Fatalf("updated event reminder = %+v", evOut.Reminder)
	}

	// Clear reminder and end; change repeat and make all-day.
	decodeResult(t, callAs(t, e, "ses_a", "update_event", map[string]any{"id": 1, "clear_remind": true, "clear_end": true, "repeat": ""}), &evOut)
	ev = evOut.Event
	if evOut.Reminder != nil || ev.RemindBeforeMinutes != nil || ev.EndAt != "" || ev.Repeat != "" {
		t.Fatalf("cleared event = %+v reminder=%+v", ev, evOut.Reminder)
	}
	decodeResult(t, callAs(t, e, "ses_a", "update_event", map[string]any{"id": 1, "start_at": "2026-12-20", "remind_before_minutes": 30}), &evOut)
	ev = evOut.Event
	if !ev.AllDay || ev.StartAt != "2026-12-20T00:00:00+03:00" || evOut.Reminder == nil || evOut.Reminder.FireAt != "2026-12-19T23:30:00+03:00" {
		t.Fatalf("all-day updated event = %+v reminder=%+v", ev, evOut.Reminder)
	}
	// Switching back to a timed start resets all_day.
	decodeResult(t, callAs(t, e, "ses_a", "update_event", map[string]any{"id": 1, "start_at": "2026-12-20 10:00"}), &evOut)
	if evOut.Event.AllDay || evOut.Event.StartAt != "2026-12-20T10:00:00+03:00" {
		t.Fatalf("timed event after all-day = %+v", evOut.Event)
	}

	// Validation errors.
	expectToolError(t, callAs(t, e, "ses_a", "update_event", map[string]any{"id": 1, "start_at": "2026-12-13 10:00"}), "future")
	expectToolError(t, callAs(t, e, "ses_a", "update_event", map[string]any{"id": 1, "start_at": "2026-12-13"}), "past")
	expectToolError(t, callAs(t, e, "ses_a", "update_event", map[string]any{"id": 1, "end_at": "2026-12-20 11:00", "clear_end": true}), "not both")
	expectToolError(t, callAs(t, e, "ses_a", "update_event", map[string]any{"id": 1, "remind_before_minutes": 5, "clear_remind": true}), "not both")
	expectToolError(t, callAs(t, e, "ses_a", "update_event", map[string]any{"id": 1, "repeat": "hourly"}), "repeat")
	expectToolError(t, callAs(t, e, "ses_a", "update_event", map[string]any{"id": 1, "end_at": "2026-12-20 09:00"}), "after start")
	expectToolError(t, callAs(t, e, "ses_a", "update_event", map[string]any{"id": 999, "title": "x"}), "not found")

	// Cancel own event; further updates fail.
	decodeResult(t, callAs(t, e, "ses_a", "cancel_event", map[string]any{"id": 1}), &evOut)
	if evOut.Event.Status != "cancelled" {
		t.Fatalf("cancelled = %+v", evOut.Event)
	}
	expectToolError(t, callAs(t, e, "ses_a", "update_event", map[string]any{"id": 1, "title": "x"}), "cancelled")
}

func TestReminderToolsOwnershipAndValidation(t *testing.T) {
	e, _ := newOwnershipEnv(t)
	var out struct {
		Reminder ReminderView `json:"reminder"`
	}
	decodeResult(t, callAs(t, e, "ses_a", "add_reminder", map[string]any{"text": "исходный текст", "at": "2026-12-14 12:00"}), &out)
	if out.Reminder.OwnerLabel != "Агент А — напоминания" || !out.Reminder.CanEdit {
		t.Fatalf("created reminder = %+v", out.Reminder)
	}
	// Edit text and time of own standalone reminder.
	decodeResult(t, callAs(t, e, "ses_a", "update_reminder", map[string]any{"id": 1, "text": "новый текст", "at": "2026-12-14 13:00"}), &out)
	if out.Reminder.Text != "новый текст" || out.Reminder.FireAt != "2026-12-14T13:00:00+03:00" || out.Reminder.Status != "pending" {
		t.Fatalf("updated reminder = %+v", out.Reminder)
	}
	// Validation.
	expectToolError(t, callAs(t, e, "ses_a", "update_reminder", map[string]any{"id": 1}), "text and/or at")
	expectToolError(t, callAs(t, e, "ses_a", "update_reminder", map[string]any{"id": 1, "at": "2026-12-14 09:00"}), "future")
	expectToolError(t, callAs(t, e, "ses_a", "update_reminder", map[string]any{"id": 1, "text": "   "}), "required")
	expectToolError(t, callAs(t, e, "ses_a", "update_reminder", map[string]any{"id": 999, "text": "x"}), "not found")

	// Agent B is denied.
	res := callAs(t, e, "ses_b", "update_reminder", map[string]any{"id": 1, "text": "чужое"})
	if !res.IsError || !strings.Contains(resultText(t, res), "access denied") {
		t.Fatalf("update_reminder as B: %v %s", res.IsError, resultText(t, res))
	}
	res = callAs(t, e, "ses_b", "cancel_reminder", map[string]any{"id": 1})
	if !res.IsError || !strings.Contains(resultText(t, res), "access denied") {
		t.Fatalf("cancel_reminder as B: %v %s", res.IsError, resultText(t, res))
	}

	// Cancel own reminder; update after cancel is rejected.
	decodeResult(t, callAs(t, e, "ses_a", "cancel_reminder", map[string]any{"id": 1}), &out)
	if out.Reminder.Status != "cancelled" {
		t.Fatalf("cancelled reminder = %+v", out.Reminder)
	}
	expectToolError(t, callAs(t, e, "ses_a", "update_reminder", map[string]any{"id": 1, "text": "x"}), "cancelled")
	expectToolError(t, callAs(t, e, "ses_a", "snooze_reminder", map[string]any{"id": 1, "minutes": 5}), "cannot be snoozed")

	// Event reminder edit must stay before start.
	var evOut struct {
		Event    EventView     `json:"event"`
		Reminder *ReminderView `json:"reminder"`
	}
	decodeResult(t, callAs(t, e, "ses_a", "add_event", map[string]any{"title": "Созвон", "start_at": "2026-12-15 10:00", "remind_before_minutes": 15}), &evOut)
	rid := evOut.Reminder.ID
	expectToolError(t, callAs(t, e, "ses_a", "update_reminder", map[string]any{"id": rid, "text": "нельзя"}), "follows")
	decodeResult(t, callAs(t, e, "ses_a", "update_reminder", map[string]any{"id": rid, "at": "2026-12-15 09:00"}), &out)
	if out.Reminder.FireAt != "2026-12-15T09:00:00+03:00" {
		t.Fatalf("event reminder updated = %+v", out.Reminder)
	}
	gotEv, _ := e.st.GetEvent(evOut.Event.ID)
	if gotEv.RemindBeforeMinutes == nil || *gotEv.RemindBeforeMinutes != 60 {
		t.Fatalf("event remind_before = %v", gotEv.RemindBeforeMinutes)
	}
	expectToolError(t, callAs(t, e, "ses_a", "update_reminder", map[string]any{"id": rid, "at": "2026-12-15 10:30"}), "before the event start")
}

func TestOwnershipResolverFailureAndClientFallback(t *testing.T) {
	resolver := opencodetest.NewFakeResolver()
	resolver.SetError(errors.New("opencode is down"))
	e := newMCPEnvWithResolver(t, resolver)

	// Creation must succeed even when the title cannot be resolved.
	var out struct {
		Task TaskView `json:"task"`
	}
	decodeResult(t, callAs(t, e, "ses_no_title", "add_task", map[string]any{"title": "Без названия"}), &out)
	if out.Task.OwnerType != "agent" || out.Task.OwnerLabel != "" || !out.Task.CanEdit {
		t.Fatalf("task with unresolved title = %+v", out.Task)
	}
	stored, _ := e.st.GetTask(out.Task.ID)
	if stored.Owner != "agent:oc:ses_no_title" || stored.OwnerLabel != "" {
		t.Fatalf("stored = %+v", stored)
	}
	// Same session can still edit its card.
	decodeResult(t, callAs(t, e, "ses_no_title", "update_task", map[string]any{"id": out.Task.ID, "title": "Обновлено"}), &out)
	if out.Task.Title != "Обновлено" {
		t.Fatalf("update failed = %+v", out.Task)
	}

	// Calls without _meta use clientInfo.name as owner ("test-client" for this env).
	var clientOut struct {
		Task TaskView `json:"task"`
	}
	decodeResult(t, callAs(t, e, "", "add_task", map[string]any{"title": "Клиентская задача"}), &clientOut)
	if clientOut.Task.OwnerType != "agent" || clientOut.Task.OwnerLabel != "MCP-клиент test-client" || !clientOut.Task.CanEdit {
		t.Fatalf("client fallback task = %+v", clientOut.Task)
	}
	decodeResult(t, callAs(t, e, "", "update_task", map[string]any{"id": clientOut.Task.ID, "title": "Клиентская (обновлено)"}), &clientOut)
	if clientOut.Task.Title != "Клиентская (обновлено)" {
		t.Fatalf("client update = %+v", clientOut.Task)
	}
	// An OpenCode session cannot edit a card of the fallback client and vice versa.
	res := callAs(t, e, "ses_no_title", "update_task", map[string]any{"id": clientOut.Task.ID, "title": "нельзя"})
	if !res.IsError || !strings.Contains(resultText(t, res), "access denied") {
		t.Fatalf("session editing client card: %v %s", res.IsError, resultText(t, res))
	}
	res = callAs(t, e, "", "update_task", map[string]any{"id": out.Task.ID, "title": "нельзя"})
	if !res.IsError || !strings.Contains(resultText(t, res), "access denied") {
		t.Fatalf("client editing session card: %v %s", res.IsError, resultText(t, res))
	}
}

func TestOwnershipRepeatingTaskViaMCP(t *testing.T) {
	e, _ := newOwnershipEnv(t)
	var out struct {
		Task     TaskView      `json:"task"`
		Reminder *ReminderView `json:"reminder"`
	}
	decodeResult(t, callAs(t, e, "ses_a", "add_task", map[string]any{
		"title": "Ежедневная зарядка", "due_at": "2026-12-14 18:00", "remind_at": "2026-12-14 17:00", "repeat": "daily",
	}), &out)
	e.now = mskAt(t, 2026, 12, 14, 10, 30)
	decodeResult(t, callAs(t, e, "ses_a", "complete_task", map[string]any{"id": out.Task.ID}), &out)
	var todos todosResult
	decodeResult(t, callAs(t, e, "ses_a", "list_todos", nil), &todos)
	if len(todos.Tasks) != 1 || todos.Tasks[0].OwnerLabel != "Агент А — напоминания" || !todos.Tasks[0].CanEdit {
		t.Fatalf("next occurrence = %+v", todos.Tasks)
	}
	nextRem, _ := e.st.PendingTaskReminder(todos.Tasks[0].ID)
	if nextRem == nil || nextRem.Owner != "agent:oc:ses_a" || nextRem.OwnerLabel != "Агент А — напоминания" {
		t.Fatalf("next reminder owner = %+v", nextRem)
	}
	// Another agent still cannot complete the next occurrence.
	res := callAs(t, e, "ses_b", "complete_task", map[string]any{"id": todos.Tasks[0].ID})
	if !res.IsError || !strings.Contains(resultText(t, res), "access denied") {
		t.Fatalf("B completing A's next occurrence: %v %s", res.IsError, resultText(t, res))
	}
}
