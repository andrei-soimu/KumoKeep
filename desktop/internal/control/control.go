// Package control is the local protocol between the sync daemon
// (kumokeep-sync run) and its clients: the CLI and the desktop app.
//
// It is newline-delimited JSON over a Unix socket at
// $XDG_RUNTIME_DIR/kumokeep/sync.sock (mode 0600, and the daemon checks the
// peer's uid). A request is {"id":1,"method":"status","params":{…}}; the
// reply carries the same id and either "result" or "error". After
// "subscribe", the daemon also sends {"event":"status","result":Status}
// whenever something changes.
package control

import (
	"encoding/json"
	"time"
)

// Methods.
const (
	MethodStatus        = "status"         // → Status
	MethodSubscribe     = "subscribe"      // then status events, the first right away
	MethodSync          = "sync"           // SyncParams → SyncResult
	MethodPause         = "pause"          // → Status
	MethodResume        = "resume"         // → Status
	MethodLogin         = "login"          // LoginParams → LoginResult; the outcome shows in Status.Login
	MethodCancelLogin   = "cancel_login"   //
	MethodLogout        = "logout"         //
	MethodAddPair       = "add_pair"       // AddPairParams → Pair
	MethodAddDefaults   = "add_defaults"   // → AddDefaultsResult
	MethodRemovePair    = "remove_pair"    // PairParams
	MethodAllowDeletes  = "allow_deletes"  // PairParams
	MethodRemoteFolders = "remote_folders" // → []string, server folder paths
	MethodVaultBackups  = "vault_backups"  // → VaultBackups
	MethodVaultBackup   = "vault_backup"   // back up now → VaultFile
	MethodVaultRestore  = "vault_restore"  // VaultRestoreParams → VaultRestoreResult
)

// EventStatus is the only event.
const EventStatus = "status"

type Request struct {
	ID     int64           `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

type Response struct {
	ID     int64           `json:"id,omitempty"`
	Event  string          `json:"event,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *Error          `json:"error,omitempty"`
}

// Error is a failed request, or a problem shown in a Status. Code is stable
// and translated by clients; Message is the English detail.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message,omitempty"`
	// Detail is the variable part of some codes (the other pair, for
	// pair_overlap).
	Detail string `json:"detail,omitempty"`
}

func (e *Error) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return e.Code
}

// Error codes.
const (
	CodeSignedOut       = "signed_out"        // the device was revoked or expired
	CodeNotSignedIn     = "not_signed_in"     //
	CodeAlreadySignedIn = "already_signed_in" // sign out first
	CodeOffline         = "offline"           // the server can't be reached
	CodeKeyringLocked   = "keyring_locked"    // the sign-in is in a keyring that isn't unlocked yet
	CodePaused          = "paused"            //
	CodeLocalMissing    = "local_missing"     // pair: local folder gone (unmounted?)
	CodeRemoteMissing   = "remote_missing"    // pair: server folder gone
	CodeSyncFailed      = "sync_failed"       // pair: some items failed; Message says which
	CodePairOverlap     = "pair_overlap"      //
	CodePairNotFound    = "pair_not_found"    //
	CodeBadLocal        = "bad_local"         //
	CodeBadRemote       = "bad_remote"        //
	CodeInvalidServer   = "invalid_server"    //
	CodeInsecureServer  = "insecure_server"   //
	CodeLoginDenied     = "login_denied"      //
	CodeLoginTimeout    = "login_timeout"     //
	CodeLoginCancelled  = "login_cancelled"   //
	CodeVaultNotAllowed = "vault_not_allowed" // this device may not back up the vault (sign in again to allow it)
	CodeVaultNoAccount  = "vault_no_account"  // the user has no vault on the server
	CodeWrongPassword   = "wrong_password"    // a master or export password
	CodeVaultFormat     = "vault_format"      // a backup this client can't read
	CodeBadRequest      = "bad_request"       //
	CodeInternal        = "internal"          //
)

// State is what the daemon is doing.
type State string

const (
	StateIdle      State = "idle"
	StateSyncing   State = "syncing"
	StatePaused    State = "paused"
	StateOffline   State = "offline"    // Status.Error says why
	StateSignedOut State = "signed_out" // never signed in, signed out, or revoked (Status.Error)
)

type Status struct {
	Version    string `json:"version"`
	Server     string `json:"server,omitempty"`
	DeviceName string `json:"device_name,omitempty"`
	// TokensInFile: no keyring was available, tokens are in a 0600 file.
	TokensInFile bool       `json:"tokens_in_file,omitempty"`
	State        State      `json:"state"`
	Error        *Error     `json:"error,omitempty"`
	Login        *Login     `json:"login,omitempty"`
	LastPass     time.Time  `json:"last_pass,omitzero"` // last pass that reached the server
	Pairs        []Pair     `json:"pairs"`
	Activity     []Activity `json:"activity"`        // newest first
	Vault        *Vault     `json:"vault,omitempty"` // while signed in
}

// Vault is how password vault backups are going.
type Vault struct {
	LastBackup time.Time `json:"last_backup,omitzero"` // newest file
	Backing    bool      `json:"backing,omitempty"`    // a backup is running
	Error      *Error    `json:"error,omitempty"`      // the last attempt failed
}

// Login is a sign-in in progress (URL set) or one that failed (Error set).
type Login struct {
	Server string `json:"server"`
	URL    string `json:"url,omitempty"`
	Error  *Error `json:"error,omitempty"`
}

type Pair struct {
	ID         string    `json:"id"`
	Local      string    `json:"local"`
	Remote     string    `json:"remote"`
	LastSync   time.Time `json:"last_sync,omitzero"`
	Error      *Error    `json:"error,omitempty"`
	HeldLocal  int       `json:"held_local,omitempty"`  // deletions held by the guard
	HeldRemote int       `json:"held_remote,omitempty"` //
	Conflicts  []string  `json:"conflicts"`             // conflict copies, absolute paths
}

// Activity is one change a pass made.
type Activity struct {
	Time  time.Time `json:"time"`
	Pair  string    `json:"pair"`
	Kind  string    `json:"kind"`           // see syncengine.Op
	Path  string    `json:"path"`           // absolute local path
	From  string    `json:"from,omitempty"` // moves: the old absolute path
	Error string    `json:"error,omitempty"`
}

type SyncParams struct {
	// Wait for a full pass that starts after this request.
	Wait bool `json:"wait,omitempty"`
}

type SyncResult struct {
	Pairs []PairResult `json:"pairs,omitempty"`
}

type PairResult struct {
	ID            string   `json:"id"`
	Uploaded      int      `json:"uploaded"`
	Downloaded    int      `json:"downloaded"`
	Moved         int      `json:"moved"`
	Conflicts     int      `json:"conflicts"`
	DeletedLocal  int      `json:"deleted_local"`
	DeletedRemote int      `json:"deleted_remote"`
	Held          bool     `json:"held,omitempty"`
	Errors        []string `json:"errors,omitempty"`
	Warnings      []string `json:"warnings,omitempty"`
}

type LoginParams struct {
	Server     string `json:"server"`
	DeviceName string `json:"device_name"`
}

type LoginResult struct {
	URL string `json:"url"` // the approval page; the client opens it
}

type AddPairParams struct {
	Local  string `json:"local"`
	Remote string `json:"remote"`
}

type PairParams struct {
	ID string `json:"id"` // or the local folder
}

type AddDefaultsResult struct {
	Added   []Pair    `json:"added"`
	Skipped []Skipped `json:"skipped,omitempty"`
}

type Skipped struct {
	Local string `json:"local"`
	Error *Error `json:"error"`
}

// VaultBackups lists the backup files, newest first.
type VaultBackups struct {
	Dir   string      `json:"dir"`
	Files []VaultFile `json:"files"`
}

type VaultFile struct {
	Path string    `json:"path"`
	Time time.Time `json:"time"`
	Size int64     `json:"size"`
}

// VaultRestoreParams restores a backup into the current vault. The
// passwords are used for this request only and never stored.
type VaultRestoreParams struct {
	Backup          string `json:"backup"`           // a backup file's path
	BackupPassword  string `json:"backup_password"`  // the master password when the backup was made
	CurrentPassword string `json:"current_password"` // the vault's master password now
}

type VaultRestoreResult struct {
	Items    int      `json:"items"`
	Folders  int      `json:"folders"`
	Problems []string `json:"problems,omitempty"` // items that couldn't be read
}
