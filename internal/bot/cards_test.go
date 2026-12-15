package bot

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/ignat/telegram-schedule/internal/opencode/opencodetest"
	"github.com/ignat/telegram-schedule/internal/store"
	"github.com/ignat/telegram-schedule/internal/telegramtest"
)

func (e *testEnv) press(t *testing.T, messageID int64, data string) {
	t.Helper()
	e.fake.QueueCallback(e.nextID, 555, messageID, data)
	e.nextID++
	if _, err := e.bot.PollOnce(context.Background()); err != nil {
		t.Fatalf("press %q: %v", data, err)
	}
}

func (e *testEnv) lastEdited(t *testing.T) telegramtest.EditTextCall {
	t.Helper()
	edits := e.fake.EditedTexts()
	if len(edits) == 0 {
		t.Fatal("no edited messages")
	}
	return edits[len(edits)-1]
}

func (e *testEnv) lastAnswer(t *testing.T) string {
	t.Helper()
	ans := e.fake.CallbackAnswers()
	if len(ans) == 0 {
		t.Fatal("no callback answers")
	}
	return ans[len(ans)-1]
}

func (e *testEnv) lastSentCallbacks(t *testing.T) []string {
	t.Helper()
	cbs := callbacksOf(t, e.lastSent(t).Markup)
	assertCallbackLengths(t, cbs)
	return cbs
}

func (e *testEnv) lastEditedCallbacks(t *testing.T) []string {
	t.Helper()
	cbs := callbacksOf(t, e.lastEdited(t).Markup)
	assertCallbackLengths(t, cbs)
	return cbs
}

func assertCallbackLengths(t *testing.T, cbs []string) {
	t.Helper()
	for _, cb := range cbs {
		if len(cb) > 64 {
			t.Fatalf("callback data too long (%d): %q", len(cb), cb)
		}
	}
}

func assertHasCallback(t *testing.T, cbs []string, want string) {
	t.Helper()
	if !hasString(cbs, want) {
		t.Fatalf("callbacks %v missing %q", cbs, want)
	}
}

func lineContaining(text, needle string) string {
	for _, line := range strings.Split(text, "\n") {
		if strings.Contains(line, needle) {
			return line
		}
	}
	return ""
}

func TestTaskListQuickDoneAndCardNavigation(t *testing.T) {
	e := newEnv(t, 555)
	now := e.now
	due := mskAt(t, 2026, 12, 14, 18, 0)
	task1 := e.addTask(t, store.TaskInput{Title: "Позвонить", DueAt: &due})
	task2 := e.addTask(t, store.TaskInput{Title: "Купить хлеб"})

	e.say(t, btnTodo)
	todo := e.lastText(t)
	if !strings.Contains(todo, "1. ⚪ Позвонить — до 14.12.2026 18:00") || !strings.Contains(todo, "2. ⚪ Купить хлеб") {
		t.Fatalf("todo list = %q", todo)
	}
	cbs := e.lastSentCallbacks(t)
	for _, want := range []string{
		fmt.Sprintf("card:t:%d:todo", task1.ID),
		fmt.Sprintf("card:t:%d:todo", task2.ID),
	} {
		assertHasCallback(t, cbs, want)
	}
	for _, cb := range cbs {
		if strings.HasPrefix(cb, "qdone:") {
			t.Fatalf("todo list must not have quick-done buttons: %v", cbs)
		}
	}

	// Open the task card directly from the task button.
	e.press(t, 77, fmt.Sprintf("card:t:%d:todo", task2.ID))
	edited := e.lastEdited(t)
	card := edited
	for _, want := range []string{
		fmt.Sprintf("📝 Задача #%d", task2.ID), "Купить хлеб", "Заметка: —", "Срок: не задан",
		"Напоминание: нет", "Приоритет: обычный", "Повтор: нет", "Статус: открыта",
	} {
		if !strings.Contains(card.Text, want) {
			t.Fatalf("task card missing %q:\n%s", want, card.Text)
		}
	}
	if strings.Contains(card.Text, "Создано агентом") {
		t.Fatalf("user task must not have creator line:\n%s", card.Text)
	}
	cbs = e.lastEditedCallbacks(t)
	for _, want := range []string{
		fmt.Sprintf("a:tdone:%d:todo", task2.ID),
		fmt.Sprintf("ed:t:%d:title:todo", task2.ID),
		fmt.Sprintf("ed:t:%d:notes:todo", task2.ID),
		fmt.Sprintf("ed:t:%d:due:todo", task2.ID),
		fmt.Sprintf("ed:t:%d:remind:todo", task2.ID),
		fmt.Sprintf("ed:t:%d:repeat:todo", task2.ID),
		fmt.Sprintf("a:tprio:%d:todo", task2.ID),
		fmt.Sprintf("del:t:%d:todo", task2.ID),
		"nav:todo",
	} {
		assertHasCallback(t, cbs, want)
	}

	// Complete and reopen from the card.
	e.press(t, 77, fmt.Sprintf("a:tdone:%d:todo", task2.ID))
	edited = e.lastEdited(t)
	if !strings.Contains(edited.Text, "Статус: выполнена") || e.lastAnswer(t) != "Готово ✅" {
		t.Fatalf("done card = %+v, answer %q", edited, e.lastAnswer(t))
	}
	cbs = e.lastEditedCallbacks(t)
	assertHasCallback(t, cbs, fmt.Sprintf("a:treopen:%d:todo", task2.ID))
	if hasString(cbs, fmt.Sprintf("a:tdone:%d:todo", task2.ID)) {
		t.Fatalf("done card still offers done: %v", cbs)
	}
	e.press(t, 77, fmt.Sprintf("a:treopen:%d:todo", task2.ID))
	edited = e.lastEdited(t)
	if !strings.Contains(edited.Text, "Статус: открыта") || e.lastAnswer(t) != "Возвращено в работу" {
		t.Fatalf("reopen card = %+v, answer %q", edited, e.lastAnswer(t))
	}
	assertHasCallback(t, e.lastEditedCallbacks(t), fmt.Sprintf("a:tdone:%d:todo", task2.ID))

	// Priority cycles 0 -> 1 -> 2 -> 0.
	for i, want := range []struct {
		prio int
		text string
	}{{1, "Приоритет: важный"}, {2, "Приоритет: критический"}, {0, "Приоритет: обычный"}} {
		e.press(t, 77, fmt.Sprintf("a:tprio:%d:todo", task2.ID))
		got, _ := e.st.GetTask(task2.ID)
		if got.Priority != want.prio {
			t.Fatalf("priority step %d = %d, want %d", i, got.Priority, want.prio)
		}
		if !strings.Contains(e.lastEdited(t).Text, want.text) {
			t.Fatalf("priority card step %d = %q", i, e.lastEdited(t).Text)
		}
		if e.lastAnswer(t) != "Приоритет: "+priorityLabel(want.prio) {
			t.Fatalf("priority answer = %q", e.lastAnswer(t))
		}
	}

	// Navigation between views.
	e.press(t, 77, "nav:todo")
	if !strings.HasPrefix(e.lastEdited(t).Text, "✅ Todo:") {
		t.Fatalf("nav todo = %q", e.lastEdited(t).Text)
	}
	assertHasCallback(t, e.lastEditedCallbacks(t), fmt.Sprintf("card:t:%d:todo", task2.ID))
	e.press(t, 77, "nav:today")
	if !strings.HasPrefix(e.lastEdited(t).Text, "📅 Сегодня") || !strings.Contains(e.lastEdited(t).Text, "1. 14.12.2026 18:00 — Позвонить") {
		t.Fatalf("nav today = %q", e.lastEdited(t).Text)
	}
	assertHasCallback(t, e.lastEditedCallbacks(t), fmt.Sprintf("qdone:%d:today", task1.ID))
	e.press(t, 77, "nav:week")
	if !strings.HasPrefix(e.lastEdited(t).Text, "🗓 <b>Ближайшие</b>") || !strings.Contains(e.lastEdited(t).Text, "⚪ <b>Позвонить</b> · до 14 декабря 2026, 18:00") || e.lastEdited(t).ParseMode != "HTML" {
		t.Fatalf("nav week = %q", e.lastEdited(t).Text)
	}

	// Missing entities and malformed callbacks are handled gracefully.
	e.press(t, 77, "card:t:999:todo")
	if e.lastAnswer(t) != "Задача не найдена" || !strings.HasPrefix(e.lastEdited(t).Text, "✅ Todo:") {
		t.Fatalf("missing card: answer=%q edit=%q", e.lastAnswer(t), e.lastEdited(t).Text)
	}
	e.press(t, 77, "qdone:999:todo")
	if e.lastAnswer(t) != "Задача не найдена" {
		t.Fatalf("missing qdone answer = %q", e.lastAnswer(t))
	}
	e.press(t, 77, "qdone:x:todo")
	if e.lastAnswer(t) != "Некорректная задача" {
		t.Fatalf("bad id answer = %q", e.lastAnswer(t))
	}
	e.press(t, 77, "a:unknown:1:todo")
	if e.lastAnswer(t) != "Неизвестное действие" {
		t.Fatalf("unknown action answer = %q", e.lastAnswer(t))
	}
	_ = now
}

func TestEventCardActionsAndCancelConfirm(t *testing.T) {
	e := newEnv(t, 555)
	start := mskAt(t, 2026, 12, 15, 10, 0)
	end := mskAt(t, 2026, 12, 15, 11, 0)
	ev, err := e.st.CreateEvent(store.EventInput{
		Title: "Врач", StartAt: start, EndAt: &end, RemindBeforeMinutes: ptrInt(15), Repeat: "daily",
	}, e.now)
	if err != nil {
		t.Fatal(err)
	}

	e.say(t, btnUpcoming)
	assertHasCallback(t, e.lastSentCallbacks(t), fmt.Sprintf("card:e:%d:week", ev.ID))

	e.press(t, 80, fmt.Sprintf("card:e:%d:week", ev.ID))
	card := e.lastEdited(t)
	for _, want := range []string{
		"🗓 <b>Врач</b>", "📅 Когда: 15 декабря 2026, 10:00–11:00", "⏱ Длительность: 1 ч",
		"📝 Заметка: —", "🔔 Напоминание: за 15 мин", "🔁 Повтор: ежедневно", "📌 Статус: запланировано",
	} {
		if !strings.Contains(card.Text, want) {
			t.Fatalf("event card missing %q:\n%s", want, card.Text)
		}
	}
	cbs := e.lastEditedCallbacks(t)
	for _, want := range []string{
		fmt.Sprintf("ed:e:%d:title:week", ev.ID),
		fmt.Sprintf("ed:e:%d:notes:week", ev.ID),
		fmt.Sprintf("ed:e:%d:start:week", ev.ID),
		fmt.Sprintf("ed:e:%d:end:week", ev.ID),
		fmt.Sprintf("ed:e:%d:remind:week", ev.ID),
		fmt.Sprintf("ed:e:%d:repeat:week", ev.ID),
		fmt.Sprintf("del:e:%d:week", ev.ID),
		"nav:week",
	} {
		assertHasCallback(t, cbs, want)
	}

	// Delete confirmation can be cancelled.
	e.press(t, 80, fmt.Sprintf("del:e:%d:week", ev.ID))
	confirm := e.lastEdited(t)
	if !strings.Contains(confirm.Text, "Отменить событие «Врач»?") {
		t.Fatalf("confirm text = %q", confirm.Text)
	}
	cbs = e.lastEditedCallbacks(t)
	assertHasCallback(t, cbs, fmt.Sprintf("delok:e:%d:week", ev.ID))
	assertHasCallback(t, cbs, fmt.Sprintf("card:e:%d:week", ev.ID))
	e.press(t, 80, fmt.Sprintf("card:e:%d:week", ev.ID))
	if !strings.Contains(e.lastEdited(t).Text, "🗓 <b>Врач</b>") {
		t.Fatalf("back to card failed: %q", e.lastEdited(t).Text)
	}

	// Confirm cancel: event and its reminder are cancelled, list refreshed.
	e.press(t, 80, fmt.Sprintf("del:e:%d:week", ev.ID))
	e.press(t, 80, fmt.Sprintf("delok:e:%d:week", ev.ID))
	if e.lastAnswer(t) != "Событие отменено" {
		t.Fatalf("answer = %q", e.lastAnswer(t))
	}
	if !strings.HasPrefix(e.lastEdited(t).Text, "🗓 <b>Ближайшие</b>") || strings.Contains(e.lastEdited(t).Text, "Врач") || e.lastEdited(t).ParseMode != "HTML" {
		t.Fatalf("list after cancel = %q", e.lastEdited(t).Text)
	}
	got, _ := e.st.GetEvent(ev.ID)
	if got.Status != store.EventCancelled {
		t.Fatalf("event status = %s", got.Status)
	}
	rem, _ := e.st.PendingEventReminder(ev.ID)
	if rem != nil {
		t.Fatalf("reminder still pending: %+v", rem)
	}

	// Cancelled event card is read-only.
	e.press(t, 80, fmt.Sprintf("card:e:%d:week", ev.ID))
	card = e.lastEdited(t)
	if !strings.Contains(card.Text, "📌 Статус: отменено") {
		t.Fatalf("cancelled card = %q", card.Text)
	}
	cbs = e.lastEditedCallbacks(t)
	if len(cbs) != 1 || cbs[0] != "nav:week" {
		t.Fatalf("cancelled card callbacks = %v", cbs)
	}
	e.press(t, 80, fmt.Sprintf("ed:e:%d:title:week", ev.ID))
	if e.lastAnswer(t) != "Событие отменено" {
		t.Fatalf("edit cancelled answer = %q", e.lastAnswer(t))
	}
	if e.bot.getEditState(555) != nil {
		t.Fatal("edit state must not be set for cancelled event")
	}

	// Missing event.
	e.press(t, 80, "delok:e:999:week")
	if e.lastAnswer(t) != "Событие не найдено" {
		t.Fatalf("missing event answer = %q", e.lastAnswer(t))
	}
}

func TestReminderCardSnoozeEditDelete(t *testing.T) {
	e := newEnv(t, 555)
	fire := mskAt(t, 2026, 12, 14, 12, 0)
	rem, err := e.st.CreateReminder("позвонить", fire, e.now)
	if err != nil {
		t.Fatal(err)
	}
	e.say(t, btnToday)
	assertHasCallback(t, e.lastSentCallbacks(t), fmt.Sprintf("card:r:%d:today", rem.ID))

	e.press(t, 81, fmt.Sprintf("card:r:%d:today", rem.ID))
	card := e.lastEdited(t)
	for _, want := range []string{
		fmt.Sprintf("⏰ <b>Напоминание #%d</b>", rem.ID), "📝 <b>позвонить</b>", "📅 Когда: 14 декабря 2026, 12:00", "🔗 Тип: самостоятельное", "📌 Статус: ожидает",
	} {
		if !strings.Contains(card.Text, want) {
			t.Fatalf("reminder card missing %q:\n%s", want, card.Text)
		}
	}
	cbs := e.lastEditedCallbacks(t)
	for _, want := range []string{
		fmt.Sprintf("ed:r:%d:text:today", rem.ID),
		fmt.Sprintf("ed:r:%d:time:today", rem.ID),
		fmt.Sprintf("a:rsnooze:%d:10:today", rem.ID),
		fmt.Sprintf("a:rsnooze:%d:60:today", rem.ID),
		fmt.Sprintf("a:rsnooze:%d:tomorrow:today", rem.ID),
		fmt.Sprintf("del:r:%d:today", rem.ID),
		"nav:today",
	} {
		assertHasCallback(t, cbs, want)
	}

	// Snooze from the card keeps the card open with the new time.
	e.press(t, 81, fmt.Sprintf("a:rsnooze:%d:10:today", rem.ID))
	got, _ := e.st.GetReminder(rem.ID)
	if got.Status != store.ReminderPending || !got.FireAt.Equal(mskAt(t, 2026, 12, 14, 10, 10)) {
		t.Fatalf("snoozed reminder = %+v", got)
	}
	if !strings.Contains(e.lastEdited(t).Text, "📅 Когда: 14 декабря 2026, 10:10") || e.lastEdited(t).ParseMode != "HTML" {
		t.Fatalf("snoozed card = %q", e.lastEdited(t).Text)
	}
	if !strings.Contains(e.lastAnswer(t), "Напомню позже") {
		t.Fatalf("snooze answer = %q", e.lastAnswer(t))
	}

	// Delete confirmation and cancel.
	e.press(t, 81, fmt.Sprintf("del:r:%d:today", rem.ID))
	confirm := e.lastEdited(t)
	if !strings.Contains(confirm.Text, "Удалить напоминание «позвонить»?") {
		t.Fatalf("confirm = %q", confirm.Text)
	}
	cbs = e.lastEditedCallbacks(t)
	assertHasCallback(t, cbs, fmt.Sprintf("delok:r:%d:today", rem.ID))
	assertHasCallback(t, cbs, fmt.Sprintf("card:r:%d:today", rem.ID))
	e.press(t, 81, fmt.Sprintf("delok:r:%d:today", rem.ID))
	if e.lastAnswer(t) != "Напоминание удалено" {
		t.Fatalf("answer = %q", e.lastAnswer(t))
	}
	got, _ = e.st.GetReminder(rem.ID)
	if got.Status != store.ReminderCancelled {
		t.Fatalf("reminder status = %s", got.Status)
	}
	if !strings.Contains(e.lastEdited(t).Text, "На сегодня ничего нет.") {
		t.Fatalf("today after delete = %q", e.lastEdited(t).Text)
	}

	// Attached reminder card: links to the task, only snooze/delete actions.
	due := mskAt(t, 2026, 12, 14, 18, 0)
	remindAt := mskAt(t, 2026, 12, 14, 17, 0)
	task, err := e.st.CreateTask(store.TaskInput{Title: "Позвонить врачу", DueAt: &due, RemindAt: &remindAt}, e.now)
	if err != nil {
		t.Fatal(err)
	}
	taskRem, err := e.st.PendingTaskReminder(task.ID)
	if err != nil || taskRem == nil {
		t.Fatalf("pending reminder = %+v, %v", taskRem, err)
	}
	e.press(t, 82, fmt.Sprintf("card:r:%d:today", taskRem.ID))
	card = e.lastEdited(t)
	if !strings.Contains(card.Text, "🔗 Тип: к задаче") || !strings.Contains(card.Text, "📌 Статус: ожидает") || !strings.Contains(card.Text, "📎 Связано с: «Позвонить врачу»") {
		t.Fatalf("attached reminder card = %q", card.Text)
	}
	cbs = e.lastEditedCallbacks(t)
	assertHasCallback(t, cbs, fmt.Sprintf("card:t:%d:today", task.ID))
	assertHasCallback(t, cbs, fmt.Sprintf("a:rsnooze:%d:10:today", taskRem.ID))
	assertHasCallback(t, cbs, fmt.Sprintf("del:r:%d:today", taskRem.ID))
	if hasString(cbs, fmt.Sprintf("ed:r:%d:text:today", taskRem.ID)) || hasString(cbs, fmt.Sprintf("ed:r:%d:time:today", taskRem.ID)) {
		t.Fatalf("attached reminder must not have text/time edit buttons: %v", cbs)
	}
	// Link opens the task card.
	e.press(t, 82, fmt.Sprintf("card:t:%d:today", task.ID))
	if !strings.Contains(e.lastEdited(t).Text, "📝 Задача #") || !strings.Contains(e.lastEdited(t).Text, "Позвонить врачу") {
		t.Fatalf("task card from reminder = %q", e.lastEdited(t).Text)
	}
	// Deleting attached reminder clears task.remind_at.
	e.press(t, 82, fmt.Sprintf("del:r:%d:today", taskRem.ID))
	e.press(t, 82, fmt.Sprintf("delok:r:%d:today", taskRem.ID))
	gotTask, _ := e.st.GetTask(task.ID)
	if gotTask.RemindAt != nil {
		t.Fatalf("task remind_at not cleared: %v", *gotTask.RemindAt)
	}
	if e.lastAnswer(t) != "Напоминание удалено" {
		t.Fatalf("attached delete answer = %q", e.lastAnswer(t))
	}

	// Missing reminder card.
	e.press(t, 82, "card:r:999:today")
	if e.lastAnswer(t) != "Напоминание не найдено" {
		t.Fatalf("missing reminder answer = %q", e.lastAnswer(t))
	}
}

func TestOwnerLabelsInListsCardsAndReminders(t *testing.T) {
	e := newEnv(t, 555)
	resolver := opencodetest.NewFakeResolver()
	resolver.Set("ses_a", "Агент А — напоминания")
	e.bot.opts.Resolver = resolver

	due := mskAt(t, 2026, 12, 14, 18, 0)
	remind := mskAt(t, 2026, 12, 14, 17, 0)
	agentTask, err := e.st.CreateTask(store.TaskInput{
		Title: "Агентская задача", DueAt: &due, RemindAt: &remind,
		Owner: "agent:oc:ses_a", OwnerLabel: "Старое имя",
	}, e.now)
	if err != nil {
		t.Fatal(err)
	}
	e.addTask(t, store.TaskInput{Title: "Пользовательская задача", DueAt: &due})

	evStart := mskAt(t, 2026, 12, 15, 10, 0)
	agentEvent, err := e.st.CreateEvent(store.EventInput{
		Title: "Агентское событие", StartAt: evStart, RemindBeforeMinutes: ptrInt(5),
		Owner: "agent:oc:ses_a", OwnerLabel: "Старое имя",
	}, e.now)
	if err != nil {
		t.Fatal(err)
	}
	agentRem, err := e.st.CreateReminderOwned("Агентское напоминание", mskAt(t, 2026, 12, 14, 15, 0), "agent:oc:ses_a", "Старое имя", e.now)
	if err != nil {
		t.Fatal(err)
	}
	unknownAgentTask, err := e.st.CreateTask(store.TaskInput{Title: "Задача без названия сессии", DueAt: &due, Owner: "agent:oc:ses_unknown"}, e.now)
	if err != nil {
		t.Fatal(err)
	}

	// Today list shows the refreshed session title for agent cards and no marker for user cards.
	e.say(t, btnToday)
	today := e.lastText(t)
	agentLine := lineContaining(today, "Агентская задача")
	if !strings.Contains(agentLine, "🤖 «Агент А — напоминания»") {
		t.Fatalf("agent task line = %q\nfull:\n%s", agentLine, today)
	}
	userLine := lineContaining(today, "Пользовательская задача")
	if userLine == "" || strings.Contains(userLine, "🤖") {
		t.Fatalf("user task line = %q", userLine)
	}
	remLine := lineContaining(today, "Агентское напоминание")
	if !strings.Contains(remLine, "🤖 «Агент А — напоминания»") {
		t.Fatalf("agent reminder line = %q", remLine)
	}
	unknownLine := lineContaining(today, "Задача без названия сессии")
	if !strings.Contains(unknownLine, "🤖 «Агент OpenCode»") {
		t.Fatalf("unknown session fallback line = %q", unknownLine)
	}

	// Upcoming list shows the agent event marker.
	e.say(t, btnUpcoming)
	weekText := e.lastText(t)
	eventLineText := lineContaining(weekText, "Агентское событие")
	if !strings.Contains(eventLineText, "<b>Агентское событие</b>") || !strings.Contains(weekText, "🤖 Создано агентом: «Агент А — напоминания»") || e.lastSent(t).ParseMode != "HTML" {
		t.Fatalf("agent event line = %q (week=%q)", eventLineText, weekText)
	}

	// Card refreshes the title from the resolver rather than using the stale snapshot.
	e.press(t, 90, fmt.Sprintf("card:t:%d:today", agentTask.ID))
	card := e.lastEdited(t)
	if !strings.Contains(card.Text, "🤖 Создано агентом: «Агент А — напоминания»") || strings.Contains(card.Text, "Старое имя") {
		t.Fatalf("agent task card = %q", card.Text)
	}
	// A changed session title is picked up on the next render.
	resolver.Set("ses_a", "Новое имя агента")
	e.press(t, 90, fmt.Sprintf("card:t:%d:today", agentTask.ID))
	if !strings.Contains(e.lastEdited(t).Text, "Новое имя агента") || strings.Contains(e.lastEdited(t).Text, "Агент А — напоминания") {
		t.Fatalf("renamed session card = %q", e.lastEdited(t).Text)
	}
	// If the resolver fails, the stored snapshot is used.
	resolver.SetError(errors.New("opencode down"))
	e.press(t, 90, fmt.Sprintf("card:t:%d:today", agentTask.ID))
	if !strings.Contains(e.lastEdited(t).Text, "🤖 Создано агентом: «Старое имя»") {
		t.Fatalf("snapshot fallback card = %q", e.lastEdited(t).Text)
	}
	resolver.SetError(nil)
	resolver.Set("ses_a", "Агент А — напоминания")

	// Event card shows the creator line.
	e.press(t, 90, fmt.Sprintf("card:e:%d:today", agentEvent.ID))
	if !strings.Contains(e.lastEdited(t).Text, "🤖 Создано агентом: «Агент А — напоминания»") {
		t.Fatalf("agent event card = %q", e.lastEdited(t).Text)
	}

	// Reminder delivery includes the creator line for agent cards.
	rem, _ := e.st.GetTask(agentTask.ID)
	taskRem, _ := e.st.PendingTaskReminder(agentTask.ID)
	if err := e.bot.SendReminder(context.Background(), taskRem, rem, nil); err != nil {
		t.Fatal(err)
	}
	if got := e.lastText(t); !strings.Contains(got, "🤖 Создано агентом: «Агент А — напоминания»") {
		t.Fatalf("agent task reminder text = %q", got)
	}
	if err := e.bot.SendReminder(context.Background(), agentRem, nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := e.lastText(t); !strings.Contains(got, "🤖 Создано агентом: «Агент А — напоминания»") {
		t.Fatalf("agent standalone reminder text = %q", got)
	}
	// User-created reminder has no creator line.
	userTask, _ := e.st.CreateTask(store.TaskInput{Title: "Юзер", DueAt: &due, RemindAt: &remind}, e.now)
	userTaskRem, _ := e.st.PendingTaskReminder(userTask.ID)
	if err := e.bot.SendReminder(context.Background(), userTaskRem, userTask, nil); err != nil {
		t.Fatal(err)
	}
	if got := e.lastText(t); strings.Contains(got, "Создано агентом") {
		t.Fatalf("user reminder has creator line = %q", got)
	}

	// Very long session titles are truncated in lists and cards.
	longTitle := strings.Repeat("Очень длинное название сессии ", 4)
	resolver.Set("ses_a", longTitle)
	e.say(t, btnUpcoming)
	longWeek := e.lastText(t)
	if !strings.Contains(longWeek, "Агентское событие") || !strings.Contains(longWeek, "…»") || strings.Contains(longWeek, longTitle) {
		t.Fatalf("long label week = %q", longWeek)
	}
	e.press(t, 90, fmt.Sprintf("card:e:%d:today", agentEvent.ID))
	if strings.Contains(e.lastEdited(t).Text, longTitle) || !strings.Contains(e.lastEdited(t).Text, "…»") {
		t.Fatalf("long label card = %q", e.lastEdited(t).Text)
	}
	_ = unknownAgentTask
}

func TestTodoGroupedByDayAndPriority(t *testing.T) {
	e := newEnv(t, 555)

	overdueDue := mskAt(t, 2026, 12, 13, 9, 0)
	todayNormalDue := mskAt(t, 2026, 12, 14, 18, 0)
	todayCriticalDue := mskAt(t, 2026, 12, 14, 19, 0)
	todayImportantDue := mskAt(t, 2026, 12, 14, 12, 0)
	tomorrowMidnight := mskAt(t, 2026, 12, 15, 0, 0)
	tomorrowDate := mskAt(t, 2026, 12, 15, 0, 0)
	futureDue := mskAt(t, 2026, 12, 20, 12, 0)

	overdue := e.addTask(t, store.TaskInput{Title: "Просроченная", DueAt: &overdueDue})
	todayNormal := e.addTask(t, store.TaskInput{Title: "Обычная сегодня", DueAt: &todayNormalDue})
	todayCritical := e.addTask(t, store.TaskInput{Title: "Критичная сегодня", DueAt: &todayCriticalDue, Priority: 2})
	todayImportant := e.addTask(t, store.TaskInput{Title: "Важная сегодня", DueAt: &todayImportantDue, Priority: 1})
	tomorrowMid := e.addTask(t, store.TaskInput{Title: "Полночь", DueAt: &tomorrowMidnight})
	tomorrowDateOnly := e.addTask(t, store.TaskInput{Title: "Завтра вечером", DueAt: &tomorrowDate, DueDateOnly: true})
	future := e.addTask(t, store.TaskInput{Title: "Будущая важная", DueAt: &futureDue, Priority: 1})
	noDateImportant := e.addTask(t, store.TaskInput{Title: "Важная без срока", Priority: 1})
	noDateNormal := e.addTask(t, store.TaskInput{Title: "Обычная без срока"})

	e.say(t, btnTodo)
	text := e.lastText(t)
	if !strings.HasPrefix(text, "✅ Todo:\nПриоритет: 🔴 критический · 🟠 важный · ⚪ обычный") {
		t.Fatalf("todo header/legend = %q", text)
	}
	if strings.Contains(text, "страница") {
		t.Fatalf("single page must not show pagination header:\n%s", text)
	}

	ordered := []string{
		"⚠️ 13.12.2026 (вс) — просрочено",
		"1. ⚪ Просроченная — до 13.12.2026 09:00 (просрочено)",
		"📅 14.12.2026 (пн) — сегодня",
		"2. 🔴 Критичная сегодня — до 14.12.2026 19:00",
		"3. 🟠 Важная сегодня — до 14.12.2026 12:00",
		"4. ⚪ Обычная сегодня — до 14.12.2026 18:00",
		"📅 15.12.2026 (вт) — завтра",
		"5. ⚪ Полночь — до 15.12.2026 00:00",
		"6. ⚪ Завтра вечером — до 15.12.2026",
		"📅 20.12.2026 (вс)",
		"7. 🟠 Будущая важная — до 20.12.2026 12:00",
		"Без срока",
		"8. 🟠 Важная без срока",
		"9. ⚪ Обычная без срока",
	}
	last := -1
	for _, want := range ordered {
		idx := strings.Index(text, want)
		if idx < 0 {
			t.Fatalf("todo view missing %q:\n%s", want, text)
		}
		if idx <= last {
			t.Fatalf("todo view out of order at %q:\n%s", want, text)
		}
		last = idx
	}

	cbs := e.lastSentCallbacks(t)
	expectedCallbacks := []string{
		fmt.Sprintf("card:t:%d:todo", overdue.ID),
		fmt.Sprintf("card:t:%d:todo", todayCritical.ID),
		fmt.Sprintf("card:t:%d:todo", todayImportant.ID),
		fmt.Sprintf("card:t:%d:todo", todayNormal.ID),
		fmt.Sprintf("card:t:%d:todo", tomorrowMid.ID),
		fmt.Sprintf("card:t:%d:todo", tomorrowDateOnly.ID),
		fmt.Sprintf("card:t:%d:todo", future.ID),
		fmt.Sprintf("card:t:%d:todo", noDateImportant.ID),
		fmt.Sprintf("card:t:%d:todo", noDateNormal.ID),
	}
	if len(cbs) != len(expectedCallbacks) {
		t.Fatalf("todo callbacks = %v, want %v", cbs, expectedCallbacks)
	}
	for i, want := range expectedCallbacks {
		if cbs[i] != want {
			t.Fatalf("todo callback %d = %q, want %q (all: %v)", i, cbs[i], want, cbs)
		}
	}
	if strings.Contains(e.lastMarkup(t), "qdone:") {
		t.Fatalf("todo must not have quick-done buttons: %s", e.lastMarkup(t))
	}

	// The task button opens the card directly, with Todo as the back target.
	e.press(t, 81, expectedCallbacks[1])
	if !strings.Contains(e.lastEdited(t).Text, fmt.Sprintf("📝 Задача #%d\nКритичная сегодня", todayCritical.ID)) || !strings.Contains(e.lastEdited(t).Text, "Приоритет: критический") {
		t.Fatalf("card opened from task button = %q", e.lastEdited(t).Text)
	}
	assertHasCallback(t, e.lastEditedCallbacks(t), "nav:todo")
}

func TestTodoPaginationPreservesPageThroughCardAndDeletion(t *testing.T) {
	e := newEnv(t, 555)
	tasks := make([]*store.Task, 0, 18)
	for i := 1; i <= 18; i++ {
		tasks = append(tasks, e.addTask(t, store.TaskInput{Title: fmt.Sprintf("Задача %02d", i)}))
	}
	e.say(t, btnTodo)
	e.press(t, 82, "nav:todo_p2")
	if !strings.HasPrefix(e.lastEdited(t).Text, "✅ Todo: страница 2 из 2 (всего 18)") {
		t.Fatalf("page 2 initial = %q", e.lastEdited(t).Text)
	}

	// Open a task from page 2, complete it from the card: all card callbacks keep todo_p2.
	task16 := tasks[15]
	e.press(t, 82, fmt.Sprintf("card:t:%d:todo_p2", task16.ID))
	card := e.lastEdited(t)
	if !strings.Contains(card.Text, fmt.Sprintf("📝 Задача #%d", task16.ID)) {
		t.Fatalf("task card from page 2 = %q", card.Text)
	}
	assertHasCallback(t, e.lastEditedCallbacks(t), "nav:todo_p2")
	assertHasCallback(t, e.lastEditedCallbacks(t), fmt.Sprintf("a:tdone:%d:todo_p2", task16.ID))
	e.press(t, 82, fmt.Sprintf("a:tdone:%d:todo_p2", task16.ID))
	if !strings.Contains(e.lastEdited(t).Text, "Статус: выполнена") {
		t.Fatalf("card after done from page 2 = %q", e.lastEdited(t).Text)
	}
	assertHasCallback(t, e.lastEditedCallbacks(t), "nav:todo_p2")

	// Back from the card returns to page 2 (now 17 open tasks, numbering 16..17).
	e.press(t, 82, "nav:todo_p2")
	if !strings.HasPrefix(e.lastEdited(t).Text, "✅ Todo: страница 2 из 2 (всего 17)") || !strings.Contains(e.lastEdited(t).Text, "16. ⚪ Задача 17") || !strings.Contains(e.lastEdited(t).Text, "17. ⚪ Задача 18") {
		t.Fatalf("page 2 after done = %q", e.lastEdited(t).Text)
	}

	// Delete tasks 17 and 18 via their cards using origin todo_p2.
	for _, idx := range []int{16, 17} {
		id := tasks[idx].ID
		e.press(t, 82, fmt.Sprintf("card:t:%d:todo_p2", id))
		assertHasCallback(t, e.lastEditedCallbacks(t), fmt.Sprintf("del:t:%d:todo_p2", id))
		e.press(t, 82, fmt.Sprintf("del:t:%d:todo_p2", id))
		assertHasCallback(t, e.lastEditedCallbacks(t), fmt.Sprintf("delok:t:%d:todo_p2", id))
		e.press(t, 82, fmt.Sprintf("delok:t:%d:todo_p2", id))
	}
	// 15 tasks left: page 2 no longer exists, so Todo clamps to page 1 without pagination.
	text := e.lastEdited(t).Text
	if !strings.HasPrefix(text, "✅ Todo:\nПриоритет:") || strings.Contains(text, "страница") {
		t.Fatalf("todo after deleting page 2 = %q", text)
	}
	if !strings.Contains(text, "1. ⚪ Задача 01") || !strings.Contains(text, "15. ⚪ Задача 15") {
		t.Fatalf("clamped page content = %q", text)
	}
	cbs := e.lastEditedCallbacks(t)
	for _, cb := range cbs {
		if strings.HasPrefix(cb, "nav:") {
			t.Fatalf("no pagination controls expected on single page: %v", cbs)
		}
	}
	assertHasCallback(t, cbs, fmt.Sprintf("card:t:%d:todo", tasks[0].ID))
}

func TestTodoPaginationAndTaskButtons(t *testing.T) {
	e := newEnv(t, 555)
	tasks := make([]*store.Task, 0, 17)
	for i := 1; i <= 17; i++ {
		tasks = append(tasks, e.addTask(t, store.TaskInput{Title: fmt.Sprintf("Задача %02d", i)}))
	}
	e.say(t, btnTodo)
	text := e.lastText(t)
	if !strings.HasPrefix(text, "✅ Todo: страница 1 из 2 (всего 17)") {
		t.Fatalf("page 1 header = %q", text)
	}
	if !strings.Contains(text, "1. ⚪ Задача 01") || !strings.Contains(text, "15. ⚪ Задача 15") {
		t.Fatalf("first 15 tasks missing:\n%s", text)
	}
	if strings.Contains(text, "Задача 16") || strings.Contains(text, "Задача 17") {
		t.Fatalf("tasks of page 2 shown on page 1:\n%s", text)
	}
	cbs := e.lastSentCallbacks(t)
	taskButtons := 0
	for _, cb := range cbs {
		if strings.HasPrefix(cb, "card:t:") {
			taskButtons++
		}
		if strings.HasPrefix(cb, "qdone:") {
			t.Fatalf("todo must not have quick-done buttons: %v", cbs)
		}
	}
	if taskButtons != 15 {
		t.Fatalf("task buttons on page 1 = %d, want 15", taskButtons)
	}
	assertHasCallback(t, cbs, "nav:todo_p2")
	if hasString(cbs, "nav:todo") {
		t.Fatalf("page 1 must not have Back button: %v", cbs)
	}
	assertHasCallback(t, cbs, fmt.Sprintf("card:t:%d:todo", tasks[0].ID))

	// Forward to page 2 edits the same message and keeps global numbering.
	e.press(t, 80, "nav:todo_p2")
	edited := e.lastEdited(t)
	if edited.MessageID != 80 || !strings.HasPrefix(edited.Text, "✅ Todo: страница 2 из 2 (всего 17)") {
		t.Fatalf("page 2 edit = %+v", edited)
	}
	if !strings.Contains(edited.Text, "16. ⚪ Задача 16") || !strings.Contains(edited.Text, "17. ⚪ Задача 17") || strings.Contains(edited.Text, "Задача 15") {
		t.Fatalf("page 2 text = %q", edited.Text)
	}
	cbs = e.lastEditedCallbacks(t)
	assertHasCallback(t, cbs, fmt.Sprintf("card:t:%d:todo_p2", tasks[15].ID))
	assertHasCallback(t, cbs, fmt.Sprintf("card:t:%d:todo_p2", tasks[16].ID))
	assertHasCallback(t, cbs, "nav:todo")
	if hasString(cbs, "nav:todo_p2") {
		t.Fatalf("page 2 must not have Forward button: %v", cbs)
	}
	if len(cbs) != 3 {
		t.Fatalf("page 2 callbacks = %v, want 2 task buttons + Back", cbs)
	}

	// Back to page 1.
	e.press(t, 80, "nav:todo")
	if !strings.HasPrefix(e.lastEdited(t).Text, "✅ Todo: страница 1 из 2 (всего 17)") {
		t.Fatalf("back to page 1 = %q", e.lastEdited(t).Text)
	}

	// Page > last is clamped to the last page.
	e.press(t, 80, "nav:todo_p99")
	if !strings.HasPrefix(e.lastEdited(t).Text, "✅ Todo: страница 2 из 2 (всего 17)") {
		t.Fatalf("out-of-range page = %q", e.lastEdited(t).Text)
	}
	// Invalid page token falls back to page 1.
	e.press(t, 80, "nav:todo_pX")
	if !strings.HasPrefix(e.lastEdited(t).Text, "✅ Todo: страница 1 из 2 (всего 17)") {
		t.Fatalf("invalid page = %q", e.lastEdited(t).Text)
	}
}
