package mcpserver

import (
	"fmt"
	"strings"
	"time"

	"github.com/ignat/telegram-schedule/internal/store"
)

func outTime(t time.Time, loc *time.Location) string {
	return t.In(loc).Format(time.RFC3339)
}

func outTimePtr(t *time.Time, loc *time.Location) string {
	if t == nil {
		return ""
	}
	return outTime(*t, loc)
}

// parseDateTime accepts RFC3339 with an offset, local datetime without a zone
// (interpreted in loc), or a date-only value (YYYY-MM-DD).
func parseDateTime(s string, loc *time.Location) (t time.Time, dateOnly bool, err error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, false, fmt.Errorf("time value is empty")
	}
	if parsed, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return parsed.UTC().Truncate(time.Second), false, nil
	}
	for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02 15:04:05", "2006-01-02 15:04"} {
		if parsed, err := time.ParseInLocation(layout, s, loc); err == nil {
			return parsed.UTC().Truncate(time.Second), false, nil
		}
	}
	if parsed, err := time.ParseInLocation("2006-01-02", s, loc); err == nil {
		return parsed.UTC(), true, nil
	}
	return time.Time{}, false, fmt.Errorf("cannot parse time %q: use ISO 8601 with offset (2026-12-15T10:00:00+03:00), local time (2026-12-15 10:00) or date (2026-12-15)", s)
}

func localMidnight(t time.Time, loc *time.Location) time.Time {
	lt := t.In(loc)
	return time.Date(lt.Year(), lt.Month(), lt.Day(), 0, 0, 0, 0, loc).UTC()
}

// RequireDateTime parses a value that must contain a time of day (not date-only).
func requireDateTime(s string, loc *time.Location) (time.Time, error) {
	t, dateOnly, err := parseDateTime(s, loc)
	if err != nil {
		return time.Time{}, err
	}
	if dateOnly {
		return time.Time{}, fmt.Errorf("time %q must include hours and minutes", s)
	}
	return t, nil
}

// caller identifies the agent making the current MCP call.
type caller struct {
	Owner string
	Label string
}

func ownerInfo(owner, label, callerOwner string) (ownerType, ownerLabel string, canEdit bool) {
	if owner == "" || owner == store.OwnerUser {
		return "user", "", false
	}
	return "agent", label, owner == callerOwner
}

type TaskView struct {
	ID          int64  `json:"id"`
	Title       string `json:"title"`
	Notes       string `json:"notes,omitempty"`
	DueAt       string `json:"due_at,omitempty"`
	DueDateOnly bool   `json:"due_date_only"`
	RemindAt    string `json:"remind_at,omitempty"`
	Priority    int    `json:"priority"`
	Status      string `json:"status"`
	Repeat      string `json:"repeat,omitempty"`
	Overdue     bool   `json:"overdue"`
	CreatedAt   string `json:"created_at"`
	CompletedAt string `json:"completed_at,omitempty"`
	OwnerType   string `json:"owner_type"`
	OwnerLabel  string `json:"owner_label,omitempty"`
	CanEdit     bool   `json:"can_edit"`
}

func taskView(t *store.Task, now time.Time, loc *time.Location, c caller) TaskView {
	ownerType, ownerLabel, canEdit := ownerInfo(t.Owner, t.OwnerLabel, c.Owner)
	return TaskView{
		ID:          t.ID,
		Title:       t.Title,
		Notes:       t.Notes,
		DueAt:       outTimePtr(t.DueAt, loc),
		DueDateOnly: t.DueDateOnly,
		RemindAt:    outTimePtr(t.RemindAt, loc),
		Priority:    t.Priority,
		Status:      t.Status,
		Repeat:      t.Repeat,
		Overdue:     store.IsOverdue(t, now),
		CreatedAt:   outTime(t.CreatedAt, loc),
		CompletedAt: outTimePtr(t.CompletedAt, loc),
		OwnerType:   ownerType,
		OwnerLabel:  ownerLabel,
		CanEdit:     canEdit,
	}
}

type EventView struct {
	ID                  int64  `json:"id"`
	Title               string `json:"title"`
	Notes               string `json:"notes,omitempty"`
	StartAt             string `json:"start_at"`
	EndAt               string `json:"end_at,omitempty"`
	AllDay              bool   `json:"all_day"`
	RemindBeforeMinutes *int   `json:"remind_before_minutes,omitempty"`
	Status              string `json:"status"`
	Repeat              string `json:"repeat,omitempty"`
	SeriesID            int64  `json:"series_id"`
	OwnerType           string `json:"owner_type"`
	OwnerLabel          string `json:"owner_label,omitempty"`
	CanEdit             bool   `json:"can_edit"`
}

func eventView(e *store.Event, loc *time.Location, c caller) EventView {
	ownerType, ownerLabel, canEdit := ownerInfo(e.Owner, e.OwnerLabel, c.Owner)
	return EventView{
		ID:                  e.ID,
		Title:               e.Title,
		Notes:               e.Notes,
		StartAt:             outTime(e.StartAt, loc),
		EndAt:               outTimePtr(e.EndAt, loc),
		AllDay:              e.AllDay,
		RemindBeforeMinutes: e.RemindBeforeMinutes,
		Status:              e.Status,
		Repeat:              e.Repeat,
		SeriesID:            e.SeriesID,
		OwnerType:           ownerType,
		OwnerLabel:          ownerLabel,
		CanEdit:             canEdit,
	}
}

type ReminderView struct {
	ID         int64  `json:"id"`
	Text       string `json:"text"`
	FireAt     string `json:"fire_at"`
	Kind       string `json:"kind"`
	Status     string `json:"status"`
	TaskID     *int64 `json:"task_id,omitempty"`
	EventID    *int64 `json:"event_id,omitempty"`
	EventStart bool   `json:"event_start,omitempty"`
	TaskDue    bool   `json:"task_due,omitempty"`
	Attempts   int    `json:"attempts"`
	OwnerType  string `json:"owner_type"`
	OwnerLabel string `json:"owner_label,omitempty"`
	CanEdit    bool   `json:"can_edit"`
}

func reminderView(r *store.Reminder, loc *time.Location, c caller) *ReminderView {
	if r == nil {
		return nil
	}
	ownerType, ownerLabel, canEdit := ownerInfo(r.Owner, r.OwnerLabel, c.Owner)
	return &ReminderView{
		ID:         r.ID,
		Text:       r.Text,
		FireAt:     outTime(r.FireAt, loc),
		Kind:       r.Kind,
		Status:     r.Status,
		TaskID:     r.TaskID,
		EventID:    r.EventID,
		EventStart: r.EventStart,
		TaskDue:    r.TaskDue,
		Attempts:   r.Attempts,
		OwnerType:  ownerType,
		OwnerLabel: ownerLabel,
		CanEdit:    canEdit,
	}
}
