package files

import (
	"context"
	"crypto/sha256"
	"strings"

	"github.com/andrei-soimu/KumoKeep/server/internal/apperr"
)

// MaxKnownHashes is how many hashes one KnownHashes call may ask about.
const MaxKnownHashes = 500

var ErrTooManyHashes = &apperr.Error{Code: "bad_request", Field: "sha256",
	Params: map[string]any{"max": MaxKnownHashes}, Msg: "too many hashes in one request"}

// KnownHashes returns which of the SHA-256 hashes belong to one of the
// user's files, anywhere and including the trash: the mobile app's photo
// backup skips those, so a photo the user already has (synced from a
// computer, or deleted on purpose) isn't uploaded again.
func (s *Service) KnownHashes(ctx context.Context, userID string, hashes [][]byte) ([][]byte, error) {
	if len(hashes) > MaxKnownHashes {
		return nil, ErrTooManyHashes
	}
	args := []any{userID}
	for _, h := range hashes {
		if len(h) != sha256.Size {
			return nil, &apperr.Error{Code: "bad_request", Field: "sha256", Msg: "hashes must be SHA-256, hex"}
		}
		args = append(args, h)
	}
	out := [][]byte{}
	if len(hashes) == 0 {
		return out, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT sha256 FROM nodes WHERE user_id = ? AND sha256 IN (?`+
		strings.Repeat(",?", len(hashes)-1)+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var h []byte
		if err := rows.Scan(&h); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}
