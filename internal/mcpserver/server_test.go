package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ignat/telegram-schedule/internal/opencode"
	"github.com/ignat/telegram-schedule/internal/store"
)

const testToken = "test-mcp-token"

type bearerTransport struct{ token string }

func (t bearerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	r := req.Clone(req.Context())
	r.Header.Set("Authorization", "Bearer "+t.token)
	return http.DefaultTransport.RoundTrip(r)
}

type mcpEnv struct {
	st      *store.Store
	server  *Server
	httpSrv *httptest.Server
	session *mcp.ClientSession
	now     time.Time
	loc     *time.Location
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

func newMCPEnv(t *testing.T) *mcpEnv {
	t.Helper()
	return newMCPEnvWithResolver(t, nil)
}

func newMCPEnvWithResolver(t *testing.T, resolver opencode.Resolver) *mcpEnv {
	t.Helper()
	loc := testLoc(t)
	st, err := store.Open(filepath.Join(t.TempDir(), "schedule.db"), loc)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	e := &mcpEnv{st: st, now: mskAt(t, 2026, 12, 14, 10, 0), loc: loc}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	e.server = New(st, testToken, resolver, func() time.Time { return e.now }, logger)
	e.httpSrv = httptest.NewServer(e.server.Handler())
	t.Cleanup(e.httpSrv.Close)

	transport := &mcp.StreamableClientTransport{
		Endpoint:   e.httpSrv.URL + "/mcp",
		HTTPClient: &http.Client{Transport: bearerTransport{token: testToken}},
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0.1.0"}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { session.Close() })
	e.session = session
	return e
}

func (e *mcpEnv) call(t *testing.T, name string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res, err := e.session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("CallTool(%s): %v", name, err)
	}
	return res
}

func decodeResult(t *testing.T, res *mcp.CallToolResult, out any) {
	t.Helper()
	if res.IsError {
		t.Fatalf("tool returned error: %s", resultText(t, res))
	}
	text := resultText(t, res)
	// Zero the destination first: tests reuse output variables and omitted
	// optional fields must not keep stale values from a previous call.
	rv := reflect.ValueOf(out)
	if rv.Kind() == reflect.Pointer && !rv.IsNil() {
		rv.Elem().Set(reflect.Zero(rv.Elem().Type()))
	}
	if err := json.Unmarshal([]byte(text), out); err != nil {
		t.Fatalf("decode tool result %q: %v", text, err)
	}
}

func resultText(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	if len(res.Content) == 0 {
		t.Fatal("empty tool result content")
	}
	tc, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("content type = %T", res.Content[0])
	}
	return tc.Text
}

func expectToolError(t *testing.T, res *mcp.CallToolResult, contains string) {
	t.Helper()
	if !res.IsError {
		t.Fatalf("expected tool error containing %q, got success: %s", contains, resultText(t, res))
	}
	if !strings.Contains(resultText(t, res), contains) {
		t.Fatalf("tool error = %q, want containing %q", resultText(t, res), contains)
	}
}

func TestInitializeHasNoInstructions(t *testing.T) {
	e := newMCPEnv(t)

	// The official client session must not receive server instructions.
	initRes := e.session.InitializeResult()
	if initRes == nil {
		t.Fatal("missing InitializeResult")
	}
	if initRes.Instructions != "" {
		t.Fatalf("server returned instructions: %q", initRes.Instructions)
	}

	// Raw initialize request must not contain an "instructions" field at all.
	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"raw","version":"1"}}}`
	req, err := http.NewRequest(http.MethodPost, e.httpSrv.URL+"/mcp", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+testToken)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("initialize status = %d body=%s", resp.StatusCode, raw)
	}
	var env struct {
		Result map[string]json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("decode initialize response %s: %v", raw, err)
	}
	if _, exists := env.Result["instructions"]; exists {
		t.Fatalf("raw initialize result contains instructions: %s", raw)
	}
	if _, exists := env.Result["serverInfo"]; !exists {
		t.Fatalf("raw initialize result missing serverInfo: %s", raw)
	}
}

func TestBearerAuthAndHealth(t *testing.T) {
	e := newMCPEnv(t)
	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"raw","version":"1"}}}`

	post := func(auth string) int {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, e.httpSrv.URL+"/mcp", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp.StatusCode
	}

	if code := post(""); code != http.StatusUnauthorized {
		t.Fatalf("no auth status = %d, want 401", code)
	}
	if code := post("Bearer wrong"); code != http.StatusUnauthorized {
		t.Fatalf("wrong auth status = %d, want 401", code)
	}
	if code := post("Basic " + testToken); code != http.StatusUnauthorized {
		t.Fatalf("basic auth status = %d, want 401", code)
	}
	if code := post("Bearer " + testToken); code != http.StatusOK {
		t.Fatalf("valid auth status = %d, want 200", code)
	}

	resp, err := http.Get(e.httpSrv.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("healthz = %d", resp.StatusCode)
	}

	// Unknown path is not served.
	resp2, err := http.Get(e.httpSrv.URL + "/other")
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown path = %d", resp2.StatusCode)
	}
}

func TestToolsListed(t *testing.T) {
	e := newMCPEnv(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res, err := e.session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range res.Tools {
		names = append(names, tool.Name)
		if tool.Description == "" {
			t.Fatalf("tool %s has empty description", tool.Name)
		}
		if tool.InputSchema == nil {
			t.Fatalf("tool %s has no input schema", tool.Name)
		}
	}
	sort.Strings(names)
	want := []string{"add_event", "add_reminder", "add_task", "cancel_event", "cancel_reminder", "complete_task", "delete_task", "get_now", "list_agenda", "list_events", "list_todos", "snooze_reminder", "update_event", "update_reminder", "update_task"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("tools = %v, want %v", names, want)
	}
}

func TestAddReminderAndSnooze(t *testing.T) {
	e := newMCPEnv(t)

	var out struct {
		Reminder ReminderView `json:"reminder"`
	}
	decodeResult(t, e.call(t, "add_reminder", map[string]any{"text": "выключить духовку", "at": "2026-12-14T10:15:00+03:00"}), &out)
	if out.Reminder.ID == 0 || out.Reminder.FireAt != "2026-12-14T10:15:00+03:00" || out.Reminder.Status != "pending" || out.Reminder.Kind != "standalone" || out.Reminder.Text != "выключить духовку" {
		t.Fatalf("reminder = %+v", out.Reminder)
	}
	// It is now stored and due at the requested moment.
	if due, _ := e.st.DueReminders(mskAt(t, 2026, 12, 14, 10, 15)); len(due) != 1 || due[0].ID != out.Reminder.ID {
		t.Fatalf("stored reminder not due: %+v", due)
	}

	// Local Moscow time without an offset is accepted.
	decodeResult(t, e.call(t, "add_reminder", map[string]any{"text": "позвонить", "at": "2026-12-14 11:00"}), &out)
	if out.Reminder.FireAt != "2026-12-14T11:00:00+03:00" {
		t.Fatalf("local time reminder = %+v", out.Reminder)
	}

	// Validation errors.
	expectToolError(t, e.call(t, "add_reminder", map[string]any{"text": "past", "at": "2026-12-14 09:59"}), "future")
	expectToolError(t, e.call(t, "add_reminder", map[string]any{"text": "date only", "at": "2026-12-15"}), "must include hours")
	expectToolError(t, e.call(t, "add_reminder", map[string]any{"text": "   ", "at": "2026-12-15 10:00"}), "required")
	expectToolError(t, e.call(t, "add_reminder", map[string]any{"text": "bad", "at": "завтра"}), "cannot parse time")

	// Snooze by minutes.
	decodeResult(t, e.call(t, "snooze_reminder", map[string]any{"id": 1, "minutes": 10}), &out)
	if out.Reminder.FireAt != "2026-12-14T10:10:00+03:00" || out.Reminder.Status != "pending" {
		t.Fatalf("snoozed = %+v", out.Reminder)
	}
	// Snooze until an explicit future time.
	decodeResult(t, e.call(t, "snooze_reminder", map[string]any{"id": 1, "until": "2026-12-14T12:00:00+03:00"}), &out)
	if out.Reminder.FireAt != "2026-12-14T12:00:00+03:00" {
		t.Fatalf("snoozed until = %+v", out.Reminder)
	}
	// Snooze validation.
	expectToolError(t, e.call(t, "snooze_reminder", map[string]any{"id": 1}), "minutes or until")
	expectToolError(t, e.call(t, "snooze_reminder", map[string]any{"id": 1, "minutes": 10, "until": "2026-12-14 12:00"}), "not both")
	expectToolError(t, e.call(t, "snooze_reminder", map[string]any{"id": 1, "minutes": -5}), "between 1 and 10080")
	expectToolError(t, e.call(t, "snooze_reminder", map[string]any{"id": 1, "until": "2026-12-14 09:00"}), "future")
	expectToolError(t, e.call(t, "snooze_reminder", map[string]any{"id": 999, "minutes": 5}), "not found")
	if err := e.st.CancelReminder(1); err != nil {
		t.Fatal(err)
	}
	expectToolError(t, e.call(t, "snooze_reminder", map[string]any{"id": 1, "minutes": 5}), "cancelled")
}

func TestAddTaskListCompleteAndRepeat(t *testing.T) {
	e := newMCPEnv(t)

	var taskOut struct {
		Task     TaskView      `json:"task"`
		Reminder *ReminderView `json:"reminder"`
	}
	decodeResult(t, e.call(t, "add_task", map[string]any{
		"title":     "Сдать отчёт",
		"notes":     "бухгалтерия",
		"due_at":    "2026-12-15",
		"remind_at": "2026-12-15 09:00",
		"priority":  2,
		"repeat":    "daily",
	}), &taskOut)
	task := taskOut.Task
	if task.ID != 1 || task.Title != "Сдать отчёт" || task.Status != "open" || task.Priority != 2 || task.Repeat != "daily" || !task.DueDateOnly {
		t.Fatalf("task = %+v", task)
	}
	if task.DueAt != "2026-12-15T23:59:59+03:00" || task.RemindAt != "2026-12-15T09:00:00+03:00" {
		t.Fatalf("task times due=%q remind=%q", task.DueAt, task.RemindAt)
	}
	if taskOut.Reminder == nil || taskOut.Reminder.Kind != "task" || taskOut.Reminder.FireAt != "2026-12-15T09:00:00+03:00" || taskOut.Reminder.TaskID == nil || *taskOut.Reminder.TaskID != 1 {
		t.Fatalf("task reminder = %+v", taskOut.Reminder)
	}

	// Validation errors.
	expectToolError(t, e.call(t, "add_task", map[string]any{"title": ""}), "required")
	expectToolError(t, e.call(t, "add_task", map[string]any{"title": "x", "priority": 5}), "priority")
	expectToolError(t, e.call(t, "add_task", map[string]any{"title": "x", "repeat": "daily"}), "requires due")
	expectToolError(t, e.call(t, "add_task", map[string]any{"title": "x", "remind_at": "2026-12-14 09:00"}), "future")
	expectToolError(t, e.call(t, "add_task", map[string]any{"title": "x", "remind_at": "2026-12-15"}), "must include hours")
	expectToolError(t, e.call(t, "add_task", map[string]any{"title": "x", "due_at": "завтра"}), "due_at")

	// Todo list before the deadline.
	var todos struct {
		Count int        `json:"count"`
		Tasks []TaskView `json:"tasks"`
	}
	decodeResult(t, e.call(t, "list_todos", map[string]any{}), &todos)
	if todos.Count != 1 || len(todos.Tasks) != 1 || todos.Tasks[0].ID != 1 || todos.Tasks[0].Overdue {
		t.Fatalf("todos = %+v", todos)
	}

	// Right after the deadline (end of Dec 15 Moscow time) the task is overdue.
	e.now = mskAt(t, 2026, 12, 16, 0, 0)
	decodeResult(t, e.call(t, "list_todos", nil), &todos)
	if len(todos.Tasks) != 1 || !todos.Tasks[0].Overdue {
		t.Fatalf("overdue todos = %+v", todos)
	}

	// Complete it: next daily occurrence appears with shifted deadline and reminder.
	decodeResult(t, e.call(t, "complete_task", map[string]any{"id": 1}), &taskOut)
	if taskOut.Task.Status != "done" || taskOut.Task.CompletedAt == "" {
		t.Fatalf("completed = %+v", taskOut.Task)
	}
	decodeResult(t, e.call(t, "list_todos", map[string]any{}), &todos)
	if todos.Count != 1 || todos.Tasks[0].ID != 2 || todos.Tasks[0].DueAt != "2026-12-16T23:59:59+03:00" || todos.Tasks[0].RemindAt != "2026-12-16T09:00:00+03:00" || todos.Tasks[0].Overdue {
		t.Fatalf("next occurrence = %+v", todos)
	}
	rem, err := e.st.PendingTaskReminder(2)
	if err != nil || rem == nil || !rem.FireAt.Equal(mskAt(t, 2026, 12, 16, 9, 0)) {
		t.Fatalf("next reminder = %+v, %v", rem, err)
	}
	// Completed tasks are filtered by default and visible with status=done/all.
	decodeResult(t, e.call(t, "list_todos", map[string]any{"status": "done"}), &todos)
	if todos.Count != 1 || todos.Tasks[0].ID != 1 {
		t.Fatalf("done todos = %+v", todos)
	}
	decodeResult(t, e.call(t, "list_todos", map[string]any{"status": "all", "limit": 1}), &todos)
	if todos.Count != 1 || len(todos.Tasks) != 1 || todos.Tasks[0].ID != 1 {
		t.Fatalf("all todos limited = %+v", todos)
	}
	expectToolError(t, e.call(t, "list_todos", map[string]any{"status": "weird"}), "unknown status")
	expectToolError(t, e.call(t, "list_todos", map[string]any{"limit": 501}), "limit")
	expectToolError(t, e.call(t, "complete_task", map[string]any{"id": 999}), "not found")
}

func TestUpdateAndDeleteTask(t *testing.T) {
	e := newMCPEnv(t)
	var out struct {
		Task     TaskView      `json:"task"`
		Reminder *ReminderView `json:"reminder"`
	}
	decodeResult(t, e.call(t, "add_task", map[string]any{"title": "Позвонить"}), &out)
	id := out.Task.ID

	// Set date-only deadline and reminder.
	decodeResult(t, e.call(t, "update_task", map[string]any{"id": id, "due_at": "2026-12-20", "remind_at": "2026-12-20 09:00", "priority": 1, "notes": "маме"}), &out)
	if out.Task.DueAt != "2026-12-20T23:59:59+03:00" || !out.Task.DueDateOnly || out.Task.RemindAt != "2026-12-20T09:00:00+03:00" || out.Task.Priority != 1 || out.Task.Notes != "маме" {
		t.Fatalf("updated = %+v", out.Task)
	}
	if out.Reminder == nil || out.Reminder.FireAt != "2026-12-20T09:00:00+03:00" {
		t.Fatalf("reminder = %+v", out.Reminder)
	}

	// Replace with a timed deadline: date-only flag resets.
	decodeResult(t, e.call(t, "update_task", map[string]any{"id": id, "title": "Позвонить вечером", "due_at": "2026-12-20 18:30"}), &out)
	if out.Task.Title != "Позвонить вечером" || out.Task.DueAt != "2026-12-20T18:30:00+03:00" || out.Task.DueDateOnly {
		t.Fatalf("timed update = %+v", out.Task)
	}
	if out.Reminder == nil || out.Reminder.FireAt != "2026-12-20T09:00:00+03:00" {
		t.Fatalf("reminder must stay when remind_at is omitted: %+v", out.Reminder)
	}

	// Clear reminder, then clear deadline.
	decodeResult(t, e.call(t, "update_task", map[string]any{"id": id, "clear_remind": true}), &out)
	if out.Reminder != nil || out.Task.RemindAt != "" {
		t.Fatalf("reminder not cleared: %+v", out)
	}
	decodeResult(t, e.call(t, "update_task", map[string]any{"id": id, "clear_due": true}), &out)
	if out.Task.DueAt != "" || out.Task.DueDateOnly {
		t.Fatalf("due not cleared: %+v", out.Task)
	}

	// Validation errors.
	expectToolError(t, e.call(t, "update_task", map[string]any{"id": id, "due_at": "2026-12-21", "clear_due": true}), "not both")
	expectToolError(t, e.call(t, "update_task", map[string]any{"id": id, "remind_at": "2026-12-13 09:00"}), "future")
	expectToolError(t, e.call(t, "update_task", map[string]any{"id": id, "remind_at": "2026-12-21 09:00", "clear_remind": true}), "not both")
	expectToolError(t, e.call(t, "update_task", map[string]any{"id": id, "priority": 9}), "priority")
	expectToolError(t, e.call(t, "update_task", map[string]any{"id": id, "repeat": "daily"}), "requires due")
	expectToolError(t, e.call(t, "update_task", map[string]any{"id": id, "status": "done"}), "complete_task")
	expectToolError(t, e.call(t, "update_task", map[string]any{"id": 999, "title": "x"}), "not found")

	// Cancel then reopen.
	decodeResult(t, e.call(t, "update_task", map[string]any{"id": id, "status": "cancelled"}), &out)
	if out.Task.Status != "cancelled" {
		t.Fatalf("cancel status = %+v", out.Task)
	}
	decodeResult(t, e.call(t, "update_task", map[string]any{"id": id, "status": "open"}), &out)
	if out.Task.Status != "open" {
		t.Fatalf("reopen status = %+v", out.Task)
	}

	// Delete.
	var del struct {
		Deleted bool  `json:"deleted"`
		ID      int64 `json:"id"`
	}
	decodeResult(t, e.call(t, "delete_task", map[string]any{"id": id}), &del)
	if !del.Deleted || del.ID != id {
		t.Fatalf("delete = %+v", del)
	}
	expectToolError(t, e.call(t, "delete_task", map[string]any{"id": id}), "not found")
}

func TestEventsAndAgenda(t *testing.T) {
	e := newMCPEnv(t)

	var evOut struct {
		Event    EventView     `json:"event"`
		Reminder *ReminderView `json:"reminder"`
	}
	decodeResult(t, e.call(t, "add_event", map[string]any{
		"title":                 "Врач",
		"start_at":              "2026-12-15 10:00",
		"end_at":                "2026-12-15 11:00",
		"remind_before_minutes": 15,
		"repeat":                "daily",
	}), &evOut)
	if evOut.Event.ID != 1 || evOut.Event.StartAt != "2026-12-15T10:00:00+03:00" || evOut.Event.EndAt != "2026-12-15T11:00:00+03:00" || evOut.Event.Repeat != "daily" || evOut.Event.SeriesID != 1 {
		t.Fatalf("event = %+v", evOut.Event)
	}
	if evOut.Reminder == nil || evOut.Reminder.Kind != "event" || evOut.Reminder.FireAt != "2026-12-15T09:45:00+03:00" {
		t.Fatalf("event reminder = %+v", evOut.Reminder)
	}

	// Date-only start creates an all-day event.
	decodeResult(t, e.call(t, "add_event", map[string]any{"title": "Отпуск", "start_at": "2026-12-16"}), &evOut)
	if evOut.Event.ID != 2 || !evOut.Event.AllDay || evOut.Event.StartAt != "2026-12-16T00:00:00+03:00" || evOut.Reminder != nil {
		t.Fatalf("all-day event = %+v reminder=%+v", evOut.Event, evOut.Reminder)
	}

	// Past events are rejected, today's all-day event is allowed.
	expectToolError(t, e.call(t, "add_event", map[string]any{"title": "past", "start_at": "2026-12-14 09:00"}), "future")
	expectToolError(t, e.call(t, "add_event", map[string]any{"title": "past day", "start_at": "2026-12-13"}), "past")
	decodeResult(t, e.call(t, "add_event", map[string]any{"title": "Сегодня весь день", "start_at": "2026-12-14"}), &evOut)
	if evOut.Event.ID != 3 || !evOut.Event.AllDay {
		t.Fatalf("today's all-day event = %+v", evOut.Event)
	}
	expectToolError(t, e.call(t, "add_event", map[string]any{"title": "bad end", "start_at": "2026-12-15 10:00", "end_at": "2026-12-15 09:00"}), "after start")
	expectToolError(t, e.call(t, "add_event", map[string]any{"title": "bad repeat", "start_at": "2026-12-15 10:00", "repeat": "hourly"}), "repeat")

	// Supporting tasks and reminders for the agenda.
	var taskOut struct {
		Task TaskView `json:"task"`
	}
	decodeResult(t, e.call(t, "add_task", map[string]any{"title": "Сдать отчёт", "due_at": "2026-12-15"}), &taskOut)
	decodeResult(t, e.call(t, "add_task", map[string]any{"title": "Старое дело", "due_at": "2026-12-13"}), &taskOut)
	var remOut struct {
		Reminder ReminderView `json:"reminder"`
	}
	decodeResult(t, e.call(t, "add_reminder", map[string]any{"text": "позвонить", "at": "2026-12-15 12:00"}), &remOut)

	// Default range: today + 6 days.
	var ag agendaResult
	decodeResult(t, e.call(t, "list_agenda", nil), &ag)
	if ag.From != "2026-12-14T00:00:00+03:00" || ag.To != "2026-12-21T00:00:00+03:00" {
		t.Fatalf("default range = %s..%s", ag.From, ag.To)
	}
	if len(ag.Events) != 3 {
		t.Fatalf("events = %+v", ag.Events)
	}
	if len(ag.Overdue) != 1 || ag.Overdue[0].Title != "Старое дело" || !ag.Overdue[0].Overdue {
		t.Fatalf("overdue = %+v", ag.Overdue)
	}
	if len(ag.Tasks) != 1 || ag.Tasks[0].Title != "Сдать отчёт" || len(ag.StandaloneReminders) != 1 || ag.StandaloneReminders[0].FireAt != "2026-12-15T12:00:00+03:00" {
		t.Fatalf("agenda tasks/reminders = %+v / %+v", ag.Tasks, ag.StandaloneReminders)
	}

	// Explicit single day via date-only from/to.
	origNow := e.now
	e.now = mskAt(t, 2026, 12, 14, 10, 0)
	decodeResult(t, e.call(t, "list_agenda", map[string]any{"from": "2026-12-15", "to": "2026-12-15"}), &ag)
	if ag.From != "2026-12-15T00:00:00+03:00" || ag.To != "2026-12-16T00:00:00+03:00" {
		t.Fatalf("date-only range = %s..%s", ag.From, ag.To)
	}
	// Events with start on Dec 15: "Врач"; all-day Dec 16 and Dec 14 are outside.
	if len(ag.Events) != 1 || ag.Events[0].Title != "Врач" {
		t.Fatalf("agenda Dec 15 events = %+v", ag.Events)
	}
	if len(ag.Tasks) != 1 || ag.Tasks[0].Title != "Сдать отчёт" {
		t.Fatalf("agenda Dec 15 tasks = %+v", ag.Tasks)
	}
	if len(ag.StandaloneReminders) != 1 || len(ag.Overdue) != 1 {
		t.Fatalf("agenda Dec 15 reminders/overdue = %+v / %+v", ag.StandaloneReminders, ag.Overdue)
	}

	// Days parameter and validation.
	decodeResult(t, e.call(t, "list_agenda", map[string]any{"days": 1}), &ag)
	if ag.To != "2026-12-15T00:00:00+03:00" {
		t.Fatalf("days=1 to = %s", ag.To)
	}
	expectToolError(t, e.call(t, "list_agenda", map[string]any{"days": 400}), "between 1 and 366")
	expectToolError(t, e.call(t, "list_agenda", map[string]any{"from": "2026-12-16", "to": "2026-12-15"}), "after from")
	expectToolError(t, e.call(t, "list_agenda", map[string]any{"from": "мусор"}), "from")
	e.now = origNow

	// Cancel event and verify agenda excludes it.
	decodeResult(t, e.call(t, "cancel_event", map[string]any{"id": 1}), &evOut)
	if evOut.Event.Status != "cancelled" {
		t.Fatalf("cancelled event = %+v", evOut.Event)
	}
	decodeResult(t, e.call(t, "cancel_event", map[string]any{"id": 1}), &evOut)
	if evOut.Event.Status != "cancelled" {
		t.Fatalf("second cancel = %+v", evOut.Event)
	}
	expectToolError(t, e.call(t, "cancel_event", map[string]any{"id": 999}), "not found")
	decodeResult(t, e.call(t, "list_agenda", map[string]any{"from": "2026-12-15", "to": "2026-12-15"}), &ag)
	if len(ag.Events) != 0 {
		t.Fatalf("cancelled event still in agenda: %+v", ag.Events)
	}
	rem, _ := e.st.PendingEventReminder(1)
	if rem != nil {
		t.Fatalf("cancelled event reminder still pending: %+v", rem)
	}
}

func TestGetNow(t *testing.T) {
	e := newMCPEnv(t)
	var out nowResult
	decodeResult(t, e.call(t, "get_now", map[string]any{}), &out)
	if out.Now != "2026-12-14T10:00:00+03:00" || out.Date != "2026-12-14" || out.Time != "10:00" || out.Weekday != "Monday" || out.Timezone != "Europe/Moscow" {
		t.Fatalf("get_now = %+v", out)
	}
}

func TestMCPChangesArePersistedAndDue(t *testing.T) {
	e := newMCPEnv(t)
	var out struct {
		Reminder ReminderView `json:"reminder"`
	}
	// Add a reminder due in 5 minutes via MCP and verify the scheduler database sees it.
	decodeResult(t, e.call(t, "add_reminder", map[string]any{"text": "проверка", "at": "2026-12-14T10:05:00+03:00"}), &out)
	due, err := e.st.DueReminders(mskAt(t, 2026, 12, 14, 10, 5))
	if err != nil || len(due) != 1 || due[0].ID != 1 {
		t.Fatalf("due = %+v, %v", due, err)
	}
	if due, _ := e.st.DueReminders(mskAt(t, 2026, 12, 14, 10, 4)); len(due) != 0 {
		t.Fatalf("reminder due too early: %+v", due)
	}
	// Snooze via MCP moves the stored fire time.
	decodeResult(t, e.call(t, "snooze_reminder", map[string]any{"id": 1, "minutes": 30}), &out)
	if due, _ := e.st.DueReminders(mskAt(t, 2026, 12, 14, 10, 5)); len(due) != 0 {
		t.Fatalf("old fire time still due: %+v", due)
	}
	if due, _ := e.st.DueReminders(mskAt(t, 2026, 12, 14, 10, 35)); len(due) != 1 {
		t.Fatalf("snoozed reminder not due: %+v", due)
	}
	// Raw HTTP initialize with trailing garbage body is rejected cleanly (no panic).
	resp, err := http.Post(e.httpSrv.URL+"/mcp", "application/json", bytes.NewReader([]byte("not json")))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	_ = resp
}
