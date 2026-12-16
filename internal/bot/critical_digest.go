package bot

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/ignat/telegram-schedule/internal/store"
)

// renderCriticalDigest renders the daily end-of-day digest of open critical
// tasks as Telegram HTML.
func renderCriticalDigest(tasks []*store.Task, now time.Time, loc *time.Location, labelFor func(owner, snapshot string) string) string {
	var sb strings.Builder
	sb.WriteString("🔴 <b>Критические задачи</b> · ")
	sb.WriteString(escHTML(prettyDate(now, loc, true)))
	for i, t := range tasks {
		fmt.Fprintf(&sb, "\n\n%d. 🔴 <b>%s</b>", i+1, escHTML(truncate(t.Title, 100)))
		sb.WriteString("\n   📅 Срок: ")
		if t.DueAt == nil {
			sb.WriteString("без срока")
		} else {
			sb.WriteString(escHTML(taskDeadlinePretty(t, loc)))
			if store.IsOverdue(t, now) {
				sb.WriteString(" · ⚠️ просрочено")
			}
		}
		if t.Repeat != "" {
			sb.WriteString("\n   🔁 ")
			sb.WriteString(repeatLabel(t.Repeat))
		}
		if notes := strings.TrimSpace(t.Notes); notes != "" {
			sb.WriteString("\n   📝 <i>")
			sb.WriteString(escHTML(truncate(notes, 120)))
			sb.WriteString("</i>")
		}
		if labelFor != nil {
			if label := labelFor(t.Owner, t.OwnerLabel); label != "" {
				sb.WriteString("\n   ")
				sb.WriteString(escHTML(creatorLine(label)))
			}
		}
	}
	return sb.String()
}

// SendCriticalDigest implements scheduler.Sender.
func (b *Bot) SendCriticalDigest(ctx context.Context, tasks []*store.Task) error {
	if len(tasks) == 0 {
		return nil
	}
	chatID, err := b.boundChatID()
	if err != nil {
		return err
	}
	text := renderCriticalDigest(tasks, b.now(), b.loc, b.labelFor(ctx))
	sendCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	_, err = b.api.SendMessageHTML(sendCtx, chatID, text, nil)
	return err
}
