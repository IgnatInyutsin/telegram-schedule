package bot

import (
	"fmt"
	"strings"
	"testing"

	"github.com/ignat/telegram-schedule/internal/store"
)

func TestEditTaskFields(t *testing.T) {
	e := newEnv(t, 555)
	due := mskAt(t, 2026, 12, 15, 10, 0)
	remind := mskAt(t, 2026, 12, 15, 9, 0)
	task, err := e.st.CreateTask(store.TaskInput{Title: "Исходная задача", DueAt: &due, RemindAt: &remind}, e.now)
	if err != nil {
		t.Fatal(err)
	}
	const msgID = 70
	e.press(t, msgID, fmt.Sprintf("card:t:%d:todo", task.ID))
	e.press(t, msgID, fmt.Sprintf("ed:t:%d:title:todo", task.ID))
	prompt := e.lastEdited(t)
	if prompt.MessageID != msgID || prompt.Text != "Введите новое название задачи:" {
		t.Fatalf("title prompt = %+v", prompt)
	}
	assertHasCallback(t, callbacksOf(t, prompt.Markup), fmt.Sprintf("card:t:%d:todo", task.ID))
	if e.bot.getEditState(555) == nil {
		t.Fatal("edit state not set")
	}
	e.say(t, "Новое название")
	edited := e.lastEdited(t)
	if edited.MessageID != msgID || !strings.Contains(edited.Text, "📝 Задача #1\nНовое название") {
		t.Fatalf("card after title edit = %+v", edited)
	}
	if e.bot.getEditState(555) != nil {
		t.Fatal("edit state not cleared after success")
	}
	got, _ := e.st.GetTask(task.ID)
	if got.Title != "Новое название" {
		t.Fatalf("stored title = %q", got.Title)
	}

	// Notes: set and clear.
	e.press(t, msgID, fmt.Sprintf("ed:t:%d:notes:todo", task.ID))
	if !strings.Contains(e.lastEdited(t).Text, "Введите заметку") {
		t.Fatalf("notes prompt = %q", e.lastEdited(t).Text)
	}
	e.say(t, "Подробности дела")
	if !strings.Contains(e.lastEdited(t).Text, "Заметка: Подробности дела") {
		t.Fatalf("card after notes = %q", e.lastEdited(t).Text)
	}
	e.press(t, msgID, fmt.Sprintf("ed:t:%d:notes:todo", task.ID))
	e.say(t, "убрать")
	if !strings.Contains(e.lastEdited(t).Text, "Заметка: —") {
		t.Fatalf("card after clearing notes = %q", e.lastEdited(t).Text)
	}

	// Due: change, clear, errors keep the dialog open.
	e.press(t, msgID, fmt.Sprintf("ed:t:%d:due:todo", task.ID))
	if !strings.Contains(e.lastEdited(t).Text, "Введите новый срок задачи") {
		t.Fatalf("due prompt = %q", e.lastEdited(t).Text)
	}
	e.say(t, "завтра 18:00")
	if !strings.Contains(e.lastEdited(t).Text, "Срок: 15.12.2026 18:00") {
		t.Fatalf("card after due = %q", e.lastEdited(t).Text)
	}
	got, _ = e.st.GetTask(task.ID)
	if got.DueAt == nil || !got.DueAt.Equal(mskAt(t, 2026, 12, 15, 18, 0)) {
		t.Fatalf("stored due = %+v", got.DueAt)
	}
	e.press(t, msgID, fmt.Sprintf("ed:t:%d:due:todo", task.ID))
	e.say(t, "убрать")
	if !strings.Contains(e.lastEdited(t).Text, "Срок: не задан") {
		t.Fatalf("card after clearing due = %q", e.lastEdited(t).Text)
	}
	got, _ = e.st.GetTask(task.ID)
	if got.DueAt != nil || got.DueDateOnly {
		t.Fatalf("due not cleared: %+v", got)
	}

	e.press(t, msgID, fmt.Sprintf("ed:t:%d:due:todo", task.ID))
	e.say(t, "сегодня 09:00")
	errText := e.lastEdited(t).Text
	if !strings.Contains(errText, "Не получилось") || !strings.Contains(errText, "Время уже прошло") || !strings.Contains(errText, "Попробуйте ещё раз") {
		t.Fatalf("due error prompt = %q", errText)
	}
	if e.bot.getEditState(555) == nil {
		t.Fatal("edit state lost after validation error")
	}
	e.say(t, "20.12")
	if !strings.Contains(e.lastEdited(t).Text, "Срок: 20.12.2026") {
		t.Fatalf("card after date-only due = %q", e.lastEdited(t).Text)
	}
	got, _ = e.st.GetTask(task.ID)
	if got.DueAt == nil || got.DueAt.In(e.loc).Format("2006-01-02 15:04:05") != "2026-12-20 23:59:59" || !got.DueDateOnly {
		t.Fatalf("date-only due = %+v", got)
	}

	// Reminder: set, reject date-only, clear.
	e.press(t, msgID, fmt.Sprintf("ed:t:%d:remind:todo", task.ID))
	if !strings.Contains(e.lastEdited(t).Text, "Введите время напоминания") {
		t.Fatalf("remind prompt = %q", e.lastEdited(t).Text)
	}
	e.say(t, "через 2 часа")
	if !strings.Contains(e.lastEdited(t).Text, "Напоминание: 14.12.2026 12:00") {
		t.Fatalf("card after remind = %q", e.lastEdited(t).Text)
	}
	pending, _ := e.st.PendingTaskReminder(task.ID)
	if pending == nil || !pending.FireAt.Equal(mskAt(t, 2026, 12, 14, 12, 0)) {
		t.Fatalf("pending reminder = %+v", pending)
	}
	e.press(t, msgID, fmt.Sprintf("ed:t:%d:remind:todo", task.ID))
	e.say(t, "завтра")
	if !strings.Contains(e.lastEdited(t).Text, "Не получилось") || !strings.Contains(e.lastEdited(t).Text, "Укажите время") {
		t.Fatalf("date-only remind error = %q", e.lastEdited(t).Text)
	}
	if e.bot.getEditState(555) == nil {
		t.Fatal("edit state lost after remind error")
	}
	e.say(t, "убрать")
	if !strings.Contains(e.lastEdited(t).Text, "Напоминание: нет") {
		t.Fatalf("card after clearing remind = %q", e.lastEdited(t).Text)
	}
	if pending, _ := e.st.PendingTaskReminder(task.ID); pending != nil {
		t.Fatalf("pending reminder not cancelled: %+v", pending)
	}

	// Cancel via text command restores the card.
	e.press(t, msgID, fmt.Sprintf("ed:t:%d:title:todo", task.ID))
	e.say(t, "/cancel")
	if !strings.Contains(e.lastEdited(t).Text, "📝 Задача #1") || e.bot.getEditState(555) != nil {
		t.Fatalf("/cancel failed: edit=%q state=%+v", e.lastEdited(t).Text, e.bot.getEditState(555))
	}
	got, _ = e.st.GetTask(task.ID)
	if got.Title != "Новое название" {
		t.Fatalf("title changed by /cancel: %q", got.Title)
	}

	// Cancel via inline button also clears the edit state.
	e.press(t, msgID, fmt.Sprintf("ed:t:%d:notes:todo", task.ID))
	e.press(t, msgID, fmt.Sprintf("card:t:%d:todo", task.ID))
	if e.bot.getEditState(555) != nil || !strings.Contains(e.lastEdited(t).Text, "📝 Задача #1") {
		t.Fatalf("inline cancel failed: %q", e.lastEdited(t).Text)
	}

	// Main menu navigation clears the edit state.
	e.press(t, msgID, fmt.Sprintf("ed:t:%d:title:todo", task.ID))
	e.say(t, btnTodo)
	if e.bot.getEditState(555) != nil {
		t.Fatal("menu navigation did not clear edit state")
	}
	if !strings.HasPrefix(e.lastText(t), "✅ Todo:") {
		t.Fatalf("todo after menu = %q", e.lastText(t))
	}

	// Clearing due of a repeating task is rejected by the store and keeps the dialog open.
	due2 := mskAt(t, 2026, 12, 15, 10, 0)
	dailyTask, err := e.st.CreateTask(store.TaskInput{Title: "Ежедневная", DueAt: &due2, Repeat: "daily"}, e.now)
	if err != nil {
		t.Fatal(err)
	}
	e.press(t, 71, fmt.Sprintf("card:t:%d:todo", dailyTask.ID))
	e.press(t, 71, fmt.Sprintf("ed:t:%d:due:todo", dailyTask.ID))
	e.say(t, "убрать")
	if !strings.Contains(e.lastEdited(t).Text, "Не получилось") || !strings.Contains(e.lastEdited(t).Text, "requires due") {
		t.Fatalf("repeat clear due error = %q", e.lastEdited(t).Text)
	}
	if e.bot.getEditState(555) == nil {
		t.Fatal("edit state lost after store error")
	}
	e.say(t, "20.12 10:00")
	if e.bot.getEditState(555) != nil {
		t.Fatal("edit state not cleared after retry")
	}
	gotDaily, _ := e.st.GetTask(dailyTask.ID)
	if gotDaily.DueAt == nil || !gotDaily.DueAt.Equal(mskAt(t, 2026, 12, 20, 10, 0)) {
		t.Fatalf("daily task due = %+v", gotDaily.DueAt)
	}
}

func TestEditEventFieldsAndChoices(t *testing.T) {
	e := newEnv(t, 555)
	start := mskAt(t, 2026, 12, 15, 10, 0)
	end := mskAt(t, 2026, 12, 15, 11, 0)
	ev, err := e.st.CreateEvent(store.EventInput{
		Title: "Исходное событие", StartAt: start, EndAt: &end, RemindBeforeMinutes: ptrInt(15), Repeat: "daily",
	}, e.now)
	if err != nil {
		t.Fatal(err)
	}
	const msgID = 71
	e.press(t, msgID, fmt.Sprintf("card:e:%d:week", ev.ID))

	// Title and notes.
	e.press(t, msgID, fmt.Sprintf("ed:e:%d:title:week", ev.ID))
	if !strings.Contains(e.lastEdited(t).Text, "Введите новое название события") {
		t.Fatalf("event title prompt = %q", e.lastEdited(t).Text)
	}
	e.say(t, "Терапевт")
	if !strings.Contains(e.lastEdited(t).Text, "🗓 <b>Терапевт</b>") {
		t.Fatalf("event after title = %q", e.lastEdited(t).Text)
	}
	e.press(t, msgID, fmt.Sprintf("ed:e:%d:notes:week", ev.ID))
	e.say(t, "взять полис")
	if !strings.Contains(e.lastEdited(t).Text, "📝 Заметка: взять полис") {
		t.Fatalf("event after notes = %q", e.lastEdited(t).Text)
	}
	e.press(t, msgID, fmt.Sprintf("ed:e:%d:notes:week", ev.ID))
	e.say(t, "убрать")
	if !strings.Contains(e.lastEdited(t).Text, "📝 Заметка: —") {
		t.Fatalf("event notes not cleared = %q", e.lastEdited(t).Text)
	}

	// Start timed (must stay before the existing end).
	e.press(t, msgID, fmt.Sprintf("ed:e:%d:start:week", ev.ID))
	if !strings.Contains(e.lastEdited(t).Text, "Введите новое начало события") {
		t.Fatalf("start prompt = %q", e.lastEdited(t).Text)
	}
	e.say(t, "15.12 09:00")
	if !strings.Contains(e.lastEdited(t).Text, "📅 Когда: 15 декабря 2026, 09:00–11:00") {
		t.Fatalf("event after start = %q", e.lastEdited(t).Text)
	}
	// End change, then clear end.
	e.press(t, msgID, fmt.Sprintf("ed:e:%d:end:week", ev.ID))
	e.say(t, "15.12 12:00")
	if !strings.Contains(e.lastEdited(t).Text, "📅 Когда: 15 декабря 2026, 09:00–12:00") {
		t.Fatalf("event after end = %q", e.lastEdited(t).Text)
	}
	e.press(t, msgID, fmt.Sprintf("ed:e:%d:end:week", ev.ID))
	e.say(t, "убрать")
	if !strings.Contains(e.lastEdited(t).Text, "📅 Когда: 15 декабря 2026, 09:00") || strings.Contains(e.lastEdited(t).Text, "09:00–") {
		t.Fatalf("event after clear end = %q", e.lastEdited(t).Text)
	}
	gotEv, _ := e.st.GetEvent(ev.ID)
	if gotEv.EndAt != nil {
		t.Fatalf("end not cleared: %v", gotEv.EndAt)
	}

	// Date-only start makes the event all-day; reminder shifts relative to midnight.
	e.press(t, msgID, fmt.Sprintf("ed:e:%d:start:week", ev.ID))
	e.say(t, "20.12")
	if !strings.Contains(e.lastEdited(t).Text, "📅 Когда: 20 декабря 2026 · весь день") {
		t.Fatalf("all-day event = %q", e.lastEdited(t).Text)
	}
	gotEv, _ = e.st.GetEvent(ev.ID)
	if !gotEv.AllDay || !gotEv.StartAt.Equal(mskAt(t, 2026, 12, 20, 0, 0)) {
		t.Fatalf("stored all-day event = %+v", gotEv)
	}
	rem, _ := e.st.PendingEventReminder(ev.ID)
	if rem == nil || !rem.FireAt.Equal(mskAt(t, 2026, 12, 19, 23, 45)) {
		t.Fatalf("all-day reminder = %+v", rem)
	}

	// Timed start switches all_day back off.
	e.press(t, msgID, fmt.Sprintf("ed:e:%d:start:week", ev.ID))
	e.say(t, "21.12 10:00")
	if !strings.Contains(e.lastEdited(t).Text, "📅 Когда: 21 декабря 2026, 10:00") {
		t.Fatalf("timed event again = %q", e.lastEdited(t).Text)
	}
	gotEv, _ = e.st.GetEvent(ev.ID)
	if gotEv.AllDay || !gotEv.StartAt.Equal(mskAt(t, 2026, 12, 21, 10, 0)) {
		t.Fatalf("stored timed event = %+v", gotEv)
	}

	// Validation errors keep the dialog open.
	e.press(t, msgID, fmt.Sprintf("ed:e:%d:start:week", ev.ID))
	e.say(t, "13.12.2026 10:00")
	if !strings.Contains(e.lastEdited(t).Text, "Время уже прошло") {
		t.Fatalf("past start error = %q", e.lastEdited(t).Text)
	}
	e.say(t, "13.12.2026")
	if !strings.Contains(e.lastEdited(t).Text, "Дата уже прошла") {
		t.Fatalf("past date error = %q", e.lastEdited(t).Text)
	}
	if e.bot.getEditState(555) == nil {
		t.Fatal("edit state lost after start errors")
	}
	e.say(t, "21.12 10:00")
	if e.bot.getEditState(555) != nil {
		t.Fatal("edit state not cleared after valid start")
	}

	e.press(t, msgID, fmt.Sprintf("ed:e:%d:end:week", ev.ID))
	e.say(t, "21.12 09:00")
	if !strings.Contains(e.lastEdited(t).Text, "Не получилось") || !strings.Contains(e.lastEdited(t).Text, "after start") {
		t.Fatalf("end before start error = %q", e.lastEdited(t).Text)
	}
	if e.bot.getEditState(555) == nil {
		t.Fatal("edit state lost after end error")
	}
	e.say(t, "21.12 12:00")
	if !strings.Contains(e.lastEdited(t).Text, "📅 Когда: 21 декабря 2026, 10:00–12:00") {
		t.Fatalf("event after end retry = %q", e.lastEdited(t).Text)
	}

	// Repeat choice keyboard.
	e.press(t, msgID, fmt.Sprintf("ed:e:%d:repeat:week", ev.ID))
	choice := e.lastEdited(t)
	if !strings.Contains(choice.Text, "Выберите повтор") {
		t.Fatalf("repeat choice text = %q", choice.Text)
	}
	cbs := callbacksOf(t, choice.Markup)
	for _, want := range []string{
		fmt.Sprintf("set:e:%d:repeat:none:week", ev.ID),
		fmt.Sprintf("set:e:%d:repeat:daily:week", ev.ID),
		fmt.Sprintf("set:e:%d:repeat:weekly:week", ev.ID),
		fmt.Sprintf("set:e:%d:repeat:monthly:week", ev.ID),
		fmt.Sprintf("set:e:%d:repeat:yearly:week", ev.ID),
		fmt.Sprintf("card:e:%d:week", ev.ID),
	} {
		assertHasCallback(t, cbs, want)
	}
	if e.bot.getEditState(555) != nil {
		t.Fatal("choice keyboard must not set text edit state")
	}
	e.press(t, msgID, fmt.Sprintf("set:e:%d:repeat:none:week", ev.ID))
	if e.lastAnswer(t) != "Повтор изменён" || !strings.Contains(e.lastEdited(t).Text, "🔁 Повтор: нет") {
		t.Fatalf("repeat none: answer=%q card=%q", e.lastAnswer(t), e.lastEdited(t).Text)
	}
	gotEv, _ = e.st.GetEvent(ev.ID)
	if gotEv.Repeat != "" {
		t.Fatalf("repeat not cleared: %q", gotEv.Repeat)
	}
	e.press(t, msgID, fmt.Sprintf("ed:e:%d:repeat:week", ev.ID))
	e.press(t, msgID, fmt.Sprintf("set:e:%d:repeat:weekly:week", ev.ID))
	if !strings.Contains(e.lastEdited(t).Text, "🔁 Повтор: еженедельно") {
		t.Fatalf("repeat weekly card = %q", e.lastEdited(t).Text)
	}
	gotEv, _ = e.st.GetEvent(ev.ID)
	if gotEv.Repeat != "weekly" {
		t.Fatalf("repeat = %q", gotEv.Repeat)
	}

	// Reminder preset choice.
	e.press(t, msgID, fmt.Sprintf("ed:e:%d:remind:week", ev.ID))
	choice = e.lastEdited(t)
	if !strings.Contains(choice.Text, "Выберите, за сколько напоминать") {
		t.Fatalf("remind choice text = %q", choice.Text)
	}
	cbs = callbacksOf(t, choice.Markup)
	for _, want := range []string{
		fmt.Sprintf("set:e:%d:remind:none:week", ev.ID),
		fmt.Sprintf("set:e:%d:remind:5:week", ev.ID),
		fmt.Sprintf("set:e:%d:remind:15:week", ev.ID),
		fmt.Sprintf("set:e:%d:remind:30:week", ev.ID),
		fmt.Sprintf("set:e:%d:remind:60:week", ev.ID),
		fmt.Sprintf("set:e:%d:remind:120:week", ev.ID),
		fmt.Sprintf("set:e:%d:remind:1440:week", ev.ID),
	} {
		assertHasCallback(t, cbs, want)
	}
	e.press(t, msgID, fmt.Sprintf("set:e:%d:remind:none:week", ev.ID))
	if e.lastAnswer(t) != "Напоминание изменено" || !strings.Contains(e.lastEdited(t).Text, "🔔 Напоминание: нет") {
		t.Fatalf("remind none: answer=%q card=%q", e.lastAnswer(t), e.lastEdited(t).Text)
	}
	if rem, _ := e.st.PendingEventReminder(ev.ID); rem != nil {
		t.Fatalf("reminder still pending: %+v", rem)
	}
	e.press(t, msgID, fmt.Sprintf("ed:e:%d:remind:week", ev.ID))
	e.press(t, msgID, fmt.Sprintf("set:e:%d:remind:60:week", ev.ID))
	if !strings.Contains(e.lastEdited(t).Text, "🔔 Напоминание: за 1 ч") {
		t.Fatalf("remind 60 card = %q", e.lastEdited(t).Text)
	}
	gotEv, _ = e.st.GetEvent(ev.ID)
	if gotEv.RemindBeforeMinutes == nil || *gotEv.RemindBeforeMinutes != 60 {
		t.Fatalf("event remind_before = %v", gotEv.RemindBeforeMinutes)
	}
	rem, _ = e.st.PendingEventReminder(ev.ID)
	if rem == nil || !rem.FireAt.Equal(mskAt(t, 2026, 12, 21, 9, 0)) {
		t.Fatalf("event reminder after choice = %+v", rem)
	}

	// Choice cancel returns to the card.
	e.press(t, msgID, fmt.Sprintf("ed:e:%d:remind:week", ev.ID))
	e.press(t, msgID, fmt.Sprintf("card:e:%d:week", ev.ID))
	if !strings.Contains(e.lastEdited(t).Text, "🗓 <b>Терапевт</b>") || e.bot.getEditState(555) != nil {
		t.Fatalf("choice cancel failed: %q", e.lastEdited(t).Text)
	}
}

func TestEditEventEndTimeOnlyUsesEventStartDay(t *testing.T) {
	e := newEnv(t, 555) // now = 2026-12-14 10:00 MSK
	now := e.now

	// Future event: "12:30" means the same day as the event start (20.12).
	futureStart := mskAt(t, 2026, 12, 20, 10, 0)
	futureEnd := mskAt(t, 2026, 12, 20, 11, 0)
	futureEv, err := e.st.CreateEvent(store.EventInput{Title: "Событие в будущем", StartAt: futureStart, EndAt: &futureEnd}, now)
	if err != nil {
		t.Fatal(err)
	}
	const msgID = 75
	e.press(t, msgID, fmt.Sprintf("card:e:%d:events", futureEv.ID))
	e.press(t, msgID, fmt.Sprintf("ed:e:%d:end:events", futureEv.ID))
	if got := e.lastEdited(t).Text; !strings.Contains(got, "в тот же день, что и начало") {
		t.Fatalf("end prompt hint = %q", got)
	}
	e.say(t, "12:30")
	card := e.lastEdited(t)
	if card.ParseMode != "HTML" || !strings.Contains(card.Text, "📅 Когда: 20 декабря 2026, 10:00–12:30") {
		t.Fatalf("event card after time-only end = %+v", card)
	}
	got, _ := e.st.GetEvent(futureEv.ID)
	if got.EndAt == nil || !got.EndAt.Equal(mskAt(t, 2026, 12, 20, 12, 30)) {
		t.Fatalf("stored end = %v", got.EndAt)
	}
	if e.bot.getEditState(555) != nil {
		t.Fatal("edit state not cleared")
	}

	// Event earlier today: "09:30" is after its 08:00 start even though it is
	// already in the past relative to now (10:01) — it must stay today.
	todayStart := mskAt(t, 2026, 12, 14, 8, 0)
	todayEnd := mskAt(t, 2026, 12, 14, 9, 0)
	todayEv, err := e.st.CreateEvent(store.EventInput{Title: "Утреннее событие", StartAt: todayStart, EndAt: &todayEnd}, now)
	if err != nil {
		t.Fatal(err)
	}
	e.press(t, msgID, fmt.Sprintf("card:e:%d:events", todayEv.ID))
	e.press(t, msgID, fmt.Sprintf("ed:e:%d:end:events", todayEv.ID))
	e.say(t, "09:30")
	got, _ = e.st.GetEvent(todayEv.ID)
	if got.EndAt == nil || !got.EndAt.Equal(mskAt(t, 2026, 12, 14, 9, 30)) {
		t.Fatalf("today end = %v, want 14.12 09:30", got.EndAt)
	}
	if !strings.Contains(e.lastEdited(t).Text, "📅 Когда: 14 декабря 2026, 08:00–09:30") {
		t.Fatalf("today card = %q", e.lastEdited(t).Text)
	}

	// Event tomorrow: "11:30" must be tomorrow, not today.
	tomorrowStart := mskAt(t, 2026, 12, 15, 10, 0)
	tomorrowEnd := mskAt(t, 2026, 12, 15, 11, 0)
	tomorrowEv, err := e.st.CreateEvent(store.EventInput{Title: "Завтрашнее событие", StartAt: tomorrowStart, EndAt: &tomorrowEnd}, now)
	if err != nil {
		t.Fatal(err)
	}
	e.press(t, msgID, fmt.Sprintf("card:e:%d:events", tomorrowEv.ID))
	e.press(t, msgID, fmt.Sprintf("ed:e:%d:end:events", tomorrowEv.ID))
	e.say(t, "в 11:30")
	got, _ = e.st.GetEvent(tomorrowEv.ID)
	if got.EndAt == nil || !got.EndAt.Equal(mskAt(t, 2026, 12, 15, 11, 30)) {
		t.Fatalf("tomorrow end = %v, want 15.12 11:30", got.EndAt)
	}

	// Time before start on the same day is rejected and keeps the dialog open.
	e.press(t, msgID, fmt.Sprintf("ed:e:%d:end:events", futureEv.ID))
	e.say(t, "09:00")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "Не получилось") || !strings.Contains(got, "after start") {
		t.Fatalf("before start error = %q", got)
	}
	if e.bot.getEditState(555) == nil {
		t.Fatal("edit state lost after invalid end")
	}
	e.say(t, "11:30")
	got, _ = e.st.GetEvent(futureEv.ID)
	if got.EndAt == nil || !got.EndAt.Equal(mskAt(t, 2026, 12, 20, 11, 30)) {
		t.Fatalf("end after retry = %v", got.EndAt)
	}
	if e.bot.getEditState(555) != nil {
		t.Fatal("edit state not cleared after valid end")
	}

	// Invalid clock value.
	e.press(t, msgID, fmt.Sprintf("ed:e:%d:end:events", futureEv.ID))
	e.say(t, "25:00")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "Не получилось") || !strings.Contains(got, "Некорректное время") {
		t.Fatalf("invalid clock error = %q", got)
	}
	e.say(t, "12:00")
	// All-day event: time-only end is rejected with a date hint.
	allDayStart := mskAt(t, 2026, 12, 20, 0, 0)
	allDayEv, err := e.st.CreateEvent(store.EventInput{Title: "Весь день", StartAt: allDayStart, AllDay: true}, now)
	if err != nil {
		t.Fatal(err)
	}
	e.press(t, msgID, fmt.Sprintf("card:e:%d:events", allDayEv.ID))
	e.press(t, msgID, fmt.Sprintf("ed:e:%d:end:events", allDayEv.ID))
	e.say(t, "12:00")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "Не получилось") || !strings.Contains(got, "укажите дату окончания") {
		t.Fatalf("all-day time-only end error = %q", got)
	}
	e.say(t, "25.12")
	got, _ = e.st.GetEvent(allDayEv.ID)
	if got.EndAt == nil || !got.EndAt.Equal(mskAt(t, 2026, 12, 25, 0, 0)) {
		t.Fatalf("all-day end = %v", got.EndAt)
	}
}

func TestEditReminderFieldsAndAttachedRestrictions(t *testing.T) {
	e := newEnv(t, 555)
	rem, err := e.st.CreateReminder("исходное напоминание", mskAt(t, 2026, 12, 14, 12, 0), e.now)
	if err != nil {
		t.Fatal(err)
	}
	const msgID = 72
	e.press(t, msgID, fmt.Sprintf("card:r:%d:today", rem.ID))
	e.press(t, msgID, fmt.Sprintf("ed:r:%d:text:today", rem.ID))
	if e.lastEdited(t).Text != "Введите новый текст напоминания:" {
		t.Fatalf("reminder text prompt = %q", e.lastEdited(t).Text)
	}
	e.say(t, "позвонить маме")
	if !strings.Contains(e.lastEdited(t).Text, "📝 <b>позвонить маме</b>") || !strings.Contains(e.lastEdited(t).Text, "⏰ <b>Напоминание #1</b>") || e.lastEdited(t).ParseMode != "HTML" {
		t.Fatalf("reminder card after text = %q", e.lastEdited(t).Text)
	}
	got, _ := e.st.GetReminder(rem.ID)
	if got.Text != "позвонить маме" {
		t.Fatalf("stored text = %q", got.Text)
	}

	// Time edit.
	e.press(t, msgID, fmt.Sprintf("ed:r:%d:time:today", rem.ID))
	if !strings.Contains(e.lastEdited(t).Text, "Введите новое время напоминания") {
		t.Fatalf("reminder time prompt = %q", e.lastEdited(t).Text)
	}
	e.say(t, "через 30 минут")
	if !strings.Contains(e.lastEdited(t).Text, "📅 Когда: 14 декабря 2026, 10:30") {
		t.Fatalf("reminder card after time = %q", e.lastEdited(t).Text)
	}
	got, _ = e.st.GetReminder(rem.ID)
	if !got.FireAt.Equal(mskAt(t, 2026, 12, 14, 10, 30)) || got.Status != store.ReminderPending {
		t.Fatalf("stored reminder = %+v", got)
	}

	// Time validation errors keep the dialog open.
	e.press(t, msgID, fmt.Sprintf("ed:r:%d:time:today", rem.ID))
	e.say(t, "сегодня 09:00")
	if !strings.Contains(e.lastEdited(t).Text, "Время уже прошло") {
		t.Fatalf("past reminder error = %q", e.lastEdited(t).Text)
	}
	e.say(t, "завтра")
	if !strings.Contains(e.lastEdited(t).Text, "Укажите время") {
		t.Fatalf("date-only reminder error = %q", e.lastEdited(t).Text)
	}
	if e.bot.getEditState(555) == nil {
		t.Fatal("edit state lost after time errors")
	}
	e.say(t, "завтра 09:00")
	got, _ = e.st.GetReminder(rem.ID)
	if !got.FireAt.Equal(mskAt(t, 2026, 12, 15, 9, 0)) {
		t.Fatalf("reminder after retry = %+v", got)
	}
	if e.bot.getEditState(555) != nil {
		t.Fatal("edit state not cleared after reminder time edit")
	}

	// Cancel via inline button.
	e.press(t, msgID, fmt.Sprintf("ed:r:%d:time:today", rem.ID))
	e.press(t, msgID, fmt.Sprintf("card:r:%d:today", rem.ID))
	if e.bot.getEditState(555) != nil || !strings.Contains(e.lastEdited(t).Text, "⏰ <b>Напоминание #1</b>") {
		t.Fatalf("reminder inline cancel failed: %q", e.lastEdited(t).Text)
	}

	// Attached reminder: text is read-only, time edit syncs task.remind_at.
	due := mskAt(t, 2026, 12, 14, 18, 0)
	remindAt := mskAt(t, 2026, 12, 14, 17, 0)
	task, err := e.st.CreateTask(store.TaskInput{Title: "Задача с напоминанием", DueAt: &due, RemindAt: &remindAt}, e.now)
	if err != nil {
		t.Fatal(err)
	}
	taskRem, _ := e.st.PendingTaskReminder(task.ID)
	const msg2 = 73
	e.press(t, msg2, fmt.Sprintf("card:r:%d:today", taskRem.ID))
	e.press(t, msg2, fmt.Sprintf("ed:r:%d:text:today", taskRem.ID))
	if e.lastAnswer(t) != "Текст привязанного напоминания меняется в задаче или событии" {
		t.Fatalf("attached text edit answer = %q", e.lastAnswer(t))
	}
	if e.bot.getEditState(555) != nil {
		t.Fatal("attached text edit must not set state")
	}
	e.press(t, msg2, fmt.Sprintf("ed:r:%d:time:today", taskRem.ID))
	e.say(t, "через 10 минут")
	gotTask, _ := e.st.GetTask(task.ID)
	if gotTask.RemindAt == nil || !gotTask.RemindAt.Equal(mskAt(t, 2026, 12, 14, 10, 10)) {
		t.Fatalf("task remind_at not synced: %+v", gotTask.RemindAt)
	}
	gotRem, _ := e.st.GetReminder(taskRem.ID)
	if !gotRem.FireAt.Equal(mskAt(t, 2026, 12, 14, 10, 10)) {
		t.Fatalf("attached reminder fire = %v", gotRem.FireAt)
	}
	if !strings.Contains(e.lastEdited(t).Text, "📅 Когда: 14 декабря 2026, 10:10") {
		t.Fatalf("attached reminder card = %q", e.lastEdited(t).Text)
	}
}

func TestChoiceSetErrorsAndInvalidEdits(t *testing.T) {
	e := newEnv(t, 555)
	undated, _ := e.st.CreateTask(store.TaskInput{Title: "Без срока"}, e.now)
	const msgID = 74
	e.press(t, msgID, fmt.Sprintf("card:t:%d:todo", undated.ID))
	e.press(t, msgID, fmt.Sprintf("ed:t:%d:repeat:todo", undated.ID))
	choice := e.lastEdited(t)
	if !strings.Contains(choice.Text, "Выберите повтор") {
		t.Fatalf("task repeat choice = %q", choice.Text)
	}
	cbs := callbacksOf(t, choice.Markup)
	for _, want := range []string{
		fmt.Sprintf("set:t:%d:repeat:none:todo", undated.ID),
		fmt.Sprintf("set:t:%d:repeat:daily:todo", undated.ID),
		fmt.Sprintf("set:t:%d:repeat:weekly:todo", undated.ID),
		fmt.Sprintf("set:t:%d:repeat:monthly:todo", undated.ID),
		fmt.Sprintf("set:t:%d:repeat:yearly:todo", undated.ID),
	} {
		assertHasCallback(t, cbs, want)
	}
	// Repeat without a deadline fails and shows an error with a back button.
	e.press(t, msgID, fmt.Sprintf("set:t:%d:repeat:daily:todo", undated.ID))
	if !strings.Contains(e.lastAnswer(t), "Ошибка") {
		t.Fatalf("answer = %q", e.lastAnswer(t))
	}
	if !strings.Contains(e.lastEdited(t).Text, "Не получилось") || !strings.Contains(e.lastEdited(t).Text, "requires due") {
		t.Fatalf("set repeat error text = %q", e.lastEdited(t).Text)
	}
	assertHasCallback(t, e.lastEditedCallbacks(t), fmt.Sprintf("card:t:%d:todo", undated.ID))
	got, _ := e.st.GetTask(undated.ID)
	if got.Repeat != "" {
		t.Fatalf("repeat changed despite error: %q", got.Repeat)
	}

	// Repeat works when the task has a deadline.
	due := mskAt(t, 2026, 12, 15, 10, 0)
	dated, _ := e.st.CreateTask(store.TaskInput{Title: "Со сроком", DueAt: &due}, e.now)
	e.press(t, msgID, fmt.Sprintf("card:t:%d:todo", dated.ID))
	e.press(t, msgID, fmt.Sprintf("ed:t:%d:repeat:todo", dated.ID))
	e.press(t, msgID, fmt.Sprintf("set:t:%d:repeat:daily:todo", dated.ID))
	if e.lastAnswer(t) != "Повтор изменён" || !strings.Contains(e.lastEdited(t).Text, "Повтор: ежедневно") {
		t.Fatalf("set repeat: answer=%q card=%q", e.lastAnswer(t), e.lastEdited(t).Text)
	}
	gotDated, _ := e.st.GetTask(dated.ID)
	if gotDated.Repeat != "daily" {
		t.Fatalf("repeat not saved: %q", gotDated.Repeat)
	}
	e.press(t, msgID, fmt.Sprintf("ed:t:%d:repeat:todo", dated.ID))
	e.press(t, msgID, fmt.Sprintf("set:t:%d:repeat:none:todo", dated.ID))
	if !strings.Contains(e.lastEdited(t).Text, "Повтор: нет") {
		t.Fatalf("repeat none card = %q", e.lastEdited(t).Text)
	}

	// Editing missing entity or unknown field gives a clear answer.
	e.press(t, msgID, "ed:t:999:title:todo")
	if e.lastAnswer(t) != "Запись не найдена" || e.bot.getEditState(555) != nil {
		t.Fatalf("missing edit: answer=%q state=%+v", e.lastAnswer(t), e.bot.getEditState(555))
	}
	e.press(t, msgID, fmt.Sprintf("ed:t:%d:bogus:todo", undated.ID))
	if e.lastAnswer(t) != "Неизвестное поле" || e.bot.getEditState(555) != nil {
		t.Fatalf("unknown field: answer=%q state=%+v", e.lastAnswer(t), e.bot.getEditState(555))
	}
}
