package bot

import (
	"fmt"
	"html"
	"strconv"
	"strings"
	"time"

	"github.com/ignat/telegram-schedule/internal/store"
)

var monthsGenitive = [...]string{
	"января", "февраля", "марта", "апреля", "мая", "июня",
	"июля", "августа", "сентября", "октября", "ноября", "декабря",
}

func escHTML(s string) string { return html.EscapeString(s) }

// eventOriginParse parses event view origins: "events"/"events_pN" (7-day
// events view) and "all_events"/"all_events_pN" (all upcoming events).
func eventOriginParse(origin string) (view string, page int, ok bool) {
	for _, v := range []string{"events", "all_events"} {
		if origin == v {
			return v, 1, true
		}
		prefix := v + "_p"
		if strings.HasPrefix(origin, prefix) {
			n, err := strconv.Atoi(strings.TrimPrefix(origin, prefix))
			if err == nil && n >= 1 {
				return v, n, true
			}
		}
	}
	return "", 0, false
}

func eventOriginFor(view string, page int) string {
	if page <= 1 {
		return view
	}
	return fmt.Sprintf("%s_p%d", view, page)
}

func prettyDate(t time.Time, loc *time.Location, withYear bool) string {
	lt := t.In(loc)
	s := fmt.Sprintf("%d %s", lt.Day(), monthsGenitive[int(lt.Month())-1])
	if withYear {
		s += fmt.Sprintf(" %d", lt.Year())
	}
	return s
}

func prettyDateTime(t time.Time, loc *time.Location, withYear bool) string {
	return prettyDate(t, loc, withYear) + ", " + t.In(loc).Format("15:04")
}

func prettyDateTimeShort(t time.Time, loc *time.Location) string {
	return prettyDateTime(t, loc, false)
}

func prettyDateRange(start, endInclusive time.Time, loc *time.Location, withYear bool) string {
	s := start.In(loc)
	e := endInclusive.In(loc)
	sd := time.Date(s.Year(), s.Month(), s.Day(), 0, 0, 0, 0, loc)
	ed := time.Date(e.Year(), e.Month(), e.Day(), 0, 0, 0, 0, loc)
	if sd.Equal(ed) {
		return prettyDate(start, loc, withYear)
	}
	sMonth := monthsGenitive[int(s.Month())-1]
	eMonth := monthsGenitive[int(e.Month())-1]
	switch {
	case s.Year() == e.Year() && s.Month() == e.Month():
		if withYear {
			return fmt.Sprintf("%d–%d %s %d", s.Day(), e.Day(), sMonth, s.Year())
		}
		return fmt.Sprintf("%d–%d %s", s.Day(), e.Day(), sMonth)
	case s.Year() == e.Year():
		if withYear {
			return fmt.Sprintf("%d %s – %d %s %d", s.Day(), sMonth, e.Day(), eMonth, s.Year())
		}
		return fmt.Sprintf("%d %s – %d %s", s.Day(), sMonth, e.Day(), eMonth)
	default:
		return fmt.Sprintf("%d %s %d – %d %s %d", s.Day(), sMonth, s.Year(), e.Day(), eMonth, e.Year())
	}
}

func formatDurationPretty(minutes int) string {
	if minutes <= 0 {
		return ""
	}
	days := minutes / (24 * 60)
	hours := (minutes % (24 * 60)) / 60
	mins := minutes % 60
	parts := make([]string, 0, 3)
	if days > 0 {
		parts = append(parts, fmt.Sprintf("%d д", days))
	}
	if hours > 0 {
		parts = append(parts, fmt.Sprintf("%d ч", hours))
	}
	if mins > 0 {
		parts = append(parts, fmt.Sprintf("%d мин", mins))
	}
	return strings.Join(parts, " ")
}

func eventReminderRuleLabel(mins int) string {
	if mins == 0 {
		return "в момент начала"
	}
	return "за " + durationMinutesLabel(mins) + " и в начале"
}

func eventDurationMinutes(e *store.Event) int {
	if e == nil || e.AllDay || e.EndAt == nil {
		return 0
	}
	diff := e.EndAt.Sub(e.StartAt)
	if diff <= 0 {
		return 0
	}
	return int(diff.Round(time.Minute) / time.Minute)
}

func sameLocalDay(a, b time.Time, loc *time.Location) bool {
	al := a.In(loc)
	bl := b.In(loc)
	return al.Year() == bl.Year() && al.Month() == bl.Month() && al.Day() == bl.Day()
}

// eventWhen returns a human-readable event date/time (used in confirmations and reminders).
func eventWhen(e *store.Event, loc *time.Location) string {
	return eventWhenPretty(e, loc, true)
}

func eventWhenPretty(e *store.Event, loc *time.Location, withYear bool) string {
	if e.AllDay {
		endInclusive := e.StartAt
		if e.EndAt != nil {
			inc := e.EndAt.In(loc).AddDate(0, 0, -1)
			if inc.After(e.StartAt.In(loc)) {
				endInclusive = inc
			}
		}
		return prettyDateRange(e.StartAt, endInclusive, loc, withYear) + " · весь день"
	}
	start := e.StartAt.In(loc)
	if e.EndAt == nil {
		return prettyDate(e.StartAt, loc, withYear) + ", " + start.Format("15:04")
	}
	end := e.EndAt.In(loc)
	if sameLocalDay(e.StartAt, *e.EndAt, loc) {
		return prettyDate(e.StartAt, loc, withYear) + ", " + start.Format("15:04") + "–" + end.Format("15:04")
	}
	return prettyDate(e.StartAt, loc, withYear) + ", " + start.Format("15:04") + " – " + prettyDate(*e.EndAt, loc, withYear) + ", " + end.Format("15:04")
}

func eventDayLabel(day, today time.Time, loc *time.Location, withYear bool) string {
	label := prettyDate(day, loc, withYear) + " (" + weekdayShort(day, loc) + ")"
	switch {
	case day.Equal(today):
		return "Сегодня, " + label
	case day.Equal(today.AddDate(0, 0, 1)):
		return "Завтра, " + label
	default:
		return label
	}
}

func eventDayHeadingHTML(day, today time.Time, loc *time.Location) string {
	withYear := day.In(loc).Year() != today.In(loc).Year()
	return "📅 <b>" + escHTML(eventDayLabel(day, today, loc, withYear)) + "</b>"
}

func eventTimePrefixPlain(e *store.Event, loc *time.Location) string {
	if e.AllDay {
		start := e.StartAt.In(loc)
		if e.EndAt != nil {
			inc := e.EndAt.In(loc).AddDate(0, 0, -1)
			if inc.After(start) {
				return "🌞 " + prettyDateRange(e.StartAt, inc, loc, false)
			}
		}
		return "🌞 Весь день"
	}
	start := e.StartAt.In(loc)
	if e.EndAt == nil {
		return "🕒 " + start.Format("15:04")
	}
	end := e.EndAt.In(loc)
	if sameLocalDay(e.StartAt, *e.EndAt, loc) {
		return "🕒 " + start.Format("15:04") + "–" + end.Format("15:04")
	}
	return "🕒 " + prettyDate(e.StartAt, loc, false) + " " + start.Format("15:04") + " – " + prettyDate(*e.EndAt, loc, false) + " " + end.Format("15:04")
}

func eventLine(e *store.Event, loc *time.Location) string {
	line := eventTimePrefixPlain(e, loc) + " — " + e.Title
	var badges []string
	if mins := eventDurationMinutes(e); mins > 0 {
		badges = append(badges, "⏱ "+formatDurationPretty(mins))
	}
	if e.RemindBeforeMinutes != nil {
		badges = append(badges, "🔔 "+eventReminderRuleLabel(*e.RemindBeforeMinutes))
	}
	if e.Repeat != "" {
		badges = append(badges, "🔁 "+repeatLabel(e.Repeat))
	}
	if len(badges) > 0 {
		line += " · " + strings.Join(badges, " · ")
	}
	return line
}

// eventLineHTML renders one event for event-only lists (HTML parse mode).
func eventLineHTML(e *store.Event, loc *time.Location, creator string) string {
	var sb strings.Builder
	sb.WriteString(eventTimePrefixPlain(e, loc))
	sb.WriteString(" · <b>")
	sb.WriteString(escHTML(truncate(e.Title, 100)))
	sb.WriteString("</b>")
	var badges []string
	if mins := eventDurationMinutes(e); mins > 0 {
		badges = append(badges, "⏱ "+formatDurationPretty(mins))
	}
	if e.AllDay && e.EndAt != nil {
		start := e.StartAt.In(loc)
		endDay := e.EndAt.In(loc).AddDate(0, 0, -1)
		days := int(time.Date(endDay.Year(), endDay.Month(), endDay.Day(), 0, 0, 0, 0, loc).Sub(time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, loc)).Hours()/24+0.5) + 1
		if days > 1 {
			badges = append(badges, fmt.Sprintf("⏱ %d дн", days))
		}
	}
	if e.RemindBeforeMinutes != nil {
		badges = append(badges, "🔔 "+eventReminderRuleLabel(*e.RemindBeforeMinutes))
	}
	if e.Repeat != "" {
		badges = append(badges, "🔁 "+repeatLabel(e.Repeat))
	}
	if len(badges) > 0 {
		sb.WriteString("\n   ")
		sb.WriteString(strings.Join(badges, " · "))
	}
	if notes := strings.TrimSpace(e.Notes); notes != "" {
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

func eventCardHTML(e *store.Event, creator string, loc *time.Location) string {
	var sb strings.Builder
	sb.WriteString("🗓 <b>")
	sb.WriteString(escHTML(e.Title))
	sb.WriteString("</b>\n")
	sb.WriteString("📅 Когда: ")
	sb.WriteString(escHTML(eventWhenPretty(e, loc, true)))
	sb.WriteString("\n")
	if mins := eventDurationMinutes(e); mins > 0 {
		sb.WriteString("⏱ Длительность: ")
		sb.WriteString(formatDurationPretty(mins))
		sb.WriteString("\n")
	}
	if e.AllDay && e.EndAt != nil {
		start := e.StartAt.In(loc)
		endDay := e.EndAt.In(loc).AddDate(0, 0, -1)
		days := int(time.Date(endDay.Year(), endDay.Month(), endDay.Day(), 0, 0, 0, 0, loc).Sub(time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, loc)).Hours()/24+0.5) + 1
		if days > 1 {
			fmt.Fprintf(&sb, "⏱ Длительность: %d дн\n", days)
		}
	}
	notes := strings.TrimSpace(e.Notes)
	if notes == "" {
		notes = "—"
	}
	sb.WriteString("📝 Заметка: ")
	sb.WriteString(escHTML(notes))
	sb.WriteString("\n")
	if e.RemindBeforeMinutes != nil {
		sb.WriteString("🔔 Напоминание: ")
		sb.WriteString(eventReminderRuleLabel(*e.RemindBeforeMinutes))
		sb.WriteString("\n")
	} else {
		sb.WriteString("🔔 Напоминание: нет\n")
	}
	if e.Repeat != "" {
		sb.WriteString("🔁 Повтор: ")
		sb.WriteString(repeatLabel(e.Repeat))
		sb.WriteString("\n")
	} else {
		sb.WriteString("🔁 Повтор: нет\n")
	}
	sb.WriteString("📌 Статус: ")
	sb.WriteString(eventStatusLabel(e.Status))
	if creator != "" {
		sb.WriteString("\n")
		sb.WriteString(escHTML(creatorLine(creator)))
	}
	return sb.String()
}
