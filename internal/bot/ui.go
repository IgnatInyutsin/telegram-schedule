package bot

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ignat/telegram-schedule/internal/parser"
	"github.com/ignat/telegram-schedule/internal/store"
	"github.com/ignat/telegram-schedule/internal/telegram"
)

const (
	addStepType  = "type"
	addStepInput = "input"

	kindTask     = "task"
	kindEvent    = "event"
	kindReminder = "reminder"

	viewLimit      = 15
	todoPageSize   = 15
	eventPageSize  = 8
	priorityLegend = "Приоритет: 🔴 критический · 🟠 важный · ⚪ обычный"
)

type addState struct {
	Step string
	Kind string
}

func (b *Bot) getAddState(chatID int64) *addState {
	b.addMu.Lock()
	defer b.addMu.Unlock()
	st := b.addStates[chatID]
	if st == nil {
		return nil
	}
	cp := *st
	return &cp
}

func (b *Bot) setAddState(chatID int64, st addState) {
	b.addMu.Lock()
	defer b.addMu.Unlock()
	b.addStates[chatID] = &st
}

func (b *Bot) clearAddState(chatID int64) {
	b.addMu.Lock()
	defer b.addMu.Unlock()
	delete(b.addStates, chatID)
}

func weekdayShort(t time.Time, loc *time.Location) string {
	switch t.In(loc).Weekday() {
	case time.Monday:
		return "пн"
	case time.Tuesday:
		return "вт"
	case time.Wednesday:
		return "ср"
	case time.Thursday:
		return "чт"
	case time.Friday:
		return "пт"
	case time.Saturday:
		return "сб"
	default:
		return "вс"
	}
}

func repeatLabel(r string) string {
	switch r {
	case "daily":
		return "ежедневно"
	case "weekly":
		return "еженедельно"
	case "monthly":
		return "ежемесячно"
	case "yearly":
		return "ежегодно"
	}
	return ""
}

func priorityLabel(p int) string {
	switch p {
	case 1:
		return "важный"
	case 2:
		return "критический"
	default:
		return "обычный"
	}
}

func priorityMark(p int) string {
	switch p {
	case 2:
		return "🔴"
	case 1:
		return "🟠"
	default:
		return "⚪"
	}
}

// todoPageFromOrigin parses Todo view origins: "todo" (page 1) and
// "todo_p<N>" (page N). Other origins return ok=false.
func todoPageFromOrigin(origin string) (int, bool) {
	if origin == "todo" {
		return 1, true
	}
	if strings.HasPrefix(origin, "todo_p") {
		n, err := strconv.Atoi(strings.TrimPrefix(origin, "todo_p"))
		if err == nil && n >= 1 {
			return n, true
		}
	}
	return 0, false
}

func originForTodoPage(page int) string {
	if page <= 1 {
		return "todo"
	}
	return fmt.Sprintf("todo_p%d", page)
}

// todayPageFromOrigin parses Today view origins: "today" (page 1) and
// "today_p<N>" (page N).
func todayPageFromOrigin(origin string) (int, bool) {
	if origin == "today" {
		return 1, true
	}
	if strings.HasPrefix(origin, "today_p") {
		n, err := strconv.Atoi(strings.TrimPrefix(origin, "today_p"))
		if err == nil && n >= 1 {
			return n, true
		}
	}
	return 0, false
}

func originForTodayPage(page int) string {
	if page <= 1 {
		return "today"
	}
	return fmt.Sprintf("today_p%d", page)
}

func taskAgendaLine(t *store.Task, loc *time.Location) string {
	s := t.Title
	if d := taskDeadline(t, loc); d != "" {
		s = d + " — " + s
	}
	if t.Repeat != "" {
		s += " 🔁"
	}
	return s
}

func btn(text, data string) telegram.InlineKeyboardButton {
	return telegram.InlineKeyboardButton{Text: text, CallbackData: data}
}

func inlineOrRemove(m *telegram.InlineKeyboardMarkup) any {
	if m == nil || len(m.InlineKeyboard) == 0 {
		return telegram.RemoveInlineKeyboard()
	}
	return m
}

func markupOrNil(m *telegram.InlineKeyboardMarkup) any {
	if m == nil || len(m.InlineKeyboard) == 0 {
		return nil
	}
	return m
}

// ownerLabel resolves the human-readable creator label for agent-owned cards.
// It refreshes the title from OpenCode when possible and falls back to the
// snapshot stored on the card.
func (b *Bot) ownerLabel(ctx context.Context, owner, snapshot string) string {
	if !store.IsAgentOwner(owner) {
		return ""
	}
	if strings.HasPrefix(owner, "agent:oc:") && b.opts.Resolver != nil {
		sid := strings.TrimPrefix(owner, "agent:oc:")
		rctx, cancel := context.WithTimeout(ctx, time.Second)
		title, err := b.opts.Resolver.Title(rctx, sid)
		cancel()
		if err == nil && strings.TrimSpace(title) != "" {
			return strings.TrimSpace(title)
		}
	}
	if s := strings.TrimSpace(snapshot); s != "" {
		return s
	}
	if strings.HasPrefix(owner, "agent:oc:") {
		return "Агент OpenCode"
	}
	return "Агент"
}

func (b *Bot) labelFor(ctx context.Context) func(owner, snapshot string) string {
	cache := make(map[string]string)
	return func(owner, snapshot string) string {
		key := owner + "\x00" + snapshot
		if v, ok := cache[key]; ok {
			return v
		}
		v := b.ownerLabel(ctx, owner, snapshot)
		cache[key] = v
		return v
	}
}

type listEntry struct {
	kind      string // "t", "e", "r"
	id        int64
	line      string
	quickDone bool
}

func keyboardForEntries(entries []listEntry, origin string, startNum int) *telegram.InlineKeyboardMarkup {
	if len(entries) == 0 {
		return nil
	}
	if startNum < 1 {
		startNum = 1
	}
	rows := make([][]telegram.InlineKeyboardButton, 0, len(entries))
	for i, e := range entries {
		n := startNum + i
		switch e.kind {
		case "t":
			row := []telegram.InlineKeyboardButton{
				btn(fmt.Sprintf("✅ %d", n), fmt.Sprintf("qdone:%d:%s", e.id, origin)),
				btn(fmt.Sprintf("⚙️ %d", n), fmt.Sprintf("card:t:%d:%s", e.id, origin)),
			}
			rows = append(rows, row)
		case "e":
			rows = append(rows, []telegram.InlineKeyboardButton{btn(fmt.Sprintf("⚙️ %d", n), fmt.Sprintf("card:e:%d:%s", e.id, origin))})
		default:
			rows = append(rows, []telegram.InlineKeyboardButton{btn(fmt.Sprintf("⚙️ %d", n), fmt.Sprintf("card:r:%d:%s", e.id, origin))})
		}
	}
	return &telegram.InlineKeyboardMarkup{InlineKeyboard: rows}
}

func (b *Bot) buildListView(ctx context.Context, origin string) (string, *telegram.InlineKeyboardMarkup, error) {
	if page, ok := todayPageFromOrigin(origin); ok {
		return b.buildTodayView(ctx, page)
	}
	if page, ok := todoPageFromOrigin(origin); ok {
		return b.buildTodoView(ctx, page)
	}
	if page, ok := weekPageFromOrigin(origin); ok {
		return b.buildUpcomingView(ctx, page)
	}
	if view, page, ok := eventOriginParse(origin); ok {
		return b.buildEventsView(ctx, view, page)
	}
	return "", nil, fmt.Errorf("unknown view origin %q", origin)
}

type todayItem struct {
	section string
	kind    string
	id      int64
	text    string
}

// buildTodayView renders today's agenda in plain text with the same sections
// as Upcoming and pagination when there are more than viewLimit entries.
func (b *Bot) buildTodayView(ctx context.Context, page int) (string, *telegram.InlineKeyboardMarkup, error) {
	now := b.now()
	labelFor := b.labelFor(ctx)
	ag, err := b.st.Today(now)
	if err != nil {
		return "", nil, err
	}
	// Today shows every pending reminder, including reminders attached to
	// tasks and events (same as Upcoming).
	ag.Reminders, err = b.st.ListPendingRemindersBetween(ag.From, ag.To)
	if err != nil {
		return "", nil, err
	}
	header := "📅 Сегодня, " + formatDate(now, b.loc) + " (" + weekdayShort(now, b.loc) + ")"
	items := make([]todayItem, 0)
	for _, t := range ag.Overdue {
		items = append(items, todayItem{
			section: "⚠️ Просрочено:", kind: "t", id: t.ID,
			text: taskAgendaLine(t, b.loc) + creatorMark(labelFor(t.Owner, t.OwnerLabel)),
		})
	}
	for _, e := range ag.Events {
		items = append(items, todayItem{
			section: "🗓 События:", kind: "e", id: e.ID,
			text: eventLine(e, b.loc) + creatorMark(labelFor(e.Owner, e.OwnerLabel)),
		})
	}
	for _, t := range ag.Tasks {
		items = append(items, todayItem{
			section: "✅ Задачи:", kind: "t", id: t.ID,
			text: taskAgendaLine(t, b.loc) + creatorMark(labelFor(t.Owner, t.OwnerLabel)),
		})
	}
	for _, r := range ag.Reminders {
		if b.isHiddenAutoReminder(r) {
			continue
		}
		linked := b.reminderLinkedTitle(r)
		items = append(items, todayItem{
			section: "⏰ Напоминания:", kind: "r", id: r.ID,
			text: reminderLinePlain(r, linked, b.loc) + creatorMark(labelFor(r.Owner, r.OwnerLabel)),
		})
	}
	total := len(items)
	if total == 0 {
		return header + "\n\nНа сегодня ничего нет.", nil, nil
	}
	totalPages := (total + viewLimit - 1) / viewLimit
	if page < 1 {
		page = 1
	}
	if page > totalPages {
		page = totalPages
	}
	start := (page - 1) * viewLimit
	end := start + viewLimit
	if end > total {
		end = total
	}
	origin := originForTodayPage(page)

	var sb strings.Builder
	sb.WriteString(header)
	if totalPages > 1 {
		fmt.Fprintf(&sb, " · страница %d из %d (всего %d)", page, totalPages, total)
	}
	entries := make([]listEntry, 0, end-start)
	prevSection := ""
	for i := start; i < end; i++ {
		it := items[i]
		if it.section != prevSection {
			sb.WriteString("\n\n")
			sb.WriteString(it.section)
			prevSection = it.section
		}
		sb.WriteString("\n")
		fmt.Fprintf(&sb, "%d. %s", i+1, it.text)
		entries = append(entries, listEntry{kind: it.kind, id: it.id, quickDone: it.kind == "t"})
	}
	markup := keyboardForEntries(entries, origin, start+1)
	if totalPages > 1 && markup != nil {
		var navRow []telegram.InlineKeyboardButton
		if page > 1 {
			navRow = append(navRow, btn("⬅️ Назад", "nav:"+originForTodayPage(page-1)))
		}
		if page < totalPages {
			navRow = append(navRow, btn("Вперёд ➡️", "nav:"+originForTodayPage(page+1)))
		}
		if len(navRow) > 0 {
			markup.InlineKeyboard = append(markup.InlineKeyboard, navRow)
		}
	}
	return truncate(sb.String(), 3900), markup, nil
}

func todoDayOf(t *store.Task, loc *time.Location) (time.Time, bool) {
	if t.DueAt == nil {
		return time.Time{}, false
	}
	lt := t.DueAt.In(loc)
	return time.Date(lt.Year(), lt.Month(), lt.Day(), 0, 0, 0, 0, loc), true
}

func todoDayHeading(day, today time.Time, loc *time.Location) string {
	label := formatDate(day, loc) + " (" + weekdayShort(day, loc) + ")"
	switch {
	case day.Before(today):
		return "⚠️ " + label + " — просрочено"
	case day.Equal(today):
		return "📅 " + label + " — сегодня"
	case day.Equal(today.AddDate(0, 0, 1)):
		return "📅 " + label + " — завтра"
	default:
		return "📅 " + label
	}
}

// buildTodoView renders the paginated Todo list: tasks are grouped by due day
// (Moscow), sorted by priority then due time within a day, and each task has a
// single inline button that opens its card. Only Todo uses this view.
func (b *Bot) buildTodoView(ctx context.Context, page int) (string, *telegram.InlineKeyboardMarkup, error) {
	now := b.now()
	tasks, err := b.st.ListTodos()
	if err != nil {
		return "", nil, err
	}
	if len(tasks) == 0 {
		return "✅ Todo:\n\nОткрытых задач нет 🎉", nil, nil
	}
	sort.SliceStable(tasks, func(i, j int) bool {
		ti, tj := tasks[i], tasks[j]
		di, oki := todoDayOf(ti, b.loc)
		dj, okj := todoDayOf(tj, b.loc)
		if oki != okj {
			return oki
		}
		if oki && !di.Equal(dj) {
			return di.Before(dj)
		}
		if ti.Priority != tj.Priority {
			return ti.Priority > tj.Priority
		}
		if oki && ti.DueAt != nil && tj.DueAt != nil && !ti.DueAt.Equal(*tj.DueAt) {
			return ti.DueAt.Before(*tj.DueAt)
		}
		return ti.ID < tj.ID
	})

	total := len(tasks)
	totalPages := (total + todoPageSize - 1) / todoPageSize
	if page < 1 {
		page = 1
	}
	if page > totalPages {
		page = totalPages
	}
	start := (page - 1) * todoPageSize
	end := start + todoPageSize
	if end > total {
		end = total
	}
	origin := originForTodoPage(page)
	labelFor := b.labelFor(ctx)
	todayStart, _ := b.st.DayBounds(now)
	today := todayStart.In(b.loc)

	var sb strings.Builder
	sb.WriteString("✅ Todo:")
	if totalPages > 1 {
		fmt.Fprintf(&sb, " страница %d из %d (всего %d)", page, totalPages, total)
	}
	sb.WriteString("\n")
	sb.WriteString(priorityLegend)

	rows := make([][]telegram.InlineKeyboardButton, 0, end-start+1)
	prevKey := ""
	for i := start; i < end; i++ {
		t := tasks[i]
		day, hasDay := todoDayOf(t, b.loc)
		key := "none"
		if hasDay {
			key = day.Format("2006-01-02")
		}
		if key != prevKey {
			sb.WriteString("\n\n")
			if hasDay {
				sb.WriteString(todoDayHeading(day, today, b.loc))
			} else {
				sb.WriteString("Без срока")
			}
			prevKey = key
		}
		num := i + 1
		marker := priorityMark(t.Priority)
		line := fmt.Sprintf("%d. %s %s", num, marker, t.Title)
		if d := taskDeadline(t, b.loc); d != "" {
			line += " — до " + d
		}
		if store.IsOverdue(t, now) {
			line += " (просрочено)"
		}
		if t.Repeat != "" {
			line += " 🔁"
		}
		line += creatorMark(labelFor(t.Owner, t.OwnerLabel))
		sb.WriteString("\n")
		sb.WriteString(line)

		buttonText := fmt.Sprintf("%d. %s %s", num, marker, truncate(t.Title, 20))
		rows = append(rows, []telegram.InlineKeyboardButton{
			btn(buttonText, fmt.Sprintf("card:t:%d:%s", t.ID, origin)),
		})
	}
	if totalPages > 1 {
		var navRow []telegram.InlineKeyboardButton
		if page > 1 {
			navRow = append(navRow, btn("⬅️ Назад", "nav:"+originForTodoPage(page-1)))
		}
		if page < totalPages {
			navRow = append(navRow, btn("Вперёд ➡️", "nav:"+originForTodoPage(page+1)))
		}
		if len(navRow) > 0 {
			rows = append(rows, navRow)
		}
	}
	return truncate(sb.String(), 3900), &telegram.InlineKeyboardMarkup{InlineKeyboard: rows}, nil
}

// buildEventsView renders event-only lists (7-day view and all upcoming events)
// grouped by day with prettier HTML formatting and pagination.
func (b *Bot) buildEventsView(ctx context.Context, view string, page int) (string, *telegram.InlineKeyboardMarkup, error) {
	now := b.now()
	from, _ := b.st.DayBounds(now)
	today := from.In(b.loc)

	var events []*store.Event
	var header, emptyMsg string
	var err error
	switch view {
	case "events":
		to := from.In(b.loc).AddDate(0, 0, 7).UTC()
		events, err = b.st.ListEvents(from, to)
		lastDay := from.In(b.loc).AddDate(0, 0, 6)
		header = "📆 <b>События</b> · " + escHTML(prettyDateRange(from, lastDay, b.loc, true))
		emptyMsg = "На ближайшие 7 дней событий нет."
	case "all_events":
		events, err = b.st.ListEventsAll(from, nil, false)
		header = "📋 <b>Все события</b>"
		emptyMsg = "Предстоящих событий нет."
	default:
		return "", nil, fmt.Errorf("unknown events view %q", view)
	}
	if err != nil {
		return "", nil, err
	}
	if len(events) == 0 {
		return header + "\n\n" + emptyMsg, nil, nil
	}

	total := len(events)
	totalPages := (total + eventPageSize - 1) / eventPageSize
	if page < 1 {
		page = 1
	}
	if page > totalPages {
		page = totalPages
	}
	start := (page - 1) * eventPageSize
	end := start + eventPageSize
	if end > total {
		end = total
	}
	origin := eventOriginFor(view, page)
	labelFor := b.labelFor(ctx)

	var sb strings.Builder
	sb.WriteString(header)
	if totalPages > 1 {
		fmt.Fprintf(&sb, " · страница %d из %d (всего %d)", page, totalPages, total)
	}

	rows := make([][]telegram.InlineKeyboardButton, 0, end-start+1)
	prevKey := ""
	for i := start; i < end; i++ {
		e := events[i]
		lt := e.StartAt.In(b.loc)
		if e.StartAt.Before(from) {
			lt = today
		}
		day := time.Date(lt.Year(), lt.Month(), lt.Day(), 0, 0, 0, 0, b.loc)
		key := day.Format("2006-01-02")
		if key != prevKey {
			sb.WriteString("\n\n")
			sb.WriteString(eventDayHeadingHTML(day, today, b.loc))
			prevKey = key
		}
		sb.WriteString("\n")
		sb.WriteString(eventLineHTML(e, b.loc, labelFor(e.Owner, e.OwnerLabel)))

		num := i + 1
		timeLabel := e.StartAt.In(b.loc).Format("15:04")
		if e.AllDay {
			timeLabel = "Весь день"
		}
		buttonText := fmt.Sprintf("%d. %s · %s", num, timeLabel, truncate(e.Title, 18))
		rows = append(rows, []telegram.InlineKeyboardButton{
			btn(buttonText, fmt.Sprintf("card:e:%d:%s", e.ID, origin)),
		})
	}
	if totalPages > 1 {
		var navRow []telegram.InlineKeyboardButton
		if page > 1 {
			navRow = append(navRow, btn("⬅️ Назад", "nav:"+eventOriginFor(view, page-1)))
		}
		if page < totalPages {
			navRow = append(navRow, btn("Вперёд ➡️", "nav:"+eventOriginFor(view, page+1)))
		}
		if len(navRow) > 0 {
			rows = append(rows, navRow)
		}
	}
	return sb.String(), &telegram.InlineKeyboardMarkup{InlineKeyboard: rows}, nil
}

func (b *Bot) showToday(ctx context.Context, chatID int64) error {
	text, markup, err := b.buildListView(ctx, "today")
	if err != nil {
		return err
	}
	return b.sendText(ctx, chatID, text, markupOrNil(markup))
}

func (b *Bot) showUpcoming(ctx context.Context, chatID int64) error {
	text, markup, err := b.buildListView(ctx, "week")
	if err != nil {
		return err
	}
	return b.sendTextHTML(ctx, chatID, text, markupOrNil(markup))
}

func (b *Bot) showTodo(ctx context.Context, chatID int64) error {
	text, markup, err := b.buildListView(ctx, "todo")
	if err != nil {
		return err
	}
	return b.sendText(ctx, chatID, text, markupOrNil(markup))
}

func (b *Bot) showEvents(ctx context.Context, chatID int64) error {
	text, markup, err := b.buildListView(ctx, "events")
	if err != nil {
		return err
	}
	return b.sendTextHTML(ctx, chatID, text, markupOrNil(markup))
}

func (b *Bot) showAllEvents(ctx context.Context, chatID int64) error {
	text, markup, err := b.buildListView(ctx, "all_events")
	if err != nil {
		return err
	}
	return b.sendTextHTML(ctx, chatID, text, markupOrNil(markup))
}

func (b *Bot) startAdd(ctx context.Context, chatID int64) error {
	b.setAddState(chatID, addState{Step: addStepType})
	return b.sendText(ctx, chatID, "Что добавить?", addTypeMenu())
}

func (b *Bot) cancelAdd(ctx context.Context, chatID int64) error {
	b.clearAddState(chatID)
	return b.sendText(ctx, chatID, "Отмена.", mainMenu())
}

func addPrompt(kind string) string {
	switch kind {
	case kindTask:
		return "Опишите задачу: название и срок одной строкой или только название.\nНапример: «завтра 10:00 врач», «20.12 сдать отчёт», «ежедневно зарядка 09:00» или «купить хлеб».\nДальше можно настроить поля кнопками."
	case kindEvent:
		return "Опишите событие: название и дата/время одной строкой или только название.\nНапример: «завтра 10:00–11:30 врач», «с 20.12 по 25.12 отпуск», «завтра в 10:00 на 1 час созвон».\nМожно повторять: «еженедельно в пятницу 18:00 планёрка».\nДальше можно настроить поля кнопками."
	default:
		return "Опишите напоминание: текст и время одной строкой или только текст.\nНапример: «через 2 часа выключить духовку» или «завтра 9:00 позвонить».\nДальше можно настроить поля кнопками."
	}
}

func (b *Bot) inputError(ctx context.Context, chatID int64, msg string) error {
	return b.sendText(ctx, chatID, msg+"\nПопробуйте ещё раз или нажмите «Отмена».", cancelMenu())
}

// handleAddInputIfActive processes menu navigation while the add dialog is
// open. It returns handled=false when the text belongs to the main menu.
func (b *Bot) handleAddInputIfActive(ctx context.Context, chatID int64, text string) (bool, error) {
	st := b.getAddState(chatID)
	if st == nil {
		return false, nil
	}
	switch text {
	case btnCancel, "/cancel":
		b.clearAddState(chatID)
		return true, b.sendText(ctx, chatID, "Отмена.", mainMenu())
	case btnToday, btnUpcoming, btnEvents, btnAllEvents, btnTodo, "/today", "/upcoming", "/events", "/all_events", "/todo":
		// Leave the dialog and let the main menu handle navigation.
		b.clearAddState(chatID)
		return false, nil
	case btnAdd, "/add":
		b.setAddState(chatID, addState{Step: addStepType})
		return true, b.sendText(ctx, chatID, "Что добавить?", addTypeMenu())
	}

	if st.Step == addStepType {
		kind := ""
		switch text {
		case btnAddTask:
			kind = kindTask
		case btnAddEvent:
			kind = kindEvent
		case btnAddRemind:
			kind = kindReminder
		default:
			return true, b.sendText(ctx, chatID, "Выберите тип: задача, событие или напоминание.", addTypeMenu())
		}
		b.setAddState(chatID, addState{Step: addStepInput, Kind: kind})
		return true, b.sendText(ctx, chatID, addPrompt(kind), cancelMenu())
	}

	// Input step: tasks, events and reminders use flexible constructors with preview.
	switch st.Kind {
	case kindTask:
		return true, b.startTaskWizard(ctx, chatID, text)
	case kindEvent:
		return true, b.startEventWizard(ctx, chatID, text)
	case kindReminder:
		return true, b.startReminderWizard(ctx, chatID, text)
	}
	return true, b.processAddInput(ctx, chatID, st.Kind, text)
}

func validateParsedAt(p parser.Result, now time.Time, loc *time.Location) error {
	if p.At == nil {
		return nil
	}
	if p.DateOnly {
		today := time.Date(now.In(loc).Year(), now.In(loc).Month(), now.In(loc).Day(), 0, 0, 0, 0, loc)
		if p.At.Before(today) {
			return fmt.Errorf("дата уже прошла")
		}
		return nil
	}
	if !p.At.After(now) {
		return fmt.Errorf("время уже прошло")
	}
	return nil
}

func (b *Bot) processAddInput(ctx context.Context, chatID int64, kind, text string) error {
	now := b.now()
	p, err := parser.Parse(text, now, b.loc)
	if err != nil {
		return b.inputError(ctx, chatID, "Не понял: "+capitalize(err.Error())+".")
	}

	switch kind {
	case kindTask:
		if p.Repeat != "" && p.At == nil {
			return b.inputError(ctx, chatID, "Для повторяющейся задачи укажите дату или время, например: «ежедневно зарядка 09:00».")
		}
		if err := validateParsedAt(p, now, b.loc); err != nil {
			return b.inputError(ctx, chatID, capitalize(err.Error())+".")
		}
		in := store.TaskInput{Title: p.Title, DueAt: p.At, DueDateOnly: p.At != nil && p.DateOnly, Repeat: p.Repeat}
		task, err := b.st.CreateTask(in, now)
		if err != nil {
			return b.inputError(ctx, chatID, "Не получилось добавить задачу: "+err.Error()+".")
		}
		msg := "✅ Задача добавлена: " + task.Title
		if d := taskDeadline(task, b.loc); d != "" {
			msg += "\nСрок: " + d
		}
		if task.Repeat != "" {
			msg += "\nПовтор: " + repeatLabel(task.Repeat)
		}
		b.clearAddState(chatID)
		return b.sendText(ctx, chatID, msg, mainMenu())

	case kindEvent:
		if p.At == nil {
			return b.inputError(ctx, chatID, "Укажите дату или время события, например: «завтра 10:00 врач» или «20.12 весь день отпуск».")
		}
		if err := validateParsedAt(p, now, b.loc); err != nil {
			return b.inputError(ctx, chatID, capitalize(err.Error())+".")
		}
		ev, err := b.st.CreateEvent(store.EventInput{
			Title:   p.Title,
			StartAt: *p.At,
			AllDay:  p.AllDay || p.DateOnly,
			Repeat:  p.Repeat,
		}, now)
		if err != nil {
			return b.inputError(ctx, chatID, "Не получилось добавить событие: "+err.Error()+".")
		}
		msg := "✅ Событие добавлено: " + ev.Title + "\nКогда: " + eventWhen(ev, b.loc)
		if ev.Repeat != "" {
			msg += "\nПовтор: " + repeatLabel(ev.Repeat)
		}
		b.clearAddState(chatID)
		return b.sendText(ctx, chatID, msg, mainMenu())

	default: // reminder
		if p.At == nil || p.DateOnly {
			return b.inputError(ctx, chatID, "Укажите время напоминания, например: «через 2 часа выключить духовку» или «завтра 9:00 позвонить».")
		}
		if err := validateParsedAt(p, now, b.loc); err != nil {
			return b.inputError(ctx, chatID, capitalize(err.Error())+".")
		}
		rem, err := b.st.CreateReminder(p.Title, *p.At, now)
		if err != nil {
			return b.inputError(ctx, chatID, "Не получилось добавить напоминание: "+err.Error()+".")
		}
		b.clearAddState(chatID)
		msg := "⏰ Напоминание добавлено: " + rem.Text + "\nКогда: " + formatDateTime(rem.FireAt, b.loc)
		return b.sendText(ctx, chatID, msg, mainMenu())
	}
}

func capitalize(s string) string {
	r := []rune(s)
	if len(r) == 0 {
		return s
	}
	return strings.ToUpper(string(r[0])) + string(r[1:])
}
