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
		"🗓 События:\n2. 14.12.2026 15:00–16:00 — Врач",
		"✅ Задачи:",
		"3. 14.12.2026 18:00 — Позвонить",
		"4. 14.12.2026 — Отчёт сегодня",
		"⏰ Напоминания:\n5. 14.12.2026 20:00 — позвонить",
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

	// Upcoming 7 days.
	e.say(t, btnUpcoming)
	week := e.lastText(t)
	if !strings.HasPrefix(week, "🗓 Ближайшие 7 дней (14.12–20.12)") {
		t.Fatalf("week header = %q", week)
	}
	for _, want := range []string{
		"13.12.2026 18:00 — Старое дело",
		"15.12.2026 10:00 — Созвон",
		"16.12.2026 (весь день) — Отпуск",
		"15.12.2026 09:00 — Зарядка 🔁",
		"15.12.2026 — Купить подарок",
		"15.12.2026 09:00 — проснуться",
	} {
		if !strings.Contains(week, want) {
			t.Fatalf("week view missing %q:\n%s", want, week)
		}
	}
	if strings.Contains(week, "Отменено") || strings.Contains(week, "Сделано") || strings.Contains(week, "Когда-нибудь") {
		t.Fatalf("week view contains hidden items:\n%s", week)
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

func TestAddDialogTaskFlow(t *testing.T) {
	e := newEnv(t, 555)

	// Open the dialog and choose a task.
	e.say(t, btnAdd)
	if got := e.lastText(t); got != "Что добавить?" {
		t.Fatalf("start add = %q", got)
	}
	if !strings.Contains(e.lastMarkup(t), btnAddTask) || !strings.Contains(e.lastMarkup(t), btnAddEvent) || !strings.Contains(e.lastMarkup(t), btnAddRemind) {
		t.Fatalf("type menu = %s", e.lastMarkup(t))
	}
	e.say(t, btnAddTask)
	if got := e.lastText(t); !strings.Contains(got, "Введите задачу") {
		t.Fatalf("task prompt = %q", got)
	}
	if !strings.Contains(e.lastMarkup(t), btnCancel) {
		t.Fatalf("input prompt must offer cancel: %s", e.lastMarkup(t))
	}

	// Valid task with time.
	e.say(t, "завтра 10:00 врач")
	msg := e.lastText(t)
	if !strings.Contains(msg, "✅ Задача добавлена: врач") || !strings.Contains(msg, "Срок: 15.12.2026 10:00") {
		t.Fatalf("task confirmation = %q", msg)
	}
	if e.bot.getAddState(555) != nil {
		t.Fatal("add state not cleared after success")
	}
	if !strings.Contains(e.lastMarkup(t), `"keyboard"`) || !strings.Contains(e.lastMarkup(t), btnToday) {
		t.Fatalf("main menu not restored: %s", e.lastMarkup(t))
	}
	todos, _ := e.st.ListTodos()
	if len(todos) != 1 || todos[0].Title != "врач" || todos[0].DueAt == nil || !todos[0].DueAt.Equal(mskAt(t, 2026, 12, 15, 10, 0)) || todos[0].DueDateOnly || todos[0].RemindAt != nil {
		t.Fatalf("stored task = %+v", todos)
	}

	// Task without a date has no deadline.
	e.say(t, btnAdd)
	e.say(t, btnAddTask)
	e.say(t, "купить хлеб")
	msg = e.lastText(t)
	if !strings.Contains(msg, "✅ Задача добавлена: купить хлеб") || strings.Contains(msg, "Срок:") {
		t.Fatalf("undated confirmation = %q", msg)
	}

	// Repeating task: time-only 09:00 is already past at 10:00, so tomorrow 09:00.
	e.say(t, btnAdd)
	e.say(t, btnAddTask)
	e.say(t, "ежедневно зарядка 09:00")
	msg = e.lastText(t)
	if !strings.Contains(msg, "✅ Задача добавлена: зарядка") || !strings.Contains(msg, "Срок: 15.12.2026 09:00") || !strings.Contains(msg, "Повтор: ежедневно") {
		t.Fatalf("repeat confirmation = %q", msg)
	}
	todos, _ = e.st.ListTodos()
	var repeated *store.Task
	for _, task := range todos {
		if task.Title == "зарядка" {
			repeated = task
		}
	}
	if repeated == nil || repeated.Repeat != "daily" || repeated.DueAt == nil || !repeated.DueAt.Equal(mskAt(t, 2026, 12, 15, 9, 0)) {
		t.Fatalf("repeated task = %+v", repeated)
	}

	// Validation error keeps the dialog open so the user can retry.
	e.say(t, btnAdd)
	e.say(t, btnAddTask)
	e.say(t, "сегодня 09:00 врач")
	msg = e.lastText(t)
	if !strings.Contains(msg, "Время уже прошло") || !strings.Contains(msg, "Попробуйте ещё раз") {
		t.Fatalf("past time error = %q", msg)
	}
	if st := e.bot.getAddState(555); st == nil || st.Step != addStepInput || st.Kind != kindTask {
		t.Fatalf("state after error = %+v", st)
	}
	e.say(t, "завтра врач")
	msg = e.lastText(t)
	if !strings.Contains(msg, "✅ Задача добавлена: врач") || !strings.Contains(msg, "Срок: 15.12.2026") || strings.Contains(msg, "Срок: 15.12.2026 00:00") {
		t.Fatalf("date-only confirmation = %q", msg)
	}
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

	// Repeat without any time is rejected politely and keeps the dialog open.
	e.say(t, btnAdd)
	e.say(t, btnAddTask)
	e.say(t, "ежедневно купить хлеб")
	msg = e.lastText(t)
	if !strings.Contains(msg, "Для повторяющейся задачи укажите дату или время") {
		t.Fatalf("repeat without date error = %q", msg)
	}
	if st := e.bot.getAddState(555); st == nil || st.Step != addStepInput {
		t.Fatalf("state after repeat error = %+v", st)
	}
	// Cancel the dialog.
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

	// Main menu navigation closes an open dialog.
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

func TestAddDialogEventAndReminderFlows(t *testing.T) {
	e := newEnv(t, 555)

	// Timed event.
	e.say(t, btnAdd)
	e.say(t, btnAddEvent)
	if got := e.lastText(t); !strings.Contains(got, "Введите событие") {
		t.Fatalf("event prompt = %q", got)
	}
	e.say(t, "завтра 10:00 врач")
	msg := e.lastText(t)
	if !strings.Contains(msg, "✅ Событие добавлено: врач") || !strings.Contains(msg, "Когда: 15.12.2026 10:00") {
		t.Fatalf("event confirmation = %q", msg)
	}
	events, _ := e.st.ListEvents(mskAt(t, 2026, 12, 14, 0, 0), mskAt(t, 2026, 12, 20, 0, 0))
	if len(events) != 1 || events[0].Title != "врач" || !events[0].StartAt.Equal(mskAt(t, 2026, 12, 15, 10, 0)) || events[0].AllDay {
		t.Fatalf("events = %+v", events)
	}

	// All-day event.
	e.say(t, btnAdd)
	e.say(t, btnAddEvent)
	e.say(t, "20.12 весь день отпуск")
	msg = e.lastText(t)
	if !strings.Contains(msg, "✅ Событие добавлено: отпуск") || !strings.Contains(msg, "Когда: 20.12.2026 (весь день)") {
		t.Fatalf("all-day confirmation = %q", msg)
	}
	allDay, err := e.st.GetEvent(2)
	if err != nil || !allDay.AllDay || !allDay.StartAt.Equal(mskAt(t, 2026, 12, 20, 0, 0)) {
		t.Fatalf("all-day event = %+v, %v", allDay, err)
	}

	// Repeating event.
	e.say(t, btnAdd)
	e.say(t, btnAddEvent)
	e.say(t, "еженедельно в пятницу 18:00 планёрка")
	msg = e.lastText(t)
	if !strings.Contains(msg, "✅ Событие добавлено: планёрка") || !strings.Contains(msg, "Повтор: еженедельно") || !strings.Contains(msg, "18.12.2026 18:00") {
		t.Fatalf("repeat event confirmation = %q", msg)
	}
	rep, err := e.st.GetEvent(3)
	if err != nil || rep.Repeat != "weekly" || !rep.StartAt.Equal(mskAt(t, 2026, 12, 18, 18, 0)) {
		t.Fatalf("repeat event = %+v, %v", rep, err)
	}

	// Event errors keep the dialog open.
	e.say(t, btnAdd)
	e.say(t, btnAddEvent)
	for _, tc := range []struct {
		text string
		want string
	}{
		{"отпуск", "Укажите дату или время события"},
		{"13.12.2026 10:00 прошлое", "Время уже прошло"},
		{"13.12.2026 прошлое", "Дата уже прошла"},
	} {
		e.say(t, tc.text)
		if got := e.lastText(t); !strings.Contains(got, tc.want) {
			t.Fatalf("event error for %q = %q, want %q", tc.text, got, tc.want)
		}
		if st := e.bot.getAddState(555); st == nil || st.Kind != kindEvent || st.Step != addStepInput {
			t.Fatalf("state after event error = %+v", st)
		}
	}
	e.say(t, btnCancel)

	// Reminder relative time.
	e.say(t, btnAdd)
	e.say(t, btnAddRemind)
	if got := e.lastText(t); !strings.Contains(got, "Введите напоминание") {
		t.Fatalf("reminder prompt = %q", got)
	}
	e.say(t, "через 2 часа выключить духовку")
	msg = e.lastText(t)
	if !strings.Contains(msg, "⏰ Напоминание добавлено: выключить духовку") || !strings.Contains(msg, "Когда: 14.12.2026 12:00") {
		t.Fatalf("reminder confirmation = %q", msg)
	}
	due, err := e.st.DueReminders(mskAt(t, 2026, 12, 14, 12, 0))
	if err != nil || len(due) != 1 || due[0].Text != "выключить духовку" || !due[0].FireAt.Equal(mskAt(t, 2026, 12, 14, 12, 0)) {
		t.Fatalf("stored reminder = %+v, %v", due, err)
	}

	// Reminder needs a time of day.
	e.say(t, btnAdd)
	e.say(t, btnAddRemind)
	for _, tc := range []struct {
		text string
		want string
	}{
		{"позвонить", "Укажите время напоминания"},
		{"завтра позвонить", "Укажите время напоминания"},
		{"13.12.2026 10:00 прошлое", "Время уже прошло"},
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
	msg = e.lastText(t)
	if !strings.Contains(msg, "⏰ Напоминание добавлено: позвонить") || !strings.Contains(msg, "Когда: 15.12.2026 09:00") {
		t.Fatalf("reminder tomorrow confirmation = %q", msg)
	}
	if e.bot.getAddState(555) != nil {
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
