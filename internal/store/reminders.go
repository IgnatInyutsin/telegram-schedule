package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	MaxReminderAttempts = 5
	retryBaseDelay      = 30 * time.Second
)

type Reminder struct {
	ID            int64      `json:"id"`
	Text          string     `json:"text"`
	FireAt        time.Time  `json:"fire_at"`
	Kind          string     `json:"kind"`
	TaskID        *int64     `json:"task_id,omitempty"`
	EventID       *int64     `json:"event_id,omitempty"`
	Status        string     `json:"status"`
	Attempts      int        `json:"attempts"`
	NextAttemptAt *time.Time `json:"next_attempt_at,omitempty"`
	SentAt        *time.Time `json:"sent_at,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	Owner         string     `json:"owner,omitempty"`
	OwnerLabel    string     `json:"owner_label,omitempty"`
}

const reminderColumns = `id, text, fire_at, kind, task_id, event_id, status, attempts, next_attempt_at, sent_at, created_at, owner, owner_label`

func scanReminder(sc scanner) (*Reminder, error) {
	var (
		r                   Reminder
		fireAt, createdAt   string
		taskID, eventID     sql.NullInt64
		nextAttempt, sentAt sql.NullString
	)
	if err := sc.Scan(&r.ID, &r.Text, &fireAt, &r.Kind, &taskID, &eventID, &r.Status, &r.Attempts, &nextAttempt, &sentAt, &createdAt, &r.Owner, &r.OwnerLabel); err != nil {
		return nil, err
	}
	var err error
	if r.FireAt, err = parseTime(fireAt); err != nil {
		return nil, err
	}
	if r.CreatedAt, err = parseTime(createdAt); err != nil {
		return nil, err
	}
	if taskID.Valid {
		v := taskID.Int64
		r.TaskID = &v
	}
	if eventID.Valid {
		v := eventID.Int64
		r.EventID = &v
	}
	if r.NextAttemptAt, err = parseNullTime(nextAttempt); err != nil {
		return nil, err
	}
	if r.SentAt, err = parseNullTime(sentAt); err != nil {
		return nil, err
	}
	return &r, nil
}

func insertReminderTx(tx dbtx, text string, fireAt time.Time, kind string, taskID, eventID *int64, owner, ownerLabel string, now time.Time) (int64, error) {
	owner, ownerLabel = normalizeOwner(owner, ownerLabel)
	res, err := tx.Exec(`INSERT INTO reminders(text, fire_at, kind, task_id, event_id, status, attempts, created_at, owner, owner_label)
		VALUES(?, ?, ?, ?, ?, ?, 0, ?, ?, ?)`,
		text, fmtTime(fireAt), kind, nullInt(taskID), nullInt(eventID), ReminderPending, fmtTime(now), owner, ownerLabel)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func nullInt(p *int64) any {
	if p == nil {
		return nil
	}
	return *p
}

// CreateReminder creates a user-owned standalone reminder.
func (s *Store) CreateReminder(text string, fireAt, now time.Time) (*Reminder, error) {
	return s.CreateReminderOwned(text, fireAt, OwnerUser, "", now)
}

// CreateReminderOwned creates a standalone reminder owned by the given owner.
func (s *Store) CreateReminderOwned(text string, fireAt time.Time, owner, ownerLabel string, now time.Time) (*Reminder, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, fmt.Errorf("%w: reminder text is required", ErrInvalid)
	}
	if fireAt.IsZero() {
		return nil, fmt.Errorf("%w: fire time is required", ErrInvalid)
	}
	id, err := insertReminderTx(s.db, text, fireAt, KindStandalone, nil, nil, owner, ownerLabel, norm(now))
	if err != nil {
		return nil, err
	}
	return s.GetReminder(id)
}

func (s *Store) GetReminder(id int64) (*Reminder, error) {
	r, err := scanReminder(s.db.QueryRow(`SELECT `+reminderColumns+` FROM reminders WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: reminder %d", ErrNotFound, id)
	}
	if err != nil {
		return nil, err
	}
	return r, nil
}

func cancelPendingTaskRemindersTx(tx dbtx, taskID int64) error {
	_, err := tx.Exec(`UPDATE reminders SET status = ?, next_attempt_at = NULL WHERE kind = ? AND task_id = ? AND status = ?`,
		ReminderCancelled, KindTask, taskID, ReminderPending)
	return err
}

func cancelPendingEventRemindersTx(tx dbtx, eventID int64) error {
	_, err := tx.Exec(`UPDATE reminders SET status = ?, next_attempt_at = NULL WHERE kind = ? AND event_id = ? AND status = ?`,
		ReminderCancelled, KindEvent, eventID, ReminderPending)
	return err
}

// syncTaskReminderTx reconciles the single pending reminder of a task with remindAt.
func syncTaskReminderTx(tx dbtx, taskID int64, title, owner, ownerLabel string, remindAt *time.Time, now time.Time) error {
	rows, err := tx.Query(`SELECT id FROM reminders WHERE kind = ? AND task_id = ? AND status = ? ORDER BY id`, KindTask, taskID, ReminderPending)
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

	if remindAt == nil {
		for _, id := range ids {
			if _, err := tx.Exec(`UPDATE reminders SET status = ?, next_attempt_at = NULL WHERE id = ?`, ReminderCancelled, id); err != nil {
				return err
			}
		}
		return nil
	}
	if len(ids) > 0 {
		if _, err := tx.Exec(`UPDATE reminders SET fire_at = ?, next_attempt_at = NULL WHERE id = ?`, fmtTime(*remindAt), ids[0]); err != nil {
			return err
		}
		for _, id := range ids[1:] {
			if _, err := tx.Exec(`UPDATE reminders SET status = ?, next_attempt_at = NULL WHERE id = ?`, ReminderCancelled, id); err != nil {
				return err
			}
		}
		return nil
	}
	_, err = insertReminderTx(tx, title, *remindAt, KindTask, &taskID, nil, owner, ownerLabel, now)
	return err
}

// PendingTaskReminder returns the pending reminder of a task, if any.
func (s *Store) PendingTaskReminder(taskID int64) (*Reminder, error) {
	r, err := scanReminder(s.db.QueryRow(`SELECT `+reminderColumns+` FROM reminders
		WHERE kind = ? AND task_id = ? AND status = ? ORDER BY id DESC LIMIT 1`, KindTask, taskID, ReminderPending))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return r, nil
}

// PendingEventReminder returns the pending reminder of an event, if any.
func (s *Store) PendingEventReminder(eventID int64) (*Reminder, error) {
	r, err := scanReminder(s.db.QueryRow(`SELECT `+reminderColumns+` FROM reminders
		WHERE kind = ? AND event_id = ? AND status = ? ORDER BY id DESC LIMIT 1`, KindEvent, eventID, ReminderPending))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return r, nil
}

// DueReminders returns pending reminders that are due and ready for another attempt.
func (s *Store) DueReminders(now time.Time) ([]*Reminder, error) {
	nowStr := fmtTime(now)
	rows, err := s.db.Query(`SELECT `+reminderColumns+` FROM reminders
		WHERE status = ? AND fire_at <= ? AND (next_attempt_at IS NULL OR next_attempt_at <= ?)
		ORDER BY fire_at ASC, id ASC`, ReminderPending, nowStr, nowStr)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Reminder{}
	for rows.Next() {
		r, err := scanReminder(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// MarkReminderSent records a successful delivery.
func (s *Store) MarkReminderSent(id int64, now time.Time) error {
	res, err := s.db.Exec(`UPDATE reminders SET status = ?, sent_at = ?, next_attempt_at = NULL, attempts = attempts + 1 WHERE id = ?`,
		ReminderSent, fmtTime(now), id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("%w: reminder %d", ErrNotFound, id)
	}
	return nil
}

// MarkReminderFailed records a failed delivery and schedules a retry with backoff.
func (s *Store) MarkReminderFailed(id int64, now time.Time) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var attempts int
	err = tx.QueryRow(`SELECT attempts FROM reminders WHERE id = ?`, id).Scan(&attempts)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: reminder %d", ErrNotFound, id)
	}
	if err != nil {
		return err
	}
	attempts++
	if attempts >= MaxReminderAttempts {
		if _, err := tx.Exec(`UPDATE reminders SET status = ?, attempts = ?, next_attempt_at = NULL WHERE id = ?`, ReminderFailed, attempts, id); err != nil {
			return err
		}
	} else {
		delay := retryBaseDelay << (attempts - 1)
		next := norm(now).Add(delay)
		if _, err := tx.Exec(`UPDATE reminders SET attempts = ?, next_attempt_at = ? WHERE id = ?`, attempts, fmtTime(next), id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SnoozeReminder reschedules a reminder (pending or already sent) for a new time.
// For a task reminder the task's remind_at is kept in sync.
func (s *Store) SnoozeReminder(id int64, until time.Time) (*Reminder, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	r, err := scanReminder(tx.QueryRow(`SELECT `+reminderColumns+` FROM reminders WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: reminder %d", ErrNotFound, id)
	}
	if err != nil {
		return nil, err
	}
	if r.Status == ReminderCancelled {
		return nil, fmt.Errorf("%w: reminder %d is cancelled", ErrInvalid, id)
	}
	if _, err := tx.Exec(`UPDATE reminders SET status = ?, fire_at = ?, next_attempt_at = NULL, sent_at = NULL, attempts = 0 WHERE id = ?`,
		ReminderPending, fmtTime(until), id); err != nil {
		return nil, err
	}
	if r.Kind == KindTask && r.TaskID != nil {
		if _, err := tx.Exec(`UPDATE tasks SET remind_at = ? WHERE id = ?`, fmtTime(until), *r.TaskID); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetReminder(id)
}

// ReminderPatch describes mutable fields of a reminder.
type ReminderPatch struct {
	Text   *string
	FireAt *time.Time
}

// UpdateReminder changes a reminder's text (standalone only) and/or fire time.
// For task reminders tasks.remind_at is updated; for event reminders the event's
// remind_before_minutes is updated, so the new time must be before event start.
func (s *Store) UpdateReminder(id int64, p ReminderPatch, now time.Time) (*Reminder, error) {
	if p.Text == nil && p.FireAt == nil {
		return nil, fmt.Errorf("%w: nothing to update", ErrInvalid)
	}
	now = norm(now)
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	r, err := scanReminder(tx.QueryRow(`SELECT `+reminderColumns+` FROM reminders WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: reminder %d", ErrNotFound, id)
	}
	if err != nil {
		return nil, err
	}
	if r.Status == ReminderCancelled {
		return nil, fmt.Errorf("%w: reminder %d is cancelled", ErrInvalid, id)
	}

	text := r.Text
	if p.Text != nil {
		if r.Kind != KindStandalone {
			return nil, fmt.Errorf("%w: text of a task/event reminder follows the task/event title", ErrInvalid)
		}
		text = strings.TrimSpace(*p.Text)
		if text == "" {
			return nil, fmt.Errorf("%w: reminder text is required", ErrInvalid)
		}
	}
	fireAt := r.FireAt
	if p.FireAt != nil {
		if p.FireAt.IsZero() {
			return nil, fmt.Errorf("%w: fire time is required", ErrInvalid)
		}
		if !p.FireAt.After(now) {
			return nil, fmt.Errorf("%w: reminder time must be in the future", ErrInvalid)
		}
		fireAt = norm(*p.FireAt)
		if r.Kind == KindEvent && r.EventID != nil {
			e, err := scanEvent(tx.QueryRow(`SELECT `+eventColumns+` FROM events WHERE id = ?`, *r.EventID))
			if err != nil {
				return nil, err
			}
			if !fireAt.Before(e.StartAt) {
				return nil, fmt.Errorf("%w: event reminder must be before the event start %s", ErrInvalid, e.StartAt.In(s.loc).Format("02.01.2006 15:04"))
			}
			mins := int(e.StartAt.Sub(fireAt).Round(time.Minute) / time.Minute)
			if mins < 0 || mins > 60*24*366 {
				return nil, fmt.Errorf("%w: invalid remind_before_minutes", ErrInvalid)
			}
			if _, err := tx.Exec(`UPDATE events SET remind_before_minutes = ? WHERE id = ?`, mins, e.ID); err != nil {
				return nil, err
			}
		}
		if r.Kind == KindTask && r.TaskID != nil {
			if _, err := tx.Exec(`UPDATE tasks SET remind_at = ? WHERE id = ?`, fmtTime(fireAt), *r.TaskID); err != nil {
				return nil, err
			}
		}
	}

	status := r.Status
	var sentAt any = fmtTimePtr(r.SentAt)
	attempts := r.Attempts
	if p.FireAt != nil {
		status = ReminderPending
		sentAt = nil
		attempts = 0
	}
	if _, err := tx.Exec(`UPDATE reminders SET text = ?, fire_at = ?, status = ?, next_attempt_at = NULL, sent_at = ?, attempts = ? WHERE id = ?`,
		text, fmtTime(fireAt), status, sentAt, attempts, id); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetReminder(id)
}

// CancelReminder cancels a reminder so it will not fire and clears the
// reminder reference on the parent task/event.
func (s *Store) CancelReminder(id int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	r, err := scanReminder(tx.QueryRow(`SELECT `+reminderColumns+` FROM reminders WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: reminder %d", ErrNotFound, id)
	}
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE reminders SET status = ?, next_attempt_at = NULL WHERE id = ?`, ReminderCancelled, id); err != nil {
		return err
	}
	if r.Kind == KindTask && r.TaskID != nil && r.Status != ReminderCancelled && r.Status != ReminderSent {
		if _, err := tx.Exec(`UPDATE tasks SET remind_at = NULL WHERE id = ?`, *r.TaskID); err != nil {
			return err
		}
	}
	if r.Kind == KindEvent && r.EventID != nil && r.Status != ReminderCancelled && r.Status != ReminderSent {
		if _, err := tx.Exec(`UPDATE events SET remind_before_minutes = NULL WHERE id = ?`, *r.EventID); err != nil {
			return err
		}
	}
	return tx.Commit()
}
