package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	TelegramToken       string
	TelegramBaseURL     string // optional Bot API base override (tests/dev)
	TelegramChatID      int64  // 0 means: bind to the first chat that sends /start
	MCPToken            string
	ListenAddr          string
	DBPath              string
	Timezone            string
	Location            *time.Location
	TickInterval        time.Duration
	OpenCodeServiceFile string // optional override for ~/.local/state/opencode/service.json
}

// Load reads configuration from the environment.
func Load() (*Config, error) {
	return LoadFrom(os.Getenv)
}

func LoadFrom(getenv func(string) string) (*Config, error) {
	c := &Config{
		TelegramToken:       strings.TrimSpace(getenv("TELEGRAM_BOT_TOKEN")),
		TelegramBaseURL:     strings.TrimSpace(getenv("TELEGRAM_API_BASE")),
		MCPToken:            strings.TrimSpace(getenv("MCP_TOKEN")),
		ListenAddr:          strings.TrimSpace(getenv("LISTEN_ADDR")),
		DBPath:              strings.TrimSpace(getenv("DB_PATH")),
		Timezone:            strings.TrimSpace(getenv("TZ")),
		OpenCodeServiceFile: strings.TrimSpace(getenv("OPENCODE_SERVICE_FILE")),
	}
	if c.TelegramToken == "" {
		return nil, fmt.Errorf("TELEGRAM_BOT_TOKEN is required")
	}
	if c.MCPToken == "" {
		return nil, fmt.Errorf("MCP_TOKEN is required")
	}
	if c.ListenAddr == "" {
		c.ListenAddr = "127.0.0.1:8787"
	}
	if c.DBPath == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("resolve home dir: %w", err)
		}
		c.DBPath = filepath.Join(home, ".local", "share", "telegram-schedule", "schedule.db")
	}
	if c.Timezone == "" {
		c.Timezone = "Europe/Moscow"
	}
	loc, err := time.LoadLocation(c.Timezone)
	if err != nil {
		return nil, fmt.Errorf("load timezone %q: %w", c.Timezone, err)
	}
	c.Location = loc

	if raw := strings.TrimSpace(getenv("TELEGRAM_CHAT_ID")); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("TELEGRAM_CHAT_ID must be an integer: %w", err)
		}
		c.TelegramChatID = id
	}

	c.TickInterval = 5 * time.Second
	if raw := strings.TrimSpace(getenv("TICK_INTERVAL")); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil {
			return nil, fmt.Errorf("TICK_INTERVAL must be a duration: %w", err)
		}
		if d <= 0 {
			return nil, fmt.Errorf("TICK_INTERVAL must be positive")
		}
		c.TickInterval = d
	}
	return c, nil
}
