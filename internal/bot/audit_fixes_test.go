package bot

import (
	"context"
	"strings"
	"testing"

	"github.com/ignat/telegram-schedule/internal/store"
)

func TestMenuNavigationCancelsActiveWizards(t *testing.T) {
	e := newEnv(t, 555)

	// Event wizard waiting for title text.
	e.say(t, btnAdd)
	e.say(t, btnAddEvent)
	e.say(t, "Встреча")
	msgID := e.lastSent(t).MessageID
	e.press(t, msgID, "wiz:field:title")
	if w := e.bot.getWizard(555); w == nil || w.Awaiting != "title" {
		t.Fatalf("event wizard not awaiting title: %+v", w)
	}
	e.say(t, btnToday)
	if e.bot.getWizard(555) != nil {
		t.Fatal("event wizard not cleared by menu navigation")
	}
	if got := e.lastText(t); !strings.HasPrefix(got, "📅 Сегодня") {
		t.Fatalf("today view not shown: %q", got)
	}

	// Task wizard.
	e.say(t, btnAdd)
	e.say(t, btnAddTask)
	e.say(t, "Позвонить")
	if e.bot.getTaskWizard(555) == nil {
		t.Fatal("task wizard not started")
	}
	e.say(t, btnTodo)
	if e.bot.getTaskWizard(555) != nil {
		t.Fatal("task wizard not cleared by menu navigation")
	}
	if got := e.lastText(t); !strings.HasPrefix(got, "✅ Todo:") {
		t.Fatalf("todo view not shown: %q", got)
	}

	// Reminder wizard.
	e.say(t, btnAdd)
	e.say(t, btnAddRemind)
	e.say(t, "позвонить")
	if e.bot.getReminderWizard(555) == nil {
		t.Fatal("reminder wizard not started")
	}
	e.say(t, btnUpcoming)
	if e.bot.getReminderWizard(555) != nil {
		t.Fatal("reminder wizard not cleared by menu navigation")
	}
	if got := e.lastSent(t); got.ParseMode != "HTML" || !strings.HasPrefix(got.Text, "🗓 <b>Ближайшие</b>") {
		t.Fatalf("upcoming view not shown: %+v", got)
	}
}

func TestEventWizardExplicitAllDayTextSwitchesFromTimed(t *testing.T) {
	e := newEnv(t, 555)
	e.say(t, btnAdd)
	e.say(t, btnAddEvent)
	e.say(t, "Событие")
	msgID := e.lastSent(t).MessageID

	e.press(t, msgID, "wiz:date:tomorrow")
	e.press(t, msgID, "wiz:time:1000")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "15 декабря 2026, 10:00") {
		t.Fatalf("timed preview = %q", got)
	}
	e.press(t, msgID, "wiz:field:date")
	e.press(t, msgID, "wiz:input:date")
	e.say(t, "20.12 весь день")
	preview := e.lastEdited(t).Text
	if !strings.Contains(preview, "20 декабря 2026 · весь день") || strings.Contains(preview, "10:00") {
		t.Fatalf("all-day text preview = %q", preview)
	}
	e.press(t, msgID, "wiz:save")
	events, err := e.st.ListEvents(mskAt(t, 2026, 12, 20, 0, 0), mskAt(t, 2026, 12, 21, 0, 0))
	if err != nil || len(events) != 1 || !events[0].AllDay || !events[0].StartAt.Equal(mskAt(t, 2026, 12, 20, 0, 0)) || events[0].EndAt != nil {
		t.Fatalf("saved all-day event = %+v, %v", events, err)
	}
}

func TestTodayShowsAttachedRemindersAndOngoingMultiDayEvent(t *testing.T) {
	e := newEnv(t, 555)
	now := e.now // 2026-12-14 10:00 MSK
	due := mskAt(t, 2026, 12, 14, 18, 0)
	remind := mskAt(t, 2026, 12, 14, 17, 0)
	if _, err := e.st.CreateTask(store.TaskInput{Title: "Позвонить врачу", DueAt: &due, RemindAt: &remind}, now); err != nil {
		t.Fatal(err)
	}
	start := mskAt(t, 2026, 12, 13, 0, 0)
	end := mskAt(t, 2026, 12, 15, 0, 0) // 13-14 Dec inclusive
	if _, err := e.st.CreateEvent(store.EventInput{Title: "Конференция", StartAt: start, EndAt: &end, AllDay: true}, now); err != nil {
		t.Fatal(err)
	}
	e.say(t, btnToday)
	today := e.lastText(t)
	for _, want := range []string{
		"🌞 13–14 декабря — Конференция",
		"🕒 14 декабря, 17:00 — Позвонить врачу (к задаче)",
	} {
		if !strings.Contains(today, want) {
			t.Fatalf("today view missing %q:\n%s", want, today)
		}
	}
	if !strings.Contains(e.lastMarkup(t), "card:r:") {
		t.Fatalf("today view has no attached reminder button: %s", e.lastMarkup(t))
	}
}

func TestTodayPaginationPreservesPageOrigin(t *testing.T) {
	e := newEnv(t, 555)
	due := mskAt(t, 2026, 12, 14, 18, 0)
	for i := 1; i <= 16; i++ {
		if _, err := e.st.CreateTask(store.TaskInput{Title: "Задача " + itoa(int64(i)), DueAt: &due}, e.now); err != nil {
			t.Fatal(err)
		}
	}
	e.say(t, btnToday)
	msg := e.lastSent(t)
	if !strings.Contains(msg.Text, "📅 Сегодня, 14.12.2026 (пн) · страница 1 из 2 (всего 16)") {
		t.Fatalf("today page1 header = %q", msg.Text)
	}
	cbs := callbacksOf(t, msg.Markup)
	assertHasCallback(t, cbs, "nav:today_p2")
	assertHasCallback(t, cbs, "card:t:1:today")
	if hasString(cbs, "card:t:16:today") {
		t.Fatalf("page1 has item 16: %v", cbs)
	}
	e.press(t, msg.MessageID, "nav:today_p2")
	page2 := e.lastEdited(t)
	if !strings.Contains(page2.Text, "страница 2 из 2 (всего 16)") || !strings.Contains(page2.Text, "16. 14.12.2026 18:00 — Задача 16") {
		t.Fatalf("today page2 = %q", page2.Text)
	}
	cbs = callbacksOf(t, page2.Markup)
	assertHasCallback(t, cbs, "nav:today")
	assertHasCallback(t, cbs, "card:t:16:today_p2")
	e.press(t, msg.MessageID, "card:t:16:today_p2")
	cardCbs := e.lastEditedCallbacks(t)
	assertHasCallback(t, cardCbs, "nav:today_p2")
}

func TestEventStartReminderNotificationWording(t *testing.T) {
	loc := testLoc(t)
	start := mskAt(t, 2026, 12, 15, 10, 0)
	end := mskAt(t, 2026, 12, 15, 11, 0)
	ev := &store.Event{Title: "Врач", StartAt: start, EndAt: &end, AllDay: false, Status: store.EventScheduled, Repeat: "daily"}
	rem := &store.Reminder{ID: 7, Text: "Врач", FireAt: start, Kind: store.KindEvent, EventID: ptrInt64(1), Status: store.ReminderPending}
	text, _ := RenderReminder(rem, nil, ev, loc)
	for _, want := range []string{
		"🔔 <b>Событие начинается: Врач</b>",
		"📅 Когда: 15 декабря 2026, 10:00–11:00",
		"🕒 Начало: 15 декабря 2026, 10:00",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("start reminder missing %q:\n%s", want, text)
		}
	}
	// Event card explains both notification moments.
	card := eventCardHTML(&store.Event{Title: "Врач", StartAt: start, EndAt: &end, RemindBeforeMinutes: ptrInt(15)}, "", loc)
	if !strings.Contains(card, "🔔 Напоминание: за 15 мин и в начале") {
		t.Fatalf("event card reminder label = %q", card)
	}
}

func ptrInt64(v int64) *int64 { return &v }

func TestCompletedTaskCardHidesReminderAndEditButtons(t *testing.T) {
	e := newEnv(t, 555)
	now := e.now
	due := mskAt(t, 2026, 12, 14, 18, 0)
	task, err := e.st.CreateTask(store.TaskInput{Title: "Позвонить", DueAt: &due}, now)
	if err != nil {
		t.Fatal(err)
	}
	e.say(t, btnTodo)
	msgID := e.lastSent(t).MessageID
	e.press(t, msgID, "card:t:"+itoa(task.ID)+":todo")
	e.press(t, msgID, "a:tdone:"+itoa(task.ID)+":todo")
	cbs := e.lastEditedCallbacks(t)
	if hasString(cbs, "ed:t:"+itoa(task.ID)+":remind:todo") || hasString(cbs, "ed:t:"+itoa(task.ID)+":due:todo") {
		t.Fatalf("completed task card still has edit/reminder buttons: %v", cbs)
	}
	if !hasString(cbs, "a:treopen:"+itoa(task.ID)+":todo") {
		t.Fatalf("completed task card missing reopen: %v", cbs)
	}
	// An old callback for a closed task is rejected by the store/bot cleanly.
	e.press(t, msgID, "ed:t:"+itoa(task.ID)+":remind:todo")
	if e.lastAnswer(t) != "Задача закрыта" {
		t.Fatalf("closed task edit answer = %q", e.lastAnswer(t))
	}
	if e.bot.getEditState(555) != nil {
		t.Fatal("edit state set for closed task")
	}
}

func TestCriticalDigestRenderingHTMLStyle(t *testing.T) {
	loc := testLoc(t)
	now := mskAt(t, 2026, 12, 14, 21, 0)
	overdueDue := mskAt(t, 2026, 12, 13, 18, 0)
	dateDue := mskAt(t, 2026, 12, 15, 0, 0)
	overdue := &store.Task{ID: 1, Title: "Сдать <отчёт> &", Notes: "проверить <b>", DueAt: &overdueDue, Priority: 2, Status: store.TaskOpen, Repeat: "daily", Owner: "agent:oc:ses_a", OwnerLabel: "Сессия"}
	noDue := &store.Task{ID: 2, Title: "Позвонить", Priority: 2, Status: store.TaskOpen}
	dateOnly := &store.Task{ID: 3, Title: "Купить билеты", DueAt: &dateDue, DueDateOnly: true, Priority: 2, Status: store.TaskOpen}
	text := renderCriticalDigest([]*store.Task{overdue, noDue, dateOnly}, now, loc, func(owner, snap string) string {
		if owner != "" {
			return snap
		}
		return ""
	})
	for _, want := range []string{
		"🔴 <b>Критические задачи</b> · 14 декабря 2026",
		"1. 🔴 <b>Сдать &lt;отчёт&gt; &amp;</b>",
		"📅 Срок: 13 декабря 2026, 18:00 · ⚠️ просрочено",
		"🔁 ежедневно",
		"📝 <i>проверить &lt;b&gt;</i>",
		"🤖 Создано агентом: «Сессия»",
		"2. 🔴 <b>Позвонить</b>",
		"📅 Срок: без срока",
		"3. 🔴 <b>Купить билеты</b>",
		"📅 Срок: 15 декабря 2026 (до конца дня)",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("digest missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "<отчёт>") {
		t.Fatalf("digest contains unescaped user text:\n%s", text)
	}
}

func TestCriticalTaskCardAndListsHideAutoDueReminder(t *testing.T) {
	e := newEnv(t, 555)
	now := e.now
	due := mskAt(t, 2026, 12, 14, 18, 0)
	task, err := e.st.CreateTask(store.TaskInput{Title: "Критичная задача", DueAt: &due, Priority: 2}, now)
	if err != nil {
		t.Fatal(err)
	}
	e.say(t, btnToday)
	today := e.lastText(t)
	if !strings.Contains(today, "14.12.2026 18:00 — Критичная задача") {
		t.Fatalf("today missing critical task:\n%s", today)
	}
	if strings.Contains(today, "⏰ Напоминания:") {
		t.Fatalf("today lists hidden auto due reminder separately:\n%s", today)
	}
	msgID := e.lastSent(t).MessageID
	e.press(t, msgID, "card:t:"+itoa(task.ID)+":today")
	if card := e.lastEdited(t).Text; !strings.Contains(card, "Напоминание: в срок 14.12.2026 18:00") {
		t.Fatalf("task card missing auto due reminder: %q", card)
	}
	// Sending the digest through the bot uses HTML and escapes content.
	if err := e.bot.SendCriticalDigest(context.Background(), []*store.Task{{ID: task.ID, Title: "Критичная <задача>", DueAt: &due, Priority: 2, Status: store.TaskOpen}}); err != nil {
		t.Fatal(err)
	}
	sent := e.lastSent(t)
	if sent.ParseMode != "HTML" || !strings.Contains(sent.Text, "🔴 <b>Критичная &lt;задача&gt;</b>") {
		t.Fatalf("sent digest = %+v", sent)
	}
}

func TestCriticalTaskDueNotificationWording(t *testing.T) {
	loc := testLoc(t)
	due := mskAt(t, 2026, 12, 14, 18, 0)
	task := &store.Task{ID: 5, Title: "Сдать отчёт", DueAt: &due, Priority: 2, Status: store.TaskOpen}
	rem := &store.Reminder{ID: 9, Text: "Сдать отчёт", FireAt: due, Kind: store.KindTask, TaskID: ptrInt64(5), TaskDue: true, Status: store.ReminderPending}
	text, _ := RenderReminder(rem, task, nil, loc)
	for _, want := range []string{"🔴 <b>Критическая задача — срок!</b>", "📝 <b>Сдать отчёт</b>", "🕒 Напоминание: 14 декабря 2026, 18:00"} {
		if !strings.Contains(text, want) {
			t.Fatalf("critical task reminder missing %q:\n%s", want, text)
		}
	}
}
