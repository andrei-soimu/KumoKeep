package files

import "github.com/andrei-soimu/KumoKeep/server/internal/apperr"

var (
	ErrNotFound    = apperr.New("not_found", "no such file or folder")
	ErrInvalidName = &apperr.Error{Code: "invalid_name", Field: "name", Params: map[string]any{"max": MaxNameBytes},
		Msg: "names must be 1-255 bytes and can't contain '/' or control characters, or be '.' or '..'"}
	ErrNameTaken       = &apperr.Error{Code: "name_taken", Field: "name", Msg: "an item with this name already exists here"}
	ErrNotADirectory   = apperr.New("not_a_directory", "the target is not a folder")
	ErrNotAFile        = apperr.New("not_a_file", "the item is a folder, not a file")
	ErrInvalidMove     = apperr.New("invalid_move", "a folder can't be moved into itself or one of its subfolders")
	ErrRootReadonly    = apperr.New("root_readonly", "the root folder can't be renamed, moved or deleted")
	ErrVersionConflict = apperr.New("version_conflict", "the item changed since it was last read") // params: current_version
	ErrQuotaExceeded   = apperr.New("quota_exceeded", "storage quota exceeded")                     // params: quota_bytes, used_bytes
	ErrUploadTooLarge  = apperr.New("upload_too_large", "upload exceeds the maximum size")          // params: max_bytes
	ErrUploadOffset    = apperr.New("upload_offset_mismatch", "upload offset doesn't match the bytes received") // params: offset
	ErrUploadBusy      = apperr.New("upload_busy", "another request is writing to this upload")
	ErrChecksum        = apperr.New("checksum_mismatch", "uploaded content doesn't match the expected SHA-256")
	ErrInvalidUpload   = apperr.New("invalid_upload", "invalid upload metadata") // field: metadata key
	ErrInvalidCursor   = apperr.New("invalid_cursor", "invalid sync cursor or page token")
	ErrCursorExpired   = apperr.New("cursor_expired", "the journal was pruned past this cursor; sync again from a snapshot")
)

func conflict(current int64) error {
	return ErrVersionConflict.With(map[string]any{"current_version": current})
}

func invalidUpload(field string) error {
	e := *ErrInvalidUpload
	e.Field = field
	return &e
}
