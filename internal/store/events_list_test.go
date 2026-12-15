package store

import (
	"testing"
	"time"
)

func TestListEventsAllFilteringOrderingAndCancellation(t *testing.T) {
	st := newTestStore(t)
	now := msk(t, 2026, 12, 14, 10, 0)
	start := msk(t, 2026, 12, 10, 9, 0)

	e1, err := st.CreateEvent(EventInput{Title: "первое", StartAt: start}, now)
	if err != nil {
		t.Fatal(err)
	}
	e2, err := st.CreateEvent(EventInput{Title: "второе", StartAt: msk(t, 2026, 12, 16, 12, 0)}, now)
	if err != nil {
		t.Fatal(err)
	}
	e2b, err := st.CreateEvent(EventInput{Title: "второе-раньше", StartAt: msk(t, 2026, 12, 16, 9, 0)}, now)
	if err != nil {
		t.Fatal(err)
	}
	cancelled, err := st.CreateEvent(EventInput{Title: "отменённое", StartAt: msk(t, 2026, 12, 15, 9, 0)}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CancelEvent(cancelled.ID, now); err != nil {
		t.Fatal(err)
	}

	from := msk(t, 2026, 12, 14, 0, 0)
	// Only future/upcoming from: e2b, e2 (e1 is in the past), cancelled excluded.
	events, err := st.ListEventsAll(from, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[0].ID != e2b.ID || events[1].ID != e2.ID {
		t.Fatalf("upcoming = %+v", events)
	}
	// From before everything, includes past but not cancelled.
	events, err = st.ListEventsAll(start.Add(-time.Hour), nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 3 || events[0].ID != e1.ID || events[1].ID != e2b.ID || events[2].ID != e2.ID {
		t.Fatalf("from early = %+v", events)
	}
	// includeCancelled includes it in sorted order.
	events, err = st.ListEventsAll(from, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 3 || events[0].ID != cancelled.ID || events[1].ID != e2b.ID || events[2].ID != e2.ID {
		t.Fatalf("with cancelled = %+v", events)
	}
	// Upper bound is exclusive.
	to := msk(t, 2026, 12, 16, 10, 0)
	events, err = st.ListEventsAll(from, &to, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].ID != e2b.ID {
		t.Fatalf("bounded = %+v", events)
	}
	// Empty result is an empty slice, not nil.
	events, err = st.ListEventsAll(msk(t, 2027, 1, 1, 0, 0), nil, false)
	if err != nil || len(events) != 0 {
		t.Fatalf("far future = %+v, %v", events, err)
	}
}
