package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

type Event struct {
	ID                  int64      `json:"id"`
	Title               string     `json:"title"`
	Notes               string     `json:"notes,omitempty"`
	StartAt             time.Time  `json:"start_at"`
	EndAt               *time.Time `json:"end_at,omitempty"`
	AllDay              bool       `json:"all_day,omitempty"`
	RemindBeforeMinutes *int       `json:"remind_before_minutes,omitempty"`
	Status              string     `json:"status"`
	Repeat              string     `json:"repeat,omitempty"`
	SeriesID            int64      `json:"series_id"`
	CreatedAt           time.Time  `json:"created_at"`
	Owner               string     `json:"owner,omitempty"`
	OwnerLabel          string     `json:"owner_label,omitempty"`
}

type EventInput struct {
	Title               string
	Notes               string
	StartAt             time.Time
	EndAt               *time.Time
	AllDay              bool
	RemindBeforeMinutes *int
	Repeat              string
	Owner               string
	OwnerLabel          string
}

type EventPatch struct {
	Title               *string
	Notes               *string
	StartAt             *time.Time
	EndAt               OptionalTime
	AllDay              *bool
	RemindBeforeMinutes OptionalInt
	Repeat              *string
}

const eventColumns = `id, title, notes, start_at, end_at, all_day, remind_before_minutes, status, repeat, series_id, created_at, owner, owner_label`

func scanEvent(sc scanner) (*Event, error) {
	var (
		e             Event
		startAt, cre  string
		endAt         sql.NullString
		allDay        int
		remindMinutes sql.NullInt64
	)
	if err := sc.Scan(&e.ID, &e.Title, &e.Notes, &startAt, &endAt, &allDay, &remindMinutes, &e.Status, &e.Repeat, &e.SeriesID, &cre, &e.Owner, &e.OwnerLabel); err != nil {
		return nil, err
	}
	var err error
	if e.StartAt, err = parseTime(startAt); err != nil {
		return nil, err
	}
	if e.CreatedAt, err = parseTime(cre); err != nil {
		return nil, err
	}
	if e.EndAt, err = parseNullTime(endAt); err != nil {
		return nil, err
	}
	e.AllDay = allDay != 0
	if remindMinutes.Valid {
		v := int(remindMinutes.Int64)
		e.RemindBeforeMinutes = &v
	}
	return &e, nil
}

func localMidnight(t time.Time, loc *time.Location) time.Time {
	lt := t.In(loc)
	return time.Date(lt.Year(), lt.Month(), lt.Day(), 0, 0, 0, 0, loc).UTC()
}

func validateRemindBefore(p *int) error {
	if p != nil && (*p < 0 || *p > 60*24*366) {
		return fmt.Errorf("%w: remind_before_minutes must be between 0 and 527040", ErrInvalid)
	}
	return nil
}

// CreateEvent creates a calendar event and its reminder rule (if any).
func (s *Store) CreateEvent(in EventInput, now time.Time) (*Event, error) {
	title, err := trimTitle(in.Title)
	if err != nil {
		return nil, err
	}
	if in.StartAt.IsZero() {
		return nil, fmt.Errorf("%w: start time is required", ErrInvalid)
	}
	if !validRepeat(in.Repeat) {
		return nil, fmt.Errorf("%w: unknown repeat %q", ErrInvalid, in.Repeat)
	}
	if err := validateRemindBefore(in.RemindBeforeMinutes); err != nil {
		return nil, err
	}
	start := norm(in.StartAt)
	var end *time.Time
	if in.EndAt != nil {
		e := norm(*in.EndAt)
		end = &e
	}
	if in.AllDay {
		start = localMidnight(start, s.loc)
		if end != nil {
			e := localMidnight(*end, s.loc)
			end = &e
		}
	}
	if end != nil && !end.After(start) {
		return nil, fmt.Errorf("%w: end time must be after start time", ErrInvalid)
	}
	now = norm(now)
	owner, ownerLabel := normalizeOwner(in.Owner, in.OwnerLabel)

	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	res, err := tx.Exec(`INSERT INTO events(title, notes, start_at, end_at, all_day, remind_before_minutes, status, repeat, series_id, created_at, owner, owner_label)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?)`,
		title, strings.TrimSpace(in.Notes), fmtTime(start), fmtTimePtr(end), boolInt(in.AllDay), nullIntPtr(in.RemindBeforeMinutes), EventScheduled, in.Repeat, fmtTime(now), owner, ownerLabel)
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`UPDATE events SET series_id = ? WHERE id = ?`, id, id); err != nil {
		return nil, err
	}
	if in.RemindBeforeMinutes != nil {
		for _, fireAt := range eventReminderFires(start, in.RemindBeforeMinutes, now) {
			if _, err := insertReminderTx(tx, title, fireAt, KindEvent, nil, &id, fireAt.Equal(start), false, owner, ownerLabel, now); err != nil {
				return nil, err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetEvent(id)
}

func nullIntPtr(p *int) any {
	if p == nil {
		return nil
	}
	return *p
}

func (s *Store) GetEvent(id int64) (*Event, error) {
	e, err := scanEvent(s.db.QueryRow(`SELECT `+eventColumns+` FROM events WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: event %d", ErrNotFound, id)
	}
	if err != nil {
		return nil, err
	}
	return e, nil
}

// eventReminderFires returns future reminder moments for an event. An event
// with a configured reminder is notified both N minutes before start (when
// N > 0) and at the start moment. Events without a reminder rule produce none.
func eventReminderFires(start time.Time, remindBefore *int, now time.Time) []time.Time {
	if remindBefore == nil {
		return nil
	}
	out := make([]time.Time, 0, 2)
	if *remindBefore > 0 {
		advance := start.Add(-time.Duration(*remindBefore) * time.Minute)
		if advance.After(now) {
			out = append(out, advance)
		}
	}
	if start.After(now) {
		out = append(out, start)
	}
	return out
}

// UpdateEvent patches an event and reconciles its pending reminder.
func (s *Store) UpdateEvent(id int64, p EventPatch, now time.Time) (*Event, error) {
	now = norm(now)
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	e, err := scanEvent(tx.QueryRow(`SELECT `+eventColumns+` FROM events WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: event %d", ErrNotFound, id)
	}
	if err != nil {
		return nil, err
	}
	if e.Status == EventCancelled {
		return nil, fmt.Errorf("%w: event %d is cancelled", ErrInvalid, id)
	}
	if p.Title != nil {
		title, err := trimTitle(*p.Title)
		if err != nil {
			return nil, err
		}
		e.Title = title
	}
	if p.Notes != nil {
		e.Notes = strings.TrimSpace(*p.Notes)
	}
	timeChanged := false
	if p.StartAt != nil {
		if p.StartAt.IsZero() {
			return nil, fmt.Errorf("%w: start time is required", ErrInvalid)
		}
		e.StartAt = norm(*p.StartAt)
		timeChanged = true
	}
	if p.EndAt.Set {
		if p.EndAt.Value == nil {
			e.EndAt = nil
		} else {
			v := norm(*p.EndAt.Value)
			e.EndAt = &v
		}
	}
	if p.AllDay != nil {
		e.AllDay = *p.AllDay
		timeChanged = true
	}
	if p.RemindBeforeMinutes.Set {
		if err := validateRemindBefore(p.RemindBeforeMinutes.Value); err != nil {
			return nil, err
		}
		e.RemindBeforeMinutes = p.RemindBeforeMinutes.Value
		timeChanged = true
	}
	if p.Repeat != nil {
		if !validRepeat(*p.Repeat) {
			return nil, fmt.Errorf("%w: unknown repeat %q", ErrInvalid, *p.Repeat)
		}
		e.Repeat = *p.Repeat
	}
	if e.AllDay {
		e.StartAt = localMidnight(e.StartAt, s.loc)
		if e.EndAt != nil {
			v := localMidnight(*e.EndAt, s.loc)
			e.EndAt = &v
		}
	}
	if e.EndAt != nil && !e.EndAt.After(e.StartAt) {
		return nil, fmt.Errorf("%w: end time must be after start time", ErrInvalid)
	}

	if _, err := tx.Exec(`UPDATE events SET title=?, notes=?, start_at=?, end_at=?, all_day=?, remind_before_minutes=?, repeat=? WHERE id=?`,
		e.Title, e.Notes, fmtTime(e.StartAt), fmtTimePtr(e.EndAt), boolInt(e.AllDay), nullIntPtr(e.RemindBeforeMinutes), e.Repeat, id); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`UPDATE reminders SET text=? WHERE kind=? AND event_id=?`, e.Title, KindEvent, id); err != nil {
		return nil, err
	}
	if timeChanged {
		if err := s.syncEventReminderTx(tx, e, now); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetEvent(id)
}

func (s *Store) syncEventReminderTx(tx dbtx, e *Event, now time.Time) error {
	return reconcileEventRemindersTx(tx, e, now, 0)
}

// reconcileEventRemindersTx makes the pending event reminders match the
// desired rule (advance + start). preserveID, when non-zero, is reused for the
// first desired firing (used by UpdateReminder so an edited reminder keeps its ID).
func reconcileEventRemindersTx(tx dbtx, e *Event, now time.Time, preserveID int64) error {
	rows, err := tx.Query(`SELECT id FROM reminders WHERE kind = ? AND event_id = ? AND status = ? ORDER BY id`, KindEvent, e.ID, ReminderPending)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	if preserveID > 0 {
		filtered := []int64{preserveID}
		for _, id := range ids {
			if id != preserveID {
				filtered = append(filtered, id)
			}
		}
		ids = filtered
	}

	desired := eventReminderFires(e.StartAt, e.RemindBeforeMinutes, now)
	for i, fire := range desired {
		if i < len(ids) {
			id := ids[i]
			if _, err := tx.Exec(`UPDATE reminders SET text = ?, fire_at = ?, status = ?, next_attempt_at = NULL, sent_at = NULL, attempts = 0, event_start = ? WHERE id = ?`,
				e.Title, fmtTime(fire), ReminderPending, boolInt(fire.Equal(e.StartAt)), id); err != nil {
				return err
			}
			continue
		}
		if _, err := insertReminderTx(tx, e.Title, fire, KindEvent, nil, &e.ID, fire.Equal(e.StartAt), false, e.Owner, e.OwnerLabel, now); err != nil {
			return err
		}
	}
	for _, id := range ids[minInt(len(desired), len(ids)):] {
		if _, err := tx.Exec(`UPDATE reminders SET status = ?, next_attempt_at = NULL WHERE id = ?`, ReminderCancelled, id); err != nil {
			return err
		}
	}
	return nil
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// CancelEvent cancels an event and its pending reminder.
func (s *Store) CancelEvent(id int64, now time.Time) (*Event, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	e, err := scanEvent(tx.QueryRow(`SELECT `+eventColumns+` FROM events WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: event %d", ErrNotFound, id)
	}
	if err != nil {
		return nil, err
	}
	if e.Status == EventCancelled {
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		return e, nil
	}
	// Cancelling a repeating event cancels this occurrence and all later ones
	// in the series, so the result does not depend on whether the next
	// occurrence has already been materialized by the scheduler.
	ids := []int64{id}
	if e.Repeat != "" {
		rows, err := tx.Query(`SELECT id FROM events WHERE series_id = ? AND status = ? AND start_at >= ? AND id != ?`,
			e.SeriesID, EventScheduled, fmtTime(e.StartAt), id)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var other int64
			if err := rows.Scan(&other); err != nil {
				rows.Close()
				return nil, err
			}
			ids = append(ids, other)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	for _, evID := range ids {
		if _, err := tx.Exec(`UPDATE events SET status = ? WHERE id = ?`, EventCancelled, evID); err != nil {
			return nil, err
		}
		if err := cancelPendingEventRemindersTx(tx, evID); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	e.Status = EventCancelled
	return e, nil
}

// ListEvents returns scheduled events overlapping [from, to). Multi-day events
// whose start is before from but whose end is after from are included.
func (s *Store) ListEvents(from, to time.Time) ([]*Event, error) {
	rows, err := s.db.Query(`SELECT `+eventColumns+` FROM events
		WHERE status = ? AND start_at < ?
		  AND ((end_at IS NOT NULL AND end_at > ?) OR (end_at IS NULL AND start_at >= ?))
		ORDER BY start_at ASC, id ASC`, EventScheduled, fmtTime(to), fmtTime(from), fmtTime(from))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Event{}
	for rows.Next() {
		e, err := scanEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// ListEventsAll returns events starting at or after from (optionally before
// to), ordered by start time. Cancelled events are excluded unless requested.
func (s *Store) ListEventsAll(from time.Time, to *time.Time, includeCancelled bool) ([]*Event, error) {
	query := `SELECT ` + eventColumns + ` FROM events WHERE start_at >= ?`
	args := []any{fmtTime(from)}
	if !includeCancelled {
		query += ` AND status = ?`
		args = append(args, EventScheduled)
	}
	if to != nil {
		query += ` AND start_at < ?`
		args = append(args, fmtTime(*to))
	}
	query += ` ORDER BY start_at ASC, id ASC`
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Event{}
	for rows.Next() {
		e, err := scanEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// GenerateNextOccurrences materializes the next occurrence for repeating
// events whose current occurrence has already started. Missed occurrences are
// skipped; only the next upcoming one is created. It returns the created events.
func (s *Store) GenerateNextOccurrences(now time.Time) ([]*Event, error) {
	now = norm(now)
	rows, err := s.db.Query(`SELECT DISTINCT series_id FROM events
		WHERE repeat != '' AND status = ? AND start_at <= ?`, EventScheduled, fmtTime(now))
	if err != nil {
		return nil, err
	}
	var series []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		series = append(series, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	var created []*Event
	for _, seriesID := range series {
		ev, err := s.generateNextForSeries(seriesID, now)
		if err != nil {
			return created, err
		}
		if ev != nil {
			created = append(created, ev)
		}
	}
	return created, nil
}

func (s *Store) generateNextForSeries(seriesID int64, now time.Time) (*Event, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	// Use the latest occurrence of the entire series as the template, so edits
	// made to the current occurrence (duration, title, notes, reminder, repeat,
	// etc.) carry over to the next one. If repeat was cleared on the latest
	// occurrence or it was cancelled, the series is stopped.
	latest, err := scanEvent(tx.QueryRow(`SELECT `+eventColumns+` FROM events WHERE series_id = ? ORDER BY start_at DESC LIMIT 1`, seriesID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if latest.Repeat == "" || latest.Status != EventScheduled {
		return nil, nil
	}
	// The next occurrence is already scheduled.
	if latest.StartAt.After(now) {
		return nil, nil
	}
	// Remember the original anchor date so month-end repeats (Jan 31, Feb 29)
	// do not drift to the 28th.
	var anchorStr string
	err = tx.QueryRow(`SELECT start_at FROM events WHERE series_id = ? ORDER BY start_at ASC LIMIT 1`, seriesID).Scan(&anchorStr)
	if err != nil {
		return nil, err
	}
	anchor, err := parseTime(anchorStr)
	if err != nil {
		return nil, err
	}
	next, err := AddPeriodAnchored(latest.StartAt, anchor, latest.Repeat, s.loc)
	if err != nil {
		return nil, err
	}
	for !next.After(now) {
		next, err = AddPeriodAnchored(next, anchor, latest.Repeat, s.loc)
		if err != nil {
			return nil, err
		}
	}
	// Do not duplicate an occurrence already present.
	var exists int
	err = tx.QueryRow(`SELECT COUNT(1) FROM events WHERE series_id = ? AND start_at = ?`, seriesID, fmtTime(next)).Scan(&exists)
	if err != nil {
		return nil, err
	}
	if exists > 0 {
		return nil, nil
	}
	var end *time.Time
	if latest.EndAt != nil {
		dur := latest.EndAt.Sub(latest.StartAt)
		e := next.Add(dur)
		end = &e
	}
	res, err := tx.Exec(`INSERT INTO events(title, notes, start_at, end_at, all_day, remind_before_minutes, status, repeat, series_id, created_at, owner, owner_label)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		latest.Title, latest.Notes, fmtTime(next), fmtTimePtr(end), boolInt(latest.AllDay), nullIntPtr(latest.RemindBeforeMinutes), EventScheduled, latest.Repeat, seriesID, fmtTime(now), latest.Owner, latest.OwnerLabel)
	if err != nil {
		return nil, err
	}
	newID, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	if latest.RemindBeforeMinutes != nil {
		for _, fireAt := range eventReminderFires(next, latest.RemindBeforeMinutes, now) {
			if _, err := insertReminderTx(tx, latest.Title, fireAt, KindEvent, nil, &newID, fireAt.Equal(next), false, latest.Owner, latest.OwnerLabel, now); err != nil {
				return nil, err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetEvent(newID)
}
