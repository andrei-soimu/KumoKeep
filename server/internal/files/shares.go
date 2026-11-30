package files

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"os"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/andrei-soimu/KumoKeep/server/internal/apperr"
	"github.com/andrei-soimu/KumoKeep/server/internal/auth"
	"github.com/andrei-soimu/KumoKeep/server/internal/db/store"
)

// Share links: read-only public access to one file or folder.

const (
	MaxShares            = 1000
	MinSharePasswordLen  = 6
	ShareAccessTTL       = time.Hour // how long an unlocked password-protected link stays open
	shareTokenBytes      = 18        // 144 bits, 24 URL-safe characters
	maxShareAccessTokens = 10000
)

var (
	ErrShareExpired          = apperr.New("share_expired", "this link has expired")
	ErrSharePasswordRequired = apperr.New("share_password_required", "this link is protected by a password")
	ErrWrongSharePassword    = apperr.New("wrong_share_password", "wrong password")
	ErrInvalidSharePassword  = &apperr.Error{Code: "invalid_share_password", Field: "password",
		Params: map[string]any{"min": MinSharePasswordLen}, Msg: "the password must be at least 6 characters"}
	ErrInvalidExpiry = &apperr.Error{Code: "invalid_expiry", Field: "expires_at", Msg: "the expiry must be in the future"}
	ErrTooManyShares = apperr.New("too_many_shares", "too many share links; revoke unused ones first").
				With(map[string]any{"max": MaxShares})
)

// Share is a link with the current state of what it points to.
type Share struct {
	store.Share
	Node Node
	// Live is false while the node is in the trash: the link doesn't work
	// then, and works again if it is restored.
	Live bool
}

func (sh Share) Expired(now time.Time) bool {
	return sh.ExpiresAt.Valid && sh.ExpiresAt.Int64 <= now.Unix()
}

func newShareToken() (string, error) {
	b := make([]byte, shareTokenBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// CreateShare makes a link to a live node. password and expiresAt are optional.
func (s *Service) CreateShare(ctx context.Context, userID, nodeID, password string, expiresAt *time.Time) (Share, error) {
	n, err := s.Get(ctx, userID, nodeID)
	if err != nil {
		return Share{}, err
	}
	var pwHash sql.NullString
	if password != "" {
		if utf8.RuneCountInString(password) < MinSharePasswordLen || len(password) > auth.MaxPasswordLen {
			return Share{}, ErrInvalidSharePassword
		}
		h, err := auth.HashPassword(password)
		if err != nil {
			return Share{}, err
		}
		pwHash = sql.NullString{String: h, Valid: true}
	}
	var exp sql.NullInt64
	if expiresAt != nil {
		if !expiresAt.After(s.now()) {
			return Share{}, ErrInvalidExpiry
		}
		exp = sql.NullInt64{Int64: expiresAt.Unix(), Valid: true}
	}
	if c, err := s.q.CountShares(ctx, userID); err != nil {
		return Share{}, err
	} else if c >= MaxShares {
		return Share{}, ErrTooManyShares
	}
	token, err := newShareToken()
	if err != nil {
		return Share{}, err
	}
	sh, err := s.q.CreateShare(ctx, store.CreateShareParams{
		ID: uuid.NewString(), UserID: userID, NodeID: n.ID, Token: token,
		PasswordHash: pwHash, ExpiresAt: exp, CreatedAt: s.now().Unix(),
	})
	if err != nil {
		return Share{}, err
	}
	return Share{Share: sh, Node: n, Live: true}, nil
}

func (s *Service) withNodes(ctx context.Context, userID string, rows []store.Share) ([]Share, error) {
	out := make([]Share, 0, len(rows))
	for _, sh := range rows {
		n, err := s.q.GetNode(ctx, store.GetNodeParams{ID: sh.NodeID, UserID: userID})
		if err != nil {
			return nil, err
		}
		p, live, err := nodePath(ctx, s.db, userID, n.ID)
		if err != nil {
			return nil, err
		}
		out = append(out, Share{Share: sh, Node: Node{Node: n, Path: p}, Live: live})
	}
	return out, nil
}

// ListShares returns the user's active links, newest first.
func (s *Service) ListShares(ctx context.Context, userID string) ([]Share, error) {
	rows, err := s.q.ListShares(ctx, userID)
	if err != nil {
		return nil, err
	}
	return s.withNodes(ctx, userID, rows)
}

// ListNodeShares returns the active links to one node.
func (s *Service) ListNodeShares(ctx context.Context, userID, nodeID string) ([]Share, error) {
	if _, err := s.Get(ctx, userID, nodeID); err != nil {
		return nil, err
	}
	rows, err := s.q.ListNodeShares(ctx, store.ListNodeSharesParams{UserID: userID, NodeID: nodeID})
	if err != nil {
		return nil, err
	}
	return s.withNodes(ctx, userID, rows)
}

var ErrShareNotFound = apperr.New("not_found", "no such share link")

func (s *Service) RevokeShare(ctx context.Context, userID, id string) error {
	n, err := s.q.RevokeShare(ctx, store.RevokeShareParams{
		RevokedAt: sql.NullInt64{Int64: s.now().Unix(), Valid: true}, ID: id, UserID: userID,
	})
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrShareNotFound
	}
	s.shareAccess.forgetShare(id)
	return nil
}

// PublicShare is a link opened by a visitor. Everything a visitor can reach
// is resolved from Root downwards, one validated name at a time, so nothing
// outside the shared node is reachable.
type PublicShare struct {
	store.Share
	Root Node
}

func (ps PublicShare) NeedsPassword() bool { return ps.PasswordHash.Valid }

// OpenShare looks up a link by its token. Unknown, revoked, and trashed or
// deleted targets are all ErrNotFound; an expired link is ErrShareExpired.
func (s *Service) OpenShare(ctx context.Context, token string) (PublicShare, error) {
	if len(token) != base64.RawURLEncoding.EncodedLen(shareTokenBytes) {
		return PublicShare{}, ErrNotFound
	}
	sh, err := s.q.GetShareByToken(ctx, token)
	if errors.Is(err, sql.ErrNoRows) {
		return PublicShare{}, ErrNotFound
	}
	if err != nil {
		return PublicShare{}, err
	}
	if sh.ExpiresAt.Valid && sh.ExpiresAt.Int64 <= s.now().Unix() {
		return PublicShare{}, ErrShareExpired
	}
	root, err := s.getLive(ctx, s.q, s.db, sh.UserID, sh.NodeID)
	if err != nil {
		return PublicShare{}, err // ErrNotFound while in the trash
	}
	return PublicShare{Share: sh, Root: root}, nil
}

// UnlockShare checks a link's password and returns an access token valid for
// ShareAccessTTL, to send with later requests (header or ?access=).
func (s *Service) UnlockShare(ps PublicShare, password string) (string, error) {
	if !ps.NeedsPassword() {
		return "", nil
	}
	ok, _, err := auth.VerifyPassword(password, ps.PasswordHash.String)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", ErrWrongSharePassword
	}
	return s.shareAccess.issue(ps.ID, s.now().Add(ShareAccessTTL))
}

// CheckShareAccess returns nil if the visitor may read the link's content.
func (s *Service) CheckShareAccess(ps PublicShare, accessToken string) error {
	if !ps.NeedsPassword() || s.shareAccess.valid(ps.ID, accessToken, s.now()) {
		return nil
	}
	return ErrSharePasswordRequired
}

// ShareResolve finds the node at rel (e.g. "/2026/IMG_1.jpg") inside the share.
// The returned node's Path is relative to the shared node ("/" for itself).
func (s *Service) ShareResolve(ctx context.Context, ps PublicShare, rel string) (Node, error) {
	parts, err := SplitPath(rel)
	if err != nil {
		return Node{}, ErrNotFound
	}
	n := ps.Root
	n.Path = "/"
	for _, name := range parts {
		if !n.IsDir() {
			return Node{}, ErrNotFound
		}
		c, err := s.q.GetLiveChild(ctx, store.GetLiveChildParams{UserID: ps.UserID, ParentID: nullStr(n.ID), Name: name})
		if errors.Is(err, sql.ErrNoRows) {
			return Node{}, ErrNotFound
		}
		if err != nil {
			return Node{}, err
		}
		n = Node{Node: c, Path: JoinPath(n.Path, name)}
	}
	return n, nil
}

// ShareChildren lists a folder inside a share, with paths relative to the share.
func (s *Service) ShareChildren(ctx context.Context, ps PublicShare, rel string) (Node, []Node, error) {
	dir, err := s.ShareResolve(ctx, ps, rel)
	if err != nil {
		return Node{}, nil, err
	}
	if !dir.IsDir() {
		return Node{}, nil, ErrNotADirectory
	}
	rows, err := s.q.ListLiveChildren(ctx, store.ListLiveChildrenParams{UserID: ps.UserID, ParentID: nullStr(dir.ID)})
	if err != nil {
		return Node{}, nil, err
	}
	out := make([]Node, len(rows))
	for i, c := range rows {
		out[i] = Node{Node: c, Path: JoinPath(dir.Path, c.Name)}
	}
	return dir, out, nil
}

// ShareOpen opens a file inside a share for download.
func (s *Service) ShareOpen(ctx context.Context, ps PublicShare, rel string) (*os.File, Node, error) {
	n, err := s.ShareResolve(ctx, ps, rel)
	if err != nil {
		return nil, Node{}, err
	}
	if n.IsDir() {
		return nil, Node{}, ErrNotAFile
	}
	f, full, err := s.Open(ctx, ps.UserID, n.ID)
	if err != nil {
		return nil, Node{}, err
	}
	full.Path = n.Path
	return f, full, nil
}

// CountShareDownload records a download for the owner's link list.
func (s *Service) CountShareDownload(ctx context.Context, ps PublicShare) {
	_ = s.q.CountShareDownload(ctx, store.CountShareDownloadParams{
		LastAccessedAt: sql.NullInt64{Int64: s.now().Unix(), Valid: true}, ID: ps.ID,
	})
}

// shareAccessTokens remembers unlocked links in memory (hashed). A restart
// just asks visitors for the password again.
type shareAccessTokens struct {
	mu     sync.Mutex
	tokens map[[32]byte]shareAccess
}

type shareAccess struct {
	shareID string
	expires time.Time
}

func (t *shareAccessTokens) issue(shareID string, expires time.Time) (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	tok := base64.RawURLEncoding.EncodeToString(b)
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.tokens == nil {
		t.tokens = map[[32]byte]shareAccess{}
	}
	if len(t.tokens) >= maxShareAccessTokens {
		now := time.Now()
		for k, v := range t.tokens {
			if v.expires.Before(now) {
				delete(t.tokens, k)
			}
		}
	}
	t.tokens[sha256.Sum256([]byte(tok))] = shareAccess{shareID: shareID, expires: expires}
	return tok, nil
}

func (t *shareAccessTokens) valid(shareID, tok string, now time.Time) bool {
	if tok == "" {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	a, ok := t.tokens[sha256.Sum256([]byte(tok))]
	return ok && a.shareID == shareID && now.Before(a.expires)
}

func (t *shareAccessTokens) forgetShare(shareID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for k, v := range t.tokens {
		if v.shareID == shareID {
			delete(t.tokens, k)
		}
	}
}
