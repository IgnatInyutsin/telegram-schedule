package bot

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ignat/telegram-schedule/internal/store"
	"github.com/ignat/telegram-schedule/internal/telegram"
	"github.com/ignat/telegram-schedule/internal/telegramtest"
)

type testEnv struct {
	st     *store.Store
	fake   *telegramtest.Fake
	client *telegram.Client
	bot    *Bot
	now    time.Time
	loc    *time.Location
	nextID int64
}

func testLoc(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Moscow")
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func mskAt(t *testing.T, y int, mo time.Month, d, h, mi int) time.Time {
	t.Helper()
	return time.Date(y, mo, d, h, mi, 0, 0, testLoc(t)).UTC()
}

func newEnv(t *testing.T, configuredChat int64) *testEnv {
	t.Helper()
	loc := testLoc(t)
	st, err := store.Open(filepath.Join(t.TempDir(), "schedule.db"), loc)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	fake := telegramtest.New()
	t.Cleanup(fake.Close)
	client := telegram.NewClientWithBase("TESTTOKEN", fake.URL(), &http.Client{})
	e := &testEnv{st: st, fake: fake, client: client, now: mskAt(t, 2026, 12, 14, 10, 0), loc: loc, nextID: 1}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	e.bot = New(client, st, Options{
		ChatID:      configuredChat,
		PollTimeout: time.Millisecond,
		Now:         func() time.Time { return e.now },
		Logger:      logger,
	})
	return e
}

func ptrTime(t time.Time) *time.Time { return &t }
func ptrInt(v int) *int              { return &v }

type inlineKB struct {
	InlineKeyboard [][]struct {
		Text         string `json:"text"`
		CallbackData string `json:"callback_data"`
	} `json:"inline_keyboard"`
}

func callbacksOf(t *testing.T, raw json.RawMessage) []string {
	t.Helper()
	if len(raw) == 0 {
		return nil
	}
	var kb inlineKB
	if err := json.Unmarshal(raw, &kb); err != nil {
		t.Fatalf("decode inline keyboard %s: %v", raw, err)
	}
	var out []string
	for _, row := range kb.InlineKeyboard {
		for _, btn := range row {
			out = append(out, btn.CallbackData)
		}
	}
	return out
}

func hasString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func TestStartBindsFirstChatAndIgnoresForeign(t *testing.T) {
	e := newEnv(t, 0)
	ctx := context.Background()

	e.fake.QueueMessage(1, 111, "/start")
	n, err := e.bot.PollOnce(ctx)
	if err != nil || n != 1 {
		t.Fatalf("poll = %d, %v", n, err)
	}
	sent := e.fake.Sent()
	if len(sent) != 1 || sent[0].ChatID != 111 || sent[0].Text != welcomeText {
		t.Fatalf("sent = %+v", sent)
	}
	if !strings.Contains(string(sent[0].Markup), `"keyboard"`) || !strings.Contains(string(sent[0].Markup), btnToday) {
		t.Fatalf("welcome markup = %s", sent[0].Markup)
	}
	if v, _ := e.st.GetMeta(metaChatID); v != "111" {
		t.Fatalf("meta chat_id = %q", v)
	}
	if v, _ := e.st.GetMeta(metaOffset); v != "2" {
		t.Fatalf("meta offset = %q", v)
	}

	// A foreign chat cannot bind or use the bot.
	e.fake.QueueMessage(2, 222, "/start")
	e.fake.QueueMessage(3, 222, "привет")
	if _, err := e.bot.PollOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if len(e.fake.Sent()) != 1 {
		t.Fatalf("foreign chat got a reply: %+v", e.fake.Sent())
	}
	if v, _ := e.st.GetMeta(metaChatID); v != "111" {
		t.Fatalf("chat_id was rebound: %q", v)
	}
	if v, _ := e.st.GetMeta(metaOffset); v != "4" {
		t.Fatalf("meta offset = %q", v)
	}

	// The bound chat works.
	e.fake.QueueMessage(4, 111, btnToday)
	if n, err := e.bot.PollOnce(ctx); err != nil || n != 1 {
		t.Fatalf("poll bound = %d, %v", n, err)
	}
	sent = e.fake.Sent()
	if len(sent) != 2 || sent[1].ChatID != 111 {
		t.Fatalf("bound chat reply missing: %+v", sent)
	}
}

func TestConfiguredChatIDOnlyAcceptsThatChat(t *testing.T) {
	e := newEnv(t, 555)
	ctx := context.Background()

	e.fake.QueueMessage(1, 111, "/start")
	if _, err := e.bot.PollOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if len(e.fake.Sent()) != 0 {
		t.Fatalf("foreign /start answered: %+v", e.fake.Sent())
	}
	e.fake.QueueMessage(2, 555, "/start")
	if _, err := e.bot.PollOnce(ctx); err != nil {
		t.Fatal(err)
	}
	sent := e.fake.Sent()
	if len(sent) != 1 || sent[0].ChatID != 555 {
		t.Fatalf("sent = %+v", sent)
	}
	if v, _ := e.st.GetMeta(metaChatID); v != "" {
		t.Fatalf("configured chat should not need meta, got %q", v)
	}

	// Foreign callback is ignored.
	task, _ := e.st.CreateTask(store.TaskInput{Title: "x"}, e.now)
	e.fake.QueueCallback(3, 111, 77, "done:"+itoa(task.ID))
	if _, err := e.bot.PollOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if len(e.fake.Edited()) != 0 || len(e.fake.CallbackAnswers()) != 0 {
		t.Fatalf("foreign callback handled: edited=%+v answers=%+v", e.fake.Edited(), e.fake.CallbackAnswers())
	}
	got, _ := e.st.GetTask(task.ID)
	if got.Status != store.TaskOpen {
		t.Fatalf("foreign callback modified task: %+v", got)
	}
}

func itoa(v int64) string { return strconv.FormatInt(v, 10) }

func TestSendReminderRequiresBoundChatAndDelivers(t *testing.T) {
	e := newEnv(t, 0)
	ctx := context.Background()
	rem, err := e.st.CreateReminder("выключить духовку", e.now.Add(time.Minute), e.now)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.bot.SendReminder(ctx, rem, nil, nil); !errors.Is(err, errChatNotBound) {
		t.Fatalf("unbound err = %v", err)
	}
	if len(e.fake.Sent()) != 0 {
		t.Fatalf("sent without bound chat")
	}

	// Bind the chat.
	e.fake.QueueMessage(1, 111, "/start")
	if _, err := e.bot.PollOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if err := e.bot.SendReminder(ctx, rem, nil, nil); err != nil {
		t.Fatal(err)
	}
	sent := e.fake.Sent()
	if len(sent) != 2 || sent[1].ChatID != 111 || !strings.Contains(sent[1].Text, "выключить духовку") {
		t.Fatalf("sent = %+v", sent)
	}
	cbs := callbacksOf(t, sent[1].Markup)
	if !hasString(cbs, "dismiss:1") || !hasString(cbs, "snooze:1:10") || !hasString(cbs, "snooze:1:60") || !hasString(cbs, "snooze:1:tomorrow") {
		t.Fatalf("standalone callbacks = %v", cbs)
	}
}

func TestRenderReminderKinds(t *testing.T) {
	loc := testLoc(t)

	// Task with deadline.
	due := mskAt(t, 2026, 12, 15, 18, 0)
	task := &store.Task{ID: 5, Title: "Сдать отчёт", Notes: "важно", DueAt: &due}
	rem := &store.Reminder{ID: 9, Kind: store.KindTask, Text: "старый снапшот", FireAt: mskAt(t, 2026, 12, 15, 17, 0)}
	text, markup := RenderReminder(rem, task, nil, loc)
	for _, want := range []string{"⏰ <b>Напоминание</b>", "📝 <b>Сдать отчёт</b>", "📅 Срок: 15.12.2026 18:00", "🕒 Напоминание: 15 декабря 2026, 17:00", "📝 важно"} {
		if !strings.Contains(text, want) {
			t.Fatalf("task text missing %q: %q", want, text)
		}
	}
	cbs := callbacksOf(t, mustMarshal(t, markup))
	for _, want := range []string{"done:5", "dismiss:9", "snooze:9:10", "snooze:9:60", "snooze:9:tomorrow"} {
		if !hasString(cbs, want) {
			t.Fatalf("task callbacks %v missing %s", cbs, want)
		}
	}

	// Date-only deadline.
	dueDate := mskAt(t, 2026, 12, 15, 23, 59)
	taskDate := &store.Task{ID: 6, Title: "Отчёт", DueAt: &dueDate, DueDateOnly: true}
	text, _ = RenderReminder(&store.Reminder{ID: 10, Kind: store.KindTask, FireAt: mskAt(t, 2026, 12, 15, 17, 0)}, taskDate, nil, loc)
	if !strings.Contains(text, "📅 Срок: 15.12.2026") || strings.Contains(text, "23:59") {
		t.Fatalf("date-only text = %q", text)
	}

	// Timed event with end.
	start := mskAt(t, 2026, 12, 15, 10, 0)
	end := mskAt(t, 2026, 12, 15, 11, 0)
	ev := &store.Event{ID: 3, Title: "Врач", StartAt: start, EndAt: &end}
	text, markup = RenderReminder(&store.Reminder{ID: 11, Kind: store.KindEvent, FireAt: mskAt(t, 2026, 12, 15, 9, 45)}, nil, ev, loc)
	for _, want := range []string{"🔔 <b>Событие: Врач</b>", "📅 Когда: 15 декабря 2026, 10:00–11:00", "🕒 Напоминание: 15 декабря 2026, 09:45"} {
		if !strings.Contains(text, want) {
			t.Fatalf("event text missing %q: %q", want, text)
		}
	}
	cbs = callbacksOf(t, mustMarshal(t, markup))
	for _, want := range []string{"dismiss:11", "snooze:11:10", "snooze:11:60", "snooze:11:tomorrow"} {
		if !hasString(cbs, want) {
			t.Fatalf("event callbacks %v missing %s", cbs, want)
		}
	}

	// All-day event.
	dayStart := mskAt(t, 2026, 12, 20, 0, 0)
	dayEnd := mskAt(t, 2026, 12, 22, 0, 0)
	evAllDay := &store.Event{ID: 4, Title: "Отпуск", StartAt: dayStart, EndAt: &dayEnd, AllDay: true}
	text, _ = RenderReminder(&store.Reminder{ID: 12, Kind: store.KindEvent, FireAt: mskAt(t, 2026, 12, 19, 19, 0)}, nil, evAllDay, loc)
	if !strings.Contains(text, "📅 Когда: 20–21 декабря 2026 · весь день") {
		t.Fatalf("all-day text = %q", text)
	}

	// Standalone uses reminder text.
	text, markup = RenderReminder(&store.Reminder{ID: 13, Kind: store.KindStandalone, Text: "выключить духовку", FireAt: mskAt(t, 2026, 12, 14, 10, 0)}, nil, nil, loc)
	if text != "⏰ <b>Напоминание</b>\n📝 <b>выключить духовку</b>" {
		t.Fatalf("standalone text = %q", text)
	}
	cbs = callbacksOf(t, mustMarshal(t, markup))
	if !hasString(cbs, "dismiss:13") || !hasString(cbs, "snooze:13:10") {
		t.Fatalf("standalone callbacks = %v", cbs)
	}
}

func mustMarshal(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestCallbackDoneCompletesTaskAndRemovesKeyboard(t *testing.T) {
	e := newEnv(t, 555)
	ctx := context.Background()
	due := e.now.Add(time.Hour)
	task, err := e.st.CreateTask(store.TaskInput{Title: "Позвонить", DueAt: &due, RemindAt: &due}, e.now)
	if err != nil {
		t.Fatal(err)
	}
	e.fake.QueueCallback(10, 555, 77, "done:"+itoa(task.ID))
	n, err := e.bot.PollOnce(ctx)
	if err != nil || n != 1 {
		t.Fatalf("poll = %d, %v", n, err)
	}
	got, _ := e.st.GetTask(task.ID)
	if got.Status != store.TaskDone || got.CompletedAt == nil {
		t.Fatalf("task = %+v", got)
	}
	rem, _ := e.st.GetReminder(1)
	if rem.Status != store.ReminderCancelled {
		t.Fatalf("reminder status = %s", rem.Status)
	}
	edits := e.fake.Edited()
	if len(edits) != 1 || edits[0].ChatID != 555 || edits[0].MessageID != 77 {
		t.Fatalf("edits = %+v", edits)
	}
	if string(edits[0].Markup) != `{"inline_keyboard":[]}` {
		t.Fatalf("markup = %s", edits[0].Markup)
	}
	if ans := e.fake.CallbackAnswers(); len(ans) != 1 || ans[0] != "Готово ✅" {
		t.Fatalf("answers = %v", ans)
	}

	// Completing a missing task answers politely and removes buttons.
	e.fake.QueueCallback(11, 555, 78, "done:99999")
	if _, err := e.bot.PollOnce(ctx); err != nil {
		t.Fatal(err)
	}
	ans := e.fake.CallbackAnswers()
	if len(ans) != 2 || ans[1] != "Задача не найдена" {
		t.Fatalf("answers = %v", ans)
	}
	if len(e.fake.Edited()) != 2 {
		t.Fatalf("keyboard not removed for missing task")
	}
}

func TestCallbackSnoozeAndDismiss(t *testing.T) {
	e := newEnv(t, 555)
	ctx := context.Background()
	e.now = mskAt(t, 2026, 12, 14, 10, 0)
	rem, err := e.st.CreateReminder("позвонить", e.now.Add(time.Minute), e.now)
	if err != nil {
		t.Fatal(err)
	}

	// +10 minutes.
	e.fake.QueueCallback(1, 555, 50, "snooze:"+itoa(rem.ID)+":10")
	if _, err := e.bot.PollOnce(ctx); err != nil {
		t.Fatal(err)
	}
	got, _ := e.st.GetReminder(rem.ID)
	if got.Status != store.ReminderPending || !got.FireAt.Equal(e.now.Add(10*time.Minute)) {
		t.Fatalf("snooze 10 = %+v", got)
	}
	if ans := e.fake.CallbackAnswers(); len(ans) != 1 || !strings.Contains(ans[0], "10:10") {
		t.Fatalf("answers = %v", ans)
	}
	if len(e.fake.Edited()) != 1 || e.fake.Edited()[0].MessageID != 50 {
		t.Fatalf("edits = %+v", e.fake.Edited())
	}

	// "Tomorrow" means next calendar day at 09:00 Moscow time.
	e.now = mskAt(t, 2026, 12, 14, 23, 30)
	e.fake.QueueCallback(2, 555, 51, "snooze:"+itoa(rem.ID)+":tomorrow")
	if _, err := e.bot.PollOnce(ctx); err != nil {
		t.Fatal(err)
	}
	got, _ = e.st.GetReminder(rem.ID)
	wantTomorrow := mskAt(t, 2026, 12, 15, 9, 0)
	if !got.FireAt.Equal(wantTomorrow) || got.Status != store.ReminderPending {
		t.Fatalf("snooze tomorrow = %+v, want %v", got, wantTomorrow)
	}

	// Dismiss only removes the keyboard.
	e.fake.QueueCallback(3, 555, 52, "dismiss:"+itoa(rem.ID))
	if _, err := e.bot.PollOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if ans := e.fake.CallbackAnswers(); len(ans) != 3 || ans[2] != "Ок" {
		t.Fatalf("answers = %v", ans)
	}
	if len(e.fake.Edited()) != 3 || e.fake.Edited()[2].MessageID != 52 {
		t.Fatalf("edits = %+v", e.fake.Edited())
	}
	got, _ = e.st.GetReminder(rem.ID)
	if got.Status != store.ReminderPending {
		t.Fatalf("dismiss changed reminder: %+v", got)
	}

	// Unknown callback.
	e.fake.QueueCallback(4, 555, 53, "bogus:x")
	if _, err := e.bot.PollOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if ans := e.fake.CallbackAnswers(); len(ans) != 4 || ans[3] != "Неизвестное действие" {
		t.Fatalf("answers = %v", ans)
	}
	if len(e.fake.Edited()) != 3 {
		t.Fatalf("unknown callback edited keyboard")
	}
}

func TestCallbackSnoozeInactiveReminder(t *testing.T) {
	e := newEnv(t, 555)
	ctx := context.Background()
	rem, _ := e.st.CreateReminder("x", e.now.Add(time.Hour), e.now)
	if err := e.st.CancelReminder(rem.ID); err != nil {
		t.Fatal(err)
	}
	e.fake.QueueCallback(1, 555, 60, "snooze:"+itoa(rem.ID)+":10")
	if _, err := e.bot.PollOnce(ctx); err != nil {
		t.Fatal(err)
	}
	got, _ := e.st.GetReminder(rem.ID)
	if got.Status != store.ReminderCancelled {
		t.Fatalf("cancelled reminder was reopened: %+v", got)
	}
	if ans := e.fake.CallbackAnswers(); len(ans) != 1 || ans[0] != "Напоминание уже неактивно" {
		t.Fatalf("answers = %v", ans)
	}
	if len(e.fake.Edited()) != 1 {
		t.Fatalf("keyboard not removed")
	}
}

func TestPollKeepsUpdatesOnFailures(t *testing.T) {
	e := newEnv(t, 555)
	ctx := context.Background()

	// getUpdates network failure: nothing is lost or confirmed.
	e.fake.FailNextGetUpdates(1)
	e.fake.QueueMessage(5, 555, "/start")
	if _, err := e.bot.PollOnce(ctx); err == nil {
		t.Fatal("expected getUpdates error")
	}
	if v, _ := e.st.GetMeta(metaOffset); v != "" {
		t.Fatalf("offset advanced on failed poll: %q", v)
	}
	if n, err := e.bot.PollOnce(ctx); err != nil || n != 1 {
		t.Fatalf("retry poll = %d, %v", n, err)
	}
	if v, _ := e.st.GetMeta(metaOffset); v != "6" {
		t.Fatalf("offset = %q", v)
	}
	if e.fake.GetUpdatesCalls() != 2 {
		t.Fatalf("getUpdates calls = %d", e.fake.GetUpdatesCalls())
	}
	sentAfterStart := len(e.fake.Sent())

	// sendMessage failure while handling an update: offset stays, update is redelivered.
	e.fake.QueueMessage(6, 555, "первое")
	e.fake.QueueMessage(7, 555, "второе")
	e.fake.FailNextSend(1)
	if _, err := e.bot.PollOnce(ctx); err == nil {
		t.Fatal("expected sendMessage error")
	}
	if v, _ := e.st.GetMeta(metaOffset); v != "6" {
		t.Fatalf("offset advanced despite send failure: %q", v)
	}
	n, err := e.bot.PollOnce(ctx)
	if err != nil || n != 2 {
		t.Fatalf("second poll = %d, %v", n, err)
	}
	if v, _ := e.st.GetMeta(metaOffset); v != "8" {
		t.Fatalf("offset = %q", v)
	}
	if got := len(e.fake.Sent()) - sentAfterStart; got != 2 {
		t.Fatalf("replies after retry = %d, want 2", got)
	}

	// Confirmed updates are not returned again.
	n, err = e.bot.PollOnce(ctx)
	if err != nil || n != 0 {
		t.Fatalf("empty poll = %d, %v", n, err)
	}
}
