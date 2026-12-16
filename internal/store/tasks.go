package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

type dbtx interface {
	Exec(query string, args ...any) (sql.Result, error)
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
}

type scanner interface {
	Scan(dest ...any) error
}

// OptionalTime distinguishes "field not provided" from "explicitly null".
type OptionalTime struct {
	Set   bool
	Value *time.Time
}

// OptionalInt distinguishes "field not provided" from "explicitly null".
type OptionalInt struct {
	Set   bool
	Value *int
}

type Task struct {
	ID          int64      `json:"id"`
	Title       string     `json:"title"`
	Notes       string     `json:"notes,omitempty"`
	DueAt       *time.Time `json:"due_at,omitempty"`
	DueDateOnly bool       `json:"due_date_only,omitempty"`
	RemindAt    *time.Time `json:"remind_at,omitempty"`
	Priority    int        `json:"priority"`
	Status      string     `json:"status"`
	Repeat      string     `json:"repeat,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
	Owner       string     `json:"owner,omitempty"`
	OwnerLabel  string     `json:"owner_label,omitempty"`

	// Internal recurrence state: the anchor date defines the original day of
	// month for monthly/yearly repeats; the offset preserves the reminder's
	// position relative to the deadline even after snoozing a single firing.
	repeatAnchor          *time.Time
	repeatRemindOffsetSec *int
}

type TaskInput struct {
	Title       string
	Notes       string
	DueAt       *time.Time
	DueDateOnly bool
	RemindAt    *time.Time
	Priority    int
	Repeat      string
	Owner       string
	OwnerLabel  string
}

type TaskPatch struct {
	Title       *string
	Notes       *string
	DueAt       OptionalTime
	DueDateOnly *bool
	RemindAt    OptionalTime
	Priority    *int
	Repeat      *string
	Status      *string
}

const taskColumns = `id, title, notes, due_at, due_date_only, remind_at, priority, status, repeat, created_at, completed_at, owner, owner_label, repeat_anchor_at, repeat_remind_offset_seconds`

func scanTask(sc scanner) (*Task, error) {
	var (
		t                       Task
		dueAt, remindAt, compAt sql.NullString
		anchorAt                sql.NullString
		remindOffset            sql.NullInt64
		createdAt               string
		dueDateOnly             int
	)
	if err := sc.Scan(&t.ID, &t.Title, &t.Notes, &dueAt, &dueDateOnly, &remindAt, &t.Priority, &t.Status, &t.Repeat, &createdAt, &compAt, &t.Owner, &t.OwnerLabel, &anchorAt, &remindOffset); err != nil {
		return nil, err
	}
	var err error
	if t.DueAt, err = parseNullTime(dueAt); err != nil {
		return nil, err
	}
	if t.RemindAt, err = parseNullTime(remindAt); err != nil {
		return nil, err
	}
	if t.CompletedAt, err = parseNullTime(compAt); err != nil {
		return nil, err
	}
	if t.repeatAnchor, err = parseNullTime(anchorAt); err != nil {
		return nil, err
	}
	if remindOffset.Valid {
		v := int(remindOffset.Int64)
		t.repeatRemindOffsetSec = &v
	}
	t.DueDateOnly = dueDateOnly != 0
	if t.CreatedAt, err = parseTime(createdAt); err != nil {
		return nil, err
	}
	return &t, nil
}

func repeatAnchorValue(repeat string, due *time.Time) any {
	if repeat == "" || due == nil {
		return nil
	}
	return fmtTime(*due)
}

func repeatRemindOffsetValue(repeat string, due, remind *time.Time) any {
	if repeat == "" || due == nil || remind == nil {
		return nil
	}
	return int(due.Sub(*remind) / time.Second)
}

func normalizeDue(due *time.Time, dateOnly bool, loc *time.Location) *time.Time {
	if due == nil || !dateOnly {
		return due
	}
	lt := due.In(loc)
	end := time.Date(lt.Year(), lt.Month(), lt.Day(), 23, 59, 59, 0, loc).UTC()
	return &end
}

func normalizeRemind(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	n := norm(*t)
	return &n
}

// CreateTask creates a task and, when RemindAt is set, its pending reminder.
func (s *Store) CreateTask(in TaskInput, now time.Time) (*Task, error) {
	title, err := trimTitle(in.Title)
	if err != nil {
		return nil, err
	}
	if !validRepeat(in.Repeat) {
		return nil, fmt.Errorf("%w: unknown repeat %q", ErrInvalid, in.Repeat)
	}
	if in.Priority < 0 || in.Priority > 2 {
		return nil, fmt.Errorf("%w: priority must be 0..2", ErrInvalid)
	}
	due := normalizeDue(in.DueAt, in.DueDateOnly, s.loc)
	remind := normalizeRemind(in.RemindAt)
	if in.Repeat != "" && due == nil {
		return nil, fmt.Errorf("%w: repeating task requires due time (срок)", ErrInvalid)
	}
	now = norm(now)
	owner, ownerLabel := normalizeOwner(in.Owner, in.OwnerLabel)

	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	res, err := tx.Exec(`INSERT INTO tasks(title, notes, due_at, due_date_only, remind_at, priority, status, repeat, created_at, owner, owner_label, repeat_anchor_at, repeat_remind_offset_seconds)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		title, strings.TrimSpace(in.Notes), fmtTimePtr(due), boolInt(in.DueDateOnly), fmtTimePtr(remind), in.Priority, TaskOpen, in.Repeat, fmtTime(now), owner, ownerLabel,
		repeatAnchorValue(in.Repeat, due), repeatRemindOffsetValue(in.Repeat, due, remind))
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	if remind != nil {
		if _, err := insertReminderTx(tx, title, *remind, KindTask, &id, nil, false, false, owner, ownerLabel, now); err != nil {
			return nil, err
		}
	}
	if err := syncTaskAutoDueReminderTx(tx, &Task{
		ID: id, Title: title, DueAt: due, DueDateOnly: in.DueDateOnly, Priority: in.Priority,
		Status: TaskOpen, Owner: owner, OwnerLabel: ownerLabel,
	}, now); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetTask(id)
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (s *Store) GetTask(id int64) (*Task, error) {
	t, err := scanTask(s.db.QueryRow(`SELECT `+taskColumns+` FROM tasks WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: task %d", ErrNotFound, id)
	}
	if err != nil {
		return nil, err
	}
	return t, nil
}

// UpdateTask patches a task. Completing a task must go through CompleteTask.
func (s *Store) UpdateTask(id int64, p TaskPatch, now time.Time) (*Task, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	t, err := scanTask(tx.QueryRow(`SELECT `+taskColumns+` FROM tasks WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: task %d", ErrNotFound, id)
	}
	if err != nil {
		return nil, err
	}

	if p.Title != nil {
		title, err := trimTitle(*p.Title)
		if err != nil {
			return nil, err
		}
		t.Title = title
	}
	if p.Notes != nil {
		t.Notes = strings.TrimSpace(*p.Notes)
	}
	if p.DueAt.Set {
		t.DueAt = normalizeRemind(p.DueAt.Value)
		// An explicit datetime wins over the previous date-only flag unless set below.
		t.DueDateOnly = false
	}
	if p.DueDateOnly != nil {
		t.DueDateOnly = *p.DueDateOnly
	}
	if t.DueAt != nil && t.DueDateOnly {
		t.DueAt = normalizeDue(t.DueAt, true, s.loc)
	}
	if p.RemindAt.Set {
		t.RemindAt = normalizeRemind(p.RemindAt.Value)
	}
	if p.Priority != nil {
		if *p.Priority < 0 || *p.Priority > 2 {
			return nil, fmt.Errorf("%w: priority must be 0..2", ErrInvalid)
		}
		t.Priority = *p.Priority
	}
	if p.Repeat != nil {
		if !validRepeat(*p.Repeat) {
			return nil, fmt.Errorf("%w: unknown repeat %q", ErrInvalid, *p.Repeat)
		}
		t.Repeat = *p.Repeat
	}
	if p.Status != nil {
		switch *p.Status {
		case TaskOpen, TaskCancelled:
			t.Status = *p.Status
		case TaskDone:
			return nil, fmt.Errorf("%w: use complete_task to complete a task", ErrInvalid)
		default:
			return nil, fmt.Errorf("%w: unknown task status %q", ErrInvalid, *p.Status)
		}
	}
	if t.Repeat != "" && t.DueAt == nil {
		return nil, fmt.Errorf("%w: repeating task requires due time (срок)", ErrInvalid)
	}
	if t.Status != TaskOpen && p.RemindAt.Set && p.RemindAt.Value != nil {
		return nil, fmt.Errorf("%w: cannot schedule a reminder for a closed task", ErrInvalid)
	}
	if t.Status != TaskOpen {
		t.RemindAt = nil
		t.repeatAnchor = nil
		t.repeatRemindOffsetSec = nil
	} else if t.Repeat == "" {
		t.repeatAnchor = nil
		t.repeatRemindOffsetSec = nil
	} else {
		if (p.DueAt.Set || p.Repeat != nil || t.repeatAnchor == nil) && t.DueAt != nil {
			v := *t.DueAt
			t.repeatAnchor = &v
		}
		if p.DueAt.Set || p.RemindAt.Set || p.Repeat != nil || t.repeatRemindOffsetSec == nil {
			if t.DueAt != nil && t.RemindAt != nil {
				v := int(t.DueAt.Sub(*t.RemindAt) / time.Second)
				t.repeatRemindOffsetSec = &v
			} else {
				t.repeatRemindOffsetSec = nil
			}
		}
	}

	var completedAt *time.Time
	if t.Status == TaskOpen {
		t.CompletedAt = nil
	} else if t.Status == TaskCancelled {
		t.CompletedAt = nil
	}
	completedAt = t.CompletedAt

	if _, err := tx.Exec(`UPDATE tasks SET title=?, notes=?, due_at=?, due_date_only=?, remind_at=?, priority=?, status=?, repeat=?, completed_at=?, repeat_anchor_at=?, repeat_remind_offset_seconds=? WHERE id=?`,
		t.Title, t.Notes, fmtTimePtr(t.DueAt), boolInt(t.DueDateOnly), fmtTimePtr(t.RemindAt), t.Priority, t.Status, t.Repeat, fmtTimePtr(completedAt),
		fmtTimePtr(t.repeatAnchor), nullIntPtr(t.repeatRemindOffsetSec), id); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`UPDATE reminders SET text=? WHERE kind=? AND task_id=?`, t.Title, KindTask, id); err != nil {
		return nil, err
	}
	if t.Status != TaskOpen {
		if err := cancelPendingTaskRemindersTx(tx, id); err != nil {
			return nil, err
		}
	} else {
		if p.RemindAt.Set {
			if err := syncTaskReminderTx(tx, id, t.Title, t.Owner, t.OwnerLabel, t.RemindAt, norm(now)); err != nil {
				return nil, err
			}
		}
		if p.DueAt.Set || p.DueDateOnly != nil || p.Priority != nil || p.Status != nil {
			if err := syncTaskAutoDueReminderTx(tx, t, norm(now)); err != nil {
				return nil, err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetTask(id)
}

// CompleteTask marks a task done, cancels its pending reminders and, for a
// repeating task, creates the next occurrence.
func (s *Store) CompleteTask(id int64, now time.Time) (*Task, error) {
	now = norm(now)
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	t, err := scanTask(tx.QueryRow(`SELECT `+taskColumns+` FROM tasks WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: task %d", ErrNotFound, id)
	}
	if err != nil {
		return nil, err
	}
	if t.Status == TaskDone {
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		return t, nil
	}
	if t.Status == TaskCancelled {
		return nil, fmt.Errorf("%w: task %d is cancelled", ErrInvalid, id)
	}
	if _, err := tx.Exec(`UPDATE tasks SET status=?, completed_at=?, remind_at=NULL WHERE id=?`, TaskDone, fmtTime(now), id); err != nil {
		return nil, err
	}
	if err := cancelPendingTaskRemindersTx(tx, id); err != nil {
		return nil, err
	}

	if t.Repeat != "" && t.DueAt != nil {
		anchor := *t.DueAt
		if t.repeatAnchor != nil {
			anchor = *t.repeatAnchor
		}
		var offset *time.Duration
		var offsetSec *int
		if t.RemindAt != nil {
			sec := int(t.DueAt.Sub(*t.RemindAt) / time.Second)
			if t.repeatRemindOffsetSec != nil {
				sec = *t.repeatRemindOffsetSec
			}
			offsetSec = &sec
			d := time.Duration(sec) * time.Second
			offset = &d
		}

		base := *t.DueAt
		var nextDue time.Time
		var nextRemind *time.Time
		for {
			var err error
			nextDue, err = AddPeriodAnchored(base, anchor, t.Repeat, s.loc)
			if err != nil {
				return nil, err
			}
			base = nextDue
			nextDuePtr := normalizeDue(&nextDue, t.DueDateOnly, s.loc)
			nextDue = *nextDuePtr
			nextRemind = nil
			if offset != nil {
				nr := nextDue.Add(-*offset)
				nextRemind = &nr
			}
			if nextDue.After(now) && (nextRemind == nil || nextRemind.After(now)) {
				break
			}
		}
		nextDuePtr := nextDue
		nextAnchor := anchor
		res, err := tx.Exec(`INSERT INTO tasks(title, notes, due_at, due_date_only, remind_at, priority, status, repeat, created_at, owner, owner_label, repeat_anchor_at, repeat_remind_offset_seconds)
			VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			t.Title, t.Notes, fmtTimePtr(&nextDuePtr), boolInt(t.DueDateOnly), fmtTimePtr(nextRemind), t.Priority, TaskOpen, t.Repeat, fmtTime(now), t.Owner, t.OwnerLabel,
			fmtTimePtr(&nextAnchor), nullIntPtr(offsetSec))
		if err != nil {
			return nil, err
		}
		newID, err := res.LastInsertId()
		if err != nil {
			return nil, err
		}
		if nextRemind != nil {
			if _, err := insertReminderTx(tx, t.Title, *nextRemind, KindTask, &newID, nil, false, false, t.Owner, t.OwnerLabel, now); err != nil {
				return nil, err
			}
		}
		nextTask := &Task{
			ID: newID, Title: t.Title, DueAt: &nextDuePtr, DueDateOnly: t.DueDateOnly,
			Priority: t.Priority, Status: TaskOpen, Owner: t.Owner, OwnerLabel: t.OwnerLabel,
		}
		if err := syncTaskAutoDueReminderTx(tx, nextTask, now); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	t.Status = TaskDone
	t.CompletedAt = &now
	t.RemindAt = nil
	return t, nil
}

// DeleteTask removes a task and all of its reminders.
func (s *Store) DeleteTask(id int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`DELETE FROM tasks WHERE id = ?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("%w: task %d", ErrNotFound, id)
	}
	if _, err := tx.Exec(`DELETE FROM reminders WHERE kind = ? AND task_id = ?`, KindTask, id); err != nil {
		return err
	}
	return tx.Commit()
}

// ListTasks returns tasks with the given status ("open", "done", "cancelled"
// or "" for all) ordered by deadline, undated last.
func (s *Store) ListTasks(status string) ([]*Task, error) {
	query := `SELECT ` + taskColumns + ` FROM tasks`
	args := []any{}
	if status != "" {
		query += ` WHERE status = ?`
		args = append(args, status)
	}
	query += ` ORDER BY CASE WHEN due_at IS NULL THEN 1 ELSE 0 END, due_at ASC, priority DESC, id ASC`
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return collectTasks(rows)
}

func collectTasks(rows *sql.Rows) ([]*Task, error) {
	tasks := []*Task{}
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		tasks = append(tasks, t)
	}
	return tasks, rows.Err()
}

// ListTodos returns open tasks: overdue and dated first, undated last.
func (s *Store) ListTodos() ([]*Task, error) {
	return s.ListTasks(TaskOpen)
}

// IsOverdue reports whether an open task's deadline has passed.
func IsOverdue(t *Task, now time.Time) bool {
	return t != nil && t.Status == TaskOpen && t.DueAt != nil && t.DueAt.Before(now)
}

// addDays is a small helper used by views.
func addDaysLocal(t time.Time, days int, loc *time.Location) time.Time {
	return t.In(loc).AddDate(0, 0, days).UTC()
}
