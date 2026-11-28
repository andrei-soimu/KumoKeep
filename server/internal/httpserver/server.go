// Package httpserver wires KumoKeep's HTTP routes and middleware.
package httpserver

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/andrei-soimu/KumoKeep/server/internal/auth"
	"github.com/andrei-soimu/KumoKeep/server/internal/config"
	"github.com/andrei-soimu/KumoKeep/server/internal/files"
	"github.com/andrei-soimu/KumoKeep/server/internal/web"
)

// loginWindow is the rate-limit window for login and registration attempts.
const loginWindow = 15 * time.Minute

type Server struct {
	cfg   *config.Config
	auth  *auth.Service
	files *files.Service
	log   *slog.Logger

	loginByIP      *rateLimiter
	loginByAccount *rateLimiter
}

func New(cfg *config.Config, authSvc *auth.Service, filesSvc *files.Service, log *slog.Logger) *Server {
	return &Server{
		cfg:            cfg,
		auth:           authSvc,
		files:          filesSvc,
		log:            log,
		loginByIP:      newRateLimiter(20, loginWindow),
		loginByAccount: newRateLimiter(5, loginWindow),
	}
}

// Handler returns the root handler with all routes and middleware.
func (s *Server) Handler() http.Handler {
	api := http.NewServeMux()
	api.HandleFunc("GET /api/v1/health", s.handleHealth)
	api.HandleFunc("POST /api/v1/auth/login", s.handleLogin)
	api.HandleFunc("POST /api/v1/auth/register", s.handleRegister)
	api.Handle("POST /api/v1/auth/logout", s.requireUser(s.handleLogout))
	api.Handle("GET /api/v1/me", s.requireUser(s.handleMe))
	api.Handle("PATCH /api/v1/me", s.requireUser(s.handleUpdateMe))
	api.Handle("POST /api/v1/admin/invites", s.requireAdmin(s.handleCreateInvite))

	// Files (docs/ARCHITECTURE.md#sync-api)
	api.Handle("GET /api/v1/files", s.requireUser(s.handleResolve))
	api.Handle("GET /api/v1/files/{id}", s.requireUser(s.handleGetNode))
	api.Handle("PATCH /api/v1/files/{id}", s.requireUser(s.handleMoveNode))
	api.Handle("DELETE /api/v1/files/{id}", s.requireUser(s.handleTrashNode))
	api.Handle("GET /api/v1/files/{id}/children", s.requireUser(s.handleChildren))
	api.Handle("POST /api/v1/files/{id}/children", s.requireUser(s.handleCreateChild))
	api.Handle("GET /api/v1/files/{id}/content", s.requireUser(s.handleDownload))
	api.Handle("GET /api/v1/trash", s.requireUser(s.handleListTrash))
	api.Handle("POST /api/v1/trash/{id}/restore", s.requireUser(s.handleRestore))
	api.Handle("DELETE /api/v1/trash/{id}", s.requireUser(s.handlePurge))
	api.Handle("GET /api/v1/usage", s.requireUser(s.handleUsage))

	// Sync
	api.Handle("GET /api/v1/sync/snapshot", s.requireUser(s.handleSnapshot))
	api.Handle("GET /api/v1/sync/changes", s.requireUser(s.handleChanges))
	api.Handle("GET /api/v1/sync/events", s.requireUser(s.handleSyncEvents))

	// Resumable uploads (tus 1.0.0)
	api.HandleFunc("OPTIONS /api/v1/uploads", s.handleUploadOptions)
	api.Handle("POST /api/v1/uploads", s.requireUser(s.handleCreateUpload))
	api.Handle("HEAD /api/v1/uploads/{id}", s.requireUser(s.handleUploadHead))
	api.Handle("PATCH /api/v1/uploads/{id}", s.requireUser(s.handleUploadPatch))
	api.Handle("DELETE /api/v1/uploads/{id}", s.requireUser(s.handleUploadDelete))
	api.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", "no such endpoint")
	})

	root := http.NewServeMux()
	root.Handle("/api/", apiHeaders(api))
	root.Handle("/", web.Handler())

	// Rejects cross-origin state-changing browser requests (CSRF) using
	// Sec-Fetch-Site / Origin. Non-browser clients send neither and pass.
	csrf := http.NewCrossOriginProtection()

	var h http.Handler = root
	h = csrf.Handler(h)
	h = securityHeaders(s.cfg)(h)
	h = s.logRequests(h)
	h = s.recoverPanics(h)
	return h
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
