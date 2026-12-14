package app

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ignat/telegram-schedule/internal/config"
	"github.com/ignat/telegram-schedule/internal/telegramtest"
)

type bearerTransport struct{ token string }

func (t bearerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	r := req.Clone(req.Context())
	r.Header.Set("Authorization", "Bearer "+t.token)
	return http.DefaultTransport.RoundTrip(r)
}

func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	return addr
}

func waitFor(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestServiceEndToEnd starts the real service with a fake Telegram API and
// verifies: chat binding via /start, MCP authorization, add_reminder over MCP,
// scheduler delivery to Telegram, and graceful shutdown.
func TestServiceEndToEnd(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Moscow")
	if err != nil {
		t.Fatal(err)
	}
	fake := telegramtest.New()
	defer fake.Close()
	fake.QueueMessage(1, 111, "/start")

	addr := freeAddr(t)
	cfg := &config.Config{
		TelegramToken:   "TESTTOKEN",
		TelegramBaseURL: fake.URL(),
		MCPToken:        "e2e-secret",
		ListenAddr:      addr,
		DBPath:          filepath.Join(t.TempDir(), "schedule.db"),
		Timezone:        "Europe/Moscow",
		Location:        loc,
		TickInterval:    20 * time.Millisecond,
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() { errCh <- Run(ctx, cfg, logger) }()

	// 1. Bot binds the chat from the queued /start and greets the user.
	waitFor(t, 3*time.Second, "welcome message", func() bool {
		for _, m := range fake.Sent() {
			if m.ChatID == 111 && strings.Contains(m.Text, "планировщик") {
				return true
			}
		}
		return false
	})

	// 2. HTTP server is up and healthy.
	waitFor(t, 3*time.Second, "healthz", func() bool {
		resp, err := http.Get("http://" + addr + "/healthz")
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp.StatusCode == http.StatusOK
	})

	// 3. MCP requires the bearer token.
	unauthReq, _ := http.NewRequest(http.MethodPost, "http://"+addr+"/mcp", strings.NewReader(`{}`))
	unauthResp, err := http.DefaultClient.Do(unauthReq)
	if err != nil {
		t.Fatal(err)
	}
	unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated MCP status = %d", unauthResp.StatusCode)
	}

	// 4. Add a reminder via MCP due in ~2 seconds.
	transport := &mcp.StreamableClientTransport{
		Endpoint:   "http://" + addr + "/mcp",
		HTTPClient: &http.Client{Transport: bearerTransport{token: "e2e-secret"}},
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "e2e-client", Version: "0.1.0"}, nil)
	connCtx, connCancel := context.WithTimeout(ctx, 5*time.Second)
	defer connCancel()
	session, err := client.Connect(connCtx, transport, nil)
	if err != nil {
		t.Fatalf("mcp connect: %v", err)
	}
	defer session.Close()

	at := time.Now().Add(2 * time.Second).In(loc).Format(time.RFC3339)
	callCtx, callCancel := context.WithTimeout(ctx, 5*time.Second)
	defer callCancel()
	res, err := session.CallTool(callCtx, &mcp.CallToolParams{
		Name:      "add_reminder",
		Arguments: map[string]any{"text": "e2e напоминание", "at": at},
	})
	if err != nil {
		t.Fatalf("call add_reminder: %v", err)
	}
	if res.IsError {
		t.Fatalf("add_reminder error: %+v", res.Content)
	}

	// 5. The scheduler delivers it to Telegram with inline buttons.
	waitFor(t, 6*time.Second, "reminder delivery", func() bool {
		for _, m := range fake.Sent() {
			if m.ChatID == 111 && strings.Contains(m.Text, "e2e напоминание") && strings.Contains(string(m.Markup), "snooze:") {
				return true
			}
		}
		return false
	})

	// 6. Graceful shutdown.
	cancel()
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("Run returned error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("service did not stop in time")
	}
}
