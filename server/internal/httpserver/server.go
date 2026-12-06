// Package httpserver wires KumoKeep's HTTP routes and middleware.
package httpserver

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/andrei-soimu/KumoKeep/server/internal/auth"
	"github.com/andrei-soimu/KumoKeep/server/internal/config"
	"github.com/andrei-soimu/KumoKeep/server/internal/files"
	"github.com/andrei-soimu/KumoKeep/server/internal/notes"
	"github.com/andrei-soimu/KumoKeep/server/internal/photos"
	"github.com/andrei-soimu/KumoKeep/server/internal/vault"
	"github.com/andrei-soimu/KumoKeep/server/internal/web"
)

// loginWindow is the rate-limit window for login and registration attempts.
const loginWindow = 15 * time.Minute

type Server struct {
	cfg    *config.Config
	auth   *auth.Service
	files  *files.Service
	notes  *notes.Service
	photos *photos.Service
	vault  *vault.Service
	log    *slog.Logger

	loginByIP      *rateLimiter
	loginByAccount *rateLimiter
	tokenByIP      *rateLimiter
	davFailByIP    *rateLimiter
	davLocks       davLocks

	shareMissByIP    *rateLimiter
	shareUnlockFails *rateLimiter
}

func New(cfg *config.Config, authSvc *auth.Service, filesSvc *files.Service, notesSvc *notes.Service, photosSvc *photos.Service,
	vaultSvc *vault.Service, log *slog.Logger) *Server {
	s := &Server{
		cfg:            cfg,
		auth:           authSvc,
		files:          filesSvc,
		notes:          notesSvc,
		photos:         photosSvc,
		vault:          vaultSvc,
		log:            log,
		loginByIP:      newRateLimiter(20, loginWindow),
		loginByAccount: newRateLimiter(5, loginWindow),
		tokenByIP:      newRateLimiter(60, loginWindow),
		davFailByIP:    newRateLimiter(30, loginWindow),

		shareMissByIP:    newRateLimiter(50, loginWindow),
		shareUnlockFails: newRateLimiter(10, loginWindow),
	}
	vaultSvc.ClientIP = s.clientIP
	// Passkeys belong to the web app's origin; in development also to the
	// Vite dev server's (make dev-web), which proxies the API.
	var devOrigins []string
	if cfg.Dev {
		devOrigins = []string{"http://localhost:5173"}
	}
	if err := authSvc.SetRelyingParty(cfg.BaseURL, devOrigins...); err != nil {
		log.Error("passkeys disabled", "err", err)
	}
	return s
}

// Handler returns the root handler with all routes and middleware.
func (s *Server) Handler() http.Handler {
	api := http.NewServeMux()
	api.HandleFunc("GET /api/v1/health", s.handleHealth)
	api.HandleFunc("POST /api/v1/auth/login", s.handleLogin)
	api.HandleFunc("POST /api/v1/auth/register", s.handleRegister)
	api.Handle("POST /api/v1/auth/logout", s.requireSession(s.handleLogout))
	api.Handle("GET /api/v1/me", s.requireUser(s.handleMe))
	api.Handle("PATCH /api/v1/me", s.requireUser(s.handleUpdateMe))
	api.Handle("POST /api/v1/admin/invites", s.requireAdmin(s.handleCreateInvite))
	api.Handle("GET /api/v1/admin/activity", s.requireAdmin(s.handleAdminActivity))
	api.Handle("GET /api/v1/account/activity", s.requireSession(s.handleMyActivity))

	// Two-step sign-in (docs/ARCHITECTURE.md#two-step-sign-in)
	api.HandleFunc("POST /api/v1/auth/login/second-step", s.handleLoginSecondStep)
	api.HandleFunc("POST /api/v1/auth/login/passkey/options", s.handlePasskeyLoginOptions)
	api.HandleFunc("POST /api/v1/auth/login/passkey", s.handlePasskeyLogin)
	api.Handle("GET /api/v1/account/two-step", s.requireSession(s.handleTwoStepStatus))
	api.Handle("POST /api/v1/account/two-step/totp/setup", s.requireSession(s.handleTOTPSetup))
	api.Handle("POST /api/v1/account/two-step/totp", s.requireSession(s.handleTOTPEnable))
	api.Handle("POST /api/v1/account/two-step/totp/disable", s.requireSession(s.handleTOTPDisable))
	api.Handle("POST /api/v1/account/two-step/passkeys/options", s.requireSession(s.handlePasskeyOptions))
	api.Handle("POST /api/v1/account/two-step/passkeys", s.requireSession(s.handleAddPasskey))
	api.Handle("PATCH /api/v1/account/two-step/passkeys/{id}", s.requireSession(s.handleRenamePasskey))
	api.Handle("DELETE /api/v1/account/two-step/passkeys/{id}", s.requireSession(s.handleDeletePasskey))
	api.Handle("POST /api/v1/account/two-step/recovery-codes", s.requireSession(s.handleRecoveryCodes))

	// Devices (docs/ARCHITECTURE.md#desktop-login)
	api.Handle("POST /api/v1/devices/authorize", s.requireSession(s.handleDeviceAuthorize))
	api.HandleFunc("POST /api/v1/devices/token", s.handleDeviceToken)
	api.HandleFunc("POST /api/v1/devices/login", s.handleDeviceLogin)
	api.HandleFunc("POST /api/v1/devices/login/second-step", s.handleDeviceLoginSecondStep)
	api.Handle("GET /api/v1/devices", s.requireSession(s.handleListDevices))
	api.Handle("DELETE /api/v1/devices/current", s.requireUser(s.handleRevokeCurrentDevice))
	api.Handle("DELETE /api/v1/devices/{id}", s.requireSession(s.handleRevokeDevice))
	api.Handle("GET /api/v1/app-passwords", s.requireSession(s.handleListAppPasswords))
	api.Handle("POST /api/v1/app-passwords", s.requireSession(s.handleCreateAppPassword))
	api.Handle("DELETE /api/v1/app-passwords/{id}", s.requireSession(s.handleRevokeAppPassword))

	// Files (docs/ARCHITECTURE.md#sync-api)
	api.Handle("GET /api/v1/files", s.requireScope(auth.ScopeFiles, s.handleResolve))
	api.Handle("GET /api/v1/files/{id}", s.requireScope(auth.ScopeFiles, s.handleGetNode))
	api.Handle("PATCH /api/v1/files/{id}", s.requireScope(auth.ScopeFiles, s.handleMoveNode))
	api.Handle("DELETE /api/v1/files/{id}", s.requireScope(auth.ScopeFiles, s.handleTrashNode))
	api.Handle("GET /api/v1/files/{id}/children", s.requireScope(auth.ScopeFiles, s.handleChildren))
	api.Handle("POST /api/v1/files/{id}/children", s.requireScope(auth.ScopeFiles, s.handleCreateChild))
	api.Handle("GET /api/v1/files/{id}/content", s.requireScope(auth.ScopeFiles, s.handleDownload))
	api.Handle("GET /api/v1/trash", s.requireScope(auth.ScopeFiles, s.handleListTrash))
	api.Handle("DELETE /api/v1/trash", s.requireScope(auth.ScopeFiles, s.handleEmptyTrash))
	api.Handle("POST /api/v1/trash/{id}/restore", s.requireScope(auth.ScopeFiles, s.handleRestore))
	api.Handle("DELETE /api/v1/trash/{id}", s.requireScope(auth.ScopeFiles, s.handlePurge))
	api.Handle("GET /api/v1/usage", s.requireScope(auth.ScopeFiles, s.handleUsage))

	// Notes: Markdown files under /Notes, so the files scope covers them.
	// Renaming, moving and deleting go through the files API.
	api.Handle("GET /api/v1/notes", s.requireScope(auth.ScopeFiles, s.handleListNotes))
	api.Handle("POST /api/v1/notes", s.requireScope(auth.ScopeFiles, s.handleCreateNote))
	api.Handle("GET /api/v1/notes/overview", s.requireScope(auth.ScopeFiles, s.handleNotesOverview))
	api.Handle("POST /api/v1/notes/notebooks", s.requireScope(auth.ScopeFiles, s.handleCreateNotebook))
	api.Handle("GET /api/v1/notes/{id}", s.requireScope(auth.ScopeFiles, s.handleGetNote))
	api.Handle("PUT /api/v1/notes/{id}/content", s.requireScope(auth.ScopeFiles, s.handleSaveNote))
	api.Handle("GET /api/v1/notes/{id}/attachment", s.requireScope(auth.ScopeFiles, s.handleNoteAttachment))
	api.Handle("POST /api/v1/notes/{id}/attachments", s.requireScope(auth.ScopeFiles, s.handleAddNoteAttachment))

	// Photos: images and videos under /Photos, also covered by the files scope.
	api.Handle("GET /api/v1/photos", s.requireScope(auth.ScopeFiles, s.handleTimeline))
	api.Handle("POST /api/v1/photos/upload-folder", s.requireScope(auth.ScopeFiles, s.handleUploadFolder))
	api.Handle("POST /api/v1/photos/known", s.requireScope(auth.ScopeFiles, s.handleKnownPhotos))
	api.Handle("GET /api/v1/photos/{id}", s.requireScope(auth.ScopeFiles, s.handleGetPhoto))
	api.Handle("GET /api/v1/photos/{id}/thumbnail", s.requireScope(auth.ScopeFiles, s.handleThumbnail))
	// The password vault, as the web app sees it (signed-in browsers only).
	api.Handle("GET /api/v1/vault", s.requireSession(s.handleVaultStatus))
	api.Handle("POST /api/v1/vault/registration", s.requireSession(s.handleVaultRegistration))
	api.Handle("DELETE /api/v1/vault/devices/{id}", s.requireSession(s.handleVaultSignOutDevice))
	api.Handle("POST /api/v1/vault/unlock-key", s.requireSession(s.handleVaultUnlockKey))
	api.Handle("PUT /api/v1/vault/master-password", s.requireSession(s.handleVaultMasterPassword))
	api.Handle("POST /api/v1/vault/two-factor/setup", s.requireSession(s.handleVaultTwoFactorSetup))
	api.Handle("POST /api/v1/vault/two-factor", s.requireSession(s.handleVaultTwoFactorEnable))
	api.Handle("POST /api/v1/vault/two-factor/disable", s.requireSession(s.handleVaultTwoFactorDisable))
	// Backups for the desktop client: device tokens need vault.backup.
	api.Handle("GET /api/v1/vault/backup", s.requireScope(auth.ScopeVaultBackup, s.handleVaultBackup))
	api.Handle("POST /api/v1/vault/restore", s.requireScope(auth.ScopeVaultBackup, s.handleVaultRestore))
	api.Handle("GET /api/v1/vault/orgs", s.requireSession(s.handleVaultOrgs))
	api.Handle("POST /api/v1/vault/orgs", s.requireSession(s.handleVaultCreateOrg))
	api.Handle("PATCH /api/v1/vault/orgs/{id}", s.requireSession(s.handleVaultRenameOrg))
	api.Handle("DELETE /api/v1/vault/orgs/{id}", s.requireSession(s.handleVaultDeleteOrg))
	api.Handle("POST /api/v1/vault/orgs/{id}/accept", s.requireSession(s.handleVaultAcceptOrg))
	api.Handle("POST /api/v1/vault/orgs/{id}/leave", s.requireSession(s.handleVaultLeaveOrg))
	api.Handle("GET /api/v1/vault/orgs/{id}/candidate", s.requireSession(s.handleVaultCandidate))
	api.Handle("POST /api/v1/vault/orgs/{id}/members", s.requireSession(s.handleVaultAddMember))
	api.Handle("PUT /api/v1/vault/orgs/{id}/members/{member}", s.requireSession(s.handleVaultUpdateMember))
	api.Handle("DELETE /api/v1/vault/orgs/{id}/members/{member}", s.requireSession(s.handleVaultRemoveMember))
	api.Handle("POST /api/v1/vault/orgs/{id}/collections", s.requireSession(s.handleVaultCreateCollection))
	api.Handle("PATCH /api/v1/vault/orgs/{id}/collections/{collection}", s.requireSession(s.handleVaultRenameCollection))
	api.Handle("DELETE /api/v1/vault/orgs/{id}/collections/{collection}", s.requireSession(s.handleVaultDeleteCollection))

	api.Handle("GET /api/v1/albums", s.requireScope(auth.ScopeFiles, s.handleListAlbums))
	api.Handle("POST /api/v1/albums", s.requireScope(auth.ScopeFiles, s.handleCreateAlbum))
	api.Handle("GET /api/v1/albums/{id}", s.requireScope(auth.ScopeFiles, s.handleGetAlbum))
	api.Handle("PATCH /api/v1/albums/{id}", s.requireScope(auth.ScopeFiles, s.handleUpdateAlbum))
	api.Handle("DELETE /api/v1/albums/{id}", s.requireScope(auth.ScopeFiles, s.handleDeleteAlbum))
	api.Handle("POST /api/v1/albums/{id}/photos", s.requireScope(auth.ScopeFiles, s.albumItems(true)))
	api.Handle("POST /api/v1/albums/{id}/photos/remove", s.requireScope(auth.ScopeFiles, s.albumItems(false)))
	api.Handle("POST /api/v1/albums/{id}/shares", s.requireScope(auth.ScopeFiles, s.handleCreateAlbumShare))
	api.Handle("GET /api/v1/albums/{id}/shares", s.requireScope(auth.ScopeFiles, s.handleListAlbumShares))

	// Share links: owners
	api.Handle("POST /api/v1/files/{id}/shares", s.requireScope(auth.ScopeFiles, s.handleCreateShare))
	api.Handle("GET /api/v1/files/{id}/shares", s.requireScope(auth.ScopeFiles, s.handleListNodeShares))
	api.Handle("GET /api/v1/shares", s.requireScope(auth.ScopeFiles, s.handleListShares))
	api.Handle("DELETE /api/v1/shares/{id}", s.requireScope(auth.ScopeFiles, s.handleRevokeShare))
	// Share links: visitors (no login)
	api.HandleFunc("GET /api/v1/public/shares/{token}", s.handlePublicShare)
	api.HandleFunc("POST /api/v1/public/shares/{token}/unlock", s.handleUnlockShare)
	api.HandleFunc("GET /api/v1/public/shares/{token}/children", s.handlePublicShareChildren)
	api.HandleFunc("GET /api/v1/public/shares/{token}/content", s.handlePublicShareContent)
	api.HandleFunc("GET /api/v1/public/shares/{token}/zip", s.handlePublicShareZip)
	api.HandleFunc("POST /api/v1/public/shares/{token}/zip", s.handlePublicShareZip)
	api.HandleFunc("GET /api/v1/public/shares/{token}/photos", s.handlePublicAlbumPhotos)
	api.HandleFunc("GET /api/v1/public/shares/{token}/photos/{id}/thumbnail", s.handlePublicAlbumThumbnail)
	api.HandleFunc("GET /api/v1/public/shares/{token}/photos/{id}/content", s.handlePublicAlbumContent)

	// Sync
	api.Handle("GET /api/v1/sync/snapshot", s.requireScope(auth.ScopeFiles, s.handleSnapshot))
	api.Handle("GET /api/v1/sync/changes", s.requireScope(auth.ScopeFiles, s.handleChanges))
	api.Handle("GET /api/v1/sync/events", s.requireScope(auth.ScopeFiles, s.handleSyncEvents))

	// Resumable uploads (tus 1.0.0)
	api.HandleFunc("OPTIONS /api/v1/uploads", s.handleUploadOptions)
	api.Handle("POST /api/v1/uploads", s.requireScope(auth.ScopeFiles, s.handleCreateUpload))
	api.Handle("HEAD /api/v1/uploads/{id}", s.requireScope(auth.ScopeFiles, s.handleUploadHead))
	api.Handle("PATCH /api/v1/uploads/{id}", s.requireScope(auth.ScopeFiles, s.handleUploadPatch))
	api.Handle("DELETE /api/v1/uploads/{id}", s.requireScope(auth.ScopeFiles, s.handleUploadDelete))
	api.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", "no such endpoint")
	})

	root := http.NewServeMux()
	root.Handle("/api/", apiHeaders(api))
	root.HandleFunc(davPrefix+"/", s.handleDAV)
	root.HandleFunc(davPrefix, s.handleDAV)
	root.Handle("/s/", noIndex(web.Handler())) // public share pages
	root.Handle(vault.Prefix+"/", s.vault.Handler())
	root.Handle("/", web.Handler())

	// Rejects cross-origin state-changing browser requests (CSRF) using
	// Sec-Fetch-Site / Origin. Non-browser clients send neither and pass.
	csrf := http.NewCrossOriginProtection()
	// The vault uses bearer tokens, never cookies, and browser extensions
	// call it from their own origin.
	csrf.AddInsecureBypassPattern(vault.Prefix + "/")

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
