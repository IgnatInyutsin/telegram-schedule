package bot

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ignat/telegram-schedule/internal/parser"
	"github.com/ignat/telegram-schedule/internal/store"
	"github.com/ignat/telegram-schedule/internal/telegram"
)

var reHHMM = regexp.MustCompile(`^(\d{1,2}):(\d{2})$`)

type eventWizard struct {
	MessageID    int64
	Title        string
	Notes        string
	StartAt      *time.Time
	EndAt        *time.Time
	AllDay       bool
	RemindBefore *int
	Repeat       string
	Awaiting     string // "", title, notes, date, time, end
}

func (b *Bot) getWizard(chatID int64) *eventWizard {
	b.wizardMu.Lock()
	defer b.wizardMu.Unlock()
	w := b.wizards[chatID]
	if w == nil {
		return nil
	}
	cp := *w
	return &cp
}

func (b *Bot) setWizard(chatID int64, w *eventWizard) {
	b.wizardMu.Lock()
	defer b.wizardMu.Unlock()
	cp := *w
	b.wizards[chatID] = &cp
}

func (b *Bot) clearWizard(chatID int64) {
	b.wizardMu.Lock()
	defer b.wizardMu.Unlock()
	delete(b.wizards, chatID)
}

func (b *Bot) hasWizard(chatID int64) bool {
	b.wizardMu.Lock()
	defer b.wizardMu.Unlock()
	return b.wizards[chatID] != nil
}

func localDateOnly(t time.Time, loc *time.Location) time.Time {
	lt := t.In(loc)
	return time.Date(lt.Year(), lt.Month(), lt.Day(), 0, 0, 0, 0, loc)
}

func localDateTimeAt(date time.Time, h, m int, loc *time.Location) time.Time {
	lt := date.In(loc)
	return time.Date(lt.Year(), lt.Month(), lt.Day(), h, m, 0, 0, loc).UTC()
}

func validateWizardStart(start time.Time, allDay bool, now time.Time, loc *time.Location) error {
	today := localDateOnly(now, loc)
	if allDay {
		if localDateOnly(start, loc).Before(today) {
			return fmt.Errorf("дата уже прошла")
		}
		return nil
	}
	if !start.After(now) {
		return fmt.Errorf("время уже прошло")
	}
	return nil
}

func (b *Bot) startEventWizard(ctx context.Context, chatID int64, text string) error {
	now := b.now()
	p, err := parser.Parse(text, now, b.loc)
	if err != nil {
		return b.inputError(ctx, chatID, "Не понял: "+capitalize(err.Error())+".")
	}
	w := &eventWizard{Title: p.Title, Repeat: p.Repeat}
	if p.At != nil {
		allDay := p.AllDay || p.DateOnly
		if err := validateWizardStart(*p.At, allDay, now, b.loc); err != nil {
			return b.inputError(ctx, chatID, capitalize(err.Error())+".")
		}
		if p.EndAt != nil && !p.EndAt.After(*p.At) {
			return b.inputError(ctx, chatID, "Окончание должно быть позже начала.")
		}
		w.StartAt = p.At
		w.AllDay = allDay
		w.EndAt = p.EndAt
	}
	b.clearAddState(chatID)
	textPreview, markup := b.renderEventWizard(w, now, "")
	msg, err := b.sendHTMLMessage(ctx, chatID, textPreview, markup)
	if err != nil {
		return err
	}
	w.MessageID = msg.MessageID
	b.setWizard(chatID, w)
	return nil
}

func (b *Bot) renderEventWizard(w *eventWizard, now time.Time, notice string) (string, *telegram.InlineKeyboardMarkup) {
	var sb strings.Builder
	if notice != "" {
		sb.WriteString("⚠️ ")
		sb.WriteString(escHTML(notice))
		sb.WriteString("\n\n")
	}
	sb.WriteString("🗓 <b>Новое событие</b>\n")
	title := w.Title
	if title == "" {
		title = "—"
	}
	sb.WriteString("Название: <b>")
	sb.WriteString(escHTML(title))
	sb.WriteString("</b>\n")
	if w.StartAt != nil {
		tmp := &store.Event{StartAt: *w.StartAt, EndAt: w.EndAt, AllDay: w.AllDay}
		sb.WriteString("📅 Когда: ")
		sb.WriteString(escHTML(eventWhenPretty(tmp, b.loc, true)))
		sb.WriteString("\n")
		if !w.AllDay && w.EndAt != nil {
			if mins := int(w.EndAt.Sub(*w.StartAt).Round(time.Minute) / time.Minute); mins > 0 {
				sb.WriteString("⏱ Длительность: ")
				sb.WriteString(formatDurationPretty(mins))
				sb.WriteString("\n")
			}
		}
	} else {
		sb.WriteString("📅 Когда: <i>не выбрано — укажите дату и время</i>\n")
	}
	if w.RemindBefore != nil {
		sb.WriteString("🔔 Напоминание: ")
		sb.WriteString(eventReminderRuleLabel(*w.RemindBefore))
		sb.WriteString("\n")
	} else {
		sb.WriteString("🔔 Напоминание: нет\n")
	}
	if w.Repeat != "" {
		sb.WriteString("🔁 Повтор: ")
		sb.WriteString(repeatLabel(w.Repeat))
		sb.WriteString("\n")
	} else {
		sb.WriteString("🔁 Повтор: нет\n")
	}
	notes := w.Notes
	if notes == "" {
		notes = "—"
	}
	sb.WriteString("📝 Заметка: ")
	sb.WriteString(escHTML(notes))

	rows := make([][]telegram.InlineKeyboardButton, 0, 8)
	if w.StartAt != nil {
		rows = append(rows, []telegram.InlineKeyboardButton{
			btn("✅ Создать", "wiz:save"),
			btn("✖️ Отмена", "wiz:cancel"),
		})
	} else {
		rows = append(rows, []telegram.InlineKeyboardButton{btn("✖️ Отмена", "wiz:cancel")})
	}
	rows = append(rows,
		[]telegram.InlineKeyboardButton{
			btn("✏️ Название", "wiz:field:title"),
			btn("📝 Заметка", "wiz:field:notes"),
		},
		[]telegram.InlineKeyboardButton{
			btn("📅 Дата", "wiz:field:date"),
			btn("🕒 Время", "wiz:field:time"),
		},
		[]telegram.InlineKeyboardButton{
			btn("🕔 Конец", "wiz:field:end"),
			btn(allDayToggleLabel(w.AllDay), "wiz:allday"),
		},
		[]telegram.InlineKeyboardButton{
			btn("🔔 Напоминание", "wiz:field:remind"),
			btn("🔁 Повтор", "wiz:field:repeat"),
		},
	)
	return sb.String(), &telegram.InlineKeyboardMarkup{InlineKeyboard: rows}
}

func allDayToggleLabel(allDay bool) string {
	if allDay {
		return "🕒 По времени"
	}
	return "🌞 Весь день"
}

func wizardCancelMarkup() *telegram.InlineKeyboardMarkup {
	return &telegram.InlineKeyboardMarkup{InlineKeyboard: [][]telegram.InlineKeyboardButton{
		{btn("✖️ Отмена", "wiz:cancel")},
	}}
}

func wizardInputPrompt(w *eventWizard, field string) string {
	switch field {
	case "title":
		return "Введите название события:"
	case "notes":
		return "Введите заметку к событию (или «убрать», чтобы очистить):"
	case "date":
		return "Введите дату (и при желании время) события.\nПримеры: «20.12», «завтра 15:00», «2027-01-05 10:00»."
	case "time":
		return "Введите время в формате ЧЧ:ММ, например «10:00»."
	case "end":
		if w != nil && w.AllDay {
			return "Введите дату окончания включительно, например «25.12»."
		}
		return "Введите время окончания, например «11:30» или «завтра 12:00»."
	}
	return "Введите значение:"
}

func (b *Bot) editWizardPreview(ctx context.Context, chatID int64, w *eventWizard, notice string) error {
	text, markup := b.renderEventWizard(w, b.now(), notice)
	return b.editTextMessageMode(ctx, chatID, w.MessageID, text, markup, "HTML")
}

func (b *Bot) editWizardInputPrompt(ctx context.Context, chatID int64, w *eventWizard, field, notice string) error {
	text := wizardInputPrompt(w, field)
	if notice != "" {
		text += "\n\n⚠️ " + notice
	}
	return b.editTextMessageMode(ctx, chatID, w.MessageID, text, wizardCancelMarkup(), "")
}

func (b *Bot) removeWizardInline(ctx context.Context, chatID, messageID int64) {
	if messageID == 0 {
		return
	}
	eCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := b.api.EditMessageReplyMarkup(eCtx, chatID, messageID, telegram.RemoveInlineKeyboard()); err != nil {
		b.opts.Logger.Warn("editMessageReplyMarkup failed", "error", err)
	}
}

func dateChoiceMarkup() *telegram.InlineKeyboardMarkup {
	return &telegram.InlineKeyboardMarkup{InlineKeyboard: [][]telegram.InlineKeyboardButton{
		{btn("Сегодня", "wiz:date:today"), btn("Завтра", "wiz:date:tomorrow"), btn("Послезавтра", "wiz:date:after")},
		{btn("✏️ Другая дата", "wiz:input:date")},
		{btn("◀️ Назад", "wiz:back")},
	}}
}

func timeChoiceMarkup() *telegram.InlineKeyboardMarkup {
	return &telegram.InlineKeyboardMarkup{InlineKeyboard: [][]telegram.InlineKeyboardButton{
		{btn("09:00", "wiz:time:0900"), btn("10:00", "wiz:time:1000"), btn("12:00", "wiz:time:1200")},
		{btn("15:00", "wiz:time:1500"), btn("18:00", "wiz:time:1800"), btn("20:00", "wiz:time:2000")},
		{btn("🌞 Весь день", "wiz:time:allday"), btn("✏️ Другое время", "wiz:input:time")},
		{btn("◀️ Назад", "wiz:back")},
	}}
}

func endChoiceMarkup(allDay bool) *telegram.InlineKeyboardMarkup {
	if allDay {
		return &telegram.InlineKeyboardMarkup{InlineKeyboard: [][]telegram.InlineKeyboardButton{
			{btn("Один день", "wiz:end:oneday")},
			{btn("📅 По дату…", "wiz:input:end")},
			{btn("◀️ Назад", "wiz:back")},
		}}
	}
	return &telegram.InlineKeyboardMarkup{InlineKeyboard: [][]telegram.InlineKeyboardButton{
		{btn("Без конца", "wiz:end:none"), btn("30 мин", "wiz:end:30")},
		{btn("1 час", "wiz:end:60"), btn("2 часа", "wiz:end:120")},
		{btn("✏️ Другое время", "wiz:input:end")},
		{btn("◀️ Назад", "wiz:back")},
	}}
}

func wizardRemindMarkup() *telegram.InlineKeyboardMarkup {
	return &telegram.InlineKeyboardMarkup{InlineKeyboard: [][]telegram.InlineKeyboardButton{
		{btn("Без напоминания", "wiz:remind:none")},
		{btn("За 5 мин", "wiz:remind:5"), btn("За 15 мин", "wiz:remind:15"), btn("За 30 мин", "wiz:remind:30")},
		{btn("За 1 час", "wiz:remind:60"), btn("За 2 часа", "wiz:remind:120"), btn("За день", "wiz:remind:1440")},
		{btn("◀️ Назад", "wiz:back")},
	}}
}

func wizardRepeatMarkup() *telegram.InlineKeyboardMarkup {
	return &telegram.InlineKeyboardMarkup{InlineKeyboard: [][]telegram.InlineKeyboardButton{
		{btn("Без повтора", "wiz:repeat:none")},
		{btn("Ежедневно", "wiz:repeat:daily"), btn("Еженедельно", "wiz:repeat:weekly")},
		{btn("Ежемесячно", "wiz:repeat:monthly"), btn("Ежегодно", "wiz:repeat:yearly")},
		{btn("◀️ Назад", "wiz:back")},
	}}
}

func (b *Bot) handleWizardCallback(ctx context.Context, chatID, messageID int64, parts []string, answer answerFunc, editText editTextFunc, removeKeyboard func() error) (bool, error) {
	if len(parts) == 0 || parts[0] != "wiz" {
		return false, nil
	}
	w := b.getWizard(chatID)
	if w == nil {
		return true, answer("Создание события уже завершено")
	}
	// Answer the callback exactly once, even on branches that only edit the preview.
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
		text, markup := b.renderEventWizard(w, now, notice)
		return editText(text, markup, "HTML")
	}

	switch parts[1] {
	case "cancel":
		b.clearWizard(chatID)
		_ = removeKeyboard()
		return true, b.sendText(ctx, chatID, "Создание события отменено.", mainMenu())

	case "save":
		if strings.TrimSpace(w.Title) == "" {
			_ = preview("Укажите название события")
			return true, answer("Укажите название")
		}
		if w.StartAt == nil {
			_ = preview("Укажите дату и время события")
			return true, answer("Укажите дату")
		}
		if err := validateWizardStart(*w.StartAt, w.AllDay, now, b.loc); err != nil {
			_ = preview(capitalize(err.Error()))
			return true, answer("Ошибка")
		}
		if w.EndAt != nil && !w.EndAt.After(*w.StartAt) {
			_ = preview("Окончание должно быть позже начала")
			return true, answer("Ошибка")
		}
		ev, err := b.st.CreateEvent(store.EventInput{
			Title:               w.Title,
			Notes:               w.Notes,
			StartAt:             *w.StartAt,
			EndAt:               w.EndAt,
			AllDay:              w.AllDay,
			RemindBeforeMinutes: w.RemindBefore,
			Repeat:              w.Repeat,
		}, now)
		if err != nil {
			_ = preview("Не получилось создать событие: " + err.Error())
			return true, answer("Ошибка")
		}
		b.clearWizard(chatID)
		_ = removeKeyboard()
		confirmation := "✅ Событие создано\n\n" + eventCardHTML(ev, "", b.loc)
		if err := b.sendTextHTML(ctx, chatID, confirmation, mainMenu()); err != nil {
			return true, err
		}
		return true, answer("Событие создано")

	case "back":
		w.Awaiting = ""
		b.setWizard(chatID, w)
		return true, preview("")

	case "field":
		if len(parts) != 3 {
			return true, answer("Некорректная кнопка")
		}
		field := parts[2]
		switch field {
		case "title", "notes":
			w.Awaiting = field
			b.setWizard(chatID, w)
			_ = b.editWizardInputPrompt(ctx, chatID, w, field, "")
			return true, answer("")
		case "date":
			return true, editText("Выберите дату события:", dateChoiceMarkup(), "")
		case "time":
			return true, editText("Выберите время события:", timeChoiceMarkup(), "")
		case "end":
			return true, editText("Выберите окончание события:", endChoiceMarkup(w.AllDay), "")
		case "remind":
			return true, editText("Выберите напоминание:", wizardRemindMarkup(), "")
		case "repeat":
			return true, editText("Выберите повтор:", wizardRepeatMarkup(), "")
		}
		return true, answer("Неизвестное поле")

	case "input":
		if len(parts) != 3 {
			return true, answer("Некорректная кнопка")
		}
		field := parts[2]
		w.Awaiting = field
		b.setWizard(chatID, w)
		_ = b.editWizardInputPrompt(ctx, chatID, w, field, "")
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
		if err := b.setWizardDate(w, base, now); err != nil {
			return true, preview(capitalize(err.Error()))
		}
		b.setWizard(chatID, w)
		return true, preview("")

	case "time":
		if len(parts) != 3 {
			return true, answer("Некорректная кнопка")
		}
		if parts[2] == "allday" {
			b.toggleWizardAllDay(w, now)
			b.setWizard(chatID, w)
			return true, preview("")
		}
		if len(parts[2]) != 4 {
			return true, answer("Некорректное время")
		}
		n, err := strconv.Atoi(parts[2])
		if err != nil {
			return true, answer("Некорректное время")
		}
		if err := b.setWizardTime(w, n/100, n%100, now); err != nil {
			return true, preview(capitalize(err.Error()))
		}
		b.setWizard(chatID, w)
		return true, preview("")

	case "end":
		if len(parts) != 3 {
			return true, answer("Некорректная кнопка")
		}
		if parts[2] == "none" || parts[2] == "oneday" {
			w.EndAt = nil
			b.setWizard(chatID, w)
			return true, preview("")
		}
		if w.StartAt == nil {
			return true, preview("Сначала укажите дату и время")
		}
		if w.AllDay {
			return true, preview("Для события весь день выберите дату окончания")
		}
		mins, err := strconv.Atoi(parts[2])
		if err != nil || mins <= 0 {
			return true, answer("Некорректная длительность")
		}
		end := w.StartAt.Add(time.Duration(mins) * time.Minute)
		w.EndAt = &end
		b.setWizard(chatID, w)
		return true, preview("")

	case "remind":
		if len(parts) != 3 {
			return true, answer("Некорректная кнопка")
		}
		if parts[2] == "none" {
			w.RemindBefore = nil
		} else {
			mins, err := strconv.Atoi(parts[2])
			if err != nil || mins < 0 {
				return true, answer("Некорректное напоминание")
			}
			w.RemindBefore = &mins
		}
		b.setWizard(chatID, w)
		return true, preview("")

	case "repeat":
		if len(parts) != 3 {
			return true, answer("Некорректная кнопка")
		}
		if parts[2] == "none" {
			w.Repeat = ""
		} else {
			switch parts[2] {
			case "daily", "weekly", "monthly", "yearly":
				w.Repeat = parts[2]
			default:
				return true, answer("Некорректный повтор")
			}
		}
		b.setWizard(chatID, w)
		return true, preview("")

	case "allday":
		b.toggleWizardAllDay(w, now)
		b.setWizard(chatID, w)
		return true, preview("")
	}
	return true, answer("Неизвестное действие")
}

func (b *Bot) setWizardDate(w *eventWizard, dateLocal time.Time, now time.Time) error {
	today := localDateOnly(now, b.loc)
	dateDay := localDateOnly(dateLocal, b.loc)
	if dateDay.Before(today) {
		return fmt.Errorf("дата уже прошла")
	}
	oldStart := w.StartAt
	if oldStart != nil && !w.AllDay {
		oldLocal := oldStart.In(b.loc)
		newStart := localDateTimeAt(dateDay, oldLocal.Hour(), oldLocal.Minute(), b.loc)
		if err := validateWizardStart(newStart, false, now, b.loc); err != nil {
			return err
		}
		if w.EndAt != nil {
			if dur := w.EndAt.Sub(*oldStart); dur > 0 {
				e := newStart.Add(dur)
				w.EndAt = &e
			}
		}
		w.StartAt = &newStart
		w.AllDay = false
		return nil
	}
	newStart := dateDay.UTC()
	if oldStart != nil && w.AllDay && w.EndAt != nil {
		days := int(w.EndAt.Sub(*oldStart).Hours()/24 + 0.5)
		if days > 0 {
			e := dateDay.AddDate(0, 0, days).UTC()
			w.EndAt = &e
		}
	}
	w.StartAt = &newStart
	w.AllDay = true
	return nil
}

// setWizardAllDayDate switches the wizard to an all-day event on the given
// date (used when the user explicitly types e.g. "20.12 весь день").
func (b *Bot) setWizardAllDayDate(w *eventWizard, dateLocal time.Time, now time.Time) error {
	today := localDateOnly(now, b.loc)
	dateDay := localDateOnly(dateLocal, b.loc)
	if dateDay.Before(today) {
		return fmt.Errorf("дата уже прошла")
	}
	oldStart, oldAllDay, oldEnd := w.StartAt, w.AllDay, w.EndAt
	var newEnd *time.Time
	if oldStart != nil && oldAllDay && oldEnd != nil {
		days := int(oldEnd.Sub(*oldStart).Hours()/24 + 0.5)
		if days > 0 {
			e := dateDay.AddDate(0, 0, days).UTC()
			newEnd = &e
		}
	}
	newStart := dateDay.UTC()
	w.StartAt = &newStart
	w.AllDay = true
	w.EndAt = newEnd
	return nil
}

func (b *Bot) setWizardTime(w *eventWizard, h, m int, now time.Time) error {
	if h < 0 || h > 23 || m < 0 || m > 59 {
		return fmt.Errorf("некорректное время")
	}
	today := localDateOnly(now, b.loc)
	var dateDay time.Time
	if w.StartAt != nil {
		dateDay = localDateOnly(*w.StartAt, b.loc)
	} else {
		dateDay = today
	}
	newStart := localDateTimeAt(dateDay, h, m, b.loc)
	if dateDay.Equal(today) && !newStart.After(now) {
		newStart = localDateTimeAt(today.AddDate(0, 0, 1), h, m, b.loc)
	} else if newStart.Before(now) {
		return fmt.Errorf("время уже прошло")
	}
	oldAllDay := w.AllDay
	if oldAllDay {
		w.EndAt = nil
	} else if w.StartAt != nil && w.EndAt != nil {
		if dur := w.EndAt.Sub(*w.StartAt); dur > 0 {
			e := newStart.Add(dur)
			w.EndAt = &e
		}
	}
	w.StartAt = &newStart
	w.AllDay = false
	return nil
}

func (b *Bot) toggleWizardAllDay(w *eventWizard, now time.Time) {
	today := localDateOnly(now, b.loc)
	if w.AllDay || w.StartAt == nil {
		dateDay := today
		if w.StartAt != nil {
			dateDay = localDateOnly(*w.StartAt, b.loc)
		}
		ns := localDateTimeAt(dateDay, 9, 0, b.loc)
		if !ns.After(now) {
			ns = localDateTimeAt(dateDay.AddDate(0, 0, 1), 9, 0, b.loc)
		}
		w.StartAt = &ns
		w.AllDay = false
		w.EndAt = nil
		return
	}
	dateDay := localDateOnly(*w.StartAt, b.loc)
	ns := dateDay.UTC()
	w.StartAt = &ns
	w.AllDay = true
	w.EndAt = nil
}

func (b *Bot) handleWizardText(ctx context.Context, chatID int64, text string) (bool, error) {
	w := b.getWizard(chatID)
	if w == nil {
		return false, nil
	}
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return true, nil
	}
	if trimmed == "/cancel" || trimmed == btnCancel {
		b.clearWizard(chatID)
		b.removeWizardInline(ctx, chatID, w.MessageID)
		return true, b.sendText(ctx, chatID, "Создание события отменено.", mainMenu())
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
		var p parser.Result
		p, err = parseWhen(text, now, b.loc)
		if err == nil {
			if p.At == nil {
				err = fmt.Errorf("не понял дату; примеры: «20.12», «завтра 15:00»")
			} else if p.AllDay {
				err = b.setWizardAllDayDate(w, localDateOnly(*p.At, b.loc), now)
			} else if p.DateOnly {
				err = b.setWizardDate(w, localDateOnly(*p.At, b.loc), now)
			} else {
				if verr := validateWizardStart(*p.At, false, now, b.loc); verr != nil {
					err = verr
				} else {
					if w.StartAt != nil && w.EndAt != nil && !w.AllDay {
						if dur := w.EndAt.Sub(*w.StartAt); dur > 0 {
							e := p.At.Add(dur)
							w.EndAt = &e
						}
					} else if w.AllDay {
						w.EndAt = nil
					}
					w.StartAt = p.At
					w.AllDay = false
				}
			}
		}
	case "time":
		sm := reHHMM.FindStringSubmatch(trimmed)
		if sm == nil {
			err = fmt.Errorf("не понял время; введите в формате ЧЧ:ММ, например «10:00»")
		} else {
			h, _ := strconv.Atoi(sm[1])
			m, _ := strconv.Atoi(sm[2])
			err = b.setWizardTime(w, h, m, now)
		}
	case "end":
		err = b.applyWizardEndInput(w, text, now)
	}
	if err != nil {
		_ = b.editWizardInputPrompt(ctx, chatID, w, w.Awaiting, capitalize(err.Error()))
		return true, nil
	}
	w.Awaiting = ""
	b.setWizard(chatID, w)
	_ = b.editWizardPreview(ctx, chatID, w, "")
	return true, nil
}

func (b *Bot) applyWizardEndInput(w *eventWizard, text string, now time.Time) error {
	if w.StartAt == nil {
		return fmt.Errorf("сначала укажите дату и время")
	}
	if w.AllDay {
		p, err := parseWhen(text, now, b.loc)
		if err != nil {
			return err
		}
		if p.At == nil {
			return fmt.Errorf("не понял дату; пример: «25.12»")
		}
		startDay := localDateOnly(*w.StartAt, b.loc)
		endDay := localDateOnly(*p.At, b.loc)
		if endDay.Before(startDay) {
			return fmt.Errorf("дата окончания раньше даты начала")
		}
		e := endDay.AddDate(0, 0, 1).UTC()
		w.EndAt = &e
		return nil
	}
	if sm := reHHMM.FindStringSubmatch(strings.TrimSpace(text)); sm != nil {
		h, _ := strconv.Atoi(sm[1])
		m, _ := strconv.Atoi(sm[2])
		if h > 23 || m > 59 {
			return fmt.Errorf("некорректное время окончания")
		}
		end := localDateTimeAt(localDateOnly(*w.StartAt, b.loc), h, m, b.loc)
		if !end.After(*w.StartAt) {
			return fmt.Errorf("окончание должно быть позже начала")
		}
		w.EndAt = &end
		return nil
	}
	p, err := parseWhen(text, now, b.loc)
	if err != nil {
		return err
	}
	if p.At == nil || p.DateOnly {
		return fmt.Errorf("укажите время окончания, например «11:30» или «завтра 12:00»")
	}
	if !p.At.After(*w.StartAt) {
		return fmt.Errorf("окончание должно быть позже начала")
	}
	w.EndAt = p.At
	return nil
}
