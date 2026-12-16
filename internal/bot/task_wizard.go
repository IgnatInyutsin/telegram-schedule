package bot

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/ignat/telegram-schedule/internal/parser"
	"github.com/ignat/telegram-schedule/internal/store"
	"github.com/ignat/telegram-schedule/internal/telegram"
)

type taskWizard struct {
	MessageID   int64
	Title       string
	Notes       string
	DueAt       *time.Time
	DueDateOnly bool
	RemindAt    *time.Time
	Priority    int
	Repeat      string
	Awaiting    string // "", title, notes, date, time, remind
}

func (b *Bot) getTaskWizard(chatID int64) *taskWizard {
	b.taskWizardMu.Lock()
	defer b.taskWizardMu.Unlock()
	w := b.taskWizards[chatID]
	if w == nil {
		return nil
	}
	cp := *w
	return &cp
}

func (b *Bot) setTaskWizard(chatID int64, w *taskWizard) {
	b.taskWizardMu.Lock()
	defer b.taskWizardMu.Unlock()
	cp := *w
	b.taskWizards[chatID] = &cp
}

func (b *Bot) clearTaskWizard(chatID int64) {
	b.taskWizardMu.Lock()
	defer b.taskWizardMu.Unlock()
	delete(b.taskWizards, chatID)
}

func (b *Bot) hasTaskWizard(chatID int64) bool {
	b.taskWizardMu.Lock()
	defer b.taskWizardMu.Unlock()
	return b.taskWizards[chatID] != nil
}

func taskCardHTML(t *store.Task, loc *time.Location) string {
	var sb strings.Builder
	sb.WriteString("📝 <b>")
	sb.WriteString(escHTML(t.Title))
	sb.WriteString("</b>\n")
	if d := taskDeadlinePretty(t, loc); d != "" {
		sb.WriteString("📅 Срок: ")
		sb.WriteString(escHTML(d))
		sb.WriteString("\n")
	} else {
		sb.WriteString("📅 Срок: не задан\n")
	}
	autoDue := t.Status == store.TaskOpen && t.Priority == 2 && t.DueAt != nil && !t.DueDateOnly
	if t.RemindAt != nil {
		line := prettyDateTime(*t.RemindAt, loc, true)
		if autoDue {
			line += " + в срок " + prettyDateTime(*t.DueAt, loc, true)
		}
		sb.WriteString("⏰ Напоминание: ")
		sb.WriteString(escHTML(line))
		sb.WriteString("\n")
	} else if autoDue {
		sb.WriteString("⏰ Напоминание: в срок ")
		sb.WriteString(escHTML(prettyDateTime(*t.DueAt, loc, true)))
		sb.WriteString("\n")
	} else {
		sb.WriteString("⏰ Напоминание: нет\n")
	}
	if t.Repeat != "" {
		sb.WriteString("🔁 Повтор: ")
		sb.WriteString(repeatLabel(t.Repeat))
		sb.WriteString("\n")
	} else {
		sb.WriteString("🔁 Повтор: нет\n")
	}
	sb.WriteString("🏷 Приоритет: ")
	sb.WriteString(priorityMark(t.Priority))
	sb.WriteString(" ")
	sb.WriteString(priorityLabel(t.Priority))
	sb.WriteString("\n")
	notes := strings.TrimSpace(t.Notes)
	if notes == "" {
		notes = "—"
	}
	sb.WriteString("📝 Заметка: ")
	sb.WriteString(escHTML(notes))
	return sb.String()
}

func taskCancelMarkup() *telegram.InlineKeyboardMarkup {
	return &telegram.InlineKeyboardMarkup{InlineKeyboard: [][]telegram.InlineKeyboardButton{
		{btn("✖️ Отмена", "twiz:cancel")},
	}}
}

func validateTaskDue(due *time.Time, dateOnly bool, now time.Time, loc *time.Location) error {
	if due == nil {
		return nil
	}
	if dateOnly {
		if localDateOnly(*due, loc).Before(localDateOnly(now, loc)) {
			return fmt.Errorf("дата уже прошла")
		}
		return nil
	}
	if !due.After(now) {
		return fmt.Errorf("время уже прошло")
	}
	return nil
}

func taskEffectiveDue(w *taskWizard, loc *time.Location) (time.Time, bool) {
	if w == nil || w.DueAt == nil {
		return time.Time{}, false
	}
	if w.DueDateOnly {
		day := localDateOnly(*w.DueAt, loc)
		return time.Date(day.Year(), day.Month(), day.Day(), 23, 59, 59, 0, loc).UTC(), true
	}
	return *w.DueAt, true
}

func (b *Bot) startTaskWizard(ctx context.Context, chatID int64, text string) error {
	now := b.now()
	p, err := parser.Parse(text, now, b.loc)
	if err != nil {
		return b.inputError(ctx, chatID, "Не понял: "+capitalize(err.Error())+".")
	}
	if p.Repeat != "" && p.At == nil {
		return b.inputError(ctx, chatID, "Для повторяющейся задачи укажите дату или время, например: «ежедневно зарядка 09:00».")
	}
	if p.At != nil {
		if err := validateTaskDue(p.At, p.DateOnly, now, b.loc); err != nil {
			return b.inputError(ctx, chatID, capitalize(err.Error())+".")
		}
	}
	w := &taskWizard{Title: p.Title, Repeat: p.Repeat}
	if p.At != nil {
		w.DueAt = p.At
		w.DueDateOnly = p.DateOnly
	}
	b.clearAddState(chatID)
	preview, markup := b.renderTaskWizard(w, now, "")
	msg, err := b.sendHTMLMessage(ctx, chatID, preview, markup)
	if err != nil {
		return err
	}
	w.MessageID = msg.MessageID
	b.setTaskWizard(chatID, w)
	return nil
}

func (b *Bot) renderTaskWizard(w *taskWizard, now time.Time, notice string) (string, *telegram.InlineKeyboardMarkup) {
	var sb strings.Builder
	if notice != "" {
		sb.WriteString("⚠️ ")
		sb.WriteString(escHTML(notice))
		sb.WriteString("\n\n")
	}
	sb.WriteString("📝 <b>Новое задание</b>\n")
	title := w.Title
	if title == "" {
		title = "—"
	}
	sb.WriteString("Название: <b>")
	sb.WriteString(escHTML(title))
	sb.WriteString("</b>\n")
	tmp := &store.Task{DueAt: w.DueAt, DueDateOnly: w.DueDateOnly}
	if d := taskDeadlinePretty(tmp, b.loc); d != "" {
		sb.WriteString("📅 Срок: ")
		sb.WriteString(escHTML(d))
		sb.WriteString("\n")
	} else {
		sb.WriteString("📅 Срок: <i>не задан</i>\n")
	}
	if w.RemindAt != nil {
		sb.WriteString("⏰ Напоминание: ")
		sb.WriteString(escHTML(prettyDateTime(*w.RemindAt, b.loc, true)))
		sb.WriteString("\n")
	} else {
		sb.WriteString("⏰ Напоминание: нет\n")
	}
	if w.Repeat != "" {
		sb.WriteString("🔁 Повтор: ")
		sb.WriteString(repeatLabel(w.Repeat))
		sb.WriteString("\n")
	} else {
		sb.WriteString("🔁 Повтор: нет\n")
	}
	sb.WriteString("🏷 Приоритет: ")
	sb.WriteString(priorityMark(w.Priority))
	sb.WriteString(" ")
	sb.WriteString(priorityLabel(w.Priority))
	sb.WriteString("\n")
	notes := w.Notes
	if notes == "" {
		notes = "—"
	}
	sb.WriteString("📝 Заметка: ")
	sb.WriteString(escHTML(notes))

	rows := make([][]telegram.InlineKeyboardButton, 0, 7)
	if strings.TrimSpace(w.Title) != "" {
		rows = append(rows, []telegram.InlineKeyboardButton{
			btn("✅ Создать", "twiz:save"),
			btn("✖️ Отмена", "twiz:cancel"),
		})
	} else {
		rows = append(rows, []telegram.InlineKeyboardButton{btn("✖️ Отмена", "twiz:cancel")})
	}
	rows = append(rows,
		[]telegram.InlineKeyboardButton{
			btn("✏️ Название", "twiz:field:title"),
			btn("📝 Заметка", "twiz:field:notes"),
		},
		[]telegram.InlineKeyboardButton{
			btn("📅 Срок", "twiz:field:due"),
			btn("🕒 Время", "twiz:field:time"),
		},
		[]telegram.InlineKeyboardButton{
			btn("⏰ Напоминание", "twiz:field:remind"),
			btn("🔁 Повтор", "twiz:field:repeat"),
		},
		[]telegram.InlineKeyboardButton{
			btn("🏷 Приоритет: "+priorityMark(w.Priority)+" "+priorityLabel(w.Priority), "twiz:priority"),
		},
	)
	return sb.String(), &telegram.InlineKeyboardMarkup{InlineKeyboard: rows}
}

func taskDateMarkup() *telegram.InlineKeyboardMarkup {
	return &telegram.InlineKeyboardMarkup{InlineKeyboard: [][]telegram.InlineKeyboardButton{
		{btn("Сегодня", "twiz:date:today"), btn("Завтра", "twiz:date:tomorrow"), btn("Послезавтра", "twiz:date:after")},
		{btn("✏️ Другая дата", "twiz:input:date"), btn("Без срока", "twiz:due:none")},
		{btn("◀️ Назад", "twiz:back")},
	}}
}

func taskTimeMarkup() *telegram.InlineKeyboardMarkup {
	return &telegram.InlineKeyboardMarkup{InlineKeyboard: [][]telegram.InlineKeyboardButton{
		{btn("09:00", "twiz:time:0900"), btn("10:00", "twiz:time:1000"), btn("12:00", "twiz:time:1200")},
		{btn("15:00", "twiz:time:1500"), btn("18:00", "twiz:time:1800"), btn("20:00", "twiz:time:2000")},
		{btn("✏️ Другое время", "twiz:input:time")},
		{btn("📅 Без времени (до конца дня)", "twiz:time:dateonly")},
		{btn("◀️ Назад", "twiz:back")},
	}}
}

func taskRemindMarkup(hasDue bool) *telegram.InlineKeyboardMarkup {
	rows := [][]telegram.InlineKeyboardButton{{btn("Без напоминания", "twiz:remind:none")}}
	if hasDue {
		rows = append(rows,
			[]telegram.InlineKeyboardButton{btn("За 15 мин", "twiz:remind:15"), btn("За 1 час", "twiz:remind:60")},
			[]telegram.InlineKeyboardButton{btn("За день", "twiz:remind:1440")},
		)
	}
	rows = append(rows,
		[]telegram.InlineKeyboardButton{btn("✏️ Своё время", "twiz:input:remind")},
		[]telegram.InlineKeyboardButton{btn("◀️ Назад", "twiz:back")},
	)
	return &telegram.InlineKeyboardMarkup{InlineKeyboard: rows}
}

func taskRepeatMarkup() *telegram.InlineKeyboardMarkup {
	return &telegram.InlineKeyboardMarkup{InlineKeyboard: [][]telegram.InlineKeyboardButton{
		{btn("Без повтора", "twiz:repeat:none")},
		{btn("Ежедневно", "twiz:repeat:daily"), btn("Еженедельно", "twiz:repeat:weekly")},
		{btn("Ежемесячно", "twiz:repeat:monthly"), btn("Ежегодно", "twiz:repeat:yearly")},
		{btn("◀️ Назад", "twiz:back")},
	}}
}

func taskInputPrompt(field string) string {
	switch field {
	case "title":
		return "Введите название задачи:"
	case "notes":
		return "Введите заметку к задаче (или «убрать», чтобы очистить):"
	case "date":
		return "Введите дату (и при желании время) срока.\nПримеры: «20.12», «завтра 18:00», «2027-01-05».\nЧтобы убрать срок, отправьте «убрать»."
	case "time":
		return "Введите время срока в формате ЧЧ:ММ, например «18:00»."
	case "remind":
		return "Введите время напоминания (в будущем).\nПримеры: «завтра 9:00», «через 2 часа»."
	}
	return "Введите значение:"
}

func (b *Bot) editTaskWizardPreview(ctx context.Context, chatID int64, w *taskWizard, notice string) error {
	text, markup := b.renderTaskWizard(w, b.now(), notice)
	return b.editTextMessageMode(ctx, chatID, w.MessageID, text, markup, "HTML")
}

func (b *Bot) editTaskWizardPrompt(ctx context.Context, chatID int64, w *taskWizard, field, notice string) error {
	text := taskInputPrompt(field)
	if notice != "" {
		text += "\n\n⚠️ " + notice
	}
	return b.editTextMessageMode(ctx, chatID, w.MessageID, text, taskCancelMarkup(), "")
}

func (b *Bot) handleTaskWizardCallback(ctx context.Context, chatID, messageID int64, parts []string, answer answerFunc, editText editTextFunc, removeKeyboard func() error) (bool, error) {
	if len(parts) == 0 || parts[0] != "twiz" {
		return false, nil
	}
	w := b.getTaskWizard(chatID)
	if w == nil {
		return true, answer("Создание задачи уже завершено")
	}
	origAnswer := answer
	answered := false
	answer = func(text string) error {
		if answered {
			return nil
		}
		answered = true
		return origAnswer(text)
	}
	defer func() {
		if !answered {
			_ = origAnswer("")
		}
	}()
	if w.MessageID == 0 {
		w.MessageID = messageID
	}
	now := b.now()
	preview := func(notice string) error {
		text, markup := b.renderTaskWizard(w, now, notice)
		return editText(text, markup, "HTML")
	}

	switch parts[1] {
	case "cancel":
		b.clearTaskWizard(chatID)
		_ = removeKeyboard()
		return true, b.sendText(ctx, chatID, "Создание задачи отменено.", mainMenu())

	case "save":
		if strings.TrimSpace(w.Title) == "" {
			_ = preview("Укажите название задачи")
			return true, answer("Укажите название")
		}
		if err := validateTaskDue(w.DueAt, w.DueDateOnly, now, b.loc); err != nil {
			_ = preview(capitalize(err.Error()))
			return true, answer("Ошибка")
		}
		if w.RemindAt != nil && !w.RemindAt.After(now) {
			_ = preview("Время напоминания уже прошло")
			return true, answer("Ошибка")
		}
		if w.Repeat != "" && w.DueAt == nil {
			_ = preview("Для повтора укажите срок")
			return true, answer("Ошибка")
		}
		task, err := b.st.CreateTask(store.TaskInput{
			Title:       w.Title,
			Notes:       w.Notes,
			DueAt:       w.DueAt,
			DueDateOnly: w.DueDateOnly,
			RemindAt:    w.RemindAt,
			Priority:    w.Priority,
			Repeat:      w.Repeat,
		}, now)
		if err != nil {
			_ = preview("Не получилось создать задачу: " + err.Error())
			return true, answer("Ошибка")
		}
		b.clearTaskWizard(chatID)
		_ = removeKeyboard()
		confirmation := "✅ Задача создана\n\n" + taskCardHTML(task, b.loc)
		if err := b.sendTextHTML(ctx, chatID, confirmation, mainMenu()); err != nil {
			return true, err
		}
		return true, answer("Задача создана")

	case "back":
		w.Awaiting = ""
		b.setTaskWizard(chatID, w)
		return true, preview("")

	case "field":
		if len(parts) != 3 {
			return true, answer("Некорректная кнопка")
		}
		field := parts[2]
		switch field {
		case "title", "notes":
			w.Awaiting = field
			b.setTaskWizard(chatID, w)
			_ = b.editTaskWizardPrompt(ctx, chatID, w, field, "")
			return true, answer("")
		case "due":
			return true, editText("Выберите срок задачи:", taskDateMarkup(), "")
		case "time":
			return true, editText("Выберите время срока:", taskTimeMarkup(), "")
		case "remind":
			return true, editText("Выберите напоминание:", taskRemindMarkup(w.DueAt != nil), "")
		case "repeat":
			return true, editText("Выберите повтор:", taskRepeatMarkup(), "")
		}
		return true, answer("Неизвестное поле")

	case "input":
		if len(parts) != 3 {
			return true, answer("Некорректная кнопка")
		}
		field := parts[2]
		w.Awaiting = field
		b.setTaskWizard(chatID, w)
		_ = b.editTaskWizardPrompt(ctx, chatID, w, field, "")
		return true, answer("")

	case "date":
		if len(parts) != 3 {
			return true, answer("Некорректная кнопка")
		}
		base := localDateOnly(now, b.loc)
		switch parts[2] {
		case "today":
		case "tomorrow":
			base = base.AddDate(0, 0, 1)
		case "after":
			base = base.AddDate(0, 0, 2)
		default:
			return true, answer("Некорректная дата")
		}
		if err := b.setTaskDueDate(w, base, now); err != nil {
			return true, preview(capitalize(err.Error()))
		}
		b.setTaskWizard(chatID, w)
		return true, preview("")

	case "due":
		if len(parts) != 3 || parts[2] != "none" {
			return true, answer("Некорректная кнопка")
		}
		w.DueAt = nil
		w.DueDateOnly = false
		w.Repeat = ""
		b.setTaskWizard(chatID, w)
		return true, preview("")

	case "time":
		if len(parts) != 3 {
			return true, answer("Некорректная кнопка")
		}
		if parts[2] == "dateonly" {
			if err := b.setTaskDateOnly(w, now); err != nil {
				return true, preview(capitalize(err.Error()))
			}
			b.setTaskWizard(chatID, w)
			return true, preview("")
		}
		if len(parts[2]) != 4 {
			return true, answer("Некорректное время")
		}
		n, err := strconv.Atoi(parts[2])
		if err != nil {
			return true, answer("Некорректное время")
		}
		if err := b.setTaskDueTime(w, n/100, n%100, now); err != nil {
			return true, preview(capitalize(err.Error()))
		}
		b.setTaskWizard(chatID, w)
		return true, preview("")

	case "remind":
		if len(parts) != 3 {
			return true, answer("Некорректная кнопка")
		}
		if parts[2] == "none" {
			w.RemindAt = nil
			b.setTaskWizard(chatID, w)
			return true, preview("")
		}
		mins, err := strconv.Atoi(parts[2])
		if err != nil || mins <= 0 {
			return true, answer("Некорректное напоминание")
		}
		due, ok := taskEffectiveDue(w, b.loc)
		if !ok {
			return true, preview("Сначала укажите срок")
		}
		fire := due.Add(-time.Duration(mins) * time.Minute)
		if !fire.After(now) {
			return true, preview("Время напоминания уже прошло — выберите время в будущем")
		}
		w.RemindAt = &fire
		b.setTaskWizard(chatID, w)
		return true, preview("")

	case "repeat":
		if len(parts) != 3 {
			return true, answer("Некорректная кнопка")
		}
		if parts[2] == "none" {
			w.Repeat = ""
			b.setTaskWizard(chatID, w)
			return true, preview("")
		}
		switch parts[2] {
		case "daily", "weekly", "monthly", "yearly":
		default:
			return true, answer("Некорректный повтор")
		}
		if w.DueAt == nil {
			return true, preview("Сначала укажите срок — повтор без срока невозможен")
		}
		w.Repeat = parts[2]
		b.setTaskWizard(chatID, w)
		return true, preview("")

	case "priority":
		w.Priority = (w.Priority + 1) % 3
		b.setTaskWizard(chatID, w)
		return true, preview("")
	}
	return true, answer("Неизвестное действие")
}

func (b *Bot) setTaskDueDate(w *taskWizard, dateLocal time.Time, now time.Time) error {
	today := localDateOnly(now, b.loc)
	day := localDateOnly(dateLocal, b.loc)
	if day.Before(today) {
		return fmt.Errorf("дата уже прошла")
	}
	if w.DueAt != nil && !w.DueDateOnly {
		old := w.DueAt.In(b.loc)
		at := localDateTimeAt(day, old.Hour(), old.Minute(), b.loc)
		if err := validateTaskDue(&at, false, now, b.loc); err != nil {
			return err
		}
		w.DueAt = &at
		w.DueDateOnly = false
		return nil
	}
	midnight := day.UTC()
	w.DueAt = &midnight
	w.DueDateOnly = true
	return nil
}

func (b *Bot) setTaskDueTime(w *taskWizard, h, m int, now time.Time) error {
	if h < 0 || h > 23 || m < 0 || m > 59 {
		return fmt.Errorf("некорректное время")
	}
	today := localDateOnly(now, b.loc)
	var day time.Time
	if w.DueAt != nil {
		day = localDateOnly(*w.DueAt, b.loc)
	} else {
		day = today
	}
	if day.Before(today) {
		return fmt.Errorf("дата уже прошла")
	}
	at := localDateTimeAt(day, h, m, b.loc)
	if day.Equal(today) && !at.After(now) {
		at = localDateTimeAt(today.AddDate(0, 0, 1), h, m, b.loc)
	} else if at.Before(now) {
		return fmt.Errorf("время уже прошло")
	}
	w.DueAt = &at
	w.DueDateOnly = false
	return nil
}

func (b *Bot) setTaskDateOnly(w *taskWizard, now time.Time) error {
	today := localDateOnly(now, b.loc)
	day := today
	if w.DueAt != nil {
		day = localDateOnly(*w.DueAt, b.loc)
	}
	if day.Before(today) {
		return fmt.Errorf("дата уже прошла")
	}
	midnight := day.UTC()
	w.DueAt = &midnight
	w.DueDateOnly = true
	return nil
}

func (b *Bot) handleTaskWizardText(ctx context.Context, chatID int64, text string) (bool, error) {
	w := b.getTaskWizard(chatID)
	if w == nil {
		return false, nil
	}
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return true, nil
	}
	if trimmed == "/cancel" || trimmed == btnCancel {
		b.clearTaskWizard(chatID)
		b.removeWizardInline(ctx, chatID, w.MessageID)
		return true, b.sendText(ctx, chatID, "Создание задачи отменено.", mainMenu())
	}
	if w.Awaiting == "" {
		return true, b.sendText(ctx, chatID, "Выберите поле кнопкой под сообщением или нажмите «✖️ Отмена».", nil)
	}
	now := b.now()
	var err error
	switch w.Awaiting {
	case "title":
		if trimmed == "" {
			err = fmt.Errorf("название не может быть пустым")
		} else {
			w.Title = trimmed
		}
	case "notes":
		if isClearWord(trimmed) {
			w.Notes = ""
		} else {
			w.Notes = trimmed
		}
	case "date":
		if isClearWord(trimmed) {
			w.DueAt = nil
			w.DueDateOnly = false
			w.Repeat = ""
			break
		}
		var p parser.Result
		p, err = parseWhen(text, now, b.loc)
		if err == nil {
			if p.At == nil {
				err = fmt.Errorf("не понял дату; примеры: «20.12», «завтра 18:00»")
			} else if p.DateOnly {
				err = b.setTaskDueDate(w, localDateOnly(*p.At, b.loc), now)
			} else {
				if verr := validateTaskDue(p.At, false, now, b.loc); verr != nil {
					err = verr
				} else {
					w.DueAt = p.At
					w.DueDateOnly = false
				}
			}
		}
	case "time":
		sm := reHHMM.FindStringSubmatch(trimmed)
		if sm == nil {
			err = fmt.Errorf("не понял время; введите в формате ЧЧ:ММ, например «18:00»")
		} else {
			h, _ := strconv.Atoi(sm[1])
			m, _ := strconv.Atoi(sm[2])
			err = b.setTaskDueTime(w, h, m, now)
		}
	case "remind":
		if isClearWord(trimmed) {
			w.RemindAt = nil
			break
		}
		var p parser.Result
		p, err = parseWhen(text, now, b.loc)
		if err == nil {
			if p.At == nil || p.DateOnly {
				err = fmt.Errorf("укажите время напоминания, например «завтра 9:00» или «через 2 часа»")
			} else if !p.At.After(now) {
				err = fmt.Errorf("время напоминания уже прошло")
			} else {
				w.RemindAt = p.At
			}
		}
	}
	if err != nil {
		_ = b.editTaskWizardPrompt(ctx, chatID, w, w.Awaiting, capitalize(err.Error()))
		return true, nil
	}
	w.Awaiting = ""
	b.setTaskWizard(chatID, w)
	_ = b.editTaskWizardPreview(ctx, chatID, w, "")
	return true, nil
}
