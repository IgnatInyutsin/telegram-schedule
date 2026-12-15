package bot

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/ignat/telegram-schedule/internal/parser"
	"github.com/ignat/telegram-schedule/internal/telegram"
)

type reminderWizard struct {
	MessageID int64
	Text      string
	FireAt    *time.Time
	Awaiting  string // "", text, date, time
}

func (b *Bot) getReminderWizard(chatID int64) *reminderWizard {
	b.remWizardMu.Lock()
	defer b.remWizardMu.Unlock()
	w := b.remWizards[chatID]
	if w == nil {
		return nil
	}
	cp := *w
	return &cp
}

func (b *Bot) setReminderWizard(chatID int64, w *reminderWizard) {
	b.remWizardMu.Lock()
	defer b.remWizardMu.Unlock()
	cp := *w
	b.remWizards[chatID] = &cp
}

func (b *Bot) clearReminderWizard(chatID int64) {
	b.remWizardMu.Lock()
	defer b.remWizardMu.Unlock()
	delete(b.remWizards, chatID)
}

func (b *Bot) hasReminderWizard(chatID int64) bool {
	b.remWizardMu.Lock()
	defer b.remWizardMu.Unlock()
	return b.remWizards[chatID] != nil
}

func (b *Bot) startReminderWizard(ctx context.Context, chatID int64, text string) error {
	now := b.now()
	p, err := parser.Parse(text, now, b.loc)
	if err != nil {
		return b.inputError(ctx, chatID, "Не понял: "+capitalize(err.Error())+".")
	}
	w := &reminderWizard{Text: p.Title}
	if p.At != nil {
		if p.DateOnly {
			return b.inputError(ctx, chatID, "Укажите время напоминания, например: «через 2 часа выключить духовку» или «завтра 9:00 позвонить».")
		}
		if !p.At.After(now) {
			return b.inputError(ctx, chatID, "Время уже прошло.")
		}
		w.FireAt = p.At
	}
	b.clearAddState(chatID)
	preview, markup := b.renderReminderWizard(w, now, "")
	msg, err := b.sendHTMLMessage(ctx, chatID, preview, markup)
	if err != nil {
		return err
	}
	w.MessageID = msg.MessageID
	b.setReminderWizard(chatID, w)
	return nil
}

func (b *Bot) renderReminderWizard(w *reminderWizard, now time.Time, notice string) (string, *telegram.InlineKeyboardMarkup) {
	var sb strings.Builder
	if notice != "" {
		sb.WriteString("⚠️ ")
		sb.WriteString(escHTML(notice))
		sb.WriteString("\n\n")
	}
	sb.WriteString("⏰ <b>Новое напоминание</b>\n")
	text := w.Text
	if text == "" {
		text = "—"
	}
	sb.WriteString("📝 Текст: <b>")
	sb.WriteString(escHTML(text))
	sb.WriteString("</b>\n")
	if w.FireAt != nil {
		sb.WriteString("📅 Когда: ")
		sb.WriteString(escHTML(prettyDateTime(*w.FireAt, b.loc, true)))
	} else {
		sb.WriteString("📅 Когда: <i>не выбрано — укажите дату и время</i>")
	}

	rows := make([][]telegram.InlineKeyboardButton, 0, 6)
	if strings.TrimSpace(w.Text) != "" && w.FireAt != nil {
		rows = append(rows, []telegram.InlineKeyboardButton{
			btn("✅ Создать", "rwiz:save"),
			btn("✖️ Отмена", "rwiz:cancel"),
		})
	} else {
		rows = append(rows, []telegram.InlineKeyboardButton{btn("✖️ Отмена", "rwiz:cancel")})
	}
	rows = append(rows,
		[]telegram.InlineKeyboardButton{
			btn("✏️ Текст", "rwiz:field:text"),
		},
		[]telegram.InlineKeyboardButton{
			btn("📅 Дата", "rwiz:field:date"),
			btn("🕒 Время", "rwiz:field:time"),
		},
		[]telegram.InlineKeyboardButton{
			btn("⚡ Через 10 мин", "rwiz:quick:10"),
			btn("Через 30 мин", "rwiz:quick:30"),
			btn("Через 1 час", "rwiz:quick:60"),
		},
	)
	return sb.String(), &telegram.InlineKeyboardMarkup{InlineKeyboard: rows}
}

func reminderCancelMarkup() *telegram.InlineKeyboardMarkup {
	return &telegram.InlineKeyboardMarkup{InlineKeyboard: [][]telegram.InlineKeyboardButton{
		{btn("✖️ Отмена", "rwiz:cancel")},
	}}
}

func reminderDateMarkup() *telegram.InlineKeyboardMarkup {
	return &telegram.InlineKeyboardMarkup{InlineKeyboard: [][]telegram.InlineKeyboardButton{
		{btn("Сегодня", "rwiz:date:today"), btn("Завтра", "rwiz:date:tomorrow"), btn("Послезавтра", "rwiz:date:after")},
		{btn("✏️ Другая дата", "rwiz:input:date")},
		{btn("◀️ Назад", "rwiz:back")},
	}}
}

func reminderTimeMarkup() *telegram.InlineKeyboardMarkup {
	return &telegram.InlineKeyboardMarkup{InlineKeyboard: [][]telegram.InlineKeyboardButton{
		{btn("09:00", "rwiz:time:0900"), btn("10:00", "rwiz:time:1000"), btn("12:00", "rwiz:time:1200")},
		{btn("15:00", "rwiz:time:1500"), btn("18:00", "rwiz:time:1800"), btn("20:00", "rwiz:time:2000")},
		{btn("✏️ Другое время", "rwiz:input:time")},
		{btn("◀️ Назад", "rwiz:back")},
	}}
}

func reminderInputPrompt(field string) string {
	switch field {
	case "text":
		return "Введите текст напоминания:"
	case "date":
		return "Введите дату (и при желании время) напоминания.\nПримеры: «20.12», «завтра 15:00», «2027-01-05 10:00»."
	case "time":
		return "Введите время напоминания в формате ЧЧ:ММ, например «10:00»."
	}
	return "Введите значение:"
}

func (b *Bot) editReminderWizardPreview(ctx context.Context, chatID int64, w *reminderWizard, notice string) error {
	text, markup := b.renderReminderWizard(w, b.now(), notice)
	return b.editTextMessageMode(ctx, chatID, w.MessageID, text, markup, "HTML")
}

func (b *Bot) editReminderWizardPrompt(ctx context.Context, chatID int64, w *reminderWizard, field, notice string) error {
	text := reminderInputPrompt(field)
	if notice != "" {
		text += "\n\n⚠️ " + notice
	}
	return b.editTextMessageMode(ctx, chatID, w.MessageID, text, reminderCancelMarkup(), "")
}

func defaultReminderTimeOnDay(day time.Time, now time.Time, loc *time.Location) time.Time {
	for _, h := range []int{9, 12, 15, 18, 20, 22} {
		at := localDateTimeAt(day, h, 0, loc)
		if at.After(now) {
			return at
		}
	}
	return localDateTimeAt(day.AddDate(0, 0, 1), 9, 0, loc)
}

func (b *Bot) setReminderDate(w *reminderWizard, dateLocal time.Time, now time.Time) error {
	today := localDateOnly(now, b.loc)
	day := localDateOnly(dateLocal, b.loc)
	if day.Before(today) {
		return fmt.Errorf("дата уже прошла")
	}
	if w.FireAt != nil {
		old := w.FireAt.In(b.loc)
		at := localDateTimeAt(day, old.Hour(), old.Minute(), b.loc)
		if !at.After(now) {
			return fmt.Errorf("время уже прошло — выберите время в будущем")
		}
		w.FireAt = &at
		return nil
	}
	at := defaultReminderTimeOnDay(day, now, b.loc)
	w.FireAt = &at
	return nil
}

func (b *Bot) setReminderTime(w *reminderWizard, h, m int, now time.Time) error {
	if h < 0 || h > 23 || m < 0 || m > 59 {
		return fmt.Errorf("некорректное время")
	}
	today := localDateOnly(now, b.loc)
	day := today
	if w.FireAt != nil {
		day = localDateOnly(*w.FireAt, b.loc)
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
	w.FireAt = &at
	return nil
}

func (b *Bot) handleReminderWizardCallback(ctx context.Context, chatID, messageID int64, parts []string, answer answerFunc, editText editTextFunc, removeKeyboard func() error) (bool, error) {
	if len(parts) == 0 || parts[0] != "rwiz" {
		return false, nil
	}
	w := b.getReminderWizard(chatID)
	if w == nil {
		return true, answer("Создание напоминания уже завершено")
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
		text, markup := b.renderReminderWizard(w, now, notice)
		return editText(text, markup, "HTML")
	}

	switch parts[1] {
	case "cancel":
		b.clearReminderWizard(chatID)
		_ = removeKeyboard()
		return true, b.sendText(ctx, chatID, "Создание напоминания отменено.", mainMenu())

	case "save":
		if strings.TrimSpace(w.Text) == "" {
			_ = preview("Укажите текст напоминания")
			return true, answer("Укажите текст")
		}
		if w.FireAt == nil {
			_ = preview("Укажите дату и время напоминания")
			return true, answer("Укажите время")
		}
		if !w.FireAt.After(now) {
			_ = preview("Время напоминания уже прошло")
			return true, answer("Ошибка")
		}
		rem, err := b.st.CreateReminder(w.Text, *w.FireAt, now)
		if err != nil {
			_ = preview("Не получилось создать напоминание: " + err.Error())
			return true, answer("Ошибка")
		}
		b.clearReminderWizard(chatID)
		_ = removeKeyboard()
		confirmation := "✅ Напоминание создано\n\n⏰ <b>" + escHTML(rem.Text) + "</b>\n📅 Когда: " + escHTML(prettyDateTime(rem.FireAt, b.loc, true))
		if err := b.sendTextHTML(ctx, chatID, confirmation, mainMenu()); err != nil {
			return true, err
		}
		return true, answer("Напоминание создано")

	case "back":
		w.Awaiting = ""
		b.setReminderWizard(chatID, w)
		return true, preview("")

	case "field":
		if len(parts) != 3 {
			return true, answer("Некорректная кнопка")
		}
		switch parts[2] {
		case "text":
			w.Awaiting = "text"
			b.setReminderWizard(chatID, w)
			_ = b.editReminderWizardPrompt(ctx, chatID, w, "text", "")
			return true, answer("")
		case "date":
			return true, editText("Выберите дату напоминания:", reminderDateMarkup(), "")
		case "time":
			return true, editText("Выберите время напоминания:", reminderTimeMarkup(), "")
		}
		return true, answer("Неизвестное поле")

	case "input":
		if len(parts) != 3 {
			return true, answer("Некорректная кнопка")
		}
		field := parts[2]
		w.Awaiting = field
		b.setReminderWizard(chatID, w)
		_ = b.editReminderWizardPrompt(ctx, chatID, w, field, "")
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
		if err := b.setReminderDate(w, base, now); err != nil {
			return true, preview(capitalize(err.Error()))
		}
		b.setReminderWizard(chatID, w)
		return true, preview("")

	case "time":
		if len(parts) != 3 || len(parts[2]) != 4 {
			return true, answer("Некорректное время")
		}
		n, err := strconv.Atoi(parts[2])
		if err != nil {
			return true, answer("Некорректное время")
		}
		if err := b.setReminderTime(w, n/100, n%100, now); err != nil {
			return true, preview(capitalize(err.Error()))
		}
		b.setReminderWizard(chatID, w)
		return true, preview("")

	case "quick":
		if len(parts) != 3 {
			return true, answer("Некорректная кнопка")
		}
		mins, err := strconv.Atoi(parts[2])
		if err != nil || mins <= 0 {
			return true, answer("Некорректное время")
		}
		at := now.Add(time.Duration(mins) * time.Minute).UTC().Truncate(time.Second)
		w.FireAt = &at
		b.setReminderWizard(chatID, w)
		return true, preview("")
	}
	return true, answer("Неизвестное действие")
}

func (b *Bot) handleReminderWizardText(ctx context.Context, chatID int64, text string) (bool, error) {
	w := b.getReminderWizard(chatID)
	if w == nil {
		return false, nil
	}
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return true, nil
	}
	if trimmed == "/cancel" || trimmed == btnCancel {
		b.clearReminderWizard(chatID)
		b.removeWizardInline(ctx, chatID, w.MessageID)
		return true, b.sendText(ctx, chatID, "Создание напоминания отменено.", mainMenu())
	}
	if w.Awaiting == "" {
		return true, b.sendText(ctx, chatID, "Выберите поле кнопкой под сообщением или нажмите «✖️ Отмена».", nil)
	}
	now := b.now()
	var err error
	switch w.Awaiting {
	case "text":
		w.Text = trimmed
	case "date":
		var p parser.Result
		p, err = parseWhen(text, now, b.loc)
		if err == nil {
			if p.At == nil {
				err = fmt.Errorf("не понял дату; примеры: «20.12», «завтра 15:00»")
			} else if p.DateOnly {
				err = b.setReminderDate(w, localDateOnly(*p.At, b.loc), now)
			} else if !p.At.After(now) {
				err = fmt.Errorf("время уже прошло")
			} else {
				w.FireAt = p.At
			}
		}
	case "time":
		sm := reHHMM.FindStringSubmatch(trimmed)
		if sm == nil {
			err = fmt.Errorf("не понял время; введите в формате ЧЧ:ММ, например «10:00»")
		} else {
			h, _ := strconv.Atoi(sm[1])
			m, _ := strconv.Atoi(sm[2])
			err = b.setReminderTime(w, h, m, now)
		}
	}
	if err != nil {
		_ = b.editReminderWizardPrompt(ctx, chatID, w, w.Awaiting, capitalize(err.Error()))
		return true, nil
	}
	w.Awaiting = ""
	b.setReminderWizard(chatID, w)
	_ = b.editReminderWizardPreview(ctx, chatID, w, "")
	return true, nil
}
