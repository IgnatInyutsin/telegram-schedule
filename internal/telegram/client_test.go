package telegram

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestClientSendMessageAndGetUpdates(t *testing.T) {
	var paths []string
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		bodies = append(bodies, body)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":7,"chat":{"id":42},"text":"hi"}}`))
		case strings.HasSuffix(r.URL.Path, "/getUpdates"):
			_, _ = w.Write([]byte(`{"ok":true,"result":[{"update_id":10,"message":{"message_id":1,"chat":{"id":42,"type":"private"},"text":"/start"}}]}`))
		case strings.HasSuffix(r.URL.Path, "/editMessageReplyMarkup"):
			_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
		case strings.HasSuffix(r.URL.Path, "/answerCallbackQuery"):
			_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
		case strings.HasSuffix(r.URL.Path, "/getMe"):
			_, _ = w.Write([]byte(`{"ok":true,"result":{"id":123456789,"is_bot":true,"first_name":"Bot","username":"test_bot"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := NewClientWithBase("TOKEN123", srv.URL, srv.Client())
	ctx := context.Background()

	msg, err := client.SendMessage(ctx, 42, "hello", &InlineKeyboardMarkup{InlineKeyboard: [][]InlineKeyboardButton{{{Text: "ok", CallbackData: "done:1"}}}})
	if err != nil {
		t.Fatal(err)
	}
	if msg.MessageID != 7 || msg.Chat.ID != 42 {
		t.Fatalf("msg = %+v", msg)
	}
	if paths[0] != "/botTOKEN123/sendMessage" {
		t.Fatalf("path = %q", paths[0])
	}
	if bodies[0]["chat_id"].(float64) != 42 || bodies[0]["text"].(string) != "hello" {
		t.Fatalf("body = %+v", bodies[0])
	}
	if _, ok := bodies[0]["reply_markup"]; !ok {
		t.Fatalf("reply_markup missing: %+v", bodies[0])
	}

	updates, err := client.GetUpdates(ctx, 5, 25)
	if err != nil {
		t.Fatal(err)
	}
	if len(updates) != 1 || updates[0].UpdateID != 10 || updates[0].Message == nil || updates[0].Message.Text != "/start" {
		t.Fatalf("updates = %+v", updates)
	}
	if bodies[1]["offset"].(float64) != 5 || bodies[1]["timeout"].(float64) != 25 {
		t.Fatalf("getUpdates body = %+v", bodies[1])
	}
	allowed, ok := bodies[1]["allowed_updates"].([]any)
	if !ok || len(allowed) != 2 {
		t.Fatalf("allowed_updates = %+v", bodies[1]["allowed_updates"])
	}

	// Without markup, reply_markup must be omitted.
	if _, err := client.SendMessage(ctx, 42, "plain", nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := bodies[2]["reply_markup"]; ok {
		t.Fatalf("unexpected reply_markup: %+v", bodies[2])
	}

	// Edit removes inline keyboard, other calls succeed.
	if err := client.EditMessageReplyMarkup(ctx, 42, 7, RemoveInlineKeyboard()); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(bodies[3]["reply_markup"])
	if strings.ReplaceAll(string(b), " ", "") != `{"inline_keyboard":[]}` {
		t.Fatalf("remove markup = %s", b)
	}
	if err := client.AnswerCallbackQuery(ctx, "cb1", "ok"); err != nil {
		t.Fatal(err)
	}
	if bodies[4]["callback_query_id"] != "cb1" || bodies[4]["text"] != "ok" {
		t.Fatalf("answer body = %+v", bodies[4])
	}
	me, err := client.GetMe(ctx)
	if err != nil || me.Username != "test_bot" || !me.IsBot {
		t.Fatalf("me = %+v, %v", me, err)
	}
}

func TestClientAPIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"ok":false,"error_code":429,"description":"Too Many Requests","parameters":{"retry_after":3}}`))
	}))
	defer srv.Close()

	client := NewClientWithBase("SECRET_TOKEN", srv.URL, srv.Client())
	_, err := client.SendMessage(context.Background(), 1, "x", nil)
	if err == nil {
		t.Fatal("expected error")
	}
	apiErr, ok := err.(*APIError)
	if !ok {
		t.Fatalf("err type = %T (%v)", err, err)
	}
	if apiErr.Code != 429 || apiErr.RetryAfter != 3 || apiErr.Method != "sendMessage" {
		t.Fatalf("apiErr = %+v", apiErr)
	}
	if strings.Contains(err.Error(), "SECRET_TOKEN") {
		t.Fatalf("token leaked in error: %s", err.Error())
	}
}

func TestClientEditMessageText(t *testing.T) {
	var calls int
	var lastBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		_ = json.NewDecoder(r.Body).Decode(&lastBody)
		if r.URL.Path != "/botTOKEN/editMessageText" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if calls == 2 {
			// Telegram returns an API error when the text is unchanged; the
			// client treats it as success.
			_, _ = w.Write([]byte(`{"ok":false,"error_code":400,"description":"Bad Request: message is not modified"}`))
			return
		}
		if calls == 3 {
			_, _ = w.Write([]byte(`{"ok":false,"error_code":400,"description":"Bad Request: message to edit not found"}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
	}))
	defer srv.Close()
	client := NewClientWithBase("TOKEN", srv.URL, srv.Client())
	markup := &InlineKeyboardMarkup{InlineKeyboard: [][]InlineKeyboardButton{{{Text: "ok", CallbackData: "nav:todo"}}}}
	if err := client.EditMessageText(context.Background(), 42, 7, "new text", markup); err != nil {
		t.Fatal(err)
	}
	if lastBody["chat_id"].(float64) != 42 || lastBody["message_id"].(float64) != 7 || lastBody["text"].(string) != "new text" {
		t.Fatalf("body = %+v", lastBody)
	}
	if _, ok := lastBody["reply_markup"]; !ok {
		t.Fatalf("reply_markup missing: %+v", lastBody)
	}
	if err := client.EditMessageText(context.Background(), 42, 7, "same text", nil); err != nil {
		t.Fatalf("not modified must be ignored: %v", err)
	}
	if err := client.EditMessageText(context.Background(), 42, 7, "missing", nil); err == nil {
		t.Fatal("expected error for missing message")
	}
}

func TestClientNetworkErrorRedactsToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := srv.URL
	srv.Close() // connection refused from now on

	client := NewClientWithBase("SECRET_TOKEN", url, &http.Client{})
	_, err := client.GetUpdates(context.Background(), 0, 0)
	if err == nil {
		t.Fatal("expected network error")
	}
	if strings.Contains(err.Error(), "SECRET_TOKEN") {
		t.Fatalf("token leaked in error: %s", err.Error())
	}
	if !strings.Contains(err.Error(), "***") {
		t.Fatalf("expected redacted token marker: %s", err.Error())
	}
}
