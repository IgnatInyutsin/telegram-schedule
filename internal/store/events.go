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
		fireAt := start.Add(-time.Duration(*in.RemindBeforeMinutes) * time.Minute)
		if _, err := insertReminderTx(tx, title, fireAt, KindEvent, nil, &id, owner, ownerLabel, now); err != nil {
			return nil, err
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

func eventReminderFire(e *Event) *time.Time {
	if e.RemindBeforeMinutes == nil {
		return nil
	}
	f := e.StartAt.Add(-time.Duration(*e.RemindBeforeMinutes) * time.Minute)
	return &f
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

	desired := eventReminderFire(e)
	if desired == nil {
		for _, id := range ids {
			if _, err := tx.Exec(`UPDATE reminders SET status = ?, next_attempt_at = NULL WHERE id = ?`, ReminderCancelled, id); err != nil {
				return err
			}
		}
		return nil
	}
	if len(ids) > 0 {
		if _, err := tx.Exec(`UPDATE reminders SET fire_at = ?, next_attempt_at = NULL WHERE id = ?`, fmtTime(*desired), ids[0]); err != nil {
			return err
		}
		for _, id := range ids[1:] {
			if _, err := tx.Exec(`UPDATE reminders SET status = ?, next_attempt_at = NULL WHERE id = ?`, ReminderCancelled, id); err != nil {
				return err
			}
		}
		return nil
	}
	if !desired.After(now) {
		return nil
	}
	_, err = insertReminderTx(tx, e.Title, *desired, KindEvent, nil, &e.ID, e.Owner, e.OwnerLabel, now)
	return err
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
	if _, err := tx.Exec(`UPDATE events SET status = ? WHERE id = ?`, EventCancelled, id); err != nil {
		return nil, err
	}
	if err := cancelPendingEventRemindersTx(tx, id); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	e.Status = EventCancelled
	return e, nil
}

// ListEvents returns scheduled events whose start is in [from, to).
func (s *Store) ListEvents(from, to time.Time) ([]*Event, error) {
	rows, err := s.db.Query(`SELECT `+eventColumns+` FROM events
		WHERE status = ? AND start_at >= ? AND start_at < ?
		ORDER BY start_at ASC, id ASC`, EventScheduled, fmtTime(from), fmtTime(to))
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

	var latestStr string
	err = tx.QueryRow(`SELECT start_at FROM events WHERE series_id = ? AND repeat != '' ORDER BY start_at DESC LIMIT 1`, seriesID).Scan(&latestStr)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	latest, err := parseTime(latestStr)
	if err != nil {
		return nil, err
	}
	// The next occurrence is already scheduled.
	if latest.After(now) {
		return nil, nil
	}
	template, err := scanEvent(tx.QueryRow(`SELECT `+eventColumns+` FROM events WHERE series_id = ? AND repeat != '' ORDER BY start_at ASC LIMIT 1`, seriesID))
	if err != nil {
		return nil, err
	}
	if template.Status != EventScheduled {
		return nil, nil
	}
	next, err := AddPeriod(latest, template.Repeat, s.loc)
	if err != nil {
		return nil, err
	}
	for !next.After(now) {
		next, err = AddPeriod(next, template.Repeat, s.loc)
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
	if template.EndAt != nil {
		dur := template.EndAt.Sub(template.StartAt)
		e := next.Add(dur)
		end = &e
	}
	res, err := tx.Exec(`INSERT INTO events(title, notes, start_at, end_at, all_day, remind_before_minutes, status, repeat, series_id, created_at, owner, owner_label)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		template.Title, template.Notes, fmtTime(next), fmtTimePtr(end), boolInt(template.AllDay), nullIntPtr(template.RemindBeforeMinutes), EventScheduled, template.Repeat, seriesID, fmtTime(now), template.Owner, template.OwnerLabel)
	if err != nil {
		return nil, err
	}
	newID, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	if template.RemindBeforeMinutes != nil {
		fireAt := next.Add(-time.Duration(*template.RemindBeforeMinutes) * time.Minute)
		if _, err := insertReminderTx(tx, template.Title, fireAt, KindEvent, nil, &newID, template.Owner, template.OwnerLabel, now); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetEvent(newID)
}
