// Package telegramtest provides a fake Telegram Bot API server for tests.
package telegramtest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"

	"github.com/ignat/telegram-schedule/internal/telegram"
)

type SentMessage struct {
	MessageID int64
	ChatID    int64
	Text      string
	Markup    json.RawMessage
	ParseMode string
}

type EditCall struct {
	ChatID    int64
	MessageID int64
	Markup    json.RawMessage
}

type EditTextCall struct {
	ChatID    int64
	MessageID int64
	Text      string
	Markup    json.RawMessage
	ParseMode string
}

type Fake struct {
	mu           sync.Mutex
	server       *httptest.Server
	updates      []telegram.Update
	sent         []SentMessage
	edited       []EditCall
	editedTexts  []EditTextCall
	callbacks    []string
	sendFails    int
	updatesFails int
	getUpdCalls  int
	nextMsgID    int64
}

func New() *Fake {
	f := &Fake{nextMsgID: 100}
	f.server = httptest.NewServer(http.HandlerFunc(f.handle))
	return f
}

func (f *Fake) URL() string { return f.server.URL }
func (f *Fake) Close()      { f.server.Close() }

func (f *Fake) QueueMessage(updateID, chatID int64, text string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.updates = append(f.updates, telegram.Update{
		UpdateID: updateID,
		Message: &telegram.Message{
			MessageID: int64(len(f.updates) + 1),
			From:      &telegram.User{ID: chatID, FirstName: "Test"},
			Chat:      &telegram.Chat{ID: chatID, Type: "private"},
			Text:      text,
		},
	})
}

func (f *Fake) QueueCallback(updateID, chatID, messageID int64, data string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.updates = append(f.updates, telegram.Update{
		UpdateID: updateID,
		CallbackQuery: &telegram.CallbackQuery{
			ID:   "cb-" + strings.TrimSpace(data),
			From: &telegram.User{ID: chatID, FirstName: "Test"},
			Message: &telegram.Message{
				MessageID: messageID,
				Chat:      &telegram.Chat{ID: chatID, Type: "private"},
			},
			Data: data,
		},
	})
}

func (f *Fake) FailNextSend(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sendFails = n
}

func (f *Fake) FailNextGetUpdates(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.updatesFails = n
}

func (f *Fake) Sent() []SentMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]SentMessage, len(f.sent))
	copy(out, f.sent)
	return out
}

func (f *Fake) Edited() []EditCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]EditCall, len(f.edited))
	copy(out, f.edited)
	return out
}

func (f *Fake) EditedTexts() []EditTextCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]EditTextCall, len(f.editedTexts))
	copy(out, f.editedTexts)
	return out
}

func (f *Fake) CallbackAnswers() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.callbacks))
	copy(out, f.callbacks)
	return out
}

func (f *Fake) GetUpdatesCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.getUpdCalls
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func okResult(w http.ResponseWriter, result any) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "result": result})
}

func apiFail(w http.ResponseWriter, status, code int, desc string) {
	writeJSON(w, status, map[string]any{"ok": false, "error_code": code, "description": desc})
}

func (f *Fake) handle(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	idx := strings.LastIndex(r.URL.Path, "/")
	if idx < 0 {
		http.NotFound(w, r)
		return
	}
	method := r.URL.Path[idx+1:]
	var body map[string]json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		apiFail(w, http.StatusBadRequest, 400, "bad json")
		return
	}
	decode := func(key string, out any) {
		if raw, ok := body[key]; ok {
			_ = json.Unmarshal(raw, out)
		}
	}

	switch method {
	case "getMe":
		okResult(w, telegram.User{ID: 123456789, IsBot: true, FirstName: "TestBot", Username: "test_bot"})
	case "getUpdates":
		f.mu.Lock()
		defer f.mu.Unlock()
		f.getUpdCalls++
		if f.updatesFails > 0 {
			f.updatesFails--
			apiFail(w, http.StatusInternalServerError, 500, "internal")
			return
		}
		var offset int64
		decode("offset", &offset)
		if offset > 0 {
			kept := f.updates[:0]
			for _, u := range f.updates {
				if u.UpdateID >= offset {
					kept = append(kept, u)
				}
			}
			f.updates = kept
		}
		out := make([]telegram.Update, len(f.updates))
		copy(out, f.updates)
		okResult(w, out)
	case "sendMessage":
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.sendFails > 0 {
			f.sendFails--
			apiFail(w, http.StatusInternalServerError, 500, "internal")
			return
		}
		var chatID int64
		var text, parseMode string
		decode("chat_id", &chatID)
		decode("text", &text)
		decode("parse_mode", &parseMode)
		var markup json.RawMessage
		if raw, ok := body["reply_markup"]; ok {
			markup = append(json.RawMessage(nil), raw...)
		}
		f.nextMsgID++
		f.sent = append(f.sent, SentMessage{MessageID: f.nextMsgID, ChatID: chatID, Text: text, Markup: markup, ParseMode: parseMode})
		okResult(w, telegram.Message{
			MessageID: f.nextMsgID,
			Chat:      &telegram.Chat{ID: chatID, Type: "private"},
			Text:      text,
		})
	case "editMessageReplyMarkup":
		f.mu.Lock()
		defer f.mu.Unlock()
		var chatID, messageID int64
		decode("chat_id", &chatID)
		decode("message_id", &messageID)
		var markup json.RawMessage
		if raw, ok := body["reply_markup"]; ok {
			markup = append(json.RawMessage(nil), raw...)
		}
		f.edited = append(f.edited, EditCall{ChatID: chatID, MessageID: messageID, Markup: markup})
		okResult(w, true)
	case "editMessageText":
		f.mu.Lock()
		defer f.mu.Unlock()
		var chatID, messageID int64
		var text, parseMode string
		decode("chat_id", &chatID)
		decode("message_id", &messageID)
		decode("text", &text)
		decode("parse_mode", &parseMode)
		var markup json.RawMessage
		if raw, ok := body["reply_markup"]; ok {
			markup = append(json.RawMessage(nil), raw...)
		}
		f.editedTexts = append(f.editedTexts, EditTextCall{ChatID: chatID, MessageID: messageID, Text: text, Markup: markup, ParseMode: parseMode})
		okResult(w, true)
	case "answerCallbackQuery":
		f.mu.Lock()
		defer f.mu.Unlock()
		var id, text string
		decode("callback_query_id", &id)
		decode("text", &text)
		f.callbacks = append(f.callbacks, text)
		okResult(w, true)
	default:
		apiFail(w, http.StatusNotFound, 404, "unknown method "+method)
	}
}
