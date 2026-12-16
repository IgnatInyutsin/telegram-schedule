package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ignat/telegram-schedule/internal/store"
)

func (s *Server) registerTools() {
	mcp.AddTool(s.mcpSrv, &mcp.Tool{
		Name: "add_reminder",
		Description: "Create a one-off Telegram reminder at a specific moment. " +
			"Use for requests like 'remind me to call mom at 18:00'. " +
			"'at' must be in the future: ISO 8601 with offset (2026-12-15T10:00:00+03:00) or local Moscow time (2026-12-15 10:00). " +
			"The reminder belongs to the calling agent and can later be changed only by that agent or by the user in Telegram.",
	}, s.addReminder)

	mcp.AddTool(s.mcpSrv, &mcp.Tool{
		Name: "add_task",
		Description: "Create a todo item owned by the calling agent. 'due_at' is an optional deadline: YYYY-MM-DD means end of that day in Europe/Moscow, " +
			"a datetime can be ISO 8601 with offset or local Moscow time. 'remind_at' optionally schedules a Telegram reminder " +
			"(must be in the future). Critical tasks (priority=2) with a timed due_at automatically get a Telegram reminder at the deadline " +
			"(in addition to remind_at), and all open critical tasks are included in the daily end-of-day digest. " +
			"'repeat' (daily, weekly, monthly, yearly) requires due_at and creates the next occurrence " +
			"when the task is completed. Only the creating agent or the user in Telegram can change the task later.",
	}, s.addTask)

	mcp.AddTool(s.mcpSrv, &mcp.Tool{
		Name: "add_event",
		Description: "Create a calendar event owned by the calling agent. 'start_at' is ISO 8601 with offset or local Moscow time; a date-only start_at " +
			"(YYYY-MM-DD) creates an all-day event. Use either 'end_at' (optional, exclusive; date-only for multi-day all-day events) or " +
			"'duration_minutes' (timed events only) to set the end. Start must not be in the past (today's all-day events are allowed). " +
			"'remind_before_minutes' schedules Telegram reminders both N minutes before start and at the start moment (N=0 means at start only); " +
			"without it the event sends no notifications. 'repeat' can be daily, weekly, monthly or yearly. " +
			"Only the creating agent or the user in Telegram can change the event later.",
	}, s.addEvent)

	mcp.AddTool(s.mcpSrv, &mcp.Tool{
		Name: "list_events",
		Description: "List calendar events with pagination, ordered by start time. Cancelled events are excluded unless 'include_cancelled' is true. " +
			"By default starts from the beginning of today and has no upper bound; use 'from'/'to' (ISO 8601 or YYYY-MM-DD, date-only to includes the whole day) " +
			"or 'days' to narrow the range. 'limit' defaults to 20 (max 200), 'offset' skips the first N events. " +
			"Each event includes owner_type, owner_label and can_edit.",
	}, s.listEvents)

	mcp.AddTool(s.mcpSrv, &mcp.Tool{
		Name: "list_agenda",
		Description: "Show the schedule for a period: events, open tasks with deadlines, standalone reminders and overdue tasks. " +
			"Without arguments returns today plus the next 6 days. 'from'/'to' accept ISO 8601 or YYYY-MM-DD; a date-only 'to' " +
			"includes that whole day. 'days' sets the range length when 'to' is omitted. All times are returned with the Europe/Moscow offset. " +
			"Each item includes owner_type (user/agent), owner_label and can_edit (true only for cards created by this agent).",
	}, s.listAgenda)

	mcp.AddTool(s.mcpSrv, &mcp.Tool{
		Name: "list_todos",
		Description: "List todo tasks sorted by deadline (overdue and dated first, undated last). 'status' defaults to open; " +
			"allowed values: open, done, cancelled, all. 'limit' caps the number of returned tasks (default 50). " +
			"Each task includes owner_type, owner_label and can_edit (true only for cards created by this agent).",
	}, s.listTodos)

	mcp.AddTool(s.mcpSrv, &mcp.Tool{
		Name:        "complete_task",
		Description: "Mark a task owned by the calling agent as done and cancel its pending reminders. A repeating task automatically creates its next occurrence. Changing tasks of the user or other agents is forbidden.",
	}, s.completeTask)

	mcp.AddTool(s.mcpSrv, &mcp.Tool{
		Name: "update_task",
		Description: "Update fields of a task owned by the calling agent; only provided fields change. Use clear_due or clear_remind to remove the " +
			"deadline or reminder. Critical tasks (priority=2) with a timed due_at automatically get a deadline reminder; lowering priority or " +
			"closing the task cancels it. To mark a task done use complete_task instead of status. Changing tasks of the user or other agents is forbidden.",
	}, s.updateTask)

	mcp.AddTool(s.mcpSrv, &mcp.Tool{
		Name:        "delete_task",
		Description: "Permanently delete a task owned by the calling agent and all of its reminders. Deleting tasks of the user or other agents is forbidden.",
	}, s.deleteTask)

	mcp.AddTool(s.mcpSrv, &mcp.Tool{
		Name: "update_event",
		Description: "Update fields of an event owned by the calling agent; only provided fields change. Use clear_end to remove the end time and " +
			"clear_remind to remove the reminder. 'remind_before_minutes' sets a new reminder N minutes before start; events with a reminder are also notified at the start moment (N=0 means at start only). 'repeat' changes the repeat rule " +
			"(empty string disables). A date-only start_at makes the event all-day, a datetime makes it timed. Changing events of the user or other agents is forbidden.",
	}, s.updateEvent)

	mcp.AddTool(s.mcpSrv, &mcp.Tool{
		Name: "snooze_reminder",
		Description: "Reschedule a reminder owned by the calling agent: pass either 'minutes' (1..10080, relative to now) or 'until' " +
			"(future datetime, ISO 8601 with offset or local Moscow time). Snoozing reminders of the user or other agents is forbidden.",
	}, s.snoozeReminder)

	mcp.AddTool(s.mcpSrv, &mcp.Tool{
		Name: "update_reminder",
		Description: "Update a reminder owned by the calling agent: change 'text' (standalone reminders only) and/or 'at' (new future fire time, " +
			"ISO 8601 with offset or local Moscow time; for a task reminder the task's remind_at stays in sync; for an event reminder the new time must be before event start). " +
			"Changing reminders of the user or other agents is forbidden.",
	}, s.updateReminder)

	mcp.AddTool(s.mcpSrv, &mcp.Tool{
		Name:        "cancel_reminder",
		Description: "Cancel a reminder owned by the calling agent so it no longer fires; the task/event reminder field is cleared. Cancelling reminders of the user or other agents is forbidden.",
	}, s.cancelReminder)

	mcp.AddTool(s.mcpSrv, &mcp.Tool{
		Name:        "cancel_event",
		Description: "Cancel an event owned by the calling agent and its pending reminder. Cancelling events of the user or other agents is forbidden.",
	}, s.cancelEvent)

	mcp.AddTool(s.mcpSrv, &mcp.Tool{
		Name: "get_now",
		Description: "Return the current date and time in Europe/Moscow. Call this before resolving relative expressions " +
			"like 'tomorrow' or 'in two hours'.",
	}, s.getNow)
}

// resolveCaller determines who is making the MCP call. OpenCode passes the
// session id in _meta["ai.opencode/sessionID"]; other clients fall back to
// clientInfo.name.
func (s *Server) resolveCaller(req *mcp.CallToolRequest) caller {
	sessionID := ""
	if req != nil && req.Params != nil {
		if v, ok := req.Params.Meta["ai.opencode/sessionID"].(string); ok {
			sessionID = strings.TrimSpace(v)
		}
	}
	if sessionID != "" {
		label := ""
		if s.resolver != nil {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			if title, err := s.resolver.Title(ctx, sessionID); err == nil {
				label = title
			}
		}
		return caller{Owner: "agent:oc:" + sessionID, Label: label}
	}
	name := "mcp"
	if req != nil && req.Session != nil {
		if ip := req.Session.InitializeParams(); ip != nil && ip.ClientInfo != nil && strings.TrimSpace(ip.ClientInfo.Name) != "" {
			name = strings.TrimSpace(ip.ClientInfo.Name)
		}
	}
	return caller{Owner: "agent:client:" + name, Label: "MCP-клиент " + name}
}

func checkOwner(c caller, owner string) error {
	if owner == "" || owner == store.OwnerUser {
		return fmt.Errorf("access denied: card was created by the user; only the user can change it in Telegram")
	}
	if owner != c.Owner {
		return fmt.Errorf("access denied: card belongs to another agent; only its creator or the user in Telegram can change it")
	}
	return nil
}

// --- add_reminder ---

type addReminderInput struct {
	Text string `json:"text" jsonschema:"text of the reminder to send in Telegram"`
	At   string `json:"at" jsonschema:"when to send; future ISO 8601 with offset (2026-12-15T10:00:00+03:00) or local Moscow time (2026-12-15 10:00)"`
}

type reminderResult struct {
	Reminder *ReminderView `json:"reminder"`
}

func (s *Server) addReminder(_ context.Context, req *mcp.CallToolRequest, in addReminderInput) (*mcp.CallToolResult, reminderResult, error) {
	at, err := requireDateTime(in.At, s.loc)
	if err != nil {
		return nil, reminderResult{}, err
	}
	now := s.now()
	if !at.After(now) {
		return nil, reminderResult{}, fmt.Errorf("at must be in the future (now is %s)", outTime(now, s.loc))
	}
	c := s.resolveCaller(req)
	rem, err := s.st.CreateReminderOwned(in.Text, at, c.Owner, c.Label, now)
	if err != nil {
		return nil, reminderResult{}, err
	}
	return nil, reminderResult{Reminder: reminderView(rem, s.loc, c)}, nil
}

// --- add_task ---

type addTaskInput struct {
	Title    string `json:"title" jsonschema:"task title"`
	Notes    string `json:"notes,omitempty" jsonschema:"optional details"`
	DueAt    string `json:"due_at,omitempty" jsonschema:"optional deadline: date YYYY-MM-DD (end of day in Europe/Moscow) or datetime (ISO 8601 with offset or local Moscow time)"`
	RemindAt string `json:"remind_at,omitempty" jsonschema:"optional future Telegram reminder time (datetime, ISO 8601 with offset or local Moscow time)"`
	Priority int    `json:"priority,omitempty" jsonschema:"optional priority: 0 normal, 1 important, 2 critical (critical tasks with timed due_at get an automatic deadline reminder and appear in the daily digest)"`
	Repeat   string `json:"repeat,omitempty" jsonschema:"optional repetition after completion: daily, weekly, monthly or yearly; requires due_at"`
}

type taskResult struct {
	Task     TaskView      `json:"task"`
	Reminder *ReminderView `json:"reminder,omitempty"`
	Message  string        `json:"message,omitempty"`
}

func (s *Server) addTask(_ context.Context, req *mcp.CallToolRequest, in addTaskInput) (*mcp.CallToolResult, taskResult, error) {
	now := s.now()
	c := s.resolveCaller(req)
	ti := store.TaskInput{Title: in.Title, Notes: in.Notes, Priority: in.Priority, Repeat: strings.TrimSpace(in.Repeat), Owner: c.Owner, OwnerLabel: c.Label}
	if strings.TrimSpace(in.DueAt) != "" {
		t, dateOnly, err := parseDateTime(in.DueAt, s.loc)
		if err != nil {
			return nil, taskResult{}, fmt.Errorf("due_at: %w", err)
		}
		ti.DueAt = &t
		ti.DueDateOnly = dateOnly
	}
	if strings.TrimSpace(in.RemindAt) != "" {
		t, err := requireDateTime(in.RemindAt, s.loc)
		if err != nil {
			return nil, taskResult{}, fmt.Errorf("remind_at: %w", err)
		}
		if !t.After(now) {
			return nil, taskResult{}, fmt.Errorf("remind_at must be in the future (now is %s)", outTime(now, s.loc))
		}
		ti.RemindAt = &t
	}
	task, err := s.st.CreateTask(ti, now)
	if err != nil {
		return nil, taskResult{}, err
	}
	rem, err := s.st.PendingTaskReminder(task.ID)
	if err != nil {
		return nil, taskResult{}, err
	}
	return nil, taskResult{Task: taskView(task, now, s.loc, c), Reminder: reminderView(rem, s.loc, c)}, nil
}

// --- add_event ---

type addEventInput struct {
	Title               string `json:"title" jsonschema:"event title"`
	Notes               string `json:"notes,omitempty" jsonschema:"optional details"`
	StartAt             string `json:"start_at" jsonschema:"start: ISO 8601 with offset or local Moscow time; date YYYY-MM-DD creates an all-day event"`
	EndAt               string `json:"end_at,omitempty" jsonschema:"optional exclusive end (ISO 8601 / local time / date for all-day events); exclusive with duration_minutes"`
	DurationMinutes     *int   `json:"duration_minutes,omitempty" jsonschema:"optional duration in minutes for timed events (alternative to end_at); exclusive with end_at"`
	AllDay              bool   `json:"all_day,omitempty" jsonschema:"true for an all-day event; implied when start_at is date-only"`
	RemindBeforeMinutes *int   `json:"remind_before_minutes,omitempty" jsonschema:"optional Telegram reminder N minutes before start; when set, the event is also notified at the start moment"`
	Repeat              string `json:"repeat,omitempty" jsonschema:"optional repeat: daily, weekly, monthly or yearly"`
}

func validateDurationMinutes(v int) error {
	if v < 1 || v > 60*24*366 {
		return fmt.Errorf("duration_minutes must be between 1 and 527040")
	}
	return nil
}

type eventResult struct {
	Event    EventView     `json:"event"`
	Reminder *ReminderView `json:"reminder,omitempty"`
}

func (s *Server) addEvent(_ context.Context, req *mcp.CallToolRequest, in addEventInput) (*mcp.CallToolResult, eventResult, error) {
	now := s.now()
	c := s.resolveCaller(req)
	start, dateOnly, err := parseDateTime(in.StartAt, s.loc)
	if err != nil {
		return nil, eventResult{}, fmt.Errorf("start_at: %w", err)
	}
	allDay := in.AllDay || dateOnly
	dayStart, _ := s.st.DayBounds(now)
	if allDay {
		start = localMidnight(start, s.loc)
		if start.Before(dayStart) {
			return nil, eventResult{}, fmt.Errorf("all-day event date must not be in the past (today is %s)", dayStart.In(s.loc).Format("2006-01-02"))
		}
	} else if !start.After(now) {
		return nil, eventResult{}, fmt.Errorf("start_at must be in the future (now is %s)", outTime(now, s.loc))
	}
	ei := store.EventInput{
		Title:               in.Title,
		Notes:               in.Notes,
		StartAt:             start,
		AllDay:              allDay,
		RemindBeforeMinutes: in.RemindBeforeMinutes,
		Repeat:              strings.TrimSpace(in.Repeat),
		Owner:               c.Owner,
		OwnerLabel:          c.Label,
	}
	if strings.TrimSpace(in.EndAt) != "" && in.DurationMinutes != nil {
		return nil, eventResult{}, fmt.Errorf("pass either end_at or duration_minutes, not both")
	}
	if strings.TrimSpace(in.EndAt) != "" {
		end, endDateOnly, err := parseDateTime(in.EndAt, s.loc)
		if err != nil {
			return nil, eventResult{}, fmt.Errorf("end_at: %w", err)
		}
		if allDay || endDateOnly {
			end = localMidnight(end, s.loc)
		}
		ei.EndAt = &end
	}
	if in.DurationMinutes != nil {
		if err := validateDurationMinutes(*in.DurationMinutes); err != nil {
			return nil, eventResult{}, err
		}
		if allDay {
			return nil, eventResult{}, fmt.Errorf("duration_minutes is only for timed events; use end_at for all-day events")
		}
		end := start.Add(time.Duration(*in.DurationMinutes) * time.Minute)
		ei.EndAt = &end
	}
	ev, err := s.st.CreateEvent(ei, now)
	if err != nil {
		return nil, eventResult{}, err
	}
	rem, err := s.st.PendingEventReminder(ev.ID)
	if err != nil {
		return nil, eventResult{}, err
	}
	return nil, eventResult{Event: eventView(ev, s.loc, c), Reminder: reminderView(rem, s.loc, c)}, nil
}

// --- list_agenda ---

type listAgendaInput struct {
	From string `json:"from,omitempty" jsonschema:"optional range start: ISO 8601 or YYYY-MM-DD; defaults to start of today"`
	To   string `json:"to,omitempty" jsonschema:"optional range end: ISO 8601 or YYYY-MM-DD (date-only includes the whole day)"`
	Days int    `json:"days,omitempty" jsonschema:"optional number of days when to is omitted (default 7, max 366)"`
}

type agendaResult struct {
	From                string         `json:"from"`
	To                  string         `json:"to"`
	Events              []EventView    `json:"events"`
	Tasks               []TaskView     `json:"tasks"`
	StandaloneReminders []ReminderView `json:"standalone_reminders"`
	Overdue             []TaskView     `json:"overdue"`
}

func (s *Server) listAgenda(_ context.Context, req *mcp.CallToolRequest, in listAgendaInput) (*mcp.CallToolResult, agendaResult, error) {
	now := s.now()
	c := s.resolveCaller(req)
	dayStart, _ := s.st.DayBounds(now)

	from := dayStart
	if strings.TrimSpace(in.From) != "" {
		t, dateOnly, err := parseDateTime(in.From, s.loc)
		if err != nil {
			return nil, agendaResult{}, fmt.Errorf("from: %w", err)
		}
		if dateOnly {
			from = localMidnight(t, s.loc)
		} else {
			from = t
		}
	}

	var to time.Time
	if strings.TrimSpace(in.To) != "" {
		t, dateOnly, err := parseDateTime(in.To, s.loc)
		if err != nil {
			return nil, agendaResult{}, fmt.Errorf("to: %w", err)
		}
		if dateOnly {
			_, dayEnd := s.st.DayBounds(t)
			to = dayEnd
		} else {
			to = t
		}
	} else {
		days := in.Days
		if days == 0 {
			days = 7
		}
		if days < 1 || days > 366 {
			return nil, agendaResult{}, fmt.Errorf("days must be between 1 and 366")
		}
		to = from.In(s.loc).AddDate(0, 0, days).UTC()
	}
	if !to.After(from) {
		return nil, agendaResult{}, fmt.Errorf("to must be after from")
	}
	ag, err := s.st.AgendaRange(from, to)
	if err != nil {
		return nil, agendaResult{}, err
	}
	out := agendaResult{
		From:                outTime(from, s.loc),
		To:                  outTime(to, s.loc),
		Events:              make([]EventView, 0, len(ag.Events)),
		Tasks:               make([]TaskView, 0, len(ag.Tasks)),
		StandaloneReminders: make([]ReminderView, 0, len(ag.Reminders)),
		Overdue:             make([]TaskView, 0, len(ag.Overdue)),
	}
	for _, e := range ag.Events {
		out.Events = append(out.Events, eventView(e, s.loc, c))
	}
	for _, t := range ag.Tasks {
		out.Tasks = append(out.Tasks, taskView(t, now, s.loc, c))
	}
	for _, r := range ag.Reminders {
		if rv := reminderView(r, s.loc, c); rv != nil {
			out.StandaloneReminders = append(out.StandaloneReminders, *rv)
		}
	}
	for _, t := range ag.Overdue {
		out.Overdue = append(out.Overdue, taskView(t, now, s.loc, c))
	}
	return nil, out, nil
}

// --- list_events ---

type listEventsInput struct {
	From             string `json:"from,omitempty" jsonschema:"optional range start: ISO 8601 or YYYY-MM-DD; defaults to start of today"`
	To               string `json:"to,omitempty" jsonschema:"optional range end: ISO 8601 or YYYY-MM-DD (date-only includes the whole day); omit for no upper bound"`
	Days             int    `json:"days,omitempty" jsonschema:"optional number of days from 'from' to set the upper bound (1..366); exclusive with to"`
	Limit            int    `json:"limit,omitempty" jsonschema:"maximum number of events to return (default 20, max 200)"`
	Offset           int    `json:"offset,omitempty" jsonschema:"number of events to skip (default 0)"`
	IncludeCancelled bool   `json:"include_cancelled,omitempty" jsonschema:"include cancelled events (default false)"`
}

type listEventsResult struct {
	From   string      `json:"from"`
	To     string      `json:"to,omitempty"`
	Total  int         `json:"total"`
	Offset int         `json:"offset"`
	Limit  int         `json:"limit"`
	Count  int         `json:"count"`
	Events []EventView `json:"events"`
}

func (s *Server) listEvents(_ context.Context, req *mcp.CallToolRequest, in listEventsInput) (*mcp.CallToolResult, listEventsResult, error) {
	now := s.now()
	c := s.resolveCaller(req)
	dayStart, _ := s.st.DayBounds(now)

	from := dayStart
	if strings.TrimSpace(in.From) != "" {
		t, dateOnly, err := parseDateTime(in.From, s.loc)
		if err != nil {
			return nil, listEventsResult{}, fmt.Errorf("from: %w", err)
		}
		if dateOnly {
			from = localMidnight(t, s.loc)
		} else {
			from = t
		}
	}
	if strings.TrimSpace(in.To) != "" && in.Days != 0 {
		return nil, listEventsResult{}, fmt.Errorf("pass either to or days, not both")
	}
	var to *time.Time
	if strings.TrimSpace(in.To) != "" {
		t, dateOnly, err := parseDateTime(in.To, s.loc)
		if err != nil {
			return nil, listEventsResult{}, fmt.Errorf("to: %w", err)
		}
		if dateOnly {
			_, dayEnd := s.st.DayBounds(t)
			t = dayEnd
		}
		to = &t
	} else if in.Days != 0 {
		if in.Days < 1 || in.Days > 366 {
			return nil, listEventsResult{}, fmt.Errorf("days must be between 1 and 366")
		}
		t := from.In(s.loc).AddDate(0, 0, in.Days).UTC()
		to = &t
	}
	if to != nil && !to.After(from) {
		return nil, listEventsResult{}, fmt.Errorf("to must be after from")
	}
	limit := in.Limit
	if limit == 0 {
		limit = 20
	}
	if limit < 1 || limit > 200 {
		return nil, listEventsResult{}, fmt.Errorf("limit must be between 1 and 200")
	}
	if in.Offset < 0 {
		return nil, listEventsResult{}, fmt.Errorf("offset must be non-negative")
	}
	events, err := s.st.ListEventsAll(from, to, in.IncludeCancelled)
	if err != nil {
		return nil, listEventsResult{}, err
	}
	total := len(events)
	page := []*store.Event{}
	if in.Offset < total {
		end := in.Offset + limit
		if end > total {
			end = total
		}
		page = events[in.Offset:end]
	}
	out := listEventsResult{
		From:   outTime(from, s.loc),
		Total:  total,
		Offset: in.Offset,
		Limit:  limit,
		Count:  len(page),
		Events: make([]EventView, 0, len(page)),
	}
	if to != nil {
		out.To = outTime(*to, s.loc)
	}
	for _, e := range page {
		out.Events = append(out.Events, eventView(e, s.loc, c))
	}
	return nil, out, nil
}

// --- list_todos ---

type listTodosInput struct {
	Status string `json:"status,omitempty" jsonschema:"filter: open (default), done, cancelled or all"`
	Limit  int    `json:"limit,omitempty" jsonschema:"maximum number of tasks to return (default 50, max 500)"`
}

type todosResult struct {
	Count int        `json:"count"`
	Tasks []TaskView `json:"tasks"`
}

func (s *Server) listTodos(_ context.Context, req *mcp.CallToolRequest, in listTodosInput) (*mcp.CallToolResult, todosResult, error) {
	now := s.now()
	c := s.resolveCaller(req)
	status := strings.TrimSpace(in.Status)
	if status == "" {
		status = store.TaskOpen
	}
	filter := status
	switch status {
	case store.TaskOpen, store.TaskDone, store.TaskCancelled:
	case "all":
		filter = ""
	default:
		return nil, todosResult{}, fmt.Errorf("unknown status %q: use open, done, cancelled or all", status)
	}
	limit := in.Limit
	if limit == 0 {
		limit = 50
	}
	if limit < 1 || limit > 500 {
		return nil, todosResult{}, fmt.Errorf("limit must be between 1 and 500")
	}
	tasks, err := s.st.ListTasks(filter)
	if err != nil {
		return nil, todosResult{}, err
	}
	if len(tasks) > limit {
		tasks = tasks[:limit]
	}
	out := todosResult{Count: len(tasks), Tasks: make([]TaskView, 0, len(tasks))}
	for _, t := range tasks {
		out.Tasks = append(out.Tasks, taskView(t, now, s.loc, c))
	}
	return nil, out, nil
}

// --- complete_task ---

type taskIDInput struct {
	ID int64 `json:"id" jsonschema:"task id"`
}

func (s *Server) completeTask(_ context.Context, req *mcp.CallToolRequest, in taskIDInput) (*mcp.CallToolResult, taskResult, error) {
	now := s.now()
	c := s.resolveCaller(req)
	task, err := s.st.GetTask(in.ID)
	if err != nil {
		return nil, taskResult{}, err
	}
	if err := checkOwner(c, task.Owner); err != nil {
		return nil, taskResult{}, err
	}
	done, err := s.st.CompleteTask(in.ID, now)
	if err != nil {
		return nil, taskResult{}, err
	}
	return nil, taskResult{Task: taskView(done, now, s.loc, c)}, nil
}

// --- update_task ---

type updateTaskInput struct {
	ID          int64   `json:"id" jsonschema:"task id"`
	Title       *string `json:"title,omitempty" jsonschema:"new title"`
	Notes       *string `json:"notes,omitempty" jsonschema:"new notes"`
	DueAt       *string `json:"due_at,omitempty" jsonschema:"new deadline: date YYYY-MM-DD (end of day) or datetime (ISO 8601 / local Moscow time)"`
	ClearDue    bool    `json:"clear_due,omitempty" jsonschema:"remove the deadline"`
	RemindAt    *string `json:"remind_at,omitempty" jsonschema:"new future reminder time (datetime, ISO 8601 / local Moscow time)"`
	ClearRemind bool    `json:"clear_remind,omitempty" jsonschema:"remove the reminder"`
	Priority    *int    `json:"priority,omitempty" jsonschema:"priority: 0 normal, 1 important, 2 critical (automatically reminded at timed due_at and included in daily digest)"`
	Repeat      *string `json:"repeat,omitempty" jsonschema:"repeat rule: empty string disables, or daily, weekly, monthly, yearly"`
	Status      *string `json:"status,omitempty" jsonschema:"open or cancelled (to complete use complete_task)"`
}

func (s *Server) updateTask(_ context.Context, req *mcp.CallToolRequest, in updateTaskInput) (*mcp.CallToolResult, taskResult, error) {
	now := s.now()
	c := s.resolveCaller(req)
	existing, err := s.st.GetTask(in.ID)
	if err != nil {
		return nil, taskResult{}, err
	}
	if err := checkOwner(c, existing.Owner); err != nil {
		return nil, taskResult{}, err
	}
	patch := store.TaskPatch{
		Title:    in.Title,
		Notes:    in.Notes,
		Priority: in.Priority,
		Repeat:   in.Repeat,
		Status:   in.Status,
	}
	if in.DueAt != nil && in.ClearDue {
		return nil, taskResult{}, fmt.Errorf("pass either due_at or clear_due, not both")
	}
	if in.DueAt != nil {
		t, dateOnly, err := parseDateTime(*in.DueAt, s.loc)
		if err != nil {
			return nil, taskResult{}, fmt.Errorf("due_at: %w", err)
		}
		patch.DueAt = store.OptionalTime{Set: true, Value: &t}
		if dateOnly {
			patch.DueDateOnly = &dateOnly
		}
	}
	if in.ClearDue {
		patch.DueAt = store.OptionalTime{Set: true, Value: nil}
	}
	if in.RemindAt != nil && in.ClearRemind {
		return nil, taskResult{}, fmt.Errorf("pass either remind_at or clear_remind, not both")
	}
	if in.RemindAt != nil {
		t, err := requireDateTime(*in.RemindAt, s.loc)
		if err != nil {
			return nil, taskResult{}, fmt.Errorf("remind_at: %w", err)
		}
		if !t.After(now) {
			return nil, taskResult{}, fmt.Errorf("remind_at must be in the future (now is %s)", outTime(now, s.loc))
		}
		patch.RemindAt = store.OptionalTime{Set: true, Value: &t}
	}
	if in.ClearRemind {
		patch.RemindAt = store.OptionalTime{Set: true, Value: nil}
	}
	if in.Repeat != nil {
		trimmed := strings.TrimSpace(*in.Repeat)
		patch.Repeat = &trimmed
	}
	if in.Status != nil {
		trimmed := strings.TrimSpace(*in.Status)
		patch.Status = &trimmed
	}
	task, err := s.st.UpdateTask(in.ID, patch, now)
	if err != nil {
		return nil, taskResult{}, err
	}
	rem, err := s.st.PendingTaskReminder(task.ID)
	if err != nil {
		return nil, taskResult{}, err
	}
	return nil, taskResult{Task: taskView(task, now, s.loc, c), Reminder: reminderView(rem, s.loc, c)}, nil
}

// --- delete_task ---

type deleteResult struct {
	Deleted bool  `json:"deleted"`
	ID      int64 `json:"id"`
}

func (s *Server) deleteTask(_ context.Context, req *mcp.CallToolRequest, in taskIDInput) (*mcp.CallToolResult, deleteResult, error) {
	c := s.resolveCaller(req)
	task, err := s.st.GetTask(in.ID)
	if err != nil {
		return nil, deleteResult{}, err
	}
	if err := checkOwner(c, task.Owner); err != nil {
		return nil, deleteResult{}, err
	}
	if err := s.st.DeleteTask(in.ID); err != nil {
		return nil, deleteResult{}, err
	}
	return nil, deleteResult{Deleted: true, ID: in.ID}, nil
}

// --- update_event ---

type updateEventInput struct {
	ID                  int64   `json:"id" jsonschema:"event id"`
	Title               *string `json:"title,omitempty" jsonschema:"new title"`
	Notes               *string `json:"notes,omitempty" jsonschema:"new notes"`
	StartAt             *string `json:"start_at,omitempty" jsonschema:"new start: ISO 8601 / local Moscow time, or date YYYY-MM-DD for an all-day event"`
	EndAt               *string `json:"end_at,omitempty" jsonschema:"new exclusive end time"`
	DurationMinutes     *int    `json:"duration_minutes,omitempty" jsonschema:"set end as start + duration in minutes (timed events only); exclusive with end_at/clear_end"`
	ClearEnd            bool    `json:"clear_end,omitempty" jsonschema:"remove the end time"`
	AllDay              *bool   `json:"all_day,omitempty" jsonschema:"true for an all-day event, false for a timed event"`
	RemindBeforeMinutes *int    `json:"remind_before_minutes,omitempty" jsonschema:"new reminder N minutes before start (0..527040); the event is also notified at the start moment"`
	ClearRemind         bool    `json:"clear_remind,omitempty" jsonschema:"remove the reminder"`
	Repeat              *string `json:"repeat,omitempty" jsonschema:"repeat rule: empty string disables, or daily, weekly, monthly, yearly"`
}

func (s *Server) updateEvent(_ context.Context, req *mcp.CallToolRequest, in updateEventInput) (*mcp.CallToolResult, eventResult, error) {
	now := s.now()
	c := s.resolveCaller(req)
	existing, err := s.st.GetEvent(in.ID)
	if err != nil {
		return nil, eventResult{}, err
	}
	if err := checkOwner(c, existing.Owner); err != nil {
		return nil, eventResult{}, err
	}
	if existing.Status == store.EventCancelled {
		return nil, eventResult{}, fmt.Errorf("invalid input: event %d is cancelled", in.ID)
	}
	if in.EndAt != nil && in.ClearEnd {
		return nil, eventResult{}, fmt.Errorf("pass either end_at or clear_end, not both")
	}
	if in.DurationMinutes != nil && (in.EndAt != nil || in.ClearEnd) {
		return nil, eventResult{}, fmt.Errorf("pass duration_minutes or end_at/clear_end, not both")
	}
	if in.DurationMinutes != nil {
		if err := validateDurationMinutes(*in.DurationMinutes); err != nil {
			return nil, eventResult{}, err
		}
	}
	if in.RemindBeforeMinutes != nil && in.ClearRemind {
		return nil, eventResult{}, fmt.Errorf("pass either remind_before_minutes or clear_remind, not both")
	}
	patch := store.EventPatch{
		Title:  in.Title,
		Notes:  in.Notes,
		AllDay: in.AllDay,
	}
	if in.StartAt != nil {
		t, dateOnly, err := parseDateTime(*in.StartAt, s.loc)
		if err != nil {
			return nil, eventResult{}, fmt.Errorf("start_at: %w", err)
		}
		if dateOnly {
			start := localMidnight(t, s.loc)
			dayStart, _ := s.st.DayBounds(now)
			if start.Before(dayStart) {
				return nil, eventResult{}, fmt.Errorf("all-day event date must not be in the past (today is %s)", dayStart.In(s.loc).Format("2006-01-02"))
			}
			patch.StartAt = &start
			if in.AllDay == nil {
				allDay := true
				patch.AllDay = &allDay
			}
		} else {
			if !t.After(now) {
				return nil, eventResult{}, fmt.Errorf("start_at must be in the future (now is %s)", outTime(now, s.loc))
			}
			patch.StartAt = &t
			if in.AllDay == nil {
				allDay := false
				patch.AllDay = &allDay
			}
		}
	}
	if in.EndAt != nil {
		t, dateOnly, err := parseDateTime(*in.EndAt, s.loc)
		if err != nil {
			return nil, eventResult{}, fmt.Errorf("end_at: %w", err)
		}
		if dateOnly {
			t = localMidnight(t, s.loc)
		}
		patch.EndAt = store.OptionalTime{Set: true, Value: &t}
	}
	if in.ClearEnd {
		patch.EndAt = store.OptionalTime{Set: true, Value: nil}
	}
	if in.DurationMinutes != nil {
		effectiveAllDay := existing.AllDay
		if patch.AllDay != nil {
			effectiveAllDay = *patch.AllDay
		}
		if effectiveAllDay {
			return nil, eventResult{}, fmt.Errorf("duration_minutes is only for timed events; use end_at for all-day events")
		}
		effectiveStart := existing.StartAt
		if patch.StartAt != nil {
			effectiveStart = *patch.StartAt
		}
		end := effectiveStart.Add(time.Duration(*in.DurationMinutes) * time.Minute)
		patch.EndAt = store.OptionalTime{Set: true, Value: &end}
	}
	if in.RemindBeforeMinutes != nil {
		patch.RemindBeforeMinutes = store.OptionalInt{Set: true, Value: in.RemindBeforeMinutes}
	}
	if in.ClearRemind {
		patch.RemindBeforeMinutes = store.OptionalInt{Set: true, Value: nil}
	}
	if in.Repeat != nil {
		trimmed := strings.TrimSpace(*in.Repeat)
		patch.Repeat = &trimmed
	}
	ev, err := s.st.UpdateEvent(in.ID, patch, now)
	if err != nil {
		return nil, eventResult{}, err
	}
	rem, err := s.st.PendingEventReminder(ev.ID)
	if err != nil {
		return nil, eventResult{}, err
	}
	return nil, eventResult{Event: eventView(ev, s.loc, c), Reminder: reminderView(rem, s.loc, c)}, nil
}

// --- snooze_reminder ---

type snoozeReminderInput struct {
	ID      int64  `json:"id" jsonschema:"reminder id"`
	Minutes int    `json:"minutes,omitempty" jsonschema:"reschedule by this many minutes from now (1..10080); exclusive with until"`
	Until   string `json:"until,omitempty" jsonschema:"reschedule to this future datetime (ISO 8601 with offset or local Moscow time); exclusive with minutes"`
}

func (s *Server) snoozeReminder(_ context.Context, req *mcp.CallToolRequest, in snoozeReminderInput) (*mcp.CallToolResult, reminderResult, error) {
	now := s.now()
	c := s.resolveCaller(req)
	existing, err := s.st.GetReminder(in.ID)
	if err != nil {
		return nil, reminderResult{}, err
	}
	if err := checkOwner(c, existing.Owner); err != nil {
		return nil, reminderResult{}, err
	}
	var until time.Time
	switch {
	case in.Minutes != 0 && strings.TrimSpace(in.Until) != "":
		return nil, reminderResult{}, fmt.Errorf("pass either minutes or until, not both")
	case in.Minutes != 0:
		if in.Minutes < 1 || in.Minutes > 10080 {
			return nil, reminderResult{}, fmt.Errorf("minutes must be between 1 and 10080")
		}
		until = now.Add(time.Duration(in.Minutes) * time.Minute).UTC()
	case strings.TrimSpace(in.Until) != "":
		t, err := requireDateTime(in.Until, s.loc)
		if err != nil {
			return nil, reminderResult{}, fmt.Errorf("until: %w", err)
		}
		if !t.After(now) {
			return nil, reminderResult{}, fmt.Errorf("until must be in the future (now is %s)", outTime(now, s.loc))
		}
		until = t
	default:
		return nil, reminderResult{}, fmt.Errorf("pass minutes or until")
	}
	rem, err := s.st.SnoozeReminder(in.ID, until)
	if err != nil {
		if errors.Is(err, store.ErrInvalid) || errors.Is(err, store.ErrNotFound) {
			return nil, reminderResult{}, fmt.Errorf("reminder %d cannot be snoozed: it is cancelled or does not exist", in.ID)
		}
		return nil, reminderResult{}, err
	}
	return nil, reminderResult{Reminder: reminderView(rem, s.loc, c)}, nil
}

// --- update_reminder ---

type updateReminderInput struct {
	ID   int64   `json:"id" jsonschema:"reminder id"`
	Text *string `json:"text,omitempty" jsonschema:"new text (standalone reminders only)"`
	At   *string `json:"at,omitempty" jsonschema:"new future fire time (ISO 8601 with offset or local Moscow time)"`
}

func (s *Server) updateReminder(_ context.Context, req *mcp.CallToolRequest, in updateReminderInput) (*mcp.CallToolResult, reminderResult, error) {
	now := s.now()
	c := s.resolveCaller(req)
	existing, err := s.st.GetReminder(in.ID)
	if err != nil {
		return nil, reminderResult{}, err
	}
	if err := checkOwner(c, existing.Owner); err != nil {
		return nil, reminderResult{}, err
	}
	patch := store.ReminderPatch{Text: in.Text}
	if in.At != nil {
		t, err := requireDateTime(*in.At, s.loc)
		if err != nil {
			return nil, reminderResult{}, fmt.Errorf("at: %w", err)
		}
		if !t.After(now) {
			return nil, reminderResult{}, fmt.Errorf("at must be in the future (now is %s)", outTime(now, s.loc))
		}
		patch.FireAt = &t
	}
	if patch.Text == nil && patch.FireAt == nil {
		return nil, reminderResult{}, fmt.Errorf("pass text and/or at")
	}
	rem, err := s.st.UpdateReminder(in.ID, patch, now)
	if err != nil {
		return nil, reminderResult{}, err
	}
	return nil, reminderResult{Reminder: reminderView(rem, s.loc, c)}, nil
}

// --- cancel_reminder ---

type reminderIDInput struct {
	ID int64 `json:"id" jsonschema:"reminder id"`
}

func (s *Server) cancelReminder(_ context.Context, req *mcp.CallToolRequest, in reminderIDInput) (*mcp.CallToolResult, reminderResult, error) {
	c := s.resolveCaller(req)
	existing, err := s.st.GetReminder(in.ID)
	if err != nil {
		return nil, reminderResult{}, err
	}
	if err := checkOwner(c, existing.Owner); err != nil {
		return nil, reminderResult{}, err
	}
	if err := s.st.CancelReminder(in.ID); err != nil {
		return nil, reminderResult{}, err
	}
	rem, err := s.st.GetReminder(in.ID)
	if err != nil {
		return nil, reminderResult{}, err
	}
	return nil, reminderResult{Reminder: reminderView(rem, s.loc, c)}, nil
}

// --- cancel_event ---

type cancelEventInput struct {
	ID int64 `json:"id" jsonschema:"event id"`
}

func (s *Server) cancelEvent(_ context.Context, req *mcp.CallToolRequest, in cancelEventInput) (*mcp.CallToolResult, eventResult, error) {
	c := s.resolveCaller(req)
	existing, err := s.st.GetEvent(in.ID)
	if err != nil {
		return nil, eventResult{}, err
	}
	if err := checkOwner(c, existing.Owner); err != nil {
		return nil, eventResult{}, err
	}
	ev, err := s.st.CancelEvent(in.ID, s.now())
	if err != nil {
		return nil, eventResult{}, err
	}
	return nil, eventResult{Event: eventView(ev, s.loc, c)}, nil
}

// --- get_now ---

type nowResult struct {
	Now      string `json:"now"`
	Date     string `json:"date"`
	Time     string `json:"time"`
	Weekday  string `json:"weekday"`
	Timezone string `json:"timezone"`
}

func (s *Server) getNow(_ context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, nowResult, error) {
	now := s.now().In(s.loc)
	return nil, nowResult{
		Now:      now.Format(time.RFC3339),
		Date:     now.Format("2006-01-02"),
		Time:     now.Format("15:04"),
		Weekday:  now.Weekday().String(),
		Timezone: s.loc.String(),
	}, nil
}
