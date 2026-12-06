package photos

import (
	"context"
	"database/sql"
	"errors"
	"image"
	"io"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/andrei-soimu/KumoKeep/server/internal/apperr"
)

const (
	maxAlbumName = 100
	maxAlbums    = 1000
	maxBatch     = 1000 // photos added or removed at once
)

var (
	ErrAlbumNotFound    = apperr.New("not_found", "no such album")
	ErrInvalidAlbumName = &apperr.Error{Code: "invalid_album_name", Field: "name", Params: map[string]any{"max": maxAlbumName},
		Msg: "an album needs a name of at most 100 characters"}
	ErrTooManyAlbums = &apperr.Error{Code: "too_many_albums", Params: map[string]any{"max": maxAlbums}, Msg: "too many albums"}
	ErrTooManyPhotos = &apperr.Error{Code: "bad_request", Field: "ids", Msg: "at most 1000 photos at once"}
	ErrInvalidSort   = &apperr.Error{Code: "bad_request", Field: "sort", Msg: `sort is "added" or "taken"`}
)

// How an album orders its photos.
const (
	SortAdded = "added" // in the order they were added, the first first
	SortTaken = "taken" // by date taken, newest first, like the timeline
)

type Album struct {
	ID        string
	Name      string
	Count     int
	CoverID   string // the chosen cover, else the first photo as sorted; '' if empty
	Sort      string // SortAdded or SortTaken
	CreatedAt time.Time
	UpdatedAt time.Time
}

func albumName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > maxAlbumName || strings.ContainsFunc(name, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return "", ErrInvalidAlbumName
	}
	return name, nil
}

const albumColumns = `a.id, a.name, a.sort, a.created_at, a.updated_at,
	(SELECT count(*) FROM album_items i JOIN photos p ON p.node_id = i.node_id WHERE i.album_id = a.id),
	COALESCE((SELECT p.node_id FROM photos p WHERE p.node_id = a.cover_node_id
		AND EXISTS (SELECT 1 FROM album_items i WHERE i.album_id = a.id AND i.node_id = p.node_id)),
		(SELECT p.node_id FROM album_items i JOIN photos p ON p.node_id = i.node_id
		 WHERE i.album_id = a.id
		 ORDER BY CASE WHEN a.sort = 'taken' THEN -p.taken_ms ELSE i.position END, p.node_id LIMIT 1), '')`

func scanAlbum(row interface{ Scan(...any) error }) (Album, error) {
	var a Album
	var created, updated int64
	err := row.Scan(&a.ID, &a.Name, &a.Sort, &created, &updated, &a.Count, &a.CoverID)
	a.CreatedAt, a.UpdatedAt = time.Unix(created, 0).UTC(), time.Unix(updated, 0).UTC()
	return a, err
}

// Albums lists the user's albums, most recently changed first. Counts only
// photos still in /Photos.
func (s *Service) Albums(ctx context.Context, userID string) ([]Album, error) {
	if err := s.catchUp(ctx, userID); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+albumColumns+` FROM albums a WHERE a.user_id = ? ORDER BY a.updated_at DESC, a.name`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Album{}
	for rows.Next() {
		a, err := scanAlbum(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Service) album(ctx context.Context, userID, id string) (Album, error) {
	a, err := scanAlbum(s.db.QueryRowContext(ctx, `SELECT `+albumColumns+` FROM albums a WHERE a.id = ? AND a.user_id = ?`, id, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return Album{}, ErrAlbumNotFound
	}
	return a, err
}

// Album returns one album.
func (s *Service) Album(ctx context.Context, userID, id string) (Album, error) {
	if err := s.catchUp(ctx, userID); err != nil {
		return Album{}, err
	}
	return s.album(ctx, userID, id)
}

func (s *Service) CreateAlbum(ctx context.Context, userID, name string) (Album, error) {
	name, err := albumName(name)
	if err != nil {
		return Album{}, err
	}
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM albums WHERE user_id = ?`, userID).Scan(&n); err != nil {
		return Album{}, err
	}
	if n >= maxAlbums {
		return Album{}, ErrTooManyAlbums
	}
	id, now := uuid.NewString(), time.Now().Unix()
	if _, err := s.db.ExecContext(ctx, `INSERT INTO albums (id, user_id, name, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`,
		id, userID, name, now, now); err != nil {
		return Album{}, err
	}
	return s.album(ctx, userID, id)
}

// AlbumChanges are the fields to update; nil leaves a field alone.
type AlbumChanges struct {
	Name    *string
	CoverID *string // '' clears the chosen cover
	Sort    *string // SortAdded or SortTaken
}

func (s *Service) UpdateAlbum(ctx context.Context, userID, id string, c AlbumChanges) (Album, error) {
	if _, err := s.album(ctx, userID, id); err != nil {
		return Album{}, err
	}
	now := time.Now().Unix()
	if c.Name != nil {
		name, err := albumName(*c.Name)
		if err != nil {
			return Album{}, err
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE albums SET name = ?, updated_at = ? WHERE id = ?`, name, now, id); err != nil {
			return Album{}, err
		}
	}
	if c.Sort != nil {
		if *c.Sort != SortAdded && *c.Sort != SortTaken {
			return Album{}, ErrInvalidSort
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE albums SET sort = ?, updated_at = ? WHERE id = ?`, *c.Sort, now, id); err != nil {
			return Album{}, err
		}
	}
	if c.CoverID != nil {
		var cover any
		if *c.CoverID != "" {
			var ok bool
			if err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM album_items WHERE album_id = ? AND node_id = ?)`,
				id, *c.CoverID).Scan(&ok); err != nil {
				return Album{}, err
			}
			if !ok {
				return Album{}, ErrNotAPhoto
			}
			cover = *c.CoverID
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE albums SET cover_node_id = ?, updated_at = ? WHERE id = ?`, cover, now, id); err != nil {
			return Album{}, err
		}
	}
	return s.album(ctx, userID, id)
}

// DeleteAlbum deletes an album; its photos stay.
func (s *Service) DeleteAlbum(ctx context.Context, userID, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM albums WHERE id = ? AND user_id = ?`, id, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrAlbumNotFound
	}
	return nil
}

// AddToAlbum adds photos, after those already in it and in the order
// given (ids already in it keep their place). Every id must be one of the
// user's photos.
func (s *Service) AddToAlbum(ctx context.Context, userID, albumID string, ids []string) (Album, error) {
	return s.changeItems(ctx, userID, albumID, ids, true)
}

// RemoveFromAlbum takes photos out of an album; the files stay.
func (s *Service) RemoveFromAlbum(ctx context.Context, userID, albumID string, ids []string) (Album, error) {
	return s.changeItems(ctx, userID, albumID, ids, false)
}

func (s *Service) changeItems(ctx context.Context, userID, albumID string, ids []string, add bool) (Album, error) {
	if len(ids) > maxBatch {
		return Album{}, ErrTooManyPhotos
	}
	if err := s.catchUp(ctx, userID); err != nil {
		return Album{}, err
	}
	if _, err := s.album(ctx, userID, albumID); err != nil {
		return Album{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Album{}, err
	}
	defer tx.Rollback()
	now := time.Now().Unix()
	for _, id := range ids {
		if add {
			var ok bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM photos WHERE node_id = ? AND user_id = ?)`, id, userID).Scan(&ok); err != nil {
				return Album{}, err
			}
			if !ok {
				return Album{}, ErrNotAPhoto
			}
			_, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO album_items (album_id, node_id, added_at, position)
				VALUES (?, ?, ?, (SELECT COALESCE(MAX(position), 0) + 1 FROM album_items WHERE album_id = ?))`, albumID, id, now, albumID)
		} else {
			_, err = tx.ExecContext(ctx, `DELETE FROM album_items WHERE album_id = ? AND node_id = ?`, albumID, id)
		}
		if err != nil {
			return Album{}, err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE albums SET updated_at = ? WHERE id = ?`, now, albumID); err != nil {
		return Album{}, err
	}
	if err := tx.Commit(); err != nil {
		return Album{}, err
	}
	return s.album(ctx, userID, albumID)
}

// AlbumsOf lists the albums a photo is in.
func (s *Service) AlbumsOf(ctx context.Context, userID, photoID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT i.album_id FROM album_items i JOIN albums a ON a.id = i.album_id
		WHERE i.node_id = ? AND a.user_id = ?`, photoID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// imageSize reads the pixel size of formats Go can decode.
func imageSize(f *os.File) (int, int) {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return 0, 0
	}
	cfg, _, err := image.DecodeConfig(f)
	if err != nil {
		return 0, 0
	}
	return cfg.Width, cfg.Height
}

// AlbumPhoto returns a photo if it's in the album (an album link serves
// only those).
func (s *Service) AlbumPhoto(ctx context.Context, userID, albumID, photoID string) (Photo, error) {
	p, err := scanPhoto(s.db.QueryRowContext(ctx, `SELECT `+photoColumns+` FROM photos p
		JOIN album_items a ON a.node_id = p.node_id AND a.album_id = ?
		WHERE p.node_id = ? AND p.user_id = ?`, albumID, photoID, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return Photo{}, ErrNotAPhoto
	}
	return p, err
}
