package config

import (
	"strings"
	"testing"
	"time"
)

func envMap(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadFromDefaultsAndExplicitValues(t *testing.T) {
	env := map[string]string{
		"TELEGRAM_BOT_TOKEN": "123:abc",
		"MCP_TOKEN":          "secret",
	}
	c, err := LoadFrom(envMap(env))
	if err != nil {
		t.Fatal(err)
	}
	if c.ListenAddr != "127.0.0.1:8787" {
		t.Fatalf("addr = %q", c.ListenAddr)
	}
	if c.Timezone != "Europe/Moscow" || c.Location == nil {
		t.Fatalf("tz = %q", c.Timezone)
	}
	if c.TickInterval != 5*time.Second {
		t.Fatalf("tick = %v", c.TickInterval)
	}
	if c.CriticalDigestMinutes != 21*60 {
		t.Fatalf("critical digest minutes = %d, want 21:00", c.CriticalDigestMinutes)
	}
	if c.TelegramChatID != 0 {
		t.Fatalf("chat id = %d", c.TelegramChatID)
	}
	if !strings.HasSuffix(c.DBPath, "schedule.db") {
		t.Fatalf("db path = %q", c.DBPath)
	}

	env["TELEGRAM_CHAT_ID"] = "280381658"
	env["LISTEN_ADDR"] = "127.0.0.1:9999"
	env["DB_PATH"] = "/tmp/x.db"
	env["TZ"] = "UTC"
	env["TICK_INTERVAL"] = "1s"
	env["CRITICAL_DIGEST_TIME"] = "07:30"
	c, err = LoadFrom(envMap(env))
	if err != nil {
		t.Fatal(err)
	}
	if c.TelegramChatID != 280381658 || c.ListenAddr != "127.0.0.1:9999" || c.DBPath != "/tmp/x.db" || c.Timezone != "UTC" || c.TickInterval != time.Second || c.CriticalDigestMinutes != 7*60+30 {
		t.Fatalf("cfg = %+v", c)
	}
}

func TestLoadFromErrors(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"no token", map[string]string{"MCP_TOKEN": "x"}, "TELEGRAM_BOT_TOKEN"},
		{"no mcp token", map[string]string{"TELEGRAM_BOT_TOKEN": "x"}, "MCP_TOKEN"},
		{"bad chat", map[string]string{"TELEGRAM_BOT_TOKEN": "x", "MCP_TOKEN": "y", "TELEGRAM_CHAT_ID": "abc"}, "TELEGRAM_CHAT_ID"},
		{"bad tz", map[string]string{"TELEGRAM_BOT_TOKEN": "x", "MCP_TOKEN": "y", "TZ": "Mars/Olympus"}, "timezone"},
		{"bad interval", map[string]string{"TELEGRAM_BOT_TOKEN": "x", "MCP_TOKEN": "y", "TICK_INTERVAL": "soon"}, "TICK_INTERVAL"},
		{"negative interval", map[string]string{"TELEGRAM_BOT_TOKEN": "x", "MCP_TOKEN": "y", "TICK_INTERVAL": "-1s"}, "positive"},
		{"bad digest time format", map[string]string{"TELEGRAM_BOT_TOKEN": "x", "MCP_TOKEN": "y", "CRITICAL_DIGEST_TIME": "21"}, "CRITICAL_DIGEST_TIME"},
		{"bad digest hour", map[string]string{"TELEGRAM_BOT_TOKEN": "x", "MCP_TOKEN": "y", "CRITICAL_DIGEST_TIME": "25:00"}, "CRITICAL_DIGEST_TIME"},
		{"bad digest minute", map[string]string{"TELEGRAM_BOT_TOKEN": "x", "MCP_TOKEN": "y", "CRITICAL_DIGEST_TIME": "21:60"}, "CRITICAL_DIGEST_TIME"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := LoadFrom(envMap(tc.env))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want containing %q", err, tc.want)
			}
		})
	}
}
