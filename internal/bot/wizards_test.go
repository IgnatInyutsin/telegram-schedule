package bot

import (
	"strings"
	"testing"
)

func TestTaskWizardConstructorButtonsInputsAndSave(t *testing.T) {
	e := newEnv(t, 555)

	e.say(t, btnAdd)
	e.say(t, btnAddTask)
	e.say(t, "Встреча с врачом")
	preview := e.lastSent(t)
	if preview.ParseMode != "HTML" {
		t.Fatalf("task preview parse mode = %q", preview.ParseMode)
	}
	for _, want := range []string{"📝 <b>Новое задание</b>", "Название: <b>Встреча с врачом</b>", "📅 Срок: <i>не задан</i>", "⏰ Напоминание: нет", "🔁 Повтор: нет", "🏷 Приоритет: ⚪ обычный"} {
		if !strings.Contains(preview.Text, want) {
			t.Fatalf("task preview missing %q:\n%s", want, preview.Text)
		}
	}
	msgID := preview.MessageID
	assertHasCallback(t, e.lastSentCallbacks(t), "twiz:save")

	// Due date via buttons: tomorrow, date-only (end of day).
	e.press(t, msgID, "twiz:field:due")
	if got := e.lastEdited(t).Text; got != "Выберите срок задачи:" {
		t.Fatalf("due choice text = %q", got)
	}
	for _, want := range []string{"twiz:date:today", "twiz:date:tomorrow", "twiz:date:after", "twiz:input:date", "twiz:due:none", "twiz:back"} {
		assertHasCallback(t, e.lastEditedCallbacks(t), want)
	}
	e.press(t, msgID, "twiz:date:tomorrow")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "📅 Срок: 15 декабря 2026 (до конца дня)") {
		t.Fatalf("date-only due preview = %q", got)
	}
	// Time preset turns it into a timed deadline.
	e.press(t, msgID, "twiz:field:time")
	if got := e.lastEdited(t).Text; got != "Выберите время срока:" {
		t.Fatalf("time choice text = %q", got)
	}
	for _, want := range []string{"twiz:time:0900", "twiz:time:1800", "twiz:input:time", "twiz:time:dateonly"} {
		assertHasCallback(t, e.lastEditedCallbacks(t), want)
	}
	e.press(t, msgID, "twiz:time:1800")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "📅 Срок: 15 декабря 2026, 18:00") {
		t.Fatalf("timed due preview = %q", got)
	}

	// Reminder preset relative to the deadline.
	e.press(t, msgID, "twiz:field:remind")
	if got := e.lastEdited(t).Text; got != "Выберите напоминание:" {
		t.Fatalf("remind choice text = %q", got)
	}
	for _, want := range []string{"twiz:remind:none", "twiz:remind:15", "twiz:remind:60", "twiz:remind:1440", "twiz:input:remind"} {
		assertHasCallback(t, e.lastEditedCallbacks(t), want)
	}
	e.press(t, msgID, "twiz:remind:60")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "⏰ Напоминание: 15 декабря 2026, 17:00") {
		t.Fatalf("remind preview = %q", got)
	}

	// Repeat choice.
	e.press(t, msgID, "twiz:field:repeat")
	if got := e.lastEdited(t).Text; got != "Выберите повтор:" {
		t.Fatalf("repeat choice text = %q", got)
	}
	e.press(t, msgID, "twiz:repeat:daily")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "🔁 Повтор: ежедневно") {
		t.Fatalf("repeat preview = %q", got)
	}

	// Priority cycles normal -> important -> critical.
	e.press(t, msgID, "twiz:priority")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "🏷 Приоритет: 🟠 важный") {
		t.Fatalf("priority 1 preview = %q", got)
	}
	e.press(t, msgID, "twiz:priority")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "🏷 Приоритет: 🔴 критический") {
		t.Fatalf("priority 2 preview = %q", got)
	}

	// Notes and title text inputs edit the preview in place.
	e.press(t, msgID, "twiz:field:notes")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "Введите заметку к задаче") {
		t.Fatalf("notes prompt = %q", got)
	}
	e.say(t, "взять документы")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "📝 Заметка: взять документы") {
		t.Fatalf("preview after notes = %q", got)
	}
	e.press(t, msgID, "twiz:field:title")
	if got := e.lastEdited(t).Text; got != "Введите название задачи:" {
		t.Fatalf("title prompt = %q", got)
	}
	e.say(t, "Встреча с терапевтом")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "Название: <b>Встреча с терапевтом</b>") {
		t.Fatalf("preview after title = %q", got)
	}

	// Save.
	e.press(t, msgID, "twiz:save")
	if e.lastAnswer(t) != "Задача создана" || e.bot.getTaskWizard(555) != nil {
		t.Fatalf("save answer=%q wizard=%+v", e.lastAnswer(t), e.bot.getTaskWizard(555))
	}
	confirm := e.lastSent(t)
	if confirm.ParseMode != "HTML" || !strings.Contains(confirm.Text, "✅ Задача создана") || !strings.Contains(confirm.Text, "📝 <b>Встреча с терапевтом</b>") || !strings.Contains(string(confirm.Markup), btnToday) {
		t.Fatalf("confirm = %+v", confirm)
	}
	todos, _ := e.st.ListTodos()
	if len(todos) != 1 {
		t.Fatalf("todos = %+v", todos)
	}
	task := todos[0]
	if task.Title != "Встреча с терапевтом" || task.Notes != "взять документы" || task.DueAt == nil || !task.DueAt.Equal(mskAt(t, 2026, 12, 15, 18, 0)) || task.DueDateOnly || task.RemindAt == nil || !task.RemindAt.Equal(mskAt(t, 2026, 12, 15, 17, 0)) || task.Priority != 2 || task.Repeat != "daily" {
		t.Fatalf("created task = %+v", task)
	}
	rem, _ := e.st.PendingTaskReminder(task.ID)
	if rem == nil || !rem.FireAt.Equal(mskAt(t, 2026, 12, 15, 17, 0)) {
		t.Fatalf("task reminder = %+v", rem)
	}
}

func TestTaskWizardDateOnlyRepeatErrorsAndInputs(t *testing.T) {
	e := newEnv(t, 555)

	e.say(t, btnAdd)
	e.say(t, btnAddTask)
	e.say(t, "Купить хлеб")
	msgID := e.lastSent(t).MessageID

	// Repeat without a deadline is rejected with a notice and keeps state.
	e.press(t, msgID, "twiz:field:repeat")
	e.press(t, msgID, "twiz:repeat:daily")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "Сначала укажите срок") {
		t.Fatalf("repeat without due = %q", got)
	}
	if w := e.bot.getTaskWizard(555); w == nil || w.Repeat != "" || w.DueAt != nil {
		t.Fatalf("wizard after repeat error = %+v", w)
	}

	// Custom date input: past date rejected, then valid date-only.
	e.press(t, msgID, "twiz:field:due")
	e.press(t, msgID, "twiz:input:date")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "Введите дату") {
		t.Fatalf("date prompt = %q", got)
	}
	e.say(t, "13.12.2026")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "⚠️ Дата уже прошла") {
		t.Fatalf("past due error = %q", got)
	}
	if w := e.bot.getTaskWizard(555); w == nil || w.Awaiting != "date" {
		t.Fatalf("wizard after date error = %+v", w)
	}
	e.say(t, "25.12")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "📅 Срок: 25 декабря 2026 (до конца дня)") {
		t.Fatalf("date-only input preview = %q", got)
	}
	// Repeat works now.
	e.press(t, msgID, "twiz:field:repeat")
	e.press(t, msgID, "twiz:repeat:daily")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "🔁 Повтор: ежедневно") {
		t.Fatalf("repeat with due = %q", got)
	}
	// Removing due also clears repeat.
	e.press(t, msgID, "twiz:field:due")
	e.press(t, msgID, "twiz:due:none")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "📅 Срок: <i>не задан</i>") || !strings.Contains(got, "🔁 Повтор: нет") {
		t.Fatalf("due cleared = %q", got)
	}
	// Set date-only again and custom reminder time.
	e.press(t, msgID, "twiz:field:due")
	e.press(t, msgID, "twiz:date:after")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "📅 Срок: 16 декабря 2026 (до конца дня)") {
		t.Fatalf("after date = %q", got)
	}
	e.press(t, msgID, "twiz:field:remind")
	e.press(t, msgID, "twiz:input:remind")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "Введите время напоминания") {
		t.Fatalf("remind prompt = %q", got)
	}
	e.say(t, "сегодня 09:00")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "⚠️") || !strings.Contains(got, "прошло") {
		t.Fatalf("past remind error = %q", got)
	}
	if w := e.bot.getTaskWizard(555); w == nil || w.Awaiting != "remind" {
		t.Fatalf("wizard after remind error = %+v", w)
	}
	e.say(t, "через 2 часа")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "⏰ Напоминание: 14 декабря 2026, 12:00") {
		t.Fatalf("custom remind preview = %q", got)
	}
	// Back to timed due: set time, then date-only button.
	e.press(t, msgID, "twiz:field:time")
	e.press(t, msgID, "twiz:time:1000")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "📅 Срок: 16 декабря 2026, 10:00") {
		t.Fatalf("timed due from date-only = %q", got)
	}
	e.press(t, msgID, "twiz:field:time")
	e.press(t, msgID, "twiz:time:dateonly")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "📅 Срок: 16 декабря 2026 (до конца дня)") {
		t.Fatalf("time dateonly = %q", got)
	}
	// Save date-only task with repeat and custom reminder.
	e.press(t, msgID, "twiz:field:repeat")
	e.press(t, msgID, "twiz:repeat:weekly")
	e.press(t, msgID, "twiz:save")
	if e.bot.getTaskWizard(555) != nil {
		t.Fatal("wizard not cleared")
	}
	todos, _ := e.st.ListTodos()
	if len(todos) != 1 {
		t.Fatalf("todos = %+v", todos)
	}
	task := todos[0]
	if !task.DueDateOnly || task.DueAt == nil || task.DueAt.In(e.loc).Format("2006-01-02 15:04:05") != "2026-12-16 23:59:59" || task.RemindAt == nil || !task.RemindAt.Equal(mskAt(t, 2026, 12, 14, 12, 0)) || task.Repeat != "weekly" {
		t.Fatalf("date-only task = %+v", task)
	}

	// Cancel via reply button while editing text.
	e.say(t, btnAdd)
	e.say(t, btnAddTask)
	e.say(t, "Отменить меня")
	msgID = e.lastSent(t).MessageID
	e.press(t, msgID, "twiz:field:title")
	e.say(t, btnCancel)
	if got := e.lastText(t); got != "Создание задачи отменено." {
		t.Fatalf("cancel via reply = %q", got)
	}
	if e.bot.getTaskWizard(555) != nil {
		t.Fatal("task wizard not cleared by reply cancel")
	}
	if todos, _ := e.st.ListTodos(); len(todos) != 1 {
		t.Fatalf("task created on cancel: %+v", todos)
	}

	// Cancel via inline button.
	e.say(t, btnAdd)
	e.say(t, btnAddTask)
	e.say(t, "Вторая отмена")
	msgID = e.lastSent(t).MessageID
	e.press(t, msgID, "twiz:cancel")
	if got := e.lastText(t); got != "Создание задачи отменено." || e.bot.getTaskWizard(555) != nil {
		t.Fatalf("cancel inline = %q wizard=%+v", got, e.bot.getTaskWizard(555))
	}
}

func TestReminderWizardConstructorFlow(t *testing.T) {
	e := newEnv(t, 555)

	e.say(t, btnAdd)
	e.say(t, btnAddRemind)
	e.say(t, "позвонить")
	preview := e.lastSent(t)
	if preview.ParseMode != "HTML" {
		t.Fatalf("preview parse mode = %q", preview.ParseMode)
	}
	for _, want := range []string{"⏰ <b>Новое напоминание</b>", "📝 Текст: <b>позвонить</b>", "📅 Когда: <i>не выбрано — укажите дату и время</i>"} {
		if !strings.Contains(preview.Text, want) {
			t.Fatalf("preview missing %q:\n%s", want, preview.Text)
		}
	}
	cbs := e.lastSentCallbacks(t)
	if hasString(cbs, "rwiz:save") {
		t.Fatalf("save button must be absent without time: %v", cbs)
	}
	for _, want := range []string{"rwiz:cancel", "rwiz:field:text", "rwiz:field:date", "rwiz:field:time", "rwiz:quick:10", "rwiz:quick:30", "rwiz:quick:60"} {
		assertHasCallback(t, cbs, want)
	}
	msgID := preview.MessageID

	// Quick relative time.
	e.press(t, msgID, "rwiz:quick:10")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "📅 Когда: 14 декабря 2026, 10:10") {
		t.Fatalf("after quick = %q", got)
	}
	assertHasCallback(t, e.lastEditedCallbacks(t), "rwiz:save")

	// Date buttons preserve the existing time.
	e.press(t, msgID, "rwiz:field:date")
	if got := e.lastEdited(t).Text; got != "Выберите дату напоминания:" {
		t.Fatalf("date choice text = %q", got)
	}
	for _, want := range []string{"rwiz:date:today", "rwiz:date:tomorrow", "rwiz:date:after", "rwiz:input:date", "rwiz:back"} {
		assertHasCallback(t, e.lastEditedCallbacks(t), want)
	}
	e.press(t, msgID, "rwiz:date:tomorrow")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "📅 Когда: 15 декабря 2026, 10:10") {
		t.Fatalf("after date = %q", got)
	}

	// Time preset.
	e.press(t, msgID, "rwiz:field:time")
	if got := e.lastEdited(t).Text; got != "Выберите время напоминания:" {
		t.Fatalf("time choice text = %q", got)
	}
	for _, want := range []string{"rwiz:time:0900", "rwiz:time:1200", "rwiz:input:time", "rwiz:back"} {
		assertHasCallback(t, e.lastEditedCallbacks(t), want)
	}
	e.press(t, msgID, "rwiz:time:1200")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "📅 Когда: 15 декабря 2026, 12:00") {
		t.Fatalf("after time = %q", got)
	}

	// Edit text.
	e.press(t, msgID, "rwiz:field:text")
	if got := e.lastEdited(t).Text; got != "Введите текст напоминания:" {
		t.Fatalf("text prompt = %q", got)
	}
	assertHasCallback(t, e.lastEditedCallbacks(t), "rwiz:cancel")
	e.say(t, "выключить духовку")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "📝 Текст: <b>выключить духовку</b>") {
		t.Fatalf("after text = %q", got)
	}

	// Quick relative overrides date/time.
	e.press(t, msgID, "rwiz:quick:30")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "📅 Когда: 14 декабря 2026, 10:30") {
		t.Fatalf("after quick 30 = %q", got)
	}

	e.press(t, msgID, "rwiz:save")
	if e.lastAnswer(t) != "Напоминание создано" || e.bot.getReminderWizard(555) != nil {
		t.Fatalf("save answer=%q wizard=%+v", e.lastAnswer(t), e.bot.getReminderWizard(555))
	}
	confirm := e.lastSent(t)
	if confirm.ParseMode != "HTML" || !strings.Contains(confirm.Text, "✅ Напоминание создано") || !strings.Contains(confirm.Text, "⏰ <b>выключить духовку</b>") || !strings.Contains(confirm.Text, "📅 Когда: 14 декабря 2026, 10:30") || !strings.Contains(string(confirm.Markup), btnToday) {
		t.Fatalf("confirmation = %+v", confirm)
	}
	due, _ := e.st.DueReminders(mskAt(t, 2026, 12, 14, 10, 30))
	if len(due) != 1 || due[0].Text != "выключить духовку" {
		t.Fatalf("stored reminder = %+v", due)
	}
}

func TestReminderWizardTimeInputsAndCancel(t *testing.T) {
	e := newEnv(t, 555)

	e.say(t, btnAdd)
	e.say(t, btnAddRemind)
	e.say(t, "купить молоко")
	msgID := e.lastSent(t).MessageID

	// Date input errors and default future time.
	e.press(t, msgID, "rwiz:field:date")
	e.press(t, msgID, "rwiz:input:date")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "Введите дату") {
		t.Fatalf("date prompt = %q", got)
	}
	e.say(t, "13.12.2026")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "⚠️ Дата уже прошла") {
		t.Fatalf("past date error = %q", got)
	}
	if w := e.bot.getReminderWizard(555); w == nil || w.Awaiting != "date" {
		t.Fatalf("state after date error = %+v", w)
	}
	e.say(t, "20.12")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "📅 Когда: 20 декабря 2026, 09:00") {
		t.Fatalf("date input preview = %q", got)
	}

	// Time input errors.
	e.press(t, msgID, "rwiz:field:time")
	e.press(t, msgID, "rwiz:input:time")
	e.say(t, "25:00")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "⚠️ Некорректное время") {
		t.Fatalf("bad time error = %q", got)
	}
	if w := e.bot.getReminderWizard(555); w == nil || w.Awaiting != "time" {
		t.Fatalf("state after time error = %+v", w)
	}
	e.say(t, "11:00")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "📅 Когда: 20 декабря 2026, 11:00") {
		t.Fatalf("time input preview = %q", got)
	}

	// Choosing a past time today rolls to tomorrow when date is today.
	e.press(t, msgID, "rwiz:quick:60") // 11:00 today
	if got := e.lastEdited(t).Text; !strings.Contains(got, "📅 Когда: 14 декабря 2026, 11:00") {
		t.Fatalf("quick 60 preview = %q", got)
	}
	e.press(t, msgID, "rwiz:field:time")
	e.press(t, msgID, "rwiz:time:0900")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "📅 Когда: 15 декабря 2026, 09:00") {
		t.Fatalf("past time rollover = %q", got)
	}
	// Date today with an already passed time shows a notice.
	e.press(t, msgID, "rwiz:field:date")
	e.press(t, msgID, "rwiz:date:today")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "Время уже прошло") {
		t.Fatalf("past time date preview = %q", got)
	}

	// Inline cancel and reply cancel create nothing.
	e.press(t, msgID, "rwiz:cancel")
	if got := e.lastText(t); got != "Создание напоминания отменено." || e.bot.getReminderWizard(555) != nil {
		t.Fatalf("inline cancel = %q wizard=%+v", got, e.bot.getReminderWizard(555))
	}
	if due, _ := e.st.DueReminders(mskAt(t, 2026, 12, 20, 0, 0)); len(due) != 0 {
		t.Fatalf("reminder created on cancel: %+v", due)
	}

	e.say(t, btnAdd)
	e.say(t, btnAddRemind)
	e.say(t, "второе")
	msgID = e.lastSent(t).MessageID
	e.press(t, msgID, "rwiz:field:text")
	e.say(t, btnCancel)
	if got := e.lastText(t); got != "Создание напоминания отменено." || e.bot.getReminderWizard(555) != nil {
		t.Fatalf("reply cancel = %q wizard=%+v", got, e.bot.getReminderWizard(555))
	}
}
