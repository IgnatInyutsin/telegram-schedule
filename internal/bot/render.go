package bot

import (
	"fmt"
	"strings"
	"time"

	"github.com/ignat/telegram-schedule/internal/store"
	"github.com/ignat/telegram-schedule/internal/telegram"
)

const (
	btnToday     = "📅 Сегодня"
	btnUpcoming  = "🗓 Ближайшие"
	btnEvents    = "📆 События"
	btnAllEvents = "📋 Все события"
	btnTodo      = "✅ Todo"
	btnAdd       = "➕ Добавить"
	btnCancel    = "✖️ Отмена"
	btnAddTask   = "📝 Задача"
	btnAddEvent  = "🗓 Событие"
	btnAddRemind = "⏰ Напоминание"
	welcomeText  = "Привет! Я ваш планировщик.\n\nКнопки внизу: расписание на сегодня и ближайшие 7 дней, события, список дел и добавление новой записи. Сюда же будут приходить напоминания."
	helpText     = "Кнопки внизу: «📅 Сегодня», «🗓 Ближайшие», «📆 События», «📋 Все события», «✅ Todo», «➕ Добавить».\n\nАгенты в OpenCode могут добавлять напоминания, задачи и события через MCP-инструменты сервера telegram-schedule. В карточках и списках видно, каким агентом создана запись."
)

func mainMenu() *telegram.ReplyKeyboardMarkup {
	return &telegram.ReplyKeyboardMarkup{
		Keyboard: [][]telegram.KeyboardButton{
			{{Text: btnToday}, {Text: btnUpcoming}},
			{{Text: btnEvents}, {Text: btnAllEvents}},
			{{Text: btnTodo}, {Text: btnAdd}},
		},
		ResizeKeyboard: true,
		IsPersistent:   true,
	}
}

func addTypeMenu() *telegram.ReplyKeyboardMarkup {
	return &telegram.ReplyKeyboardMarkup{
		Keyboard: [][]telegram.KeyboardButton{
			{{Text: btnAddTask}, {Text: btnAddEvent}, {Text: btnAddRemind}},
			{{Text: btnCancel}},
		},
		ResizeKeyboard: true,
		IsPersistent:   true,
	}
}

func cancelMenu() *telegram.ReplyKeyboardMarkup {
	return &telegram.ReplyKeyboardMarkup{
		Keyboard: [][]telegram.KeyboardButton{
			{{Text: btnCancel}},
		},
		ResizeKeyboard: true,
		IsPersistent:   true,
	}
}

// formatDateTime renders a moment in the user's timezone.
func formatDateTime(t time.Time, loc *time.Location) string {
	return t.In(loc).Format("02.01.2006 15:04")
}

func formatDate(t time.Time, loc *time.Location) string {
	return t.In(loc).Format("02.01.2006")
}

func taskDeadline(t *store.Task, loc *time.Location) string {
	if t.DueAt == nil {
		return ""
	}
	if t.DueDateOnly {
		return formatDate(*t.DueAt, loc)
	}
	return formatDateTime(*t.DueAt, loc)
}

func truncate(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	if max <= 1 {
		return string(r[:max])
	}
	return string(r[:max-1]) + "…"
}

func shortenLabel(s string, max int) string {
	return truncate(strings.TrimSpace(s), max)
}

// creatorMark returns the compact inline suffix shown in lists.
func creatorMark(label string) string {
	label = shortenLabel(label, 28)
	if label == "" {
		return ""
	}
	return " · 🤖 «" + label + "»"
}

// creatorLine returns the verbose line shown in cards and reminder messages.
func creatorLine(label string) string {
	label = shortenLabel(label, 60)
	if label == "" {
		return ""
	}
	return "🤖 Создано агентом: «" + label + "»"
}

// RenderReminder builds reminder text and inline buttons without a creator line.
func RenderReminder(rem *store.Reminder, task *store.Task, event *store.Event, loc *time.Location) (string, *telegram.InlineKeyboardMarkup) {
	return RenderReminderWithCreator(rem, task, event, loc, "")
}

// RenderReminderWithCreator builds reminder text, inline buttons and an
// optional "created by agent" line.
func RenderReminderWithCreator(rem *store.Reminder, task *store.Task, event *store.Event, loc *time.Location, creator string) (string, *telegram.InlineKeyboardMarkup) {
	remID := rem.ID
	dismissBtn := telegram.InlineKeyboardButton{Text: "✖️ Понятно", CallbackData: fmt.Sprintf("dismiss:%d", remID)}
	snoozeRow := []telegram.InlineKeyboardButton{
		{Text: "⏰ +10 мин", CallbackData: fmt.Sprintf("snooze:%d:10", remID)},
		{Text: "+1 час", CallbackData: fmt.Sprintf("snooze:%d:60", remID)},
		{Text: "Завтра", CallbackData: fmt.Sprintf("snooze:%d:tomorrow", remID)},
	}

	var text string
	var markup *telegram.InlineKeyboardMarkup
	switch rem.Kind {
	case store.KindTask:
		title := rem.Text
		if task != nil {
			title = task.Title
		}
		var b strings.Builder
		if rem.TaskDue {
			b.WriteString("🔴 <b>Критическая задача — срок!</b>\n")
		} else {
			b.WriteString("⏰ <b>Напоминание</b>\n")
		}
		b.WriteString("📝 <b>")
		b.WriteString(escHTML(title))
		b.WriteString("</b>")
		if task != nil && task.DueAt != nil {
			b.WriteString("\n📅 Срок: ")
			b.WriteString(escHTML(taskDeadline(task, loc)))
		}
		b.WriteString("\n🕒 Напоминание: ")
		b.WriteString(escHTML(prettyDateTime(rem.FireAt, loc, true)))
		if task != nil && task.Notes != "" {
			b.WriteString("\n📝 ")
			b.WriteString(escHTML(truncate(task.Notes, 300)))
		}
		text = b.String()
		markup = &telegram.InlineKeyboardMarkup{InlineKeyboard: [][]telegram.InlineKeyboardButton{
			{
				{Text: "✅ Готово", CallbackData: fmt.Sprintf("done:%d", task.ID)},
				dismissBtn,
			},
			snoozeRow,
		}}
	case store.KindEvent:
		title := rem.Text
		if event != nil {
			title = event.Title
		}
		atStart := event != nil && rem.FireAt.Equal(event.StartAt)
		var b strings.Builder
		if atStart {
			b.WriteString("🔔 <b>Событие начинается: ")
		} else {
			b.WriteString("🔔 <b>Событие: ")
		}
		b.WriteString(escHTML(title))
		b.WriteString("</b>")
		if event != nil {
			b.WriteString("\n📅 Когда: ")
			b.WriteString(escHTML(eventWhenPretty(event, loc, true)))
			if event.Notes != "" {
				b.WriteString("\n📝 ")
				b.WriteString(escHTML(truncate(event.Notes, 300)))
			}
		}
		if atStart {
			b.WriteString("\n🕒 Начало: ")
		} else {
			b.WriteString("\n🕒 Напоминание: ")
		}
		b.WriteString(escHTML(prettyDateTime(rem.FireAt, loc, true)))
		text = b.String()
		markup = &telegram.InlineKeyboardMarkup{InlineKeyboard: [][]telegram.InlineKeyboardButton{
			{dismissBtn},
			snoozeRow,
		}}
	default:
		text = "⏰ <b>Напоминание</b>\n📝 <b>" + escHTML(truncate(rem.Text, 1000)) + "</b>"
		markup = &telegram.InlineKeyboardMarkup{InlineKeyboard: [][]telegram.InlineKeyboardButton{
			{dismissBtn},
			snoozeRow,
		}}
	}
	if line := creatorLine(creator); line != "" {
		text += "\n" + escHTML(line)
	}
	return text, markup
}

// snoozeUntil computes the new reminder moment.
func snoozeUntil(now time.Time, action string, loc *time.Location) (time.Time, error) {
	switch action {
	case "10":
		return now.Add(10 * time.Minute).UTC().Truncate(time.Second), nil
	case "60":
		return now.Add(60 * time.Minute).UTC().Truncate(time.Second), nil
	case "tomorrow":
		lt := now.In(loc).AddDate(0, 0, 1)
		return time.Date(lt.Year(), lt.Month(), lt.Day(), 9, 0, 0, 0, loc).UTC(), nil
	}
	return time.Time{}, fmt.Errorf("unknown snooze action %q", action)
}
