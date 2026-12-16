package bot

import (
	"fmt"
	"strings"
	"testing"

	"github.com/ignat/telegram-schedule/internal/store"
)

func TestEventsMainMenuAndEmptyViews(t *testing.T) {
	e := newEnv(t, 555)
	e.say(t, "/help")
	markup := e.lastMarkup(t)
	for _, want := range []string{btnToday, btnUpcoming, btnEvents, btnAllEvents, btnTodo, btnAdd} {
		if !strings.Contains(markup, want) {
			t.Fatalf("main menu missing %q: %s", want, markup)
		}
	}

	e.say(t, btnEvents)
	if got := e.lastText(t); !strings.Contains(got, "📆 <b>События</b>") || !strings.Contains(got, "На ближайшие 7 дней событий нет.") {
		t.Fatalf("empty events view = %q", got)
	}
	if e.lastSent(t).ParseMode != "HTML" {
		t.Fatalf("events view parse mode = %q", e.lastSent(t).ParseMode)
	}
	if len(e.lastSentCallbacks(t)) != 0 {
		t.Fatalf("empty events view has callbacks: %v", e.lastSentCallbacks(t))
	}

	e.say(t, btnAllEvents)
	if got := e.lastText(t); !strings.Contains(got, "📋 <b>Все события</b>") || !strings.Contains(got, "Предстоящих событий нет.") {
		t.Fatalf("empty all events view = %q", got)
	}
	if e.lastSent(t).ParseMode != "HTML" {
		t.Fatalf("all events view parse mode = %q", e.lastSent(t).ParseMode)
	}
}

func TestEventWizardPhrasePreviewAndSave(t *testing.T) {
	e := newEnv(t, 555)

	e.say(t, btnAdd)
	e.say(t, btnAddEvent)
	if got := e.lastText(t); !strings.Contains(got, "Опишите событие") {
		t.Fatalf("event prompt = %q", got)
	}
	e.say(t, "завтра 10:00–11:30 врач")
	preview := e.lastSent(t)
	if preview.ParseMode != "HTML" {
		t.Fatalf("preview parse mode = %q", preview.ParseMode)
	}
	for _, want := range []string{
		"🗓 <b>Новое событие</b>",
		"Название: <b>врач</b>",
		"📅 Когда: 15 декабря 2026, 10:00–11:30",
		"⏱ Длительность: 1 ч 30 мин",
		"🔔 Напоминание: нет",
		"🔁 Повтор: нет",
		"📝 Заметка: —",
	} {
		if !strings.Contains(preview.Text, want) {
			t.Fatalf("preview missing %q:\n%s", want, preview.Text)
		}
	}
	cbs := e.lastSentCallbacks(t)
	for _, want := range []string{"wiz:save", "wiz:cancel", "wiz:field:title", "wiz:field:notes", "wiz:field:date", "wiz:field:time", "wiz:field:end", "wiz:allday", "wiz:field:remind", "wiz:field:repeat"} {
		assertHasCallback(t, cbs, want)
	}
	if e.bot.getAddState(555) != nil {
		t.Fatal("add state must be cleared when wizard starts")
	}
	if e.bot.getWizard(555) == nil {
		t.Fatal("wizard state missing")
	}

	// Save from preview.
	e.press(t, preview.MessageID, "wiz:save")
	if e.lastAnswer(t) != "Событие создано" {
		t.Fatalf("save answer = %q", e.lastAnswer(t))
	}
	if e.bot.getWizard(555) != nil {
		t.Fatal("wizard not cleared after save")
	}
	events, _ := e.st.ListEvents(mskAt(t, 2026, 12, 14, 0, 0), mskAt(t, 2026, 12, 16, 0, 0))
	if len(events) != 1 || events[0].Title != "врач" || !events[0].StartAt.Equal(mskAt(t, 2026, 12, 15, 10, 0)) || events[0].EndAt == nil || !events[0].EndAt.Equal(mskAt(t, 2026, 12, 15, 11, 30)) || events[0].AllDay {
		t.Fatalf("created event = %+v", events)
	}
	confirm := e.lastSent(t)
	if confirm.ParseMode != "HTML" || !strings.Contains(confirm.Text, "✅ Событие создано") || !strings.Contains(confirm.Text, "🗓 <b>врач</b>") || !strings.Contains(confirm.Text, "📅 Когда: 15 декабря 2026, 10:00–11:30") {
		t.Fatalf("confirmation = %+v", confirm)
	}
	if !strings.Contains(string(confirm.Markup), btnEvents) || !strings.Contains(string(confirm.Markup), btnTodo) {
		t.Fatalf("confirmation must restore main menu: %s", confirm.Markup)
	}

	// All-day range phrase.
	e.say(t, btnAdd)
	e.say(t, btnAddEvent)
	e.say(t, "с 20.12 по 25.12 отпуск")
	preview = e.lastSent(t)
	if !strings.Contains(preview.Text, "Название: <b>отпуск</b>") || !strings.Contains(preview.Text, "📅 Когда: 20–25 декабря 2026 · весь день") {
		t.Fatalf("all-day preview = %q", preview.Text)
	}
	assertHasCallback(t, e.lastSentCallbacks(t), "wiz:allday")
	e.press(t, preview.MessageID, "wiz:save")
	events, _ = e.st.ListEvents(mskAt(t, 2026, 12, 14, 0, 0), mskAt(t, 2026, 12, 27, 0, 0))
	var allDay *store.Event
	for _, ev := range events {
		if ev.Title == "отпуск" {
			allDay = ev
		}
	}
	if allDay == nil || !allDay.AllDay || !allDay.StartAt.Equal(mskAt(t, 2026, 12, 20, 0, 0)) || allDay.EndAt == nil || !allDay.EndAt.Equal(mskAt(t, 2026, 12, 26, 0, 0)) {
		t.Fatalf("all-day event = %+v (all: %+v)", allDay, events)
	}
	if got := e.lastText(t); !strings.Contains(got, "📅 Когда: 20–25 декабря 2026 · весь день") || !strings.Contains(got, "⏱ Длительность: 6 дн") {
		t.Fatalf("all-day confirmation = %q", got)
	}

	// Repeating phrase.
	e.say(t, btnAdd)
	e.say(t, btnAddEvent)
	e.say(t, "еженедельно в пятницу 18:00 планёрка")
	preview = e.lastSent(t)
	if !strings.Contains(preview.Text, "📅 Когда: 18 декабря 2026, 18:00") || !strings.Contains(preview.Text, "🔁 Повтор: еженедельно") {
		t.Fatalf("repeat preview = %q", preview.Text)
	}
	e.press(t, preview.MessageID, "wiz:save")
	events, _ = e.st.ListEvents(mskAt(t, 2026, 12, 18, 0, 0), mskAt(t, 2026, 12, 19, 0, 0))
	if len(events) != 1 || events[0].Repeat != "weekly" || !events[0].StartAt.Equal(mskAt(t, 2026, 12, 18, 18, 0)) {
		t.Fatalf("repeat event = %+v", events)
	}

	// Cancel via inline button leaves nothing created.
	before, _ := e.st.ListEventsAll(mskAt(t, 2026, 12, 14, 0, 0), nil, true)
	e.say(t, btnAdd)
	e.say(t, btnAddEvent)
	e.say(t, "завтра 12:00 отменить меня")
	preview = e.lastSent(t)
	e.press(t, preview.MessageID, "wiz:cancel")
	if got := e.lastText(t); got != "Создание события отменено." {
		t.Fatalf("cancel text = %q", got)
	}
	if e.bot.getWizard(555) != nil {
		t.Fatal("wizard not cleared on cancel")
	}
	after, _ := e.st.ListEventsAll(mskAt(t, 2026, 12, 14, 0, 0), nil, true)
	if len(after) != len(before) {
		t.Fatalf("event created on cancel: before=%d after=%d", len(before), len(after))
	}
}

func TestEventWizardConstructorButtonsAndInputs(t *testing.T) {
	e := newEnv(t, 555)

	e.say(t, btnAdd)
	e.say(t, btnAddEvent)
	e.say(t, "Встреча с врачом")
	preview := e.lastSent(t)
	if !strings.Contains(preview.Text, "<i>не выбрано — укажите дату и время</i>") {
		t.Fatalf("title-only preview = %q", preview.Text)
	}
	cbs := e.lastSentCallbacks(t)
	if hasString(cbs, "wiz:save") {
		t.Fatalf("save button must be absent without start: %v", cbs)
	}
	msgID := preview.MessageID

	// Choose date via buttons.
	e.press(t, msgID, "wiz:field:date")
	if got := e.lastEdited(t).Text; got != "Выберите дату события:" {
		t.Fatalf("date choice text = %q", got)
	}
	for _, want := range []string{"wiz:date:today", "wiz:date:tomorrow", "wiz:date:after", "wiz:input:date", "wiz:back"} {
		assertHasCallback(t, e.lastEditedCallbacks(t), want)
	}
	e.press(t, msgID, "wiz:date:tomorrow")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "📅 Когда: 15 декабря 2026 · весь день") {
		t.Fatalf("after date = %q", got)
	}
	if e.lastEdited(t).ParseMode != "HTML" {
		t.Fatalf("preview edit parse mode = %q", e.lastEdited(t).ParseMode)
	}
	assertHasCallback(t, e.lastEditedCallbacks(t), "wiz:save")

	// Choose time via preset.
	e.press(t, msgID, "wiz:field:time")
	if got := e.lastEdited(t).Text; got != "Выберите время события:" {
		t.Fatalf("time choice text = %q", got)
	}
	for _, want := range []string{"wiz:time:0900", "wiz:time:1000", "wiz:time:1200", "wiz:time:allday", "wiz:input:time"} {
		assertHasCallback(t, e.lastEditedCallbacks(t), want)
	}
	e.press(t, msgID, "wiz:time:1000")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "📅 Когда: 15 декабря 2026, 10:00") {
		t.Fatalf("after time = %q", got)
	}

	// End via duration preset.
	e.press(t, msgID, "wiz:field:end")
	if got := e.lastEdited(t).Text; got != "Выберите окончание события:" {
		t.Fatalf("end choice text = %q", got)
	}
	for _, want := range []string{"wiz:end:none", "wiz:end:30", "wiz:end:60", "wiz:end:120", "wiz:input:end"} {
		assertHasCallback(t, e.lastEditedCallbacks(t), want)
	}
	e.press(t, msgID, "wiz:end:60")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "📅 Когда: 15 декабря 2026, 10:00–11:00") || !strings.Contains(got, "⏱ Длительность: 1 ч") {
		t.Fatalf("after end duration = %q", got)
	}

	// Reminder preset.
	e.press(t, msgID, "wiz:field:remind")
	if got := e.lastEdited(t).Text; got != "Выберите напоминание:" {
		t.Fatalf("remind choice text = %q", got)
	}
	e.press(t, msgID, "wiz:remind:15")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "🔔 Напоминание: за 15 мин") {
		t.Fatalf("after remind = %q", got)
	}

	// Repeat choice.
	e.press(t, msgID, "wiz:field:repeat")
	if got := e.lastEdited(t).Text; got != "Выберите повтор:" {
		t.Fatalf("repeat choice text = %q", got)
	}
	e.press(t, msgID, "wiz:repeat:weekly")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "🔁 Повтор: еженедельно") {
		t.Fatalf("after repeat = %q", got)
	}

	// Title and notes text inputs edit the preview message in place.
	e.press(t, msgID, "wiz:field:title")
	if got := e.lastEdited(t).Text; got != "Введите название события:" {
		t.Fatalf("title prompt = %q", got)
	}
	assertHasCallback(t, e.lastEditedCallbacks(t), "wiz:cancel")
	e.say(t, "Встреча с терапевтом")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "Название: <b>Встреча с терапевтом</b>") {
		t.Fatalf("preview after title input = %q", got)
	}
	e.press(t, msgID, "wiz:field:notes")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "Введите заметку") {
		t.Fatalf("notes prompt = %q", got)
	}
	e.say(t, "взять документы")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "📝 Заметка: взять документы") {
		t.Fatalf("preview after notes input = %q", got)
	}

	// Save and verify all fields.
	e.press(t, msgID, "wiz:save")
	if e.bot.getWizard(555) != nil {
		t.Fatal("wizard not cleared")
	}
	events, _ := e.st.ListEvents(mskAt(t, 2026, 12, 15, 0, 0), mskAt(t, 2026, 12, 16, 0, 0))
	if len(events) != 1 {
		t.Fatalf("events = %+v", events)
	}
	ev := events[0]
	if ev.Title != "Встреча с терапевтом" || ev.Notes != "взять документы" || !ev.StartAt.Equal(mskAt(t, 2026, 12, 15, 10, 0)) || ev.EndAt == nil || !ev.EndAt.Equal(mskAt(t, 2026, 12, 15, 11, 0)) || ev.AllDay || ev.RemindBeforeMinutes == nil || *ev.RemindBeforeMinutes != 15 || ev.Repeat != "weekly" {
		t.Fatalf("created event = %+v", ev)
	}
	rem, _ := e.st.PendingEventReminder(ev.ID)
	if rem == nil || !rem.FireAt.Equal(mskAt(t, 2026, 12, 15, 9, 45)) {
		t.Fatalf("event reminder = %+v", rem)
	}
}

func TestEventWizardInputsAllDayRangeTogglesAndErrors(t *testing.T) {
	e := newEnv(t, 555)

	// All-day range through text inputs.
	e.say(t, btnAdd)
	e.say(t, btnAddEvent)
	e.say(t, "Конференция")
	msgID := e.lastSent(t).MessageID
	e.press(t, msgID, "wiz:field:date")
	e.press(t, msgID, "wiz:input:date")
	if !strings.Contains(e.lastEdited(t).Text, "Введите дату") {
		t.Fatalf("date input prompt = %q", e.lastEdited(t).Text)
	}
	// Past date error keeps input open.
	e.say(t, "13.12.2026")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "⚠️ Дата уже прошла") {
		t.Fatalf("past date error = %q", got)
	}
	if w := e.bot.getWizard(555); w == nil || w.Awaiting != "date" {
		t.Fatalf("wizard state after date error = %+v", w)
	}
	e.say(t, "20.12")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "📅 Когда: 20 декабря 2026 · весь день") {
		t.Fatalf("all-day date = %q", got)
	}
	e.press(t, msgID, "wiz:field:end")
	// All-day end choices differ from timed ones.
	if got := e.lastEdited(t).Text; got != "Выберите окончание события:" {
		t.Fatalf("all-day end choice text = %q", got)
	}
	cbs := e.lastEditedCallbacks(t)
	assertHasCallback(t, cbs, "wiz:end:oneday")
	assertHasCallback(t, cbs, "wiz:input:end")
	if hasString(cbs, "wiz:end:60") {
		t.Fatalf("all-day end has timed duration buttons: %v", cbs)
	}
	e.press(t, msgID, "wiz:input:end")
	if !strings.Contains(e.lastEdited(t).Text, "Введите дату окончания") {
		t.Fatalf("end date prompt = %q", e.lastEdited(t).Text)
	}
	e.say(t, "22.12")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "📅 Когда: 20–22 декабря 2026 · весь день") {
		t.Fatalf("all-day range preview = %q", got)
	}
	e.press(t, msgID, "wiz:save")
	events, _ := e.st.ListEvents(mskAt(t, 2026, 12, 20, 0, 0), mskAt(t, 2026, 12, 24, 0, 0))
	if len(events) != 1 || !events[0].AllDay || events[0].EndAt == nil || !events[0].EndAt.Equal(mskAt(t, 2026, 12, 23, 0, 0)) {
		t.Fatalf("all-day range event = %+v", events)
	}

	// Toggle all-day -> timed via wiz:allday, then edit custom time and end with errors.
	e.say(t, btnAdd)
	e.say(t, btnAddEvent)
	e.say(t, "20.12 весь день тест")
	msgID = e.lastSent(t).MessageID
	e.press(t, msgID, "wiz:allday")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "📅 Когда: 20 декабря 2026, 09:00") {
		t.Fatalf("toggle to timed = %q", got)
	}
	e.press(t, msgID, "wiz:field:time")
	e.press(t, msgID, "wiz:input:time")
	e.say(t, "25:00")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "⚠️ Некорректное время") {
		t.Fatalf("bad time error = %q", got)
	}
	if w := e.bot.getWizard(555); w == nil || w.Awaiting != "time" {
		t.Fatalf("wizard state after bad time = %+v", w)
	}
	e.say(t, "11:00")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "📅 Когда: 20 декабря 2026, 11:00") {
		t.Fatalf("custom time = %q", got)
	}
	e.press(t, msgID, "wiz:field:end")
	e.press(t, msgID, "wiz:input:end")
	e.say(t, "10:00")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "⚠️ Окончание должно быть позже начала") {
		t.Fatalf("end before start error = %q", got)
	}
	e.say(t, "12:30")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "📅 Когда: 20 декабря 2026, 11:00–12:30") {
		t.Fatalf("custom end = %q", got)
	}
	// Clear end.
	e.press(t, msgID, "wiz:end:none")
	if got := e.lastEdited(t).Text; !strings.Contains(got, "📅 Когда: 20 декабря 2026, 11:00") || strings.Contains(got, "11:00–") {
		t.Fatalf("end clear = %q", got)
	}
	// Cancel with bottom reply button while awaiting text.
	e.press(t, msgID, "wiz:field:title")
	e.say(t, btnCancel)
	if got := e.lastText(t); got != "Создание события отменено." {
		t.Fatalf("cancel via reply button = %q", got)
	}
	if e.bot.getWizard(555) != nil {
		t.Fatal("wizard not cleared by reply cancel")
	}

	// Phrase validation errors keep the add dialog open for retry.
	e.say(t, btnAdd)
	e.say(t, btnAddEvent)
	e.say(t, "завтра 11:00–10:00 врач")
	if got := e.lastText(t); !strings.Contains(got, "Не понял") || !strings.Contains(got, "позже начала") {
		t.Fatalf("range error = %q", got)
	}
	if st := e.bot.getAddState(555); st == nil || st.Kind != kindEvent || st.Step != addStepInput {
		t.Fatalf("add state after phrase error = %+v", st)
	}
	e.say(t, "завтра 10:00 врач")
	if e.bot.getWizard(555) == nil || e.bot.getAddState(555) != nil {
		t.Fatalf("retry did not start wizard: wizard=%+v add=%+v", e.bot.getWizard(555), e.bot.getAddState(555))
	}
}

func TestEventViewsFormattingGroupingPaginationAndPagePreservation(t *testing.T) {
	e := newEnv(t, 555)
	now := e.now // 2026-12-14 10:00 MSK

	mustEvent := func(in store.EventInput) *store.Event {
		t.Helper()
		ev, err := e.st.CreateEvent(in, now)
		if err != nil {
			t.Fatal(err)
		}
		return ev
	}
	// Today event with escaping-sensitive title/notes, end, reminder and repeat.
	todayStart := mskAt(t, 2026, 12, 14, 18, 0)
	todayEnd := mskAt(t, 2026, 12, 14, 19, 0)
	evToday := mustEvent(store.EventInput{
		Title: "Врач <важно> &", Notes: "взять <b>полис</b> &", StartAt: todayStart, EndAt: &todayEnd,
		RemindBeforeMinutes: ptrInt(15), Repeat: "daily",
	})
	// Tomorrow two-day all-day event.
	evAllDay := mustEvent(store.EventInput{
		Title: "Отпуск", StartAt: mskAt(t, 2026, 12, 15, 0, 0), EndAt: ptrTime(mskAt(t, 2026, 12, 17, 0, 0)), AllDay: true,
	})
	// Event on the 20th (inside 7-day view), no end.
	evEvening := mustEvent(store.EventInput{Title: "Созвон", StartAt: mskAt(t, 2026, 12, 20, 10, 0)})
	// Event on the 21st (outside 7-day view, inside all events).
	evNextWeek := mustEvent(store.EventInput{Title: "Планёрка", StartAt: mskAt(t, 2026, 12, 21, 10, 0)})
	// Past and cancelled are excluded from both views.
	mustEvent(store.EventInput{Title: "Прошлое", StartAt: mskAt(t, 2026, 12, 13, 9, 0)})
	cancelled := mustEvent(store.EventInput{Title: "Отменённое", StartAt: mskAt(t, 2026, 12, 15, 10, 0)})
	if _, err := e.st.CancelEvent(cancelled.ID, now); err != nil {
		t.Fatal(err)
	}

	e.say(t, btnEvents)
	view := e.lastSent(t)
	if view.ParseMode != "HTML" {
		t.Fatalf("events view parse mode = %q", view.ParseMode)
	}
	text := view.Text
	for _, want := range []string{
		"📆 <b>События</b> · 14–20 декабря 2026",
		"📅 <b>Сегодня, 14 декабря (пн)</b>",
		"🕒 18:00–19:00 · <b>Врач &lt;важно&gt; &amp;</b>",
		"⏱ 1 ч · 🔔 за 15 мин и в начале · 🔁 ежедневно",
		"📝 <i>взять &lt;b&gt;полис&lt;/b&gt; &amp;</i>",
		"📅 <b>Завтра, 15 декабря (вт)</b>",
		"🌞 15–16 декабря · <b>Отпуск</b>",
		"⏱ 2 дн",
		"📅 <b>20 декабря (вс)</b>",
		"🕒 10:00 · <b>Созвон</b>",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("events view missing %q:\n%s", want, text)
		}
	}
	for _, unwanted := range []string{"Прошлое", "Отменённое", "Планёрка", "Врач <важно>"} {
		if strings.Contains(text, unwanted) {
			t.Fatalf("events view unexpectedly contains %q:\n%s", unwanted, text)
		}
	}
	cbs := e.lastSentCallbacks(t)
	for _, want := range []string{
		fmt.Sprintf("card:e:%d:events", evToday.ID),
		fmt.Sprintf("card:e:%d:events", evAllDay.ID),
		fmt.Sprintf("card:e:%d:events", evEvening.ID),
	} {
		assertHasCallback(t, cbs, want)
	}
	if hasString(cbs, fmt.Sprintf("card:e:%d:events", evNextWeek.ID)) {
		t.Fatalf("event outside 7-day view in callbacks: %v", cbs)
	}

	// Open card from events view: HTML card, escaped title/notes, back returns to events view.
	previewID := view.MessageID
	e.press(t, previewID, fmt.Sprintf("card:e:%d:events", evToday.ID))
	card := e.lastEdited(t)
	if card.ParseMode != "HTML" {
		t.Fatalf("event card parse mode = %q", card.ParseMode)
	}
	if !strings.Contains(card.Text, "🗓 <b>Врач &lt;важно&gt; &amp;</b>") || !strings.Contains(card.Text, "📅 Когда: 14 декабря 2026, 18:00–19:00") || !strings.Contains(card.Text, "⏱ Длительность: 1 ч") || !strings.Contains(card.Text, "📝 Заметка: взять &lt;b&gt;полис&lt;/b&gt; &amp;") || !strings.Contains(card.Text, "🔔 Напоминание: за 15 мин") || !strings.Contains(card.Text, "🔁 Повтор: ежедневно") || !strings.Contains(card.Text, "📌 Статус: запланировано") {
		t.Fatalf("event card = %q", card.Text)
	}
	assertHasCallback(t, e.lastEditedCallbacks(t), "nav:events")
	e.press(t, previewID, "nav:events")
	if e.lastEdited(t).ParseMode != "HTML" || !strings.Contains(e.lastEdited(t).Text, "📆 <b>События</b> · 14–20 декабря 2026") {
		t.Fatalf("back to events = %+v", e.lastEdited(t))
	}

	// Add many future events so "all events" needs pagination.
	futureIDs := make([]int64, 0, 10)
	for i := 0; i < 10; i++ {
		start := mskAt(t, 2027, 1, 3+i, 12, 0)
		ev := mustEvent(store.EventInput{Title: fmt.Sprintf("Будущее %02d", i+1), StartAt: start})
		futureIDs = append(futureIDs, ev.ID)
	}

	e.say(t, btnAllEvents)
	all := e.lastSent(t)
	if all.ParseMode != "HTML" || !strings.HasPrefix(all.Text, "📋 <b>Все события</b> · страница 1 из 2 (всего 14)") {
		t.Fatalf("all events page 1 header = %q", all.Text)
	}
	// Page 1 has 8 events: today, 15.12, 20.12, 21.12, then 2027 events 03..06.
	if !strings.Contains(all.Text, "🕒 12:00 · <b>Будущее 04</b>") || strings.Contains(all.Text, "Будущее 05") {
		t.Fatalf("all events page 1 content = %q", all.Text)
	}
	cbs = e.lastSentCallbacks(t)
	assertHasCallback(t, cbs, "nav:all_events_p2")
	if hasString(cbs, "nav:all_events") {
		t.Fatalf("page 1 has back button: %v", cbs)
	}
	allID := all.MessageID

	// Page 2 keeps global numbering and event buttons; open card preserves all_events_p2.
	e.press(t, allID, "nav:all_events_p2")
	p2 := e.lastEdited(t)
	if p2.ParseMode != "HTML" || !strings.HasPrefix(p2.Text, "📋 <b>Все события</b> · страница 2 из 2 (всего 14)") {
		t.Fatalf("all events page 2 header = %q", p2.Text)
	}
	if !strings.Contains(p2.Text, "Будущее 05") || !strings.Contains(p2.Text, "Будущее 10") {
		t.Fatalf("all events page 2 content = %q", p2.Text)
	}
	cbs = e.lastEditedCallbacks(t)
	assertHasCallback(t, cbs, "nav:all_events")
	assertHasCallback(t, cbs, fmt.Sprintf("card:e:%d:all_events_p2", futureIDs[4]))
	if hasString(cbs, "nav:all_events_p2") {
		t.Fatalf("page 2 has forward button: %v", cbs)
	}
	e.press(t, allID, fmt.Sprintf("card:e:%d:all_events_p2", futureIDs[4]))
	if card := e.lastEdited(t); !strings.Contains(card.Text, "🗓 <b>Будущее 05</b>") {
		t.Fatalf("card from page 2 = %q", card.Text)
	}
	assertHasCallback(t, e.lastEditedCallbacks(t), "nav:all_events_p2")
	e.press(t, allID, "nav:all_events_p2")
	if !strings.HasPrefix(e.lastEdited(t).Text, "📋 <b>Все события</b> · страница 2 из 2 (всего 14)") {
		t.Fatalf("back to page 2 = %q", e.lastEdited(t).Text)
	}
	// Out-of-range page clamps to the last page; invalid page falls back to page 1.
	e.press(t, allID, "nav:all_events_p99")
	if !strings.HasPrefix(e.lastEdited(t).Text, "📋 <b>Все события</b> · страница 2 из 2 (всего 14)") {
		t.Fatalf("clamped page = %q", e.lastEdited(t).Text)
	}
	e.press(t, allID, "nav:all_events_pX")
	if !strings.HasPrefix(e.lastEdited(t).Text, "📋 <b>Все события</b> · страница 1 из 2 (всего 14)") {
		t.Fatalf("invalid page = %q", e.lastEdited(t).Text)
	}
}
