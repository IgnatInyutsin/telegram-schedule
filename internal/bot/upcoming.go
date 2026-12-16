package bot

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ignat/telegram-schedule/internal/store"
	"github.com/ignat/telegram-schedule/internal/telegram"
)

const upcomingPageSize = 8

func weekPageFromOrigin(origin string) (int, bool) {
	if origin == "week" {
		return 1, true
	}
	if strings.HasPrefix(origin, "week_p") {
		n, err := strconv.Atoi(strings.TrimPrefix(origin, "week_p"))
		if err == nil && n >= 1 {
			return n, true
		}
	}
	return 0, false
}

func originForWeekPage(page int) string {
	if page <= 1 {
		return "week"
	}
	return fmt.Sprintf("week_p%d", page)
}

func taskDeadlinePretty(t *store.Task, loc *time.Location) string {
	if t == nil || t.DueAt == nil {
		return ""
	}
	if t.DueDateOnly {
		return prettyDate(*t.DueAt, loc, true) + " (до конца дня)"
	}
	return prettyDateTime(*t.DueAt, loc, true)
}

func taskLineHTML(t *store.Task, loc *time.Location, now time.Time, creator string) string {
	var sb strings.Builder
	sb.WriteString(priorityMark(t.Priority))
	sb.WriteString(" <b>")
	sb.WriteString(escHTML(truncate(t.Title, 100)))
	sb.WriteString("</b>")
	if d := taskDeadlinePretty(t, loc); d != "" {
		sb.WriteString(" · до ")
		sb.WriteString(escHTML(d))
	}
	if store.IsOverdue(t, now) {
		sb.WriteString(" · ⚠️ просрочено")
	}
	var badges []string
	if t.RemindAt != nil {
		badges = append(badges, "🔔 "+prettyDateTimeShort(*t.RemindAt, loc))
	}
	if t.Repeat != "" {
		badges = append(badges, "🔁 "+repeatLabel(t.Repeat))
	}
	if len(badges) > 0 {
		sb.WriteString("\n   ")
		sb.WriteString(strings.Join(badges, " · "))
	}
	if notes := strings.TrimSpace(t.Notes); notes != "" {
		sb.WriteString("\n   📝 <i>")
		sb.WriteString(escHTML(truncate(notes, 120)))
		sb.WriteString("</i>")
	}
	if creator != "" {
		sb.WriteString("\n   ")
		sb.WriteString(escHTML(creatorLine(creator)))
	}
	return sb.String()
}

type upcomingItem struct {
	kind     string // "e", "t", "r"
	id       int64
	group    string // "overdue" or "YYYY-MM-DD"
	day      time.Time
	order    int // events, tasks, reminders
	sortTime time.Time
	event    *store.Event
	task     *store.Task
	reminder *store.Reminder
	linked   string
	creator  string
}

func (b *Bot) buildUpcomingView(ctx context.Context, page int) (string, *telegram.InlineKeyboardMarkup, error) {
	now := b.now()
	from, _ := b.st.DayBounds(now)
	to := from.In(b.loc).AddDate(0, 0, 7).UTC()
	today := from.In(b.loc)
	labelFor := b.labelFor(ctx)

	items := make([]upcomingItem, 0)

	overdueTasks, err := b.st.OverdueOpenTasks(from)
	if err != nil {
		return "", nil, err
	}
	for _, t := range overdueTasks {
		items = append(items, upcomingItem{kind: "t", id: t.ID, group: "overdue", order: 1, sortTime: *t.DueAt, task: t, creator: labelFor(t.Owner, t.OwnerLabel)})
	}
	overdueReminders, err := b.st.PendingRemindersBefore(from)
	if err != nil {
		return "", nil, err
	}
	for _, r := range overdueReminders {
		if b.isHiddenAutoReminder(r) {
			continue
		}
		items = append(items, upcomingItem{kind: "r", id: r.ID, group: "overdue", order: 2, sortTime: r.FireAt, reminder: r, linked: b.reminderLinkedTitle(r), creator: labelFor(r.Owner, r.OwnerLabel)})
	}

	events, err := b.st.ListEvents(from, to)
	if err != nil {
		return "", nil, err
	}
	for _, e := range events {
		lt := e.StartAt.In(b.loc)
		// Ongoing multi-day events are grouped under today rather than their
		// original start date outside the displayed window.
		if e.StartAt.Before(from) {
			lt = today
		}
		day := time.Date(lt.Year(), lt.Month(), lt.Day(), 0, 0, 0, 0, b.loc)
		items = append(items, upcomingItem{kind: "e", id: e.ID, group: day.Format("2006-01-02"), day: day, order: 0, sortTime: e.StartAt, event: e, creator: labelFor(e.Owner, e.OwnerLabel)})
	}

	tasks, err := b.st.OpenTasksDueBetween(from, to)
	if err != nil {
		return "", nil, err
	}
	for _, t := range tasks {
		lt := t.DueAt.In(b.loc)
		day := time.Date(lt.Year(), lt.Month(), lt.Day(), 0, 0, 0, 0, b.loc)
		items = append(items, upcomingItem{kind: "t", id: t.ID, group: day.Format("2006-01-02"), day: day, order: 1, sortTime: *t.DueAt, task: t, creator: labelFor(t.Owner, t.OwnerLabel)})
	}

	reminders, err := b.st.ListPendingRemindersBetween(from, to)
	if err != nil {
		return "", nil, err
	}
	for _, r := range reminders {
		// The automatic reminder at event start is delivered but not duplicated
		// in the list next to the event itself.
		if b.isHiddenAutoReminder(r) {
			continue
		}
		lt := r.FireAt.In(b.loc)
		day := time.Date(lt.Year(), lt.Month(), lt.Day(), 0, 0, 0, 0, b.loc)
		items = append(items, upcomingItem{kind: "r", id: r.ID, group: day.Format("2006-01-02"), day: day, order: 2, sortTime: r.FireAt, reminder: r, linked: b.reminderLinkedTitle(r), creator: labelFor(r.Owner, r.OwnerLabel)})
	}

	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if (a.group == "overdue") != (b.group == "overdue") {
			return a.group == "overdue"
		}
		if a.group != b.group {
			return a.group < b.group
		}
		if a.order != b.order {
			return a.order < b.order
		}
		if !a.sortTime.Equal(b.sortTime) {
			return a.sortTime.Before(b.sortTime)
		}
		return a.id < b.id
	})

	lastDay := from.In(b.loc).AddDate(0, 0, 6)
	header := "🗓 <b>Ближайшие</b> · " + escHTML(prettyDateRange(from, lastDay, b.loc, true))
	total := len(items)
	if total == 0 {
		return header + "\n\nНа ближайшие 7 дней ничего нет.", nil, nil
	}
	totalPages := (total + upcomingPageSize - 1) / upcomingPageSize
	if page < 1 {
		page = 1
	}
	if page > totalPages {
		page = totalPages
	}
	start := (page - 1) * upcomingPageSize
	end := start + upcomingPageSize
	if end > total {
		end = total
	}
	origin := originForWeekPage(page)

	var sb strings.Builder
	sb.WriteString(header)
	if totalPages > 1 {
		fmt.Fprintf(&sb, " · страница %d из %d (всего %d)", page, totalPages, total)
	}

	rows := make([][]telegram.InlineKeyboardButton, 0, end-start+1)
	prevGroup := ""
	prevKind := ""
	for i := start; i < end; i++ {
		it := items[i]
		if it.group != prevGroup {
			sb.WriteString("\n\n")
			if it.group == "overdue" {
				sb.WriteString("⚠️ <b>Просрочено</b>")
			} else {
				sb.WriteString(eventDayHeadingHTML(it.day, today, b.loc))
			}
			prevGroup = it.group
			prevKind = ""
		}
		if it.kind != prevKind {
			sb.WriteString("\n")
			if it.group == "overdue" {
				switch it.kind {
				case "t":
					sb.WriteString("📝 <b>Просроченные задачи:</b>")
				case "r":
					sb.WriteString("⏰ <b>Напоминания:</b>")
				}
			} else {
				switch it.kind {
				case "e":
					sb.WriteString("🗓 <b>События:</b>")
				case "t":
					sb.WriteString("✅ <b>Задачи:</b>")
				case "r":
					sb.WriteString("⏰ <b>Напоминания:</b>")
				}
			}
			prevKind = it.kind
		}
		sb.WriteString("\n")
		num := i + 1
		var buttonText, callback string
		switch it.kind {
		case "e":
			sb.WriteString(eventLineHTML(it.event, b.loc, it.creator))
			timeLabel := it.event.StartAt.In(b.loc).Format("15:04")
			if it.event.AllDay {
				timeLabel = "Весь день"
			}
			buttonText = fmt.Sprintf("%d. %s · %s", num, timeLabel, truncate(it.event.Title, 18))
			callback = fmt.Sprintf("card:e:%d:%s", it.event.ID, origin)
		case "t":
			sb.WriteString(taskLineHTML(it.task, b.loc, now, it.creator))
			buttonText = fmt.Sprintf("%d. %s %s", num, priorityMark(it.task.Priority), truncate(it.task.Title, 20))
			callback = fmt.Sprintf("card:t:%d:%s", it.task.ID, origin)
		case "r":
			sb.WriteString(reminderLineHTML(it.reminder, it.linked, it.creator, b.loc))
			display := reminderDisplayText(it.reminder, it.linked)
			buttonText = fmt.Sprintf("%d. ⏰ %s · %s", num, it.reminder.FireAt.In(b.loc).Format("15:04"), truncate(display, 16))
			callback = fmt.Sprintf("card:r:%d:%s", it.reminder.ID, origin)
		}
		rows = append(rows, []telegram.InlineKeyboardButton{btn(buttonText, callback)})
	}
	if totalPages > 1 {
		var navRow []telegram.InlineKeyboardButton
		if page > 1 {
			navRow = append(navRow, btn("⬅️ Назад", "nav:"+originForWeekPage(page-1)))
		}
		if page < totalPages {
			navRow = append(navRow, btn("Вперёд ➡️", "nav:"+originForWeekPage(page+1)))
		}
		if len(navRow) > 0 {
			rows = append(rows, navRow)
		}
	}
	return sb.String(), &telegram.InlineKeyboardMarkup{InlineKeyboard: rows}, nil
}
