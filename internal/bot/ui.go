package bot

import (
	"context"
	"fmt"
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

	viewLimit = 15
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

func eventLine(e *store.Event, loc *time.Location) string {
	s := eventWhen(e, loc) + " — " + e.Title
	if e.Repeat != "" {
		s += " 🔁"
	}
	return s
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

func keyboardForEntries(entries []listEntry, origin string) *telegram.InlineKeyboardMarkup {
	if len(entries) == 0 {
		return nil
	}
	rows := make([][]telegram.InlineKeyboardButton, 0, len(entries))
	for i, e := range entries {
		n := i + 1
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
	now := b.now()
	labelFor := b.labelFor(ctx)
	switch origin {
	case "todo":
		tasks, err := b.st.ListTodos()
		if err != nil {
			return "", nil, err
		}
		var sb strings.Builder
		sb.WriteString("✅ Todo:")
		if len(tasks) == 0 {
			sb.WriteString("\n\nОткрытых задач нет 🎉")
			return sb.String(), nil, nil
		}
		sb.WriteString("\n")
		var entries []listEntry
		for i, t := range tasks {
			if i >= viewLimit {
				break
			}
			line := fmt.Sprintf("%d. %s", i+1, t.Title)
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
			entries = append(entries, listEntry{kind: "t", id: t.ID, quickDone: true})
		}
		if len(tasks) > viewLimit {
			fmt.Fprintf(&sb, "\n\n…и ещё %d (показаны первые %d)", len(tasks)-viewLimit, viewLimit)
		}
		return truncate(sb.String(), 3900), keyboardForEntries(entries, "todo"), nil

	case "today", "week":
		var ag *store.Agenda
		var err error
		if origin == "today" {
			ag, err = b.st.Today(now)
		} else {
			ag, err = b.st.Upcoming(now, 7)
		}
		if err != nil {
			return "", nil, err
		}
		var header, emptyMsg string
		if origin == "today" {
			header = "📅 Сегодня, " + formatDate(now, b.loc) + " (" + weekdayShort(now, b.loc) + ")"
			emptyMsg = "На сегодня ничего нет."
		} else {
			lastDay := ag.To.In(b.loc).AddDate(0, 0, -1)
			header = fmt.Sprintf("🗓 Ближайшие 7 дней (%s–%s)", ag.From.In(b.loc).Format("02.01"), lastDay.Format("02.01"))
			emptyMsg = "На ближайшие 7 дней ничего нет."
		}
		total := len(ag.Overdue) + len(ag.Events) + len(ag.Tasks) + len(ag.Reminders)
		var sb strings.Builder
		sb.WriteString(header)
		if total == 0 {
			sb.WriteString("\n\n")
			sb.WriteString(emptyMsg)
			return sb.String(), nil, nil
		}
		var entries []listEntry
		remaining := viewLimit
		nextNum := 1
		addSection := func(title string) {
			if remaining > 0 {
				sb.WriteString("\n\n")
				sb.WriteString(title)
			}
		}
		if len(ag.Overdue) > 0 && remaining > 0 {
			addSection("⚠️ Просрочено:")
			for _, t := range ag.Overdue {
				if remaining == 0 {
					break
				}
				line := fmt.Sprintf("%d. %s%s", nextNum, taskAgendaLine(t, b.loc), creatorMark(labelFor(t.Owner, t.OwnerLabel)))
				sb.WriteString("\n")
				sb.WriteString(line)
				entries = append(entries, listEntry{kind: "t", id: t.ID, quickDone: true})
				nextNum++
				remaining--
			}
		}
		if len(ag.Events) > 0 && remaining > 0 {
			addSection("🗓 События:")
			for _, e := range ag.Events {
				if remaining == 0 {
					break
				}
				line := fmt.Sprintf("%d. %s%s", nextNum, eventLine(e, b.loc), creatorMark(labelFor(e.Owner, e.OwnerLabel)))
				sb.WriteString("\n")
				sb.WriteString(line)
				entries = append(entries, listEntry{kind: "e", id: e.ID})
				nextNum++
				remaining--
			}
		}
		if len(ag.Tasks) > 0 && remaining > 0 {
			addSection("✅ Задачи:")
			for _, t := range ag.Tasks {
				if remaining == 0 {
					break
				}
				line := fmt.Sprintf("%d. %s%s", nextNum, taskAgendaLine(t, b.loc), creatorMark(labelFor(t.Owner, t.OwnerLabel)))
				sb.WriteString("\n")
				sb.WriteString(line)
				entries = append(entries, listEntry{kind: "t", id: t.ID, quickDone: true})
				nextNum++
				remaining--
			}
		}
		if len(ag.Reminders) > 0 && remaining > 0 {
			addSection("⏰ Напоминания:")
			for _, r := range ag.Reminders {
				if remaining == 0 {
					break
				}
				line := fmt.Sprintf("%d. %s — %s%s", nextNum, formatDateTime(r.FireAt, b.loc), r.Text, creatorMark(labelFor(r.Owner, r.OwnerLabel)))
				sb.WriteString("\n")
				sb.WriteString(line)
				entries = append(entries, listEntry{kind: "r", id: r.ID})
				nextNum++
				remaining--
			}
		}
		if total > viewLimit {
			fmt.Fprintf(&sb, "\n\n…и ещё %d (показаны первые %d)", total-viewLimit, viewLimit)
		}
		return truncate(sb.String(), 3900), keyboardForEntries(entries, origin), nil
	}
	return "", nil, fmt.Errorf("unknown view origin %q", origin)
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
	return b.sendText(ctx, chatID, text, markupOrNil(markup))
}

func (b *Bot) showTodo(ctx context.Context, chatID int64) error {
	text, markup, err := b.buildListView(ctx, "todo")
	if err != nil {
		return err
	}
	return b.sendText(ctx, chatID, text, markupOrNil(markup))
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
		return "Введите задачу.\nНапример: «завтра 10:00 врач» или просто «купить хлеб» (без срока).\nМожно повторять: «ежедневно зарядка 09:00»."
	case kindEvent:
		return "Введите событие.\nНапример: «завтра 10:00 врач» или «20.12 весь день отпуск».\nМожно повторять: «еженедельно в пятницу 18:00 планёрка»."
	default:
		return "Введите напоминание.\nНапример: «через 2 часа выключить духовку» или «завтра 9:00 позвонить»."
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
	case btnToday, btnUpcoming, btnTodo:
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

	// Input step.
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
