package bot

import (
	"context"
	"strings"
	"testing"

	"github.com/ignat/telegram-schedule/internal/store"
	"github.com/ignat/telegram-schedule/internal/telegramtest"
)

// say sends a text message from the configured chat and polls once.
func (e *testEnv) say(t *testing.T, text string) {
	t.Helper()
	e.fake.QueueMessage(e.nextID, 555, text)
	e.nextID++
	if _, err := e.bot.PollOnce(context.Background()); err != nil {
		t.Fatalf("poll %q: %v", text, err)
	}
}

func (e *testEnv) lastSent(t *testing.T) telegramtest.SentMessage {
	t.Helper()
	sent := e.fake.Sent()
	if len(sent) == 0 {
		t.Fatal("no messages sent")
	}
	return sent[len(sent)-1]
}

func (e *testEnv) lastText(t *testing.T) string {
	t.Helper()
	return e.lastSent(t).Text
}

func (e *testEnv) lastMarkup(t *testing.T) string {
	t.Helper()
	return string(e.lastSent(t).Markup)
}

func (e *testEnv) addTask(t *testing.T, in store.TaskInput) *store.Task {
	t.Helper()
	task, err := e.st.CreateTask(in, e.now)
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func TestTodayUpcomingTodoViews(t *testing.T) {
	e := newEnv(t, 555)
	now := e.now // 2026-12-14 10:00 MSK, Monday

	overdueDue := mskAt(t, 2026, 12, 13, 18, 0)
	todayDue := mskAt(t, 2026, 12, 14, 18, 0)
	todayDate := mskAt(t, 2026, 12, 14, 0, 0)
	tomorrowDate := mskAt(t, 2026, 12, 15, 0, 0)
	e.addTask(t, store.TaskInput{Title: "Старое дело", DueAt: &overdueDue})
	e.addTask(t, store.TaskInput{Title: "Отчёт сегодня", DueAt: &todayDate, DueDateOnly: true})
	e.addTask(t, store.TaskInput{Title: "Позвонить", DueAt: &todayDue})
	e.addTask(t, store.TaskInput{Title: "Купить подарок", DueAt: &tomorrowDate, DueDateOnly: true})
	e.addTask(t, store.TaskInput{Title: "Когда-нибудь"})
	doneDue := todayDue
	doneTask := e.addTask(t, store.TaskInput{Title: "Сделано", DueAt: &doneDue})
	if _, err := e.st.CompleteTask(doneTask.ID, now); err != nil {
		t.Fatal(err)
	}

	evToday, err := e.st.CreateEvent(store.EventInput{Title: "Врач", StartAt: mskAt(t, 2026, 12, 14, 15, 0), EndAt: ptrTime(mskAt(t, 2026, 12, 14, 16, 0))}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.CreateEvent(store.EventInput{Title: "Созвон", StartAt: mskAt(t, 2026, 12, 15, 10, 0)}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.CreateEvent(store.EventInput{Title: "Отпуск", StartAt: mskAt(t, 2026, 12, 16, 0, 0), AllDay: true}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.CreateEvent(store.EventInput{Title: "Зарядка", StartAt: mskAt(t, 2026, 12, 15, 9, 0), Repeat: "daily"}, now); err != nil {
		t.Fatal(err)
	}
	cancelled, _ := e.st.CreateEvent(store.EventInput{Title: "Отменено", StartAt: mskAt(t, 2026, 12, 14, 17, 0)}, now)
	if _, err := e.st.CancelEvent(cancelled.ID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.CreateReminder("позвонить", mskAt(t, 2026, 12, 14, 20, 0), now); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.CreateReminder("проснуться", mskAt(t, 2026, 12, 15, 9, 0), now); err != nil {
		t.Fatal(err)
	}

	// Today.
	e.say(t, btnToday)
	today := e.lastText(t)
	header := "📅 Сегодня, 14.12.2026 (пн)"
	if !strings.HasPrefix(today, header) {
		t.Fatalf("today header = %q", today)
	}
	for _, want := range []string{
		"⚠️ Просрочено:\n1. 13.12.2026 18:00 — Старое дело",
		"🗓 События:\n2. 🕒 15:00–16:00 — Врач · ⏱ 1 ч",
		"✅ Задачи:",
		"3. 14.12.2026 18:00 — Позвонить",
		"4. 14.12.2026 — Отчёт сегодня",
		"⏰ Напоминания:\n5. 🕒 14 декабря, 20:00 — позвонить",
	} {
		if !strings.Contains(today, want) {
			t.Fatalf("today view missing %q:\n%s", want, today)
		}
	}
	for _, unwanted := range []string{"Созвон", "Отпуск", "Отменено", "Зарядка", "Купить подарок", "Когда-нибудь", "Сделано", "проснуться"} {
		if strings.Contains(today, unwanted) {
			t.Fatalf("today view unexpectedly contains %q:\n%s", unwanted, today)
		}
	}
	if !strings.Contains(e.lastMarkup(t), `"inline_keyboard"`) || !strings.Contains(e.lastMarkup(t), "qdone:") || !strings.Contains(e.lastMarkup(t), "card:e:") {
		t.Fatalf("today reply missing inline actions: %s", e.lastMarkup(t))
	}

	// Upcoming 7 days: HTML, grouped by day, sections for events/tasks/reminders, paginated.
	e.say(t, btnUpcoming)
	weekMsg := e.lastSent(t)
	if weekMsg.ParseMode != "HTML" {
		t.Fatalf("week parse mode = %q", weekMsg.ParseMode)
	}
	week := weekMsg.Text
	if !strings.HasPrefix(week, "🗓 <b>Ближайшие</b> · 14–20 декабря 2026 · страница 1 из 2 (всего 10)") {
		t.Fatalf("week header = %q", week)
	}
	for _, want := range []string{
		"⚠️ <b>Просрочено</b>",
		"📝 <b>Просроченные задачи:</b>",
		"⚪ <b>Старое дело</b> · до 13 декабря 2026, 18:00 · ⚠️ просрочено",
		"📅 <b>Сегодня, 14 декабря (пн)</b>",
		"🗓 <b>События:</b>",
		"🕒 15:00–16:00 · <b>Врач</b>",
		"⏱ 1 ч",
		"✅ <b>Задачи:</b>",
		"⚪ <b>Позвонить</b> · до 14 декабря 2026, 18:00",
		"⚪ <b>Отчёт сегодня</b> · до 14 декабря 2026 (до конца дня)",
		"⏰ <b>Напоминания:</b>",
		"🕒 20:00 · <b>позвонить</b>",
		"📅 <b>Завтра, 15 декабря (вт)</b>",
		"🕒 09:00 · <b>Зарядка</b>",
		"🔁 ежедневно",
		"🕒 10:00 · <b>Созвон</b>",
		"⚪ <b>Купить подарок</b> · до 15 декабря 2026 (до конца дня)",
	} {
		if !strings.Contains(week, want) {
			t.Fatalf("week view missing %q:\n%s", want, week)
		}
	}
	for _, unwanted := range []string{"Отменено", "Сделано", "Когда-нибудь", "проснуться", "Отпуск"} {
		if strings.Contains(week, unwanted) {
			t.Fatalf("week page 1 unexpectedly contains %q:\n%s", unwanted, week)
		}
	}
	weekCbs := callbacksOf(t, weekMsg.Markup)
	assertHasCallback(t, weekCbs, "nav:week_p2")
	assertHasCallback(t, weekCbs, "card:t:1:week")
	// Page 2 has the remaining reminder and all-day event.
	e.press(t, weekMsg.MessageID, "nav:week_p2")
	week2 := e.lastEdited(t)
	if week2.ParseMode != "HTML" || !strings.HasPrefix(week2.Text, "🗓 <b>Ближайшие</b> · 14–20 декабря 2026 · страница 2 из 2 (всего 10)") {
		t.Fatalf("week page 2 = %+v", week2)
	}
	for _, want := range []string{"🕒 09:00 · <b>проснуться</b>", "📅 <b>16 декабря (ср)</b>", "🌞 Весь день · <b>Отпуск</b>"} {
		if !strings.Contains(week2.Text, want) {
			t.Fatalf("week page 2 missing %q:\n%s", want, week2.Text)
		}
	}
	assertHasCallback(t, callbacksOf(t, week2.Markup), "nav:week")
	if hasString(callbacksOf(t, week2.Markup), "nav:week_p2") {
		t.Fatalf("page 2 has forward button: %s", week2.Markup)
	}

	// Todo list groups tasks by due day and shows priorities; undated tasks go last.
	e.say(t, btnTodo)
	todo := e.lastText(t)
	if !strings.HasPrefix(todo, "✅ Todo:") {
		t.Fatalf("todo header = %q", todo)
	}
	if !strings.Contains(todo, priorityLegend) {
		t.Fatalf("todo legend missing:\n%s", todo)
	}
	for _, want := range []string{
		"⚠️ 13.12.2026 (вс) — просрочено\n1. ⚪ Старое дело — до 13.12.2026 18:00 (просрочено)",
		"📅 14.12.2026 (пн) — сегодня\n2. ⚪ Позвонить — до 14.12.2026 18:00\n3. ⚪ Отчёт сегодня — до 14.12.2026",
		"📅 15.12.2026 (вт) — завтра\n4. ⚪ Купить подарок — до 15.12.2026",
		"Без срока\n5. ⚪ Когда-нибудь",
	} {
		if !strings.Contains(todo, want) {
			t.Fatalf("todo view missing %q:\n%s", want, todo)
		}
	}
	if strings.Contains(todo, "Сделано") {
		t.Fatalf("todo view contains completed task:\n%s", todo)
	}
	// Todo now has one task button per task (no quick-done) that opens the card.
	todoCbs := e.lastSentCallbacks(t)
	for _, cb := range todoCbs {
		if strings.HasPrefix(cb, "qdone:") {
			t.Fatalf("todo must not have quick-done buttons: %v", todoCbs)
		}
	}
	for _, want := range []string{"card:t:1:todo", "card:t:4:todo", "card:t:5:todo"} {
		assertHasCallback(t, todoCbs, want)
	}
	_ = evToday
}

func TestEmptyViews(t *testing.T) {
	e := newEnv(t, 555)
	e.say(t, btnToday)
	if got := e.lastText(t); !strings.Contains(got, "На сегодня ничего нет.") {
		t.Fatalf("empty today = %q", got)
	}
	e.say(t, btnUpcoming)
	if got := e.lastText(t); !strings.Contains(got, "На ближайшие 7 дней ничего нет.") {
		t.Fatalf("empty week = %q", got)
	}
	e.say(t, btnTodo)
	if got := e.lastText(t); !strings.Contains(got, "Открытых задач нет 🎉") {
		t.Fatalf("empty todo = %q", got)
	}
}

func TestAddDialogTaskWizardIntegration(t *testing.T) {
	e := newEnv(t, 555)

	e.say(t, btnAdd)
	if got := e.lastText(t); got != "Что добавить?" {
		t.Fatalf("start add = %q", got)
	}
	if !strings.Contains(e.lastMarkup(t), btnAddTask) || !strings.Contains(e.lastMarkup(t), btnAddEvent) || !strings.Contains(e.lastMarkup(t), btnAddRemind) {
		t.Fatalf("type menu = %s", e.lastMarkup(t))
	}
	e.say(t, btnAddTask)
	if got := e.lastText(t); !strings.Contains(got, "Опишите задачу") {
		t.Fatalf("task prompt = %q", got)
	}
	if !strings.Contains(e.lastMarkup(t), btnCancel) {
		t.Fatalf("input prompt must offer cancel: %s", e.lastMarkup(t))
	}

	// Phrase starts the task constructor preview (no immediate creation).
	e.say(t, "завтра 10:00 врач")
	preview := e.lastSent(t)
	if preview.ParseMode != "HTML" {
		t.Fatalf("task preview parse mode = %q", preview.ParseMode)
	}
	for _, want := range []string{"📝 <b>Новое задание</b>", "Название: <b>врач</b>", "📅 Срок: 15 декабря 2026, 10:00", "⏰ Напоминание: нет", "🔁 Повтор: нет", "🏷 Приоритет: ⚪ обычный"} {
		if !strings.Contains(preview.Text, want) {
			t.Fatalf("task preview missing %q:\n%s", want, preview.Text)
		}
	}
	if e.bot.getAddState(555) != nil {
		t.Fatal("add state not cleared after preview")
	}
	if e.bot.getTaskWizard(555) == nil {
		t.Fatal("task wizard state missing")
	}
	if todos, _ := e.st.ListTodos(); len(todos) != 0 {
		t.Fatalf("task created before confirmation: %+v", todos)
	}
	cbs := e.lastSentCallbacks(t)
	for _, want := range []string{"twiz:save", "twiz:cancel", "twiz:field:title", "twiz:field:notes", "twiz:field:due", "twiz:field:time", "twiz:field:remind", "twiz:field:repeat", "twiz:priority"} {
		assertHasCallback(t, cbs, want)
	}
	// Confirm creation.
	e.press(t, preview.MessageID, "twiz:save")
	if e.lastAnswer(t) != "Задача создана" {
		t.Fatalf("save answer = %q", e.lastAnswer(t))
	}
	if e.bot.getTaskWizard(555) != nil {
		t.Fatal("task wizard not cleared after save")
	}
	confirm := e.lastSent(t)
	if confirm.ParseMode != "HTML" || !strings.Contains(confirm.Text, "✅ Задача создана") || !strings.Contains(confirm.Text, "📝 <b>врач</b>") || !strings.Contains(confirm.Text, "📅 Срок: 15 декабря 2026, 10:00") {
		t.Fatalf("task confirmation = %+v", confirm)
	}
	if !strings.Contains(string(confirm.Markup), btnToday) || !strings.Contains(string(confirm.Markup), btnTodo) {
		t.Fatalf("main menu not restored: %s", confirm.Markup)
	}
	todos, _ := e.st.ListTodos()
	if len(todos) != 1 || todos[0].Title != "врач" || todos[0].DueAt == nil || !todos[0].DueAt.Equal(mskAt(t, 2026, 12, 15, 10, 0)) || todos[0].DueDateOnly || todos[0].RemindAt != nil {
		t.Fatalf("stored task = %+v", todos)
	}

	// Date-only deadline.
	e.say(t, btnAdd)
	e.say(t, btnAddTask)
	e.say(t, "завтра врач")
	preview = e.lastSent(t)
	if !strings.Contains(preview.Text, "📅 Срок: 15 декабря 2026 (до конца дня)") {
		t.Fatalf("date-only preview = %q", preview.Text)
	}
	e.press(t, preview.MessageID, "twiz:save")
	todos, _ = e.st.ListTodos()
	var dateOnly *store.Task
	for _, task := range todos {
		if task.Title == "врач" && task.DueDateOnly {
			dateOnly = task
		}
	}
	if dateOnly == nil || dateOnly.DueAt == nil || dateOnly.DueAt.In(e.loc).Format("2006-01-02 15:04:05") != "2026-12-15 23:59:59" {
		t.Fatalf("date-only task = %+v", dateOnly)
	}

	// Phrase validation error keeps the add dialog open for retry.
	e.say(t, btnAdd)
	e.say(t, btnAddTask)
	e.say(t, "сегодня 09:00 врач")
	if got := e.lastText(t); !strings.Contains(got, "Не понял") || !strings.Contains(got, "Время уже прошло") {
		t.Fatalf("past time error = %q", got)
	}
	if st := e.bot.getAddState(555); st == nil || st.Step != addStepInput || st.Kind != kindTask {
		t.Fatalf("state after error = %+v", st)
	}
	e.say(t, "ежедневно купить хлеб")
	if got := e.lastText(t); !strings.Contains(got, "Для повторяющейся задачи") {
		t.Fatalf("repeat without date error = %q", got)
	}
	e.say(t, btnCancel)
	if got := e.lastText(t); got != "Отмена." {
		t.Fatalf("cancel = %q", got)
	}
	if e.bot.getAddState(555) != nil {
		t.Fatal("state not cleared on cancel")
	}
	if !strings.Contains(e.lastMarkup(t), btnToday) {
		t.Fatalf("main menu not restored after cancel: %s", e.lastMarkup(t))
	}

	// Unknown text on the type step asks to choose a type.
	e.say(t, btnAdd)
	e.say(t, "что-то")
	if got := e.lastText(t); !strings.Contains(got, "Выберите тип") {
		t.Fatalf("unknown type step = %q", got)
	}
	if st := e.bot.getAddState(555); st == nil || st.Step != addStepType {
		t.Fatalf("state after unknown type = %+v", st)
	}

	// Main menu navigation closes the add dialog.
	e.say(t, btnAddTask)
	if st := e.bot.getAddState(555); st == nil || st.Step != addStepInput {
		t.Fatalf("state not in input: %+v", st)
	}
	e.say(t, btnTodo)
	if e.bot.getAddState(555) != nil {
		t.Fatal("state not cleared by navigation")
	}
	if got := e.lastText(t); !strings.HasPrefix(got, "✅ Todo:") {
		t.Fatalf("navigation did not show todo: %q", got)
	}
}

func TestAddDialogReminderWizardIntegration(t *testing.T) {
	e := newEnv(t, 555)

	e.say(t, btnAdd)
	e.say(t, btnAddRemind)
	if got := e.lastText(t); !strings.Contains(got, "Опишите напоминание") {
		t.Fatalf("reminder prompt = %q", got)
	}
	e.say(t, "через 2 часа выключить духовку")
	preview := e.lastSent(t)
	if preview.ParseMode != "HTML" {
		t.Fatalf("reminder preview parse mode = %q", preview.ParseMode)
	}
	for _, want := range []string{"⏰ <b>Новое напоминание</b>", "📝 Текст: <b>выключить духовку</b>", "📅 Когда: 14 декабря 2026, 12:00"} {
		if !strings.Contains(preview.Text, want) {
			t.Fatalf("reminder preview missing %q:\n%s", want, preview.Text)
		}
	}
	for _, want := range []string{"rwiz:save", "rwiz:cancel", "rwiz:field:text", "rwiz:field:date", "rwiz:field:time", "rwiz:quick:10", "rwiz:quick:30", "rwiz:quick:60"} {
		assertHasCallback(t, e.lastSentCallbacks(t), want)
	}
	if e.bot.getReminderWizard(555) == nil || e.bot.getAddState(555) != nil {
		t.Fatalf("wizard/add state after preview: wizard=%+v add=%+v", e.bot.getReminderWizard(555), e.bot.getAddState(555))
	}
	if due, _ := e.st.DueReminders(mskAt(t, 2026, 12, 14, 12, 0)); len(due) != 0 {
		t.Fatalf("reminder created before confirmation: %+v", due)
	}
	e.press(t, preview.MessageID, "rwiz:save")
	if e.lastAnswer(t) != "Напоминание создано" {
		t.Fatalf("save answer = %q", e.lastAnswer(t))
	}
	if e.bot.getReminderWizard(555) != nil {
		t.Fatal("reminder wizard not cleared")
	}
	confirm := e.lastSent(t)
	if confirm.ParseMode != "HTML" || !strings.Contains(confirm.Text, "✅ Напоминание создано") || !strings.Contains(confirm.Text, "⏰ <b>выключить духовку</b>") || !strings.Contains(confirm.Text, "📅 Когда: 14 декабря 2026, 12:00") {
		t.Fatalf("reminder confirmation = %+v", confirm)
	}
	if !strings.Contains(string(confirm.Markup), btnToday) {
		t.Fatalf("main menu not restored: %s", confirm.Markup)
	}
	due, err := e.st.DueReminders(mskAt(t, 2026, 12, 14, 12, 0))
	if err != nil || len(due) != 1 || due[0].Text != "выключить духовку" || !due[0].FireAt.Equal(mskAt(t, 2026, 12, 14, 12, 0)) {
		t.Fatalf("stored reminder = %+v, %v", due, err)
	}

	// Reminder phrase errors keep the add dialog open for retry.
	e.say(t, btnAdd)
	e.say(t, btnAddRemind)
	for _, tc := range []struct {
		text string
		want string
	}{
		{"13.12.2026 10:00 прошлое", "Время уже прошло"},
		{"завтра позвонить", "Укажите время напоминания"},
	} {
		e.say(t, tc.text)
		if got := e.lastText(t); !strings.Contains(got, tc.want) {
			t.Fatalf("reminder error for %q = %q, want %q", tc.text, got, tc.want)
		}
		if st := e.bot.getAddState(555); st == nil || st.Kind != kindReminder || st.Step != addStepInput {
			t.Fatalf("state after reminder error = %+v", st)
		}
	}
	e.say(t, "завтра 9:00 позвонить")
	preview = e.lastSent(t)
	if !strings.Contains(preview.Text, "📅 Когда: 15 декабря 2026, 09:00") {
		t.Fatalf("reminder tomorrow preview = %q", preview.Text)
	}
	e.press(t, preview.MessageID, "rwiz:save")
	if e.bot.getAddState(555) != nil || e.bot.getReminderWizard(555) != nil {
		t.Fatal("state not cleared after reminder")
	}
}

func TestHelpUnknownAndCancelWithoutDialog(t *testing.T) {
	e := newEnv(t, 555)
	e.say(t, "/help")
	if got := e.lastText(t); got != helpText {
		t.Fatalf("help = %q", got)
	}
	e.say(t, "абракадабра")
	if got := e.lastText(t); !strings.Contains(got, "Не понял команду") {
		t.Fatalf("unknown = %q", got)
	}
	e.say(t, btnCancel)
	if got := e.lastText(t); got != "Отмена." {
		t.Fatalf("cancel without dialog = %q", got)
	}
	e.say(t, btnAdd)
	e.say(t, btnAddTask)
	e.say(t, "/cancel")
	if got := e.lastText(t); got != "Отмена." {
		t.Fatalf("/cancel in dialog = %q", got)
	}
	if e.bot.getAddState(555) != nil {
		t.Fatal("state not cleared by /cancel")
	}
	// Timeout-free sanity: truncate handles long lists.
	long := strings.Repeat("я", 5000)
	if got := truncate(long, 100); len([]rune(got)) != 100 || !strings.HasSuffix(got, "…") {
		t.Fatalf("truncate = %d runes", len([]rune(got)))
	}
	// Repeat labels.
	for r, want := range map[string]string{"daily": "ежедневно", "weekly": "еженедельно", "monthly": "ежемесячно", "yearly": "ежегодно"} {
		if repeatLabel(r) != want {
			t.Fatalf("repeatLabel(%s) = %q", r, repeatLabel(r))
		}
	}
}
