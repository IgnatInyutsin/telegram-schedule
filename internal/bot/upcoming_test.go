package bot

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/ignat/telegram-schedule/internal/store"
)

func TestUpcomingShowsAllRemindersAndPagination(t *testing.T) {
	e := newEnv(t, 555)
	now := e.now // 2026-12-14 10:00 MSK

	mustTask := func(in store.TaskInput) *store.Task {
		t.Helper()
		task, err := e.st.CreateTask(in, now)
		if err != nil {
			t.Fatal(err)
		}
		return task
	}
	mustEvent := func(in store.EventInput) *store.Event {
		t.Helper()
		ev, err := e.st.CreateEvent(in, now)
		if err != nil {
			t.Fatal(err)
		}
		return ev
	}
	// Overdue task and overdue pending reminder.
	oldDue := mskAt(t, 2026, 12, 13, 18, 0)
	oldTask := mustTask(store.TaskInput{Title: "Старое дело", DueAt: &oldDue})
	oldRem, err := e.st.CreateReminder("старое напоминание", mskAt(t, 2026, 12, 13, 20, 0), now)
	if err != nil {
		t.Fatal(err)
	}

	// Today: event + task + standalone / event / task reminders.
	todayStart := mskAt(t, 2026, 12, 14, 15, 0)
	todayEnd := mskAt(t, 2026, 12, 14, 16, 0)
	evToday := mustEvent(store.EventInput{
		Title: "Врач <важно>", Notes: "взять <b>полис</b> &", StartAt: todayStart, EndAt: &todayEnd, RemindBeforeMinutes: ptrInt(15),
	})
	todayDue := mskAt(t, 2026, 12, 14, 18, 0)
	todayRemind := mskAt(t, 2026, 12, 14, 17, 0)
	taskToday := mustTask(store.TaskInput{
		Title: "Позвонить врачу", DueAt: &todayDue, RemindAt: &todayRemind, Priority: 1, Notes: "взять полис",
	})
	remToday, err := e.st.CreateReminder("выключить духовку", mskAt(t, 2026, 12, 14, 12, 0), now)
	if err != nil {
		t.Fatal(err)
	}
	evRem, _ := e.st.PendingEventReminder(evToday.ID)
	taskRem, _ := e.st.PendingTaskReminder(taskToday.ID)
	_ = oldTask

	// Tomorrow: event + task + reminder.
	evTomorrow := mustEvent(store.EventInput{Title: "Созвон", StartAt: mskAt(t, 2026, 12, 15, 10, 0)})
	taskTomorrowDue := mskAt(t, 2026, 12, 15, 18, 0)
	taskTomorrow := mustTask(store.TaskInput{Title: "Сдать отчёт", DueAt: &taskTomorrowDue})
	remTomorrow, err := e.st.CreateReminder("проснуться", mskAt(t, 2026, 12, 15, 9, 0), now)
	if err != nil {
		t.Fatal(err)
	}

	// 17.12: event + task + reminder to push the list beyond one page.
	ev17 := mustEvent(store.EventInput{Title: "Планёрка", StartAt: mskAt(t, 2026, 12, 17, 11, 0)})
	task17Due := mskAt(t, 2026, 12, 17, 20, 0)
	task17 := mustTask(store.TaskInput{Title: "Позвонить маме", DueAt: &task17Due})
	rem17, err := e.st.CreateReminder("купить билеты", mskAt(t, 2026, 12, 17, 12, 0), now)
	if err != nil {
		t.Fatal(err)
	}

	e.say(t, btnUpcoming)
	msg := e.lastSent(t)
	if msg.ParseMode != "HTML" {
		t.Fatalf("upcoming parse mode = %q", msg.ParseMode)
	}
	// 13 items total (2 overdue + 5 today + 3 tomorrow + 3 on 17.12) -> 2 pages.
	if !strings.HasPrefix(msg.Text, "🗓 <b>Ближайшие</b> · 14–20 декабря 2026 · страница 1 из 2 (всего 13)") {
		t.Fatalf("upcoming header = %q", msg.Text)
	}
	text := msg.Text
	for _, want := range []string{
		"⚠️ <b>Просрочено</b>",
		"📝 <b>Просроченные задачи:</b>",
		"⚪ <b>Старое дело</b> · до 13 декабря 2026, 18:00 · ⚠️ просрочено",
		"⏰ <b>Напоминания:</b>",
		"🕒 20:00 · <b>старое напоминание</b>",
		"📅 <b>Сегодня, 14 декабря (пн)</b>",
		"🗓 <b>События:</b>",
		"🕒 15:00–16:00 · <b>Врач &lt;важно&gt;</b>",
		"⏱ 1 ч · 🔔 за 15 мин",
		"📝 <i>взять &lt;b&gt;полис&lt;/b&gt; &amp;</i>",
		"✅ <b>Задачи:</b>",
		"🟠 <b>Позвонить врачу</b> · до 14 декабря 2026, 18:00",
		"🔔 14 декабря, 17:00",
		"🕒 12:00 · <b>выключить духовку</b>",
		"🕒 14:45 · <b>Врач &lt;важно&gt;</b>",
		"📎 к событию «Врач &lt;важно&gt;»",
		"🕒 17:00 · <b>Позвонить врачу</b>",
		"📎 к задаче «Позвонить врачу»",
		"📅 <b>Завтра, 15 декабря (вт)</b>",
		"🕒 10:00 · <b>Созвон</b>",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("upcoming page 1 missing %q:\n%s", want, text)
		}
	}
	for _, unwanted := range []string{"Сдать отчёт", "проснуться", "Планёрка", "Позвонить маме", "купить билеты"} {
		if strings.Contains(text, unwanted) {
			t.Fatalf("upcoming page 1 unexpectedly contains %q:\n%s", unwanted, text)
		}
	}
	cbs := callbacksOf(t, msg.Markup)
	assertHasCallback(t, cbs, "nav:week_p2")
	assertHasCallback(t, cbs, fmt.Sprintf("card:r:%d:week", remToday.ID))
	assertHasCallback(t, cbs, fmt.Sprintf("card:e:%d:week", evToday.ID))
	assertHasCallback(t, cbs, fmt.Sprintf("card:t:%d:week", taskToday.ID))
	assertHasCallback(t, cbs, fmt.Sprintf("card:r:%d:week", evRem.ID))
	assertHasCallback(t, cbs, fmt.Sprintf("card:r:%d:week", taskRem.ID))
	assertHasCallback(t, cbs, fmt.Sprintf("card:r:%d:week", oldRem.ID))
	assertHasCallback(t, cbs, fmt.Sprintf("card:t:%d:week", oldTask.ID))

	// Reminder card opened from page 1 shows linked context and returns to the list.
	e.press(t, msg.MessageID, fmt.Sprintf("card:r:%d:week", taskRem.ID))
	rcard := e.lastEdited(t)
	if rcard.ParseMode != "HTML" {
		t.Fatalf("reminder card parse mode = %q", rcard.ParseMode)
	}
	for _, want := range []string{
		fmt.Sprintf("⏰ <b>Напоминание #%d</b>", taskRem.ID),
		"📝 <b>Позвонить врачу</b>",
		"📅 Когда: 14 декабря 2026, 17:00",
		"🔗 Тип: к задаче",
		"📎 Связано с: «Позвонить врачу»",
		"📌 Статус: ожидает",
	} {
		if !strings.Contains(rcard.Text, want) {
			t.Fatalf("reminder card missing %q:\n%s", want, rcard.Text)
		}
	}
	assertHasCallback(t, callbacksOf(t, rcard.Markup), "nav:week")
	assertHasCallback(t, callbacksOf(t, rcard.Markup), fmt.Sprintf("card:t:%d:week", taskToday.ID))
	e.press(t, msg.MessageID, "nav:week")
	if e.lastEdited(t).ParseMode != "HTML" || !strings.Contains(e.lastEdited(t).Text, "страница 1 из 2 (всего 13)") {
		t.Fatalf("back to upcoming page 1 = %+v", e.lastEdited(t))
	}

	// Page 2 and page preservation through cards and actions.
	e.press(t, msg.MessageID, "nav:week_p2")
	p2 := e.lastEdited(t)
	if p2.ParseMode != "HTML" || !strings.HasPrefix(p2.Text, "🗓 <b>Ближайшие</b> · 14–20 декабря 2026 · страница 2 из 2 (всего 13)") {
		t.Fatalf("upcoming page 2 = %+v", p2)
	}
	for _, want := range []string{
		"⚪ <b>Сдать отчёт</b> · до 15 декабря 2026, 18:00",
		"🕒 09:00 · <b>проснуться</b>",
		"📅 <b>17 декабря (чт)</b>",
		"🕒 11:00 · <b>Планёрка</b>",
		"⚪ <b>Позвонить маме</b> · до 17 декабря 2026, 20:00",
		"🕒 12:00 · <b>купить билеты</b>",
	} {
		if !strings.Contains(p2.Text, want) {
			t.Fatalf("upcoming page 2 missing %q:\n%s", want, p2.Text)
		}
	}
	cbs = callbacksOf(t, p2.Markup)
	assertHasCallback(t, cbs, "nav:week")
	assertHasCallback(t, cbs, fmt.Sprintf("card:t:%d:week_p2", taskTomorrow.ID))
	assertHasCallback(t, cbs, fmt.Sprintf("card:e:%d:week_p2", ev17.ID))
	assertHasCallback(t, cbs, fmt.Sprintf("card:r:%d:week_p2", rem17.ID))

	// Complete task from card opened on page 2; back returns to page 2 with updated count.
	e.press(t, msg.MessageID, fmt.Sprintf("card:t:%d:week_p2", taskTomorrow.ID))
	tcard := e.lastEdited(t)
	if tcard.ParseMode != "" || !strings.Contains(tcard.Text, "📝 Задача #") || !strings.Contains(tcard.Text, "Сдать отчёт") {
		t.Fatalf("task card from upcoming = %+v", tcard)
	}
	assertHasCallback(t, callbacksOf(t, tcard.Markup), "nav:week_p2")
	e.press(t, msg.MessageID, fmt.Sprintf("a:tdone:%d:week_p2", taskTomorrow.ID))
	if !strings.Contains(e.lastEdited(t).Text, "Статус: выполнена") {
		t.Fatalf("task done card = %q", e.lastEdited(t).Text)
	}
	e.press(t, msg.MessageID, "nav:week_p2")
	if !strings.HasPrefix(e.lastEdited(t).Text, "🗓 <b>Ближайшие</b> · 14–20 декабря 2026 · страница 2 из 2 (всего 12)") || strings.Contains(e.lastEdited(t).Text, "Сдать отчёт") {
		t.Fatalf("upcoming page 2 after done = %q", e.lastEdited(t).Text)
	}
	// Event card from page 2 preserves the page too.
	e.press(t, msg.MessageID, fmt.Sprintf("card:e:%d:week_p2", ev17.ID))
	ecard := e.lastEdited(t)
	if ecard.ParseMode != "HTML" || !strings.Contains(ecard.Text, "🗓 <b>Планёрка</b>") {
		t.Fatalf("event card from page 2 = %+v", ecard)
	}
	assertHasCallback(t, callbacksOf(t, ecard.Markup), "nav:week_p2")
	// Out-of-range page clamps, invalid page falls back to page 1.
	e.press(t, msg.MessageID, "nav:week_p99")
	if !strings.HasPrefix(e.lastEdited(t).Text, "🗓 <b>Ближайшие</b> · 14–20 декабря 2026 · страница 2 из 2 (всего 12)") {
		t.Fatalf("clamped week page = %q", e.lastEdited(t).Text)
	}
	e.press(t, msg.MessageID, "nav:week_pX")
	if !strings.HasPrefix(e.lastEdited(t).Text, "🗓 <b>Ближайшие</b> · 14–20 декабря 2026 · страница 1 из 2 (всего 12)") {
		t.Fatalf("invalid week page = %q", e.lastEdited(t).Text)
	}
	// Unused variables from setup kept via checks above.
	_ = evTomorrow
	_ = remTomorrow
	_ = task17
	_ = evRem
	_ = oldTask
}

func TestReminderNotificationsHTMLStyleAndEscaping(t *testing.T) {
	e := newEnv(t, 555)
	ctx := context.Background()

	due := mskAt(t, 2026, 12, 15, 18, 0)
	task, err := e.st.CreateTask(store.TaskInput{
		Title: "Задача <b> &", Notes: "заметка <i> &", DueAt: &due, RemindAt: &due,
		Owner: "agent:oc:ses_a", OwnerLabel: "Агент <A>",
	}, e.now)
	if err != nil {
		t.Fatal(err)
	}
	taskRem, _ := e.st.PendingTaskReminder(task.ID)
	if err := e.bot.SendReminder(ctx, taskRem, task, nil); err != nil {
		t.Fatal(err)
	}
	sent := e.lastSent(t)
	if sent.ParseMode != "HTML" {
		t.Fatalf("task reminder parse mode = %q", sent.ParseMode)
	}
	for _, want := range []string{
		"⏰ <b>Напоминание</b>",
		"📝 <b>Задача &lt;b&gt; &amp;</b>",
		"📅 Срок: 15.12.2026 18:00",
		"🕒 Напоминание: 15 декабря 2026, 18:00",
		"📝 заметка &lt;i&gt; &amp;",
		"🤖 Создано агентом: «Агент &lt;A&gt;»",
	} {
		if !strings.Contains(sent.Text, want) {
			t.Fatalf("task reminder missing %q:\n%s", want, sent.Text)
		}
	}

	start := mskAt(t, 2026, 12, 15, 10, 0)
	end := mskAt(t, 2026, 12, 15, 11, 0)
	ev, err := e.st.CreateEvent(store.EventInput{
		Title: "Врач <важно> &", Notes: "взять <b>полис</b> &", StartAt: start, EndAt: &end, RemindBeforeMinutes: ptrInt(15),
	}, e.now)
	if err != nil {
		t.Fatal(err)
	}
	evRem, _ := e.st.PendingEventReminder(ev.ID)
	if err := e.bot.SendReminder(ctx, evRem, nil, ev); err != nil {
		t.Fatal(err)
	}
	sent = e.lastSent(t)
	if sent.ParseMode != "HTML" {
		t.Fatalf("event reminder parse mode = %q", sent.ParseMode)
	}
	for _, want := range []string{
		"🔔 <b>Событие: Врач &lt;важно&gt; &amp;</b>",
		"📅 Когда: 15 декабря 2026, 10:00–11:00",
		"📝 взять &lt;b&gt;полис&lt;/b&gt; &amp;",
		"🕒 Напоминание: 15 декабря 2026, 09:45",
	} {
		if !strings.Contains(sent.Text, want) {
			t.Fatalf("event reminder missing %q:\n%s", want, sent.Text)
		}
	}

	rem, err := e.st.CreateReminder("<b>опасно</b> &", mskAt(t, 2026, 12, 14, 12, 0), e.now)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.bot.SendReminder(ctx, rem, nil, nil); err != nil {
		t.Fatal(err)
	}
	sent = e.lastSent(t)
	if sent.ParseMode != "HTML" || sent.Text != "⏰ <b>Напоминание</b>\n📝 <b>&lt;b&gt;опасно&lt;/b&gt; &amp;</b>" {
		t.Fatalf("standalone reminder = %+v", sent)
	}
}
