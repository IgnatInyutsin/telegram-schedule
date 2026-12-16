package bot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ignat/telegram-schedule/internal/opencode"
	"github.com/ignat/telegram-schedule/internal/store"
	"github.com/ignat/telegram-schedule/internal/telegram"
)

const (
	metaChatID = "chat_id"
	metaOffset = "tg_offset"
)

var errChatNotBound = errors.New("telegram chat is not bound yet")

type Options struct {
	ChatID      int64
	PollTimeout time.Duration
	Now         func() time.Time
	Logger      *slog.Logger
	Resolver    opencode.Resolver
}

// Bot handles Telegram updates and delivers reminders.
type Bot struct {
	api  *telegram.Client
	st   *store.Store
	loc  *time.Location
	opts Options

	mu     sync.Mutex
	chatID int64

	addMu     sync.Mutex
	addStates map[int64]*addState // keyed by chat id

	editMu     sync.Mutex
	editStates map[int64]*editState // keyed by chat id

	wizardMu sync.Mutex
	wizards  map[int64]*eventWizard // keyed by chat id

	taskWizardMu sync.Mutex
	taskWizards  map[int64]*taskWizard

	remWizardMu sync.Mutex
	remWizards  map[int64]*reminderWizard
}

func New(api *telegram.Client, st *store.Store, opts Options) *Bot {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.PollTimeout == 0 {
		opts.PollTimeout = 25 * time.Second
	}
	b := &Bot{
		api:         api,
		st:          st,
		loc:         st.Location(),
		opts:        opts,
		chatID:      opts.ChatID,
		addStates:   make(map[int64]*addState),
		editStates:  make(map[int64]*editState),
		wizards:     make(map[int64]*eventWizard),
		taskWizards: make(map[int64]*taskWizard),
		remWizards:  make(map[int64]*reminderWizard),
	}
	return b
}

func (b *Bot) now() time.Time { return b.opts.Now().UTC().Truncate(time.Second) }

// boundChatID returns the single chat this bot serves, loading it from meta if needed.
func (b *Bot) boundChatID() (int64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.chatID != 0 {
		return b.chatID, nil
	}
	v, err := b.st.GetMeta(metaChatID)
	if err != nil {
		return 0, err
	}
	if v == "" {
		return 0, errChatNotBound
	}
	id, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid stored chat_id %q: %w", v, err)
	}
	b.chatID = id
	return id, nil
}

// tryBind checks whether chatID is allowed and binds it on first /start when
// no chat is configured or stored yet.
func (b *Bot) tryBind(chatID int64) (bound bool, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.chatID == 0 {
		v, err := b.st.GetMeta(metaChatID)
		if err != nil {
			return false, err
		}
		if v != "" {
			id, err := strconv.ParseInt(v, 10, 64)
			if err != nil {
				return false, fmt.Errorf("invalid stored chat_id %q: %w", v, err)
			}
			b.chatID = id
		}
	}
	if b.chatID != 0 {
		return b.chatID == chatID, nil
	}
	if err := b.st.SetMeta(metaChatID, strconv.FormatInt(chatID, 10)); err != nil {
		return false, err
	}
	b.chatID = chatID
	return true, nil
}

// SendReminder implements scheduler.Sender.
func (b *Bot) SendReminder(ctx context.Context, rem *store.Reminder, task *store.Task, event *store.Event) error {
	chatID, err := b.boundChatID()
	if err != nil {
		return err
	}
	creator := b.ownerLabel(ctx, rem.Owner, rem.OwnerLabel)
	text, markup := RenderReminderWithCreator(rem, task, event, b.loc, creator)
	sendCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	_, err = b.api.SendMessageHTML(sendCtx, chatID, text, markup)
	return err
}

// PollOnce fetches and handles one batch of updates, persisting the offset
// only after an update has been handled.
func (b *Bot) PollOnce(ctx context.Context) (int, error) {
	offset := int64(0)
	if v, err := b.st.GetMeta(metaOffset); err != nil {
		return 0, err
	} else if v != "" {
		if parsed, err := strconv.ParseInt(v, 10, 64); err == nil {
			offset = parsed
		}
	}
	timeoutSec := int(b.opts.PollTimeout / time.Second)
	pollCtx := ctx
	var cancel context.CancelFunc
	if b.opts.PollTimeout > 0 {
		pollCtx, cancel = context.WithTimeout(ctx, b.opts.PollTimeout+15*time.Second)
		defer cancel()
	}
	updates, err := b.api.GetUpdates(pollCtx, offset, timeoutSec)
	if err != nil {
		return 0, err
	}
	processed := 0
	for _, u := range updates {
		if err := b.HandleUpdate(ctx, u); err != nil {
			return processed, err
		}
		next := u.UpdateID + 1
		if err := b.st.SetMeta(metaOffset, strconv.FormatInt(next, 10)); err != nil {
			return processed, err
		}
		processed++
	}
	return processed, nil
}

// Run polls Telegram until ctx is cancelled.
func (b *Bot) Run(ctx context.Context) {
	backoff := time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		n, err := b.PollOnce(ctx)
		if err == nil {
			backoff = time.Second
			// In production long polling blocks; yield briefly if the API
			// returned immediately with no updates.
			if n == 0 && !sleepCtx(ctx, 50*time.Millisecond) {
				return
			}
			continue
		}
		if ctx.Err() != nil {
			return
		}
		b.opts.Logger.Error("telegram poll failed", "error", err)
		if !sleepCtx(ctx, backoff) {
			return
		}
		if backoff < 30*time.Second {
			backoff *= 2
		}
	}
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// HandleUpdate dispatches one Telegram update.
func (b *Bot) HandleUpdate(ctx context.Context, u telegram.Update) error {
	switch {
	case u.Message != nil:
		return b.handleMessage(ctx, u.Message)
	case u.CallbackQuery != nil:
		return b.handleCallback(ctx, u.CallbackQuery)
	}
	return nil
}

func isStartCommand(text string) bool {
	if text == "/start" {
		return true
	}
	return strings.HasPrefix(text, "/start@") || strings.HasPrefix(text, "/start ")
}

func (b *Bot) handleMessage(ctx context.Context, msg *telegram.Message) error {
	if msg == nil || msg.Chat == nil {
		return nil
	}
	if msg.From != nil && msg.From.IsBot {
		return nil
	}
	chatID := msg.Chat.ID
	text := strings.TrimSpace(msg.Text)

	if isStartCommand(text) {
		bound, err := b.tryBind(chatID)
		if err != nil {
			return err
		}
		if !bound {
			b.opts.Logger.Warn("ignoring /start from foreign chat", "chat_id", chatID)
			return nil
		}
		b.clearAddState(chatID)
		b.clearEditState(chatID)
		b.clearWizard(chatID)
		b.clearTaskWizard(chatID)
		b.clearReminderWizard(chatID)
		return b.sendText(ctx, chatID, welcomeText, mainMenu())
	}

	boundID, err := b.boundChatID()
	if errors.Is(err, errChatNotBound) {
		return nil
	}
	if err != nil {
		return err
	}
	if chatID != boundID {
		b.opts.Logger.Warn("ignoring message from foreign chat", "chat_id", chatID)
		return nil
	}
	if text == "" {
		return nil
	}
	return b.handleText(ctx, chatID, text)
}

func isMainMenuInput(text string) bool {
	switch text {
	case btnToday, btnUpcoming, btnEvents, btnAllEvents, btnTodo, btnAdd,
		"/add", "/today", "/upcoming", "/events", "/all_events", "/todo":
		return true
	}
	return false
}

// handleText processes menu buttons and text input. Sections are filled in
// by the menu/add-dialog implementation.
func (b *Bot) handleText(ctx context.Context, chatID int64, text string) error {
	if text == "/help" {
		b.clearEditState(chatID)
		b.clearAddState(chatID)
		b.clearWizard(chatID)
		b.clearTaskWizard(chatID)
		b.clearReminderWizard(chatID)
		return b.sendText(ctx, chatID, helpText, mainMenu())
	}
	// Menu navigation must always work even while a wizard is waiting for
	// input. Cancel any active wizard (and remove its stale keyboard) and let
	// the regular menu handler below open the requested screen.
	if isMainMenuInput(text) {
		if w := b.getWizard(chatID); w != nil {
			b.clearWizard(chatID)
			b.removeWizardInline(ctx, chatID, w.MessageID)
		}
		if w := b.getTaskWizard(chatID); w != nil {
			b.clearTaskWizard(chatID)
			b.removeWizardInline(ctx, chatID, w.MessageID)
		}
		if w := b.getReminderWizard(chatID); w != nil {
			b.clearReminderWizard(chatID)
			b.removeWizardInline(ctx, chatID, w.MessageID)
		}
	}
	if b.hasWizard(chatID) {
		if handled, err := b.handleWizardText(ctx, chatID, text); handled || err != nil {
			return err
		}
	}
	if b.hasTaskWizard(chatID) {
		if handled, err := b.handleTaskWizardText(ctx, chatID, text); handled || err != nil {
			return err
		}
	}
	if b.hasReminderWizard(chatID) {
		if handled, err := b.handleReminderWizardText(ctx, chatID, text); handled || err != nil {
			return err
		}
	}
	if b.hasEditState(chatID) {
		switch text {
		case btnToday, btnUpcoming, btnEvents, btnAllEvents, btnTodo, btnAdd, "/add", "/today", "/upcoming", "/events", "/all_events", "/todo":
			b.clearEditState(chatID)
		default:
			if handled, err := b.handleEditInput(ctx, chatID, text); handled || err != nil {
				return err
			}
		}
	}
	if handled, err := b.handleAddInputIfActive(ctx, chatID, text); handled || err != nil {
		return err
	}
	switch text {
	case btnToday, "/today":
		return b.showToday(ctx, chatID)
	case btnUpcoming, "/upcoming":
		return b.showUpcoming(ctx, chatID)
	case btnEvents, "/events":
		return b.showEvents(ctx, chatID)
	case btnAllEvents, "/all_events":
		return b.showAllEvents(ctx, chatID)
	case btnTodo, "/todo":
		return b.showTodo(ctx, chatID)
	case btnAdd, "/add":
		return b.startAdd(ctx, chatID)
	case btnCancel:
		return b.cancelAdd(ctx, chatID)
	}
	return b.sendText(ctx, chatID, "Не понял команду. Используйте кнопки меню или /help.", mainMenu())
}

func (b *Bot) handleCallback(ctx context.Context, cb *telegram.CallbackQuery) error {
	if cb == nil {
		return nil
	}
	chatID := int64(0)
	messageID := int64(0)
	if cb.Message != nil && cb.Message.Chat != nil {
		chatID = cb.Message.Chat.ID
		messageID = cb.Message.MessageID
	}
	boundID, err := b.boundChatID()
	if errors.Is(err, errChatNotBound) {
		return nil
	}
	if err != nil {
		return err
	}
	if chatID == 0 || chatID != boundID {
		b.opts.Logger.Warn("ignoring callback from foreign chat", "chat_id", chatID)
		return nil
	}
	if cb.From != nil && cb.From.IsBot {
		return nil
	}

	answer := func(text string) error {
		aCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if err := b.api.AnswerCallbackQuery(aCtx, cb.ID, text); err != nil {
			b.opts.Logger.Warn("answerCallbackQuery failed", "error", err)
		}
		return nil
	}
	removeKeyboard := func() error {
		eCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if err := b.api.EditMessageReplyMarkup(eCtx, chatID, messageID, telegram.RemoveInlineKeyboard()); err != nil {
			b.opts.Logger.Warn("editMessageReplyMarkup failed", "error", err)
		}
		return nil
	}
	editText := func(text string, markup any, parseMode string) error {
		eCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		var err error
		if parseMode == "HTML" {
			err = b.api.EditMessageTextHTML(eCtx, chatID, messageID, text, markup)
		} else {
			err = b.api.EditMessageText(eCtx, chatID, messageID, text, markup)
		}
		if err != nil {
			b.opts.Logger.Warn("editMessageText failed", "error", err)
		}
		return nil
	}

	parts := strings.Split(cb.Data, ":")
	if handled, err := b.handleWizardCallback(ctx, chatID, messageID, parts, answer, editText, removeKeyboard); handled {
		return err
	}
	if handled, err := b.handleTaskWizardCallback(ctx, chatID, messageID, parts, answer, editText, removeKeyboard); handled {
		return err
	}
	if handled, err := b.handleReminderWizardCallback(ctx, chatID, messageID, parts, answer, editText, removeKeyboard); handled {
		return err
	}
	if handled, err := b.handleCardCallback(ctx, chatID, messageID, cb, parts, answer, editText, removeKeyboard); handled {
		return err
	}
	switch parts[0] {
	case "done":
		if len(parts) != 2 {
			return answer("Некорректная кнопка")
		}
		taskID, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil {
			return answer("Некорректная задача")
		}
		_, err = b.st.CompleteTask(taskID, b.now())
		if errors.Is(err, store.ErrNotFound) {
			_ = removeKeyboard()
			return answer("Задача не найдена")
		}
		if errors.Is(err, store.ErrInvalid) {
			_ = removeKeyboard()
			return answer("Задача отменена")
		}
		if err != nil {
			return err
		}
		_ = removeKeyboard()
		return answer("Готово ✅")
	case "snooze":
		if len(parts) != 3 {
			return answer("Некорректная кнопка")
		}
		remID, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil {
			return answer("Некорректное напоминание")
		}
		until, err := snoozeUntil(b.now(), parts[2], b.loc)
		if err != nil {
			return answer("Некорректное время")
		}
		_, err = b.st.SnoozeReminder(remID, until)
		if errors.Is(err, store.ErrInvalid) || errors.Is(err, store.ErrNotFound) {
			_ = removeKeyboard()
			return answer("Напоминание уже неактивно")
		}
		if err != nil {
			return err
		}
		_ = removeKeyboard()
		return answer("Напомню позже: " + prettyDateTimeShort(until, b.loc))
	case "dismiss":
		if len(parts) != 2 {
			return answer("Некорректная кнопка")
		}
		_ = removeKeyboard()
		return answer("Ок")
	default:
		return answer("Неизвестное действие")
	}
}

func (b *Bot) sendText(ctx context.Context, chatID int64, text string, markup any) error {
	sCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	_, err := b.api.SendMessage(sCtx, chatID, text, markup)
	return err
}

func (b *Bot) sendTextHTML(ctx context.Context, chatID int64, text string, markup any) error {
	_, err := b.sendHTMLMessage(ctx, chatID, text, markup)
	return err
}

func (b *Bot) sendHTMLMessage(ctx context.Context, chatID int64, text string, markup any) (*telegram.Message, error) {
	sCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return b.api.SendMessageHTML(sCtx, chatID, text, markup)
}
