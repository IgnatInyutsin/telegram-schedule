package bot

import (
	"fmt"
	"strings"
	"time"

	"github.com/ignat/telegram-schedule/internal/store"
)

// isHiddenAutoReminder reports whether r is an internal automatic reminder
// (event start or critical task deadline) that is delivered but not listed as
// a separate reminder item next to the event/task itself.
func (b *Bot) isHiddenAutoReminder(r *store.Reminder) bool {
	return r != nil && (r.EventStart || r.TaskDue)
}

func (b *Bot) reminderLinkedTitle(r *store.Reminder) string {
	if r == nil {
		return ""
	}
	switch r.Kind {
	case store.KindTask:
		if r.TaskID != nil {
			if t, err := b.st.GetTask(*r.TaskID); err == nil {
				return t.Title
			}
		}
	case store.KindEvent:
		if r.EventID != nil {
			if e, err := b.st.GetEvent(*r.EventID); err == nil {
				return e.Title
			}
		}
	}
	return ""
}

func reminderDisplayText(r *store.Reminder, linkedTitle string) string {
	if strings.TrimSpace(linkedTitle) != "" {
		return linkedTitle
	}
	return r.Text
}

func reminderKindLabelFull(kind string) string {
	switch kind {
	case store.KindTask:
		return "к задаче"
	case store.KindEvent:
		return "к событию"
	default:
		return "самостоятельное"
	}
}

func reminderCardHTML(r *store.Reminder, creator, linkedTitle string, loc *time.Location) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "⏰ <b>Напоминание #%d</b>\n", r.ID)
	sb.WriteString("📝 <b>")
	sb.WriteString(escHTML(reminderDisplayText(r, linkedTitle)))
	sb.WriteString("</b>\n")
	sb.WriteString("📅 Когда: ")
	sb.WriteString(escHTML(prettyDateTime(r.FireAt, loc, true)))
	sb.WriteString("\n")
	sb.WriteString("🔗 Тип: ")
	sb.WriteString(reminderKindLabelFull(r.Kind))
	sb.WriteString("\n")
	if strings.TrimSpace(linkedTitle) != "" {
		sb.WriteString("📎 Связано с: «")
		sb.WriteString(escHTML(linkedTitle))
		sb.WriteString("»\n")
	}
	sb.WriteString("📌 Статус: ")
	sb.WriteString(reminderStatusLabel(r.Status))
	if creator != "" {
		sb.WriteString("\n")
		sb.WriteString(escHTML(creatorLine(creator)))
	}
	return sb.String()
}

func reminderLineHTML(r *store.Reminder, linkedTitle, creator string, loc *time.Location) string {
	display := reminderDisplayText(r, linkedTitle)
	line := "🕒 " + r.FireAt.In(loc).Format("15:04") + " · <b>" + escHTML(truncate(display, 100)) + "</b>"
	if r.Kind != store.KindStandalone {
		line += "\n   📎 " + reminderKindLabelFull(r.Kind)
		if strings.TrimSpace(linkedTitle) != "" {
			line += " «" + escHTML(truncate(linkedTitle, 80)) + "»"
		}
	}
	if creator != "" {
		line += "\n   " + escHTML(creatorLine(creator))
	}
	return line
}

func reminderLinePlain(r *store.Reminder, linkedTitle string, loc *time.Location) string {
	display := reminderDisplayText(r, linkedTitle)
	line := "🕒 " + prettyDateTimeShort(r.FireAt, loc) + " — " + display
	if r.Kind != store.KindStandalone {
		line += " (" + reminderKindLabelFull(r.Kind) + ")"
	}
	return line
}
