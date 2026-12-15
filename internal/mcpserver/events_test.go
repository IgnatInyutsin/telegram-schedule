package mcpserver

import (
	"testing"

	"github.com/ignat/telegram-schedule/internal/store"
)

func TestAddEventDuration(t *testing.T) {
	e := newMCPEnv(t)

	var out struct {
		Event EventView `json:"event"`
	}
	decodeResult(t, callAs(t, e, "ses_a", "add_event", map[string]any{
		"title": "Созвон", "start_at": "2026-12-15 10:00", "duration_minutes": 90, "remind_before_minutes": 15,
	}), &out)
	if out.Event.StartAt != "2026-12-15T10:00:00+03:00" || out.Event.EndAt != "2026-12-15T11:30:00+03:00" || out.Event.RemindBeforeMinutes == nil || *out.Event.RemindBeforeMinutes != 15 {
		t.Fatalf("duration event = %+v", out.Event)
	}

	expectToolError(t, callAs(t, e, "ses_a", "add_event", map[string]any{"title": "x", "start_at": "2026-12-15 10:00", "end_at": "2026-12-15 11:00", "duration_minutes": 30}), "not both")
	expectToolError(t, callAs(t, e, "ses_a", "add_event", map[string]any{"title": "x", "start_at": "2026-12-15", "duration_minutes": 30}), "timed events")
	expectToolError(t, callAs(t, e, "ses_a", "add_event", map[string]any{"title": "x", "start_at": "2026-12-15 10:00", "duration_minutes": 0}), "duration_minutes")
	expectToolError(t, callAs(t, e, "ses_a", "add_event", map[string]any{"title": "x", "start_at": "2026-12-15 10:00", "duration_minutes": 600000}), "duration_minutes")
}

func TestUpdateEventDuration(t *testing.T) {
	e := newMCPEnv(t)
	var out struct {
		Event EventView `json:"event"`
	}
	decodeResult(t, callAs(t, e, "ses_a", "add_event", map[string]any{"title": "Встреча", "start_at": "2026-12-15 10:00"}), &out)
	id := out.Event.ID
	decodeResult(t, callAs(t, e, "ses_a", "update_event", map[string]any{"id": id, "duration_minutes": 45}), &out)
	if out.Event.EndAt != "2026-12-15T10:45:00+03:00" {
		t.Fatalf("end after duration = %q", out.Event.EndAt)
	}
	// Changing start with duration computes end from the new start.
	decodeResult(t, callAs(t, e, "ses_a", "update_event", map[string]any{"id": id, "start_at": "2026-12-16 12:00", "duration_minutes": 120}), &out)
	if out.Event.StartAt != "2026-12-16T12:00:00+03:00" || out.Event.EndAt != "2026-12-16T14:00:00+03:00" {
		t.Fatalf("start+duration = %+v", out.Event)
	}
	expectToolError(t, callAs(t, e, "ses_a", "update_event", map[string]any{"id": id, "duration_minutes": 30, "end_at": "2026-12-16 13:00"}), "not both")
	expectToolError(t, callAs(t, e, "ses_a", "update_event", map[string]any{"id": id, "duration_minutes": 30, "clear_end": true}), "not both")
	expectToolError(t, callAs(t, e, "ses_a", "update_event", map[string]any{"id": id, "duration_minutes": 0}), "duration_minutes")
	// Switching to all-day with duration is rejected.
	expectToolError(t, callAs(t, e, "ses_a", "update_event", map[string]any{"id": id, "all_day": true, "duration_minutes": 30}), "timed events")
}

func TestListEventsPaginationFiltersAndOwnership(t *testing.T) {
	e := newMCPEnv(t) // now = 2026-12-14 10:00 MSK

	// A past event (user-owned via store) must be excluded by default.
	pastStart := mskAt(t, 2026, 12, 10, 9, 0)
	if _, err := e.st.CreateEvent(store.EventInput{Title: "Прошлое", StartAt: pastStart}, e.now); err != nil {
		t.Fatal(err)
	}
	var evOut struct {
		Event EventView `json:"event"`
	}
	create := func(session, title, start string) int64 {
		t.Helper()
		decodeResult(t, callAs(t, e, session, "add_event", map[string]any{"title": title, "start_at": start}), &evOut)
		return evOut.Event.ID
	}
	todayID := create("ses_a", "Сегодня вечером", "2026-12-14 18:00")
	e2 := create("ses_a", "Событие 2", "2026-12-16 10:00")
	e3 := create("ses_a", "Событие 3", "2026-12-20 12:00")
	cancelledID := create("ses_a", "Отменённое", "2026-12-15 10:00")
	decodeResult(t, callAs(t, e, "ses_a", "cancel_event", map[string]any{"id": cancelledID}), &evOut)
	// A user-owned event created outside MCP (not editable by the agent).
	userStart := mskAt(t, 2026, 12, 17, 10, 0)
	userEv, err := e.st.CreateEvent(store.EventInput{Title: "Пользовательское", StartAt: userStart}, e.now)
	if err != nil {
		t.Fatal(err)
	}

	var list listEventsResult
	decodeResult(t, callAs(t, e, "ses_a", "list_events", map[string]any{}), &list)
	if list.From != "2026-12-14T00:00:00+03:00" || list.To != "" || list.Offset != 0 || list.Limit != 20 {
		t.Fatalf("list defaults = %+v", list)
	}
	if list.Total != 4 || list.Count != 4 {
		t.Fatalf("list totals = %+v", list)
	}
	// Ordered by start: today 18:00, e2 (16.12 10:00), user event (17.12), e3 (20.12); cancelled and past excluded.
	wantOrder := []string{"Сегодня вечером", "Событие 2", "Пользовательское", "Событие 3"}
	for i, want := range wantOrder {
		if list.Events[i].Title != want {
			t.Fatalf("event %d = %q, want %q (all: %+v)", i, list.Events[i].Title, want, list.Events)
		}
	}
	if list.Events[0].OwnerType != "agent" || !list.Events[0].CanEdit || list.Events[2].OwnerType != "user" || list.Events[2].CanEdit {
		t.Fatalf("ownership fields = %+v / %+v", list.Events[0], list.Events[2])
	}

	// Pagination: limit/offset and total.
	decodeResult(t, callAs(t, e, "ses_a", "list_events", map[string]any{"limit": 2, "offset": 1}), &list)
	if list.Total != 4 || list.Count != 2 || list.Offset != 1 || list.Limit != 2 || list.Events[0].ID != e2 || list.Events[1].ID != userEv.ID {
		t.Fatalf("page = %+v", list)
	}
	// Offset past end returns empty page with total.
	decodeResult(t, callAs(t, e, "ses_a", "list_events", map[string]any{"limit": 2, "offset": 10}), &list)
	if list.Count != 0 || len(list.Events) != 0 || list.Total != 4 {
		t.Fatalf("offset beyond = %+v", list)
	}
	// to filter is inclusive for date-only and upper bound exclusive for datetime.
	decodeResult(t, callAs(t, e, "ses_a", "list_events", map[string]any{"from": "2026-12-16", "to": "2026-12-17"}), &list)
	if list.Total != 2 || list.Events[0].ID != e2 || list.Events[1].ID != userEv.ID {
		t.Fatalf("date bounds = %+v", list)
	}
	decodeResult(t, callAs(t, e, "ses_a", "list_events", map[string]any{"from": "2026-12-14", "to": "2026-12-16T10:00:00+03:00"}), &list)
	if list.Total != 1 || list.Events[0].ID != todayID {
		t.Fatalf("datetime upper bound = %+v", list)
	}
	// days narrows range from `from`.
	decodeResult(t, callAs(t, e, "ses_a", "list_events", map[string]any{"from": "2026-12-14", "days": 3}), &list)
	if list.Total != 2 || list.Events[0].ID != todayID || list.Events[1].ID != e2 {
		t.Fatalf("days = %+v", list)
	}
	// include_cancelled exposes the cancelled event in order.
	decodeResult(t, callAs(t, e, "ses_a", "list_events", map[string]any{"include_cancelled": true}), &list)
	if list.Total != 5 {
		t.Fatalf("include cancelled total = %d, events=%+v", list.Total, list.Events)
	}
	foundCancelled := false
	for _, ev := range list.Events {
		if ev.ID == cancelledID && ev.Status == "cancelled" {
			foundCancelled = true
		}
	}
	if !foundCancelled {
		t.Fatalf("cancelled event missing: %+v", list.Events)
	}
	// Validation.
	expectToolError(t, callAs(t, e, "ses_a", "list_events", map[string]any{"limit": 201}), "limit")
	expectToolError(t, callAs(t, e, "ses_a", "list_events", map[string]any{"offset": -1}), "offset")
	expectToolError(t, callAs(t, e, "ses_a", "list_events", map[string]any{"from": "2026-12-17", "to": "2026-12-16"}), "after from")
	expectToolError(t, callAs(t, e, "ses_a", "list_events", map[string]any{"to": "2026-12-16", "days": 2}), "not both")
	expectToolError(t, callAs(t, e, "ses_a", "list_events", map[string]any{"days": 400}), "between 1 and 366")
	expectToolError(t, callAs(t, e, "ses_a", "list_events", map[string]any{"from": "bad"}), "from")
	_ = e3
}
