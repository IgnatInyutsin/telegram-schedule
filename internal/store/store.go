package store

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

var (
	ErrNotFound = errors.New("not found")
	ErrInvalid  = errors.New("invalid input")
)

// Statuses.
const (
	TaskOpen      = "open"
	TaskDone      = "done"
	TaskCancelled = "cancelled"

	EventScheduled = "scheduled"
	EventCancelled = "cancelled"

	ReminderPending   = "pending"
	ReminderSent      = "sent"
	ReminderFailed    = "failed"
	ReminderCancelled = "cancelled"

	KindStandalone = "standalone"
	KindTask       = "task"
	KindEvent      = "event"

	// OwnerUser marks cards created by the user in Telegram. Everything else
	// is an agent owner, e.g. "agent:oc:<sessionID>" or "agent:client:<name>".
	OwnerUser = "user"
)

// IsAgentOwner reports whether the owner is an AI agent rather than the user.
func IsAgentOwner(owner string) bool {
	return owner != "" && owner != OwnerUser
}

const timeFormat = time.RFC3339

// Store owns the SQLite database. All times are stored in UTC as RFC3339.
type Store struct {
	db  *sql.DB
	loc *time.Location
}

// Open opens (and creates if needed) the SQLite database at path.
func Open(path string, loc *time.Location) (*Store, error) {
	if loc == nil {
		loc = time.UTC
	}
	if path != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, fmt.Errorf("create db dir: %w", err)
		}
	}
	dsn := path
	if path != ":memory:" {
		dsn = "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open db: %w", err)
	}
	// One connection keeps writes serialized; the load is a single user.
	db.SetMaxOpenConns(1)
	s := &Store{db: db, loc: loc}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	if path != ":memory:" {
		_ = os.Chmod(path, 0o600)
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) Location() *time.Location { return s.loc }

func (s *Store) migrate() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS meta (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS tasks (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			title TEXT NOT NULL,
			notes TEXT NOT NULL DEFAULT '',
			due_at TEXT,
			due_date_only INTEGER NOT NULL DEFAULT 0,
			remind_at TEXT,
			priority INTEGER NOT NULL DEFAULT 0,
			status TEXT NOT NULL DEFAULT 'open',
			repeat TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			completed_at TEXT,
			owner TEXT NOT NULL DEFAULT 'user',
			owner_label TEXT NOT NULL DEFAULT '',
			repeat_anchor_at TEXT,
			repeat_remind_offset_seconds INTEGER
		)`,
		`CREATE INDEX IF NOT EXISTS idx_tasks_status_due ON tasks(status, due_at)`,
		`CREATE TABLE IF NOT EXISTS events (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			title TEXT NOT NULL,
			notes TEXT NOT NULL DEFAULT '',
			start_at TEXT NOT NULL,
			end_at TEXT,
			all_day INTEGER NOT NULL DEFAULT 0,
			remind_before_minutes INTEGER,
			status TEXT NOT NULL DEFAULT 'scheduled',
			repeat TEXT NOT NULL DEFAULT '',
			series_id INTEGER NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL,
			owner TEXT NOT NULL DEFAULT 'user',
			owner_label TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_events_series_start ON events(series_id, start_at) WHERE repeat != ''`,
		`CREATE INDEX IF NOT EXISTS idx_events_start ON events(status, start_at)`,
		`CREATE TABLE IF NOT EXISTS reminders (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			text TEXT NOT NULL,
			fire_at TEXT NOT NULL,
			kind TEXT NOT NULL DEFAULT 'standalone',
			task_id INTEGER,
			event_id INTEGER,
			status TEXT NOT NULL DEFAULT 'pending',
			attempts INTEGER NOT NULL DEFAULT 0,
			next_attempt_at TEXT,
			sent_at TEXT,
			created_at TEXT NOT NULL,
			owner TEXT NOT NULL DEFAULT 'user',
			owner_label TEXT NOT NULL DEFAULT '',
			event_start INTEGER NOT NULL DEFAULT 0,
			task_due INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE INDEX IF NOT EXISTS idx_reminders_due ON reminders(status, fire_at)`,
		`CREATE INDEX IF NOT EXISTS idx_reminders_task ON reminders(kind, task_id, status)`,
		`CREATE INDEX IF NOT EXISTS idx_reminders_event ON reminders(kind, event_id, status)`,
	}
	for _, stmt := range stmts {
		if _, err := s.db.Exec(stmt); err != nil {
			return fmt.Errorf("migrate: %w", err)
		}
	}
	// Additive migrations for databases created before ownership existed.
	for _, tbl := range []string{"tasks", "events", "reminders"} {
		if err := s.ensureColumn(tbl, "owner", "TEXT NOT NULL DEFAULT 'user'"); err != nil {
			return err
		}
		if err := s.ensureColumn(tbl, "owner_label", "TEXT NOT NULL DEFAULT ''"); err != nil {
			return err
		}
	}
	if err := s.ensureColumn("tasks", "repeat_anchor_at", "TEXT"); err != nil {
		return err
	}
	if err := s.ensureColumn("tasks", "repeat_remind_offset_seconds", "INTEGER"); err != nil {
		return err
	}
	if err := s.ensureColumn("reminders", "event_start", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	if err := s.ensureColumn("reminders", "task_due", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	return nil
}

func (s *Store) ensureColumn(table, column, ddl string) error {
	rows, err := s.db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return fmt.Errorf("migrate: inspect %s: %w", table, err)
	}
	var names []string
	for rows.Next() {
		var (
			cid, notNull, pk int
			name, typ        string
			dflt             sql.NullString
		)
		if err := rows.Scan(&cid, &name, &typ, &notNull, &dflt, &pk); err != nil {
			rows.Close()
			return fmt.Errorf("migrate: inspect %s: %w", table, err)
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("migrate: inspect %s: %w", table, err)
	}
	rows.Close()
	for _, n := range names {
		if n == column {
			return nil
		}
	}
	if _, err := s.db.Exec(`ALTER TABLE ` + table + ` ADD COLUMN ` + column + ` ` + ddl); err != nil {
		return fmt.Errorf("migrate: add %s.%s: %w", table, column, err)
	}
	return nil
}

func normalizeOwner(owner, label string) (string, string) {
	owner = strings.TrimSpace(owner)
	label = strings.TrimSpace(label)
	if owner == "" {
		owner = OwnerUser
	}
	if owner == OwnerUser {
		label = ""
	}
	return owner, label
}

// GetMeta returns meta value or "" if missing.
func (s *Store) GetMeta(key string) (string, error) {
	var v string
	err := s.db.QueryRow(`SELECT value FROM meta WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

func (s *Store) SetMeta(key, value string) error {
	_, err := s.db.Exec(`INSERT INTO meta(key, value) VALUES(?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

func norm(t time.Time) time.Time { return t.UTC().Truncate(time.Second) }

func fmtTime(t time.Time) string { return norm(t).Format(timeFormat) }

func fmtTimePtr(t *time.Time) any {
	if t == nil {
		return nil
	}
	return fmtTime(*t)
}

func parseTime(s string) (time.Time, error) {
	t, err := time.Parse(timeFormat, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("parse time %q: %w", s, err)
	}
	return t.UTC(), nil
}

func parseNullTime(ns sql.NullString) (*time.Time, error) {
	if !ns.Valid || ns.String == "" {
		return nil, nil
	}
	t, err := parseTime(ns.String)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func validRepeat(r string) bool {
	switch r {
	case "", "daily", "weekly", "monthly", "yearly":
		return true
	}
	return false
}

// AddPeriod shifts t by one period of a repeat rule, preserving local wall-clock time.
func AddPeriod(t time.Time, repeat string, loc *time.Location) (time.Time, error) {
	return AddPeriodAnchored(t, t, repeat, loc)
}

// AddPeriodAnchored shifts t by one period of a repeat rule. For monthly and
// yearly rules the day/month comes from anchor (clamped to the end of the
// target month), so a series starting on Jan 31 does not drift to the 28th.
func AddPeriodAnchored(t, anchor time.Time, repeat string, loc *time.Location) (time.Time, error) {
	if loc == nil {
		loc = time.UTC
	}
	switch repeat {
	case "daily":
		// Convert to local time first so DST transitions preserve wall-clock time.
		return t.In(loc).AddDate(0, 0, 1).UTC(), nil
	case "weekly":
		return t.In(loc).AddDate(0, 0, 7).UTC(), nil
	case "monthly":
		lt := t.In(loc)
		al := anchor.In(loc)
		y, m, _ := lt.Date()
		ny, nm := y, m+1
		if nm > time.December {
			nm = time.January
			ny++
		}
		last := time.Date(ny, nm+1, 0, 0, 0, 0, 0, loc).Day()
		d := al.Day()
		if d > last {
			d = last
		}
		return time.Date(ny, nm, d, lt.Hour(), lt.Minute(), lt.Second(), 0, loc).UTC(), nil
	case "yearly":
		lt := t.In(loc)
		al := anchor.In(loc)
		ny := lt.Year() + 1
		am, ad := al.Month(), al.Day()
		last := time.Date(ny, am+1, 0, 0, 0, 0, 0, loc).Day()
		if ad > last {
			ad = last
		}
		return time.Date(ny, am, ad, lt.Hour(), lt.Minute(), lt.Second(), 0, loc).UTC(), nil
	}
	return time.Time{}, fmt.Errorf("%w: unknown repeat %q", ErrInvalid, repeat)
}

// DayBounds returns [start, end) of the local calendar day containing t.
func (s *Store) DayBounds(t time.Time) (time.Time, time.Time) {
	lt := t.In(s.loc)
	start := time.Date(lt.Year(), lt.Month(), lt.Day(), 0, 0, 0, 0, s.loc)
	return start.UTC(), start.AddDate(0, 0, 1).UTC()
}

func trimTitle(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", fmt.Errorf("%w: title is required", ErrInvalid)
	}
	return s, nil
}
