package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/ignat/telegram-schedule/internal/bot"
	"github.com/ignat/telegram-schedule/internal/config"
	"github.com/ignat/telegram-schedule/internal/mcpserver"
	"github.com/ignat/telegram-schedule/internal/opencode"
	"github.com/ignat/telegram-schedule/internal/scheduler"
	"github.com/ignat/telegram-schedule/internal/store"
	"github.com/ignat/telegram-schedule/internal/telegram"
)

// Run starts the whole service (Telegram poller, scheduler and MCP HTTP server)
// and blocks until ctx is cancelled or a fatal server error occurs.
func Run(ctx context.Context, cfg *config.Config, logger *slog.Logger) error {
	if logger == nil {
		logger = slog.Default()
	}
	st, err := store.Open(cfg.DBPath, cfg.Location)
	if err != nil {
		return err
	}
	defer st.Close()

	httpClient := &http.Client{}
	var tg *telegram.Client
	if cfg.TelegramBaseURL != "" {
		tg = telegram.NewClientWithBase(cfg.TelegramToken, cfg.TelegramBaseURL, httpClient)
	} else {
		tg = telegram.NewClient(cfg.TelegramToken, httpClient)
	}
	titleResolver := opencode.NewHTTPResolver(cfg.OpenCodeServiceFile, httpClient, 5*time.Minute, time.Now)
	b := bot.New(tg, st, bot.Options{
		ChatID:      cfg.TelegramChatID,
		PollTimeout: 25 * time.Second,
		Now:         time.Now,
		Logger:      logger,
		Resolver:    titleResolver,
	})
	sched := scheduler.New(st, b, time.Now, logger)
	if cfg.CriticalDigestMinutes > 0 {
		sched.SetCriticalDigestMinutes(cfg.CriticalDigestMinutes)
	}
	mcpSrv := mcpserver.New(st, cfg.MCPToken, titleResolver, time.Now, logger)

	ln, err := net.Listen("tcp", cfg.ListenAddr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", cfg.ListenAddr, err)
	}
	httpSrv := &http.Server{
		Handler:           mcpSrv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() {
		if err := httpSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			select {
			case errCh <- err:
			default:
			}
		}
	}()

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		b.Run(runCtx)
	}()
	go func() {
		defer wg.Done()
		sched.Run(runCtx, cfg.TickInterval)
	}()

	logger.Info("telegram-schedule service started", "listen", ln.Addr().String(), "db", cfg.DBPath)

	var runErr error
	select {
	case <-ctx.Done():
	case err := <-errCh:
		runErr = fmt.Errorf("http server: %w", err)
		cancel()
	}

	// Give active requests a moment, then force-close hanging MCP streams.
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer shutdownCancel()
	if err := httpSrv.Shutdown(shutdownCtx); err != nil {
		_ = httpSrv.Close()
	}
	cancel()
	wg.Wait()
	return runErr
}
