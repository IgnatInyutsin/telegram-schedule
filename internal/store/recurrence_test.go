package store

import (
	"testing"
	"time"
)

func TestNextOccurrencePreservesLatestDurationAndFields(t *testing.T) {
	st := newTestStore(t)
	loc := testLoc(t)
	now := time.Date(2026, 12, 14, 9, 0, 0, 0, loc).UTC()
	start := time.Date(2026, 12, 14, 10, 0, 0, 0, loc).UTC()
	end := time.Date(2026, 12, 14, 11, 0, 0, 0, loc).UTC()

	ev, err := st.CreateEvent(EventInput{
		Title: "Планёрка", Notes: "исходная заметка", StartAt: start, EndAt: &end,
		RemindBeforeMinutes: ptrInt(10), Repeat: "daily", Owner: "agent:oc:ses_a", OwnerLabel: "Сессия",
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	// First occurrence starts -> next occurrence is created with the same duration.
	created, err := st.GenerateNextOccurrences(start)
	if err != nil || len(created) != 1 {
		t.Fatalf("first generation = %+v, %v", created, err)
	}
	firstNext := created[0]
	if !firstNext.StartAt.Equal(time.Date(2026, 12, 15, 10, 0, 0, 0, loc).UTC()) || firstNext.EndAt == nil || !firstNext.EndAt.Equal(time.Date(2026, 12, 15, 11, 0, 0, 0, loc).UTC()) {
		t.Fatalf("first next = %+v", firstNext)
	}
	if firstNext.EndAt.Sub(firstNext.StartAt) != time.Hour {
		t.Fatalf("first next duration = %v", firstNext.EndAt.Sub(firstNext.StartAt))
	}

	// Edit the latest occurrence: longer duration, new title/notes.
	newEnd := time.Date(2026, 12, 15, 12, 30, 0, 0, loc).UTC()
	newTitle := "Планёрка (обновлённая)"
	newNotes := "обновлённая заметка"
	if _, err := st.UpdateEvent(firstNext.ID, EventPatch{
		Title: &newTitle, Notes: &newNotes, EndAt: OptionalTime{Set: true, Value: &newEnd},
	}, now); err != nil {
		t.Fatal(err)
	}

	// At the start of the edited occurrence the next one must keep the edited duration and fields.
	created, err = st.GenerateNextOccurrences(time.Date(2026, 12, 15, 10, 0, 0, 0, loc).UTC())
	if err != nil || len(created) != 1 {
		t.Fatalf("second generation = %+v, %v", created, err)
	}
	second := created[0]
	if !second.StartAt.Equal(time.Date(2026, 12, 16, 10, 0, 0, 0, loc).UTC()) {
		t.Fatalf("second next start = %v", second.StartAt)
	}
	if second.EndAt == nil || !second.EndAt.Equal(time.Date(2026, 12, 16, 12, 30, 0, 0, loc).UTC()) {
		t.Fatalf("second next end = %v, want 16.12 12:30", second.EndAt)
	}
	if d := second.EndAt.Sub(second.StartAt); d != 2*time.Hour+30*time.Minute {
		t.Fatalf("second next duration = %v, want 2h30m", d)
	}
	if second.Title != newTitle || second.Notes != newNotes {
		t.Fatalf("second next fields = title %q notes %q", second.Title, second.Notes)
	}
	if second.RemindBeforeMinutes == nil || *second.RemindBeforeMinutes != 10 || second.Repeat != "daily" || second.Owner != "agent:oc:ses_a" || second.OwnerLabel != "Сессия" {
		t.Fatalf("second next metadata = %+v", second)
	}
	rem, err := st.PendingEventReminder(second.ID)
	if err != nil || rem == nil || !rem.FireAt.Equal(time.Date(2026, 12, 16, 9, 50, 0, 0, loc).UTC()) {
		t.Fatalf("second next reminder = %+v, %v", rem, err)
	}

	// Edit the newest occurrence again, then simulate downtime: catch-up must
	// still preserve the latest duration (3 hours).
	latestEnd := time.Date(2026, 12, 16, 13, 0, 0, 0, loc).UTC()
	if _, err := st.UpdateEvent(second.ID, EventPatch{EndAt: OptionalTime{Set: true, Value: &latestEnd}}, now); err != nil {
		t.Fatal(err)
	}
	created, err = st.GenerateNextOccurrences(time.Date(2026, 12, 19, 12, 0, 0, 0, loc).UTC())
	if err != nil || len(created) != 1 {
		t.Fatalf("catch-up generation = %+v, %v", created, err)
	}
	third := created[0]
	if !third.StartAt.Equal(time.Date(2026, 12, 20, 10, 0, 0, 0, loc).UTC()) || third.EndAt == nil || !third.EndAt.Equal(time.Date(2026, 12, 20, 13, 0, 0, 0, loc).UTC()) {
		t.Fatalf("catch-up next = %+v", third)
	}
	if d := third.EndAt.Sub(third.StartAt); d != 3*time.Hour {
		t.Fatalf("catch-up duration = %v, want 3h", d)
	}
	_ = ev
}

func TestNextOccurrenceAllDayAndNoEnd(t *testing.T) {
	st := newTestStore(t)
	loc := testLoc(t)
	now := time.Date(2026, 12, 20, 0, 0, 0, 0, loc).UTC()
	start := time.Date(2026, 12, 20, 0, 0, 0, 0, loc).UTC()
	end := time.Date(2026, 12, 22, 0, 0, 0, 0, loc).UTC() // two days: 20-21 Dec inclusive
	ev, err := st.CreateEvent(EventInput{Title: "Конференция", StartAt: start, EndAt: &end, AllDay: true, Repeat: "daily"}, now)
	if err != nil {
		t.Fatal(err)
	}
	created, err := st.GenerateNextOccurrences(start)
	if err != nil || len(created) != 1 {
		t.Fatalf("all-day creation = %+v, %v", created, err)
	}
	next := created[0]
	if !next.AllDay || !next.StartAt.Equal(time.Date(2026, 12, 21, 0, 0, 0, 0, loc).UTC()) || next.EndAt == nil || !next.EndAt.Equal(time.Date(2026, 12, 23, 0, 0, 0, 0, loc).UTC()) {
		t.Fatalf("all-day next = %+v", next)
	}
	if next.EndAt.Sub(next.StartAt) != 48*time.Hour {
		t.Fatalf("all-day duration = %v, want 48h", next.EndAt.Sub(next.StartAt))
	}
	// Edit duration of the latest all-day occurrence to 3 days (23.12 exclusive end).
	newEnd := time.Date(2026, 12, 24, 0, 0, 0, 0, loc).UTC()
	if _, err := st.UpdateEvent(next.ID, EventPatch{EndAt: OptionalTime{Set: true, Value: &newEnd}}, now); err != nil {
		t.Fatal(err)
	}
	created, err = st.GenerateNextOccurrences(time.Date(2026, 12, 21, 0, 0, 0, 0, loc).UTC())
	if err != nil || len(created) != 1 {
		t.Fatalf("all-day second = %+v, %v", created, err)
	}
	third := created[0]
	if !third.AllDay || !third.StartAt.Equal(time.Date(2026, 12, 22, 0, 0, 0, 0, loc).UTC()) || third.EndAt == nil || !third.EndAt.Equal(time.Date(2026, 12, 25, 0, 0, 0, 0, loc).UTC()) {
		t.Fatalf("all-day third = %+v", third)
	}
	_ = ev

	// Timed event without an end stays without an end.
	startNoEnd := time.Date(2026, 12, 14, 10, 0, 0, 0, loc).UTC()
	weekEv, err := st.CreateEvent(EventInput{Title: "Без конца", StartAt: startNoEnd, Repeat: "weekly"}, now)
	if err != nil {
		t.Fatal(err)
	}
	created, err = st.GenerateNextOccurrences(startNoEnd)
	if err != nil || len(created) != 1 {
		t.Fatalf("no-end generation = %+v, %v", created, err)
	}
	if !created[0].StartAt.Equal(time.Date(2026, 12, 21, 10, 0, 0, 0, loc).UTC()) || created[0].EndAt != nil {
		t.Fatalf("no-end next = %+v", created[0])
	}
	_ = weekEv
}

func TestNextOccurrenceStopsWhenLatestCancelled(t *testing.T) {
	st := newTestStore(t)
	loc := testLoc(t)
	now := time.Date(2026, 12, 14, 9, 0, 0, 0, loc).UTC()
	start := time.Date(2026, 12, 14, 10, 0, 0, 0, loc).UTC()
	end := start.Add(time.Hour)
	if _, err := st.CreateEvent(EventInput{Title: "Серия", StartAt: start, EndAt: &end, Repeat: "daily"}, now); err != nil {
		t.Fatal(err)
	}
	created, err := st.GenerateNextOccurrences(start)
	if err != nil || len(created) != 1 {
		t.Fatalf("gen = %+v, %v", created, err)
	}
	if _, err := st.CancelEvent(created[0].ID, now); err != nil {
		t.Fatal(err)
	}
	created, err = st.GenerateNextOccurrences(start.Add(24 * time.Hour))
	if err != nil || len(created) != 0 {
		t.Fatalf("cancelled latest should stop series, got %+v, %v", created, err)
	}
}
