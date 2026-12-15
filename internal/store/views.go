package store

import (
	"time"
)

// Agenda is a view over events, open dated tasks, standalone reminders and
// overdue tasks for a date range [From, To).
type Agenda struct {
	From      time.Time   `json:"from"`
	To        time.Time   `json:"to"`
	Events    []*Event    `json:"events"`
	Tasks     []*Task     `json:"tasks"`
	Reminders []*Reminder `json:"standalone_reminders"`
	Overdue   []*Task     `json:"overdue"`
}

// Agenda builds a schedule view starting at the local day of now and spanning days days.
func (s *Store) Agenda(now time.Time, days int) (*Agenda, error) {
	if days < 1 {
		days = 1
	}
	from, _ := s.DayBounds(now)
	to := addDaysLocal(from, days, s.loc)
	return s.agendaRange(from, to)
}

// Today returns today's agenda.
func (s *Store) Today(now time.Time) (*Agenda, error) { return s.Agenda(now, 1) }

// Upcoming returns the agenda for today and the following days.
func (s *Store) Upcoming(now time.Time, days int) (*Agenda, error) { return s.Agenda(now, days) }

// AgendaRange builds an agenda for an explicit [from, to) range.
func (s *Store) AgendaRange(from, to time.Time) (*Agenda, error) {
	if !to.After(from) {
		return nil, ErrInvalid
	}
	return s.agendaRange(from, to)
}

func (s *Store) agendaRange(from, to time.Time) (*Agenda, error) {
	events, err := s.ListEvents(from, to)
	if err != nil {
		return nil, err
	}
	tasks, err := s.openTasksDueBetween(from, to)
	if err != nil {
		return nil, err
	}
	reminders, err := s.pendingStandaloneRemindersBetween(from, to)
	if err != nil {
		return nil, err
	}
	overdue, err := s.OverdueOpenTasks(from)
	if err != nil {
		return nil, err
	}
	return &Agenda{From: from, To: to, Events: events, Tasks: tasks, Reminders: reminders, Overdue: overdue}, nil
}

func (s *Store) openTasksDueBetween(from, to time.Time) ([]*Task, error) {
	return s.OpenTasksDueBetween(from, to)
}

// OpenTasksDueBetween returns open tasks whose deadline is in [from, to).
func (s *Store) OpenTasksDueBetween(from, to time.Time) ([]*Task, error) {
	rows, err := s.db.Query(`SELECT `+taskColumns+` FROM tasks
		WHERE status = ? AND due_at IS NOT NULL AND due_at >= ? AND due_at < ?
		ORDER BY due_at ASC, priority DESC, id ASC`, TaskOpen, fmtTime(from), fmtTime(to))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return collectTasks(rows)
}

// OverdueOpenTasks returns open tasks whose deadline is before before.
func (s *Store) OverdueOpenTasks(before time.Time) ([]*Task, error) {
	rows, err := s.db.Query(`SELECT `+taskColumns+` FROM tasks
		WHERE status = ? AND due_at IS NOT NULL AND due_at < ?
		ORDER BY due_at ASC, priority DESC, id ASC`, TaskOpen, fmtTime(before))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return collectTasks(rows)
}

// ListPendingRemindersBetween returns all pending reminders (standalone, task
// and event) whose fire time is in [from, to), ordered by fire time.
func (s *Store) ListPendingRemindersBetween(from, to time.Time) ([]*Reminder, error) {
	rows, err := s.db.Query(`SELECT `+reminderColumns+` FROM reminders
		WHERE status = ? AND fire_at >= ? AND fire_at < ?
		ORDER BY fire_at ASC, id ASC`, ReminderPending, fmtTime(from), fmtTime(to))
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

// PendingRemindersBefore returns all pending reminders due before before.
func (s *Store) PendingRemindersBefore(before time.Time) ([]*Reminder, error) {
	rows, err := s.db.Query(`SELECT `+reminderColumns+` FROM reminders
		WHERE status = ? AND fire_at < ?
		ORDER BY fire_at ASC, id ASC`, ReminderPending, fmtTime(before))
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

func (s *Store) pendingStandaloneRemindersBetween(from, to time.Time) ([]*Reminder, error) {
	rows, err := s.db.Query(`SELECT `+reminderColumns+` FROM reminders
		WHERE kind = ? AND status = ? AND fire_at >= ? AND fire_at < ?
		ORDER BY fire_at ASC, id ASC`, KindStandalone, ReminderPending, fmtTime(from), fmtTime(to))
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
