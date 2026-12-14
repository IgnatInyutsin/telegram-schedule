package mcpserver

import (
	"crypto/subtle"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ignat/telegram-schedule/internal/opencode"
	"github.com/ignat/telegram-schedule/internal/store"
)

// Server exposes the personal reminder service over MCP (Streamable HTTP).
// It intentionally sets no ServerOptions.Instructions: the server must behave
// like any other global MCP server without injecting text into agent prompts.
type Server struct {
	st       *store.Store
	token    string
	resolver opencode.Resolver
	now      func() time.Time
	loc      *time.Location
	mcpSrv   *mcp.Server
	handler  http.Handler
}

func New(st *store.Store, token string, resolver opencode.Resolver, now func() time.Time, logger *slog.Logger) *Server {
	if now == nil {
		now = time.Now
	}
	if logger == nil {
		logger = slog.Default()
	}
	s := &Server{
		st:       st,
		token:    token,
		resolver: resolver,
		now:      now,
		loc:      st.Location(),
	}
	s.mcpSrv = mcp.NewServer(&mcp.Implementation{Name: "telegram-schedule", Version: "1.0.0"}, nil)
	s.registerTools()

	streamable := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return s.mcpSrv
	}, &mcp.StreamableHTTPOptions{
		JSONResponse:   true,
		SessionTimeout: 30 * time.Minute,
		Logger:         logger,
	})
	mux := http.NewServeMux()
	mux.Handle("/mcp", s.requireBearer(streamable))
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	s.handler = mux
	return s
}

// Handler returns the HTTP handler with "/mcp" (Bearer-protected) and "/healthz".
func (s *Server) Handler() http.Handler { return s.handler }

func (s *Server) requireBearer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		const prefix = "Bearer "
		if !strings.HasPrefix(auth, prefix) {
			unauthorized(w)
			return
		}
		got := strings.TrimPrefix(auth, prefix)
		if subtle.ConstantTimeCompare([]byte(got), []byte(s.token)) != 1 {
			unauthorized(w)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func unauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusUnauthorized)
	_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
}
