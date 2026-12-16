package bot

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/ignat/telegram-schedule/internal/store"
	"github.com/ignat/telegram-schedule/internal/telegram"
)

type answerFunc func(string) error
type editTextFunc func(text string, markup any, parseMode string) error

func safeOrigin(origin string) string {
	if page, ok := todayPageFromOrigin(origin); ok {
		return originForTodayPage(page)
	}
	if page, ok := todoPageFromOrigin(origin); ok {
		return originForTodoPage(page)
	}
	if page, ok := weekPageFromOrigin(origin); ok {
		return originForWeekPage(page)
	}
	if strings.HasPrefix(origin, "week_p") {
		return "week"
	}
	if view, page, ok := eventOriginParse(origin); ok {
		return eventOriginFor(view, page)
	}
	if strings.HasPrefix(origin, "all_events_p") {
		return "all_events"
	}
	if strings.HasPrefix(origin, "events_p") {
		return "events"
	}
	return "todo"
}

func reminderStatusLabel(status string) string {
	switch status {
	case store.ReminderPending:
		return "ожидает"
	case store.ReminderSent:
		return "отправлено"
	case store.ReminderFailed:
		return "ошибка доставки"
	case store.ReminderCancelled:
		return "отменено"
	default:
		return status
	}
}

func reminderKindLabel(kind string) string {
	switch kind {
	case store.KindTask:
		return "задачи"
	case store.KindEvent:
		return "события"
	default:
		return "самостоятельное"
	}
}

func taskStatusLabel(status string) string {
	switch status {
	case store.TaskDone:
		return "выполнена"
	case store.TaskCancelled:
		return "отменена"
	default:
		return "открыта"
	}
}

func eventStatusLabel(status string) string {
	if status == store.EventCancelled {
		return "отменено"
	}
	return "запланировано"
}

func (b *Bot) taskCard(ctx context.Context, t *store.Task, origin string, now time.Time) (string, *telegram.InlineKeyboardMarkup) {
	origin = safeOrigin(origin)
	label := b.ownerLabel(ctx, t.Owner, t.OwnerLabel)
	var sb strings.Builder
	fmt.Fprintf(&sb, "📝 Задача #%d\n%s\n", t.ID, t.Title)
	notes := t.Notes
	if notes == "" {
		notes = "—"
	}
	fmt.Fprintf(&sb, "Заметка: %s\n", notes)
	if d := taskDeadline(t, b.loc); d != "" {
		fmt.Fprintf(&sb, "Срок: %s\n", d)
	} else {
		sb.WriteString("Срок: не задан\n")
	}
	autoDue := t.Status == store.TaskOpen && t.Priority == 2 && t.DueAt != nil && !t.DueDateOnly && t.DueAt.After(now)
	if t.RemindAt != nil {
		line := "Напоминание: " + formatDateTime(*t.RemindAt, b.loc)
		if autoDue {
			line += " + в срок " + formatDateTime(*t.DueAt, b.loc)
		}
		sb.WriteString(line + "\n")
	} else if autoDue {
		fmt.Fprintf(&sb, "Напоминание: в срок %s\n", formatDateTime(*t.DueAt, b.loc))
	} else {
		sb.WriteString("Напоминание: нет\n")
	}
	fmt.Fprintf(&sb, "Приоритет: %s\n", priorityLabel(t.Priority))
	if t.Repeat != "" {
		fmt.Fprintf(&sb, "Повтор: %s\n", repeatLabel(t.Repeat))
	} else {
		sb.WriteString("Повтор: нет\n")
	}
	fmt.Fprintf(&sb, "Статус: %s", taskStatusLabel(t.Status))
	if store.IsOverdue(t, now) {
		sb.WriteString("\n⚠️ Просрочена")
	}
	if line := creatorLine(label); line != "" {
		sb.WriteString("\n")
		sb.WriteString(line)
	}

	rows := [][]telegram.InlineKeyboardButton{}
	if t.Status == store.TaskOpen {
		rows = append(rows,
			[]telegram.InlineKeyboardButton{btn("✅ Готово", fmt.Sprintf("a:tdone:%d:%s", t.ID, origin))},
			[]telegram.InlineKeyboardButton{
				btn("✏️ Название", fmt.Sprintf("ed:t:%d:title:%s", t.ID, origin)),
				btn("📝 Заметка", fmt.Sprintf("ed:t:%d:notes:%s", t.ID, origin)),
			},
			[]telegram.InlineKeyboardButton{
				btn("📅 Срок", fmt.Sprintf("ed:t:%d:due:%s", t.ID, origin)),
				btn("⏰ Напоминание", fmt.Sprintf("ed:t:%d:remind:%s", t.ID, origin)),
			},
			[]telegram.InlineKeyboardButton{
				btn("🔁 Повтор", fmt.Sprintf("ed:t:%d:repeat:%s", t.ID, origin)),
				btn("🏷 Приоритет: "+priorityLabel(t.Priority), fmt.Sprintf("a:tprio:%d:%s", t.ID, origin)),
			},
			[]telegram.InlineKeyboardButton{
				btn("🗑 Удалить", fmt.Sprintf("del:t:%d:%s", t.ID, origin)),
				btn("◀️ Назад", "nav:"+origin),
			},
		)
	} else {
		rows = append(rows,
			[]telegram.InlineKeyboardButton{btn("↩️ Вернуть", fmt.Sprintf("a:treopen:%d:%s", t.ID, origin))},
			[]telegram.InlineKeyboardButton{
				btn("🗑 Удалить", fmt.Sprintf("del:t:%d:%s", t.ID, origin)),
				btn("◀️ Назад", "nav:"+origin),
			},
		)
	}
	return sb.String(), &telegram.InlineKeyboardMarkup{InlineKeyboard: rows}
}

func (b *Bot) eventCard(ctx context.Context, e *store.Event, origin string) (string, *telegram.InlineKeyboardMarkup) {
	origin = safeOrigin(origin)
	label := b.ownerLabel(ctx, e.Owner, e.OwnerLabel)
	text := eventCardHTML(e, label, b.loc)
	rows := [][]telegram.InlineKeyboardButton{}
	if e.Status == store.EventScheduled {
		rows = append(rows,
			[]telegram.InlineKeyboardButton{
				btn("✏️ Название", fmt.Sprintf("ed:e:%d:title:%s", e.ID, origin)),
				btn("📝 Заметка", fmt.Sprintf("ed:e:%d:notes:%s", e.ID, origin)),
			},
			[]telegram.InlineKeyboardButton{
				btn("🕒 Начало", fmt.Sprintf("ed:e:%d:start:%s", e.ID, origin)),
				btn("🕔 Конец", fmt.Sprintf("ed:e:%d:end:%s", e.ID, origin)),
			},
			[]telegram.InlineKeyboardButton{
				btn("🔔 Напоминание", fmt.Sprintf("ed:e:%d:remind:%s", e.ID, origin)),
				btn("🔁 Повтор", fmt.Sprintf("ed:e:%d:repeat:%s", e.ID, origin)),
			},
			[]telegram.InlineKeyboardButton{btn("🗑 Отменить событие", fmt.Sprintf("del:e:%d:%s", e.ID, origin))},
		)
	}
	rows = append(rows, []telegram.InlineKeyboardButton{btn("◀️ Назад", "nav:"+origin)})
	return text, &telegram.InlineKeyboardMarkup{InlineKeyboard: rows}
}

func durationMinutesLabel(mins int) string {
	switch {
	case mins == 0:
		return "0 мин (в момент начала)"
	case mins%1440 == 0:
		return fmt.Sprintf("%d дн", mins/1440)
	case mins%60 == 0:
		return fmt.Sprintf("%d ч", mins/60)
	default:
		return fmt.Sprintf("%d мин", mins)
	}
}

func (b *Bot) reminderCard(ctx context.Context, r *store.Reminder, origin string) (string, *telegram.InlineKeyboardMarkup) {
	origin = safeOrigin(origin)
	label := b.ownerLabel(ctx, r.Owner, r.OwnerLabel)
	text := reminderCardHTML(r, label, b.reminderLinkedTitle(r), b.loc)

	rows := [][]telegram.InlineKeyboardButton{}
	if r.Kind == store.KindTask && r.TaskID != nil {
		rows = append(rows, []telegram.InlineKeyboardButton{btn("📝 Открыть задачу", fmt.Sprintf("card:t:%d:%s", *r.TaskID, origin))})
	}
	if r.Kind == store.KindEvent && r.EventID != nil {
		rows = append(rows, []telegram.InlineKeyboardButton{btn("🗓 Открыть событие", fmt.Sprintf("card:e:%d:%s", *r.EventID, origin))})
	}
	if r.Status != store.ReminderCancelled {
		if r.Kind == store.KindStandalone {
			rows = append(rows, []telegram.InlineKeyboardButton{
				btn("✏️ Текст", fmt.Sprintf("ed:r:%d:text:%s", r.ID, origin)),
				btn("⏰ Время", fmt.Sprintf("ed:r:%d:time:%s", r.ID, origin)),
			})
		}
		rows = append(rows, []telegram.InlineKeyboardButton{
			btn("⏰ +10 мин", fmt.Sprintf("a:rsnooze:%d:10:%s", r.ID, origin)),
			btn("+1 час", fmt.Sprintf("a:rsnooze:%d:60:%s", r.ID, origin)),
			btn("Завтра", fmt.Sprintf("a:rsnooze:%d:tomorrow:%s", r.ID, origin)),
		})
		rows = append(rows, []telegram.InlineKeyboardButton{btn("🗑 Удалить", fmt.Sprintf("del:r:%d:%s", r.ID, origin))})
	}
	rows = append(rows, []telegram.InlineKeyboardButton{btn("◀️ Назад", "nav:"+origin)})
	return text, &telegram.InlineKeyboardMarkup{InlineKeyboard: rows}
}

func backToCardMarkup(kind string, id int64, origin string) *telegram.InlineKeyboardMarkup {
	return &telegram.InlineKeyboardMarkup{InlineKeyboard: [][]telegram.InlineKeyboardButton{
		{btn("◀️ Назад", fmt.Sprintf("card:%s:%d:%s", kind, id, origin))},
	}}
}

func repeatChoiceMarkup(kind string, id int64, origin string) *telegram.InlineKeyboardMarkup {
	set := func(label, value string) telegram.InlineKeyboardButton {
		return btn(label, fmt.Sprintf("set:%s:%d:repeat:%s:%s", kind, id, value, origin))
	}
	return &telegram.InlineKeyboardMarkup{InlineKeyboard: [][]telegram.InlineKeyboardButton{
		{set("Без повтора", "none")},
		{set("Ежедневно", "daily"), set("Еженедельно", "weekly")},
		{set("Ежемесячно", "monthly"), set("Ежегодно", "yearly")},
		{btn("◀️ Отмена", fmt.Sprintf("card:%s:%d:%s", kind, id, origin))},
	}}
}

func eventRemindChoiceMarkup(id int64, origin string) *telegram.InlineKeyboardMarkup {
	set := func(label, value string) telegram.InlineKeyboardButton {
		return btn(label, fmt.Sprintf("set:e:%d:remind:%s:%s", id, value, origin))
	}
	return &telegram.InlineKeyboardMarkup{InlineKeyboard: [][]telegram.InlineKeyboardButton{
		{set("Без напоминания", "none")},
		{set("За 5 мин", "5"), set("За 15 мин", "15"), set("За 30 мин", "30")},
		{set("За 1 час", "60"), set("За 2 часа", "120"), set("За день", "1440")},
		{btn("◀️ Отмена", fmt.Sprintf("card:e:%d:%s", id, origin))},
	}}
}

func (b *Bot) refreshListEdit(ctx context.Context, editText editTextFunc, origin string) error {
	origin = safeOrigin(origin)
	text, markup, err := b.buildListView(ctx, origin)
	if err != nil {
		return err
	}
	parseMode := ""
	if _, _, ok := eventOriginParse(origin); ok {
		parseMode = "HTML"
	}
	if _, ok := weekPageFromOrigin(origin); ok {
		parseMode = "HTML"
	}
	editText(text, inlineOrRemove(markup), parseMode)
	return nil
}

func (b *Bot) editEntityCard(ctx context.Context, editText editTextFunc, kind string, id int64, origin string, answer answerFunc) (bool, error) {
	origin = safeOrigin(origin)
	switch kind {
	case "t":
		t, err := b.st.GetTask(id)
		if errors.Is(err, store.ErrNotFound) {
			answer("Задача не найдена")
			return false, b.refreshListEdit(ctx, editText, origin)
		}
		if err != nil {
			return false, err
		}
		text, markup := b.taskCard(ctx, t, origin, b.now())
		editText(text, markup, "")
	case "e":
		e, err := b.st.GetEvent(id)
		if errors.Is(err, store.ErrNotFound) {
			answer("Событие не найдено")
			return false, b.refreshListEdit(ctx, editText, origin)
		}
		if err != nil {
			return false, err
		}
		text, markup := b.eventCard(ctx, e, origin)
		editText(text, markup, "HTML")
	case "r":
		r, err := b.st.GetReminder(id)
		if errors.Is(err, store.ErrNotFound) {
			answer("Напоминание не найдено")
			return false, b.refreshListEdit(ctx, editText, origin)
		}
		if err != nil {
			return false, err
		}
		text, markup := b.reminderCard(ctx, r, origin)
		editText(text, markup, "HTML")
	}
	return true, nil
}

func parseID(s string) (int64, bool) {
	id, err := strconv.ParseInt(s, 10, 64)
	return id, err == nil && id > 0
}

// handleCardCallback handles all inline-button actions except legacy
// done/snooze/dismiss callbacks. It returns handled=false for those legacy ones.
func (b *Bot) handleCardCallback(ctx context.Context, chatID, messageID int64, cb *telegram.CallbackQuery, parts []string, answer answerFunc, editText editTextFunc, removeKeyboard func() error) (bool, error) {
	if len(parts) == 0 {
		return false, nil
	}
	switch parts[0] {
	case "nav":
		if len(parts) != 2 {
			return true, answer("Некорректная кнопка")
		}
		b.clearEditState(chatID)
		return true, b.refreshListEdit(ctx, editText, parts[1])

	case "card":
		if len(parts) != 4 {
			return true, answer("Некорректная кнопка")
		}
		id, ok := parseID(parts[2])
		if !ok {
			return true, answer("Некорректная кнопка")
		}
		b.clearEditState(chatID)
		origin := safeOrigin(parts[3])
		found, err := b.editEntityCard(ctx, editText, parts[1], id, origin, answer)
		if err != nil {
			return true, err
		}
		if found {
			return true, answer("")
		}
		return true, nil

	case "qdone":
		if len(parts) != 3 {
			return true, answer("Некорректная кнопка")
		}
		id, ok := parseID(parts[1])
		if !ok {
			return true, answer("Некорректная задача")
		}
		origin := safeOrigin(parts[2])
		if _, err := b.st.CompleteTask(id, b.now()); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				answer("Задача не найдена")
			} else if errors.Is(err, store.ErrInvalid) {
				answer("Задача отменена")
			} else {
				return true, err
			}
		} else {
			answer("Готово ✅")
		}
		return true, b.refreshListEdit(ctx, editText, origin)

	case "a":
		if len(parts) < 4 {
			return true, answer("Некорректная кнопка")
		}
		action := parts[1]
		id, ok := parseID(parts[2])
		if !ok {
			return true, answer("Некорректная кнопка")
		}
		switch action {
		case "tdone":
			origin := safeOrigin(parts[3])
			success := true
			if _, err := b.st.CompleteTask(id, b.now()); err != nil {
				if errors.Is(err, store.ErrNotFound) {
					answer("Задача не найдена")
					success = false
				} else if errors.Is(err, store.ErrInvalid) {
					answer("Задача отменена")
					success = false
				} else {
					return true, err
				}
			}
			found, err := b.editEntityCard(ctx, editText, "t", id, origin, answer)
			if err != nil {
				return true, err
			}
			if success && found {
				return true, answer("Готово ✅")
			}
			return true, nil
		case "treopen":
			origin := safeOrigin(parts[3])
			open := store.TaskOpen
			if _, err := b.st.UpdateTask(id, store.TaskPatch{Status: &open}, b.now()); err != nil {
				if errors.Is(err, store.ErrNotFound) {
					answer("Задача не найдена")
					return true, b.refreshListEdit(ctx, editText, origin)
				}
				return true, err
			}
			found, err := b.editEntityCard(ctx, editText, "t", id, origin, answer)
			if err != nil {
				return true, err
			}
			if found {
				return true, answer("Возвращено в работу")
			}
			return true, nil
		case "tprio":
			origin := safeOrigin(parts[3])
			t, err := b.st.GetTask(id)
			if errors.Is(err, store.ErrNotFound) {
				answer("Задача не найдена")
				return true, b.refreshListEdit(ctx, editText, origin)
			}
			if err != nil {
				return true, err
			}
			newPrio := (t.Priority + 1) % 3
			if _, err := b.st.UpdateTask(id, store.TaskPatch{Priority: &newPrio}, b.now()); err != nil {
				return true, err
			}
			found, err := b.editEntityCard(ctx, editText, "t", id, origin, answer)
			if err != nil {
				return true, err
			}
			if found {
				return true, answer("Приоритет: " + priorityLabel(newPrio))
			}
			return true, nil
		case "rsnooze":
			if len(parts) != 5 {
				return true, answer("Некорректная кнопка")
			}
			actionKey := parts[3]
			origin := safeOrigin(parts[4])
			until, err := snoozeUntil(b.now(), actionKey, b.loc)
			if err != nil {
				return true, answer("Некорректное время")
			}
			answerText := "Напомню позже: " + formatDateTime(until, b.loc)
			if _, err := b.st.SnoozeReminder(id, until); err != nil {
				if errors.Is(err, store.ErrInvalid) || errors.Is(err, store.ErrNotFound) {
					answerText = "Напоминание уже неактивно"
				} else {
					return true, err
				}
			}
			found, err := b.editEntityCard(ctx, editText, "r", id, origin, answer)
			if err != nil {
				return true, err
			}
			if found {
				return true, answer(answerText)
			}
			return true, nil
		default:
			return true, answer("Неизвестное действие")
		}

	case "ed":
		if len(parts) != 5 {
			return true, answer("Некорректная кнопка")
		}
		kind, field, origin := parts[1], parts[3], safeOrigin(parts[4])
		id, ok := parseID(parts[2])
		if !ok {
			return true, answer("Некорректная кнопка")
		}
		if err := b.verifyEntityForEdit(kind, id, field); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				answer("Запись не найдена")
				return true, nil
			}
			answer(capitalize(err.Error()))
			return true, nil
		}
		if (field == "repeat" && (kind == "t" || kind == "e")) || (kind == "e" && field == "remind") {
			b.clearEditState(chatID)
			var title string
			if kind == "t" {
				t, _ := b.st.GetTask(id)
				if t != nil {
					title = t.Title
				}
			} else {
				e, _ := b.st.GetEvent(id)
				if e != nil {
					title = e.Title
				}
			}
			if field == "repeat" {
				editText("Выберите повтор для записи «"+title+"»:", repeatChoiceMarkup(kind, id, origin), "")
			} else {
				editText("Выберите, за сколько напоминать о событии «"+title+"»:", eventRemindChoiceMarkup(id, origin), "")
			}
			return true, answer("")
		}
		b.clearAddState(chatID)
		b.setEditState(chatID, editState{MessageID: messageID, Kind: kind, ID: id, Field: field, Origin: origin})
		prompt := editPrompt(kind, field)
		markup := &telegram.InlineKeyboardMarkup{InlineKeyboard: [][]telegram.InlineKeyboardButton{
			{btn("✖️ Отмена", fmt.Sprintf("card:%s:%d:%s", kind, id, origin))},
		}}
		editText(prompt, markup, "")
		return true, answer("")

	case "set":
		if len(parts) != 6 {
			return true, answer("Некорректная кнопка")
		}
		kind, field, value, origin := parts[1], parts[3], parts[4], safeOrigin(parts[5])
		id, ok := parseID(parts[2])
		if !ok {
			return true, answer("Некорректная кнопка")
		}
		return true, b.handleSetCallback(ctx, editText, answer, kind, id, field, value, origin)

	case "del":
		if len(parts) != 4 {
			return true, answer("Некорректная кнопка")
		}
		kind, origin := parts[1], safeOrigin(parts[3])
		id, ok := parseID(parts[2])
		if !ok {
			return true, answer("Некорректная кнопка")
		}
		title := ""
		switch kind {
		case "t":
			t, err := b.st.GetTask(id)
			if errors.Is(err, store.ErrNotFound) {
				answer("Задача не найдена")
				return true, b.refreshListEdit(ctx, editText, origin)
			}
			if err != nil {
				return true, err
			}
			title = "Удалить задачу «" + t.Title + "»?"
		case "e":
			e, err := b.st.GetEvent(id)
			if errors.Is(err, store.ErrNotFound) {
				answer("Событие не найдено")
				return true, b.refreshListEdit(ctx, editText, origin)
			}
			if err != nil {
				return true, err
			}
			title = "Отменить событие «" + e.Title + "»?"
		case "r":
			r, err := b.st.GetReminder(id)
			if errors.Is(err, store.ErrNotFound) {
				answer("Напоминание не найдено")
				return true, b.refreshListEdit(ctx, editText, origin)
			}
			if err != nil {
				return true, err
			}
			title = "Удалить напоминание «" + r.Text + "»?"
		default:
			return true, answer("Некорректная кнопка")
		}
		markup := &telegram.InlineKeyboardMarkup{InlineKeyboard: [][]telegram.InlineKeyboardButton{
			{
				btn("Да, удалить", fmt.Sprintf("delok:%s:%d:%s", kind, id, origin)),
				btn("Отмена", fmt.Sprintf("card:%s:%d:%s", kind, id, origin)),
			},
		}}
		editText("🗑 "+title, markup, "")
		return true, answer("")

	case "delok":
		if len(parts) != 4 {
			return true, answer("Некорректная кнопка")
		}
		kind, origin := parts[1], safeOrigin(parts[3])
		id, ok := parseID(parts[2])
		if !ok {
			return true, answer("Некорректная кнопка")
		}
		switch kind {
		case "t":
			if err := b.st.DeleteTask(id); err != nil {
				if errors.Is(err, store.ErrNotFound) {
					answer("Задача не найдена")
				} else {
					return true, err
				}
			} else {
				answer("Удалено")
			}
		case "e":
			if _, err := b.st.CancelEvent(id, b.now()); err != nil {
				if errors.Is(err, store.ErrNotFound) {
					answer("Событие не найдено")
				} else {
					return true, err
				}
			} else {
				answer("Событие отменено")
			}
		case "r":
			if err := b.st.CancelReminder(id); err != nil {
				if errors.Is(err, store.ErrNotFound) {
					answer("Напоминание не найдено")
				} else {
					return true, err
				}
			} else {
				answer("Напоминание удалено")
			}
		default:
			return true, answer("Некорректная кнопка")
		}
		return true, b.refreshListEdit(ctx, editText, origin)
	}
	return false, nil
}

func (b *Bot) verifyEntityForEdit(kind string, id int64, field string) error {
	switch kind {
	case "t":
		t, err := b.st.GetTask(id)
		if err != nil {
			return err
		}
		if t.Status != store.TaskOpen {
			return fmt.Errorf("задача закрыта")
		}
		switch field {
		case "title", "notes", "due", "remind", "repeat":
			return nil
		}
		return fmt.Errorf("неизвестное поле")
	case "e":
		e, err := b.st.GetEvent(id)
		if err != nil {
			return err
		}
		if e.Status == store.EventCancelled {
			return fmt.Errorf("событие отменено")
		}
		switch field {
		case "title", "notes", "start", "end", "remind", "repeat":
			return nil
		}
		return fmt.Errorf("неизвестное поле")
	case "r":
		r, err := b.st.GetReminder(id)
		if err != nil {
			return err
		}
		if r.Status == store.ReminderCancelled {
			return fmt.Errorf("напоминание отменено")
		}
		switch field {
		case "text":
			if r.Kind != store.KindStandalone {
				return fmt.Errorf("текст привязанного напоминания меняется в задаче или событии")
			}
			return nil
		case "time":
			return nil
		}
		return fmt.Errorf("неизвестное поле")
	}
	return fmt.Errorf("неизвестная запись")
}

func (b *Bot) handleSetCallback(ctx context.Context, editText editTextFunc, answer answerFunc, kind string, id int64, field, value, origin string) error {
	now := b.now()
	fail := func(err error) error {
		answer("Ошибка: " + err.Error())
		editText("Не получилось: "+err.Error(), backToCardMarkup(kind, id, origin), "")
		return nil
	}
	switch {
	case field == "repeat" && (kind == "t" || kind == "e"):
		v := value
		if v == "none" {
			v = ""
		}
		switch kind {
		case "t":
			t, err := b.st.GetTask(id)
			if err != nil {
				if errors.Is(err, store.ErrNotFound) {
					return answer("Задача не найдена")
				}
				return err
			}
			if _, err := b.st.UpdateTask(id, store.TaskPatch{Repeat: &v}, now); err != nil {
				return fail(err)
			}
			_ = t
		case "e":
			if _, err := b.st.GetEvent(id); err != nil {
				if errors.Is(err, store.ErrNotFound) {
					return answer("Событие не найдено")
				}
				return err
			}
			if _, err := b.st.UpdateEvent(id, store.EventPatch{Repeat: &v}, now); err != nil {
				return fail(err)
			}
		}
		found, err := b.editEntityCard(ctx, editText, kind, id, origin, answer)
		if err != nil {
			return err
		}
		if found {
			answer("Повтор изменён")
		}
		return nil

	case field == "remind" && kind == "e":
		if _, err := b.st.GetEvent(id); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return answer("Событие не найдено")
			}
			return err
		}
		var opt store.OptionalInt
		opt.Set = true
		if value != "none" {
			mins, err := strconv.Atoi(value)
			if err != nil || mins < 0 {
				return answer("Некорректное значение")
			}
			opt.Value = &mins
		}
		if _, err := b.st.UpdateEvent(id, store.EventPatch{RemindBeforeMinutes: opt}, now); err != nil {
			return fail(err)
		}
		found, err := b.editEntityCard(ctx, editText, "e", id, origin, answer)
		if err != nil {
			return err
		}
		if found {
			answer("Напоминание изменено")
		}
		return nil
	}
	return answer("Неизвестное действие")
}
