# KumoKeep Architecture

KumoKeep is a small, self-hosted, multi-user personal cloud with four features:
**files**, **notes**, **photos** and a **password manager**. It is exposed to the
internet and has a mobile app and a Linux desktop sync client.

This document records the decisions and the reasons behind them. When a decision
changes, update this file in the same change.

## Goals

1. **Lightweight.** One process, one binary, one data directory. Idle memory in
   the tens of MB. No external services (no database server, no Redis, no cron).
2. **Secure by default.** Safe to expose to the internet. The password vault is
   end-to-end encrypted, so a full server compromise does not reveal passwords.
3. **No lock-in.** Files stay as plain files on disk. Standard protocols (WebDAV,
   the Bitwarden client protocol) mean existing clients work.
4. **Only what's needed.** No app store, no plugin system, no office suite.

## High-level overview

```
            Internet
               │  HTTPS (TLS 1.3, HTTP/2 + HTTP/3)
         ┌─────▼─────┐
         │   Caddy   │  TLS, certificates, compression
         └─────┬─────┘
               │ HTTP (localhost / private network)
┌──────────────▼───────────────────────────────────────────┐
│                  kumokeep (one Go binary)                  │
│                                                            │
│  /            embedded SvelteKit web app (static files)    │
│  /api/v1      KumoKeep JSON API (OpenAPI)  ◄── web, mobile,│
│  /api/v1/sync   change journal + sync API       desktop    │
│  /api/v1/uploads  tus resumable uploads    ◄── mobile, desktop│
│  /dav         WebDAV for files             ◄── other clients│
│  /vault/...   Bitwarden-compatible API     ◄── Bitwarden apps│
│                                                            │
│  background job workers (thumbnails, EXIF, cleanup)        │
└──────────────┬───────────────────────────┬────────────────┘
               │                           │
        ┌──────▼──────┐            ┌───────▼────────┐
        │ SQLite (WAL)│            │  data/users/   │
        │ kumokeep.db │            │  <uuid>/files  │
        └─────────────┘            └────────────────┘
```

Clients:

| Client | Used for | Talks to |
|---|---|---|
| Web app (SvelteKit) | Everything except vault autofill | `/api/v1`, `/api/v1/uploads` |
| KumoKeep mobile app (Flutter) | Photos (auto-upload), notes, files | `/api/v1`, `/api/v1/uploads` |
| KumoKeep desktop client (Linux) | Two-way folder sync of files, notes and photos; encrypted vault backups | `/api/v1`, `/api/v1/sync`, `/api/v1/uploads` |
| Official Bitwarden apps and extensions | Passwords and autofill | `/vault/*` |
| Any WebDAV client (OS file managers, rclone) | Browsing and simple sync | `/dav` |

## Tech stack

| Layer | Choice | Why |
|---|---|---|
| Backend language | **Go** | Memory-safe, compiles to one static binary, strong standard library for HTTP and crypto. |
| HTTP routing | Standard library `net/http` (Go 1.22+ patterns) | No framework dependency. |
| Database | **SQLite** in WAL mode via `modernc.org/sqlite` (pure Go, no cgo) | No server to run or secure. Backup = one file (plus Litestream). Fine for dozens of users. |
| SQL access | **sqlc** (type-safe Go code generated from SQL) | Plain SQL, no ORM, compile-time checked. |
| Migrations | **goose**, migrations embedded in the binary | Run automatically on startup. |
| API contract | **OpenAPI 3.1** in `api/openapi.yaml` | Single source of truth for web and mobile clients. Handlers and the desktop and mobile clients are hand-written for now; generated types and clients may come later. |
| Resumable uploads | **tus 1.0** protocol (creation, termination, expiration), implemented in `internal/httpserver` + `internal/files` | Photo backup over flaky connections. Standard clients work. A small in-house implementation instead of `tusd`: it plugs straight into auth, quotas and version checks, and avoids tusd's cloud-storage dependency tree. |
| WebDAV | `golang.org/x/net/webdav` | Existing desktop and mobile clients work without custom code. |
| Images | **libvips**' `vipsthumbnail` (external program, with `libheif` for HEIC/AVIF), pure-Go fallback | Fast, memory-efficient thumbnails while the server stays one static pure-Go binary (no cgo): tests and builds need no C libraries. Without vips, JPEG/PNG/GIF/WebP/TIFF still get thumbnails. EXIF via `imagemeta` (pure Go, HEIC too). |
| Video thumbnails | `ffmpeg` / `ffprobe` (optional external programs) | Poster frames and video size, length and date, only if installed. |
| Web frontend | **SvelteKit** with `adapter-static`, TypeScript | Small bundles, no Node server in production. Built files embedded with `go:embed`. |
| Mobile app | **Flutter** (Dart) | One codebase for iOS and Android. `photo_manager` + `workmanager` for background photo upload. |
| Desktop client | **Go** sync daemon + **Wails** tray/window app (Svelte UI, system WebKitGTK) | Shares the language with the server; the UI reuses web components; no bundled browser. Linux first. |
| Localisation | **Paraglide JS** (web, desktop UI), **go-i18n** (Go), Flutter **gen-l10n** (mobile) | English + Italian. See [Localisation](#localisation). |
| Reverse proxy | **Caddy** | Automatic HTTPS. |
| Backups | **Litestream** (SQLite) + restic (files) | Continuous, point-in-time restore. |
| Container | Distroless image | No shell, no package manager: small attack surface. |

### Why not...

- **PHP / Node backend:** heavier at runtime and a larger dependency surface.
- **Postgres:** a second service to run, secure and back up. All database access
  goes through repository interfaces, so switching later stays possible.
- **JWTs:** cannot be revoked without a server-side list anyway. Opaque random
  tokens stored hashed in the database are simpler and revocable.
- **Own password manager clients:** mobile autofill needs native Android and iOS
  extensions, and writing our own end-to-end crypto is where security bugs come
  from. See [Password manager](#password-manager).

## Repository layout

```
KumoKeep/
├── api/openapi.yaml          # KumoKeep API contract (not the vault API)
├── server/                   # Go module: github.com/andrei-soimu/KumoKeep/server
│   ├── cmd/kumokeep/         # main: `serve`, `admin` subcommands
│   └── internal/
│       ├── config/           # env-based configuration
│       ├── db/               # SQLite open, migrations, sqlc queries + generated code
│       ├── auth/             # password hashing, tokens, sessions, middleware
│       ├── httpserver/       # router, middleware, JSON helpers
│       ├── web/              # embedded web app build (web/build → web/dist)
│       ├── files/            # (planned) storage, node index, WebDAV
│       ├── sync/             # (planned) change journal, sync API
│       ├── notes/            # Notes: Markdown index + full-text search over Notes/
│       ├── photos/           # Photos: index over Photos/, EXIF, thumbnails, albums
│       ├── vault/            # password vault: server for the Bitwarden client protocol
│       └── jobs/             # SQLite-backed background job queue
├── web/                      # SvelteKit app
├── mobile/                   # Flutter app for Android and iOS (lib/api, auth, files, l10n)
├── desktop/                  # Go module: github.com/andrei-soimu/KumoKeep/desktop
│   ├── cmd/kumokeep-sync/    # sync daemon + CLI (systemd user service)
│   ├── cmd/kumokeep-desktop/ # Wails tray + window app, talks to the daemon
│   ├── internal/control/     # control socket protocol (daemon ↔ CLI and app)
│   ├── internal/syncengine/  # sync algorithm (mirror, scan, plan, execute)
│   ├── internal/state/       # local state DB: server mirror, base, conflicts
│   ├── internal/api/         # API client (hand-written, follows api/openapi.yaml)
│   ├── internal/login/       # browser sign-in (loopback + PKCE)
│   ├── internal/…            # config, secrets (keyring), ignore, trash, i18n, testserver
│   ├── packaging/            # systemd user unit, .desktop file, icon, AUR PKGBUILDs
│   └── ui/                   # Svelte UI for the app's window (reuses web/src)
├── deploy/                   # Dockerfile, Caddyfile, example config
└── docs/
```

## Data storage

```
$KUMOKEEP_DATA_DIR/
├── kumokeep.db               # SQLite: users, sessions, file index, change journal,
│                             #         notes search index, vault
├── users/<user-uuid>/
│   ├── files/                # the user's files, as plain files
│   │   ├── Notes/            #   notes: Markdown files (the Notes app's folder)
│   │   └── Photos/           #   photos: images and videos (the Photos app's folder)
│   ├── .trash/<node-id>      # trashed files and folders, purged after 30 days
│   └── .uploads/<upload-id>  # uploads in progress (same filesystem: atomic rename into place)
└── cache/thumbnails/<user-uuid>/<node-id>/{s,l}.webp   # disposable, remade on demand
```

- Paths use **user UUIDs, never usernames**, so renames don't move data and
  usernames can't be used for path tricks.
- All file access goes through `os.Root` (Go 1.24+), which makes it impossible
  to escape a user's directory via `..` or symlinks.
- **Everything is a file.** A note is a Markdown file under `Notes/`, a photo is
  an image or video under `Photos/`. The Notes and Photos apps are views with
  their own indexes on top of those folders, so one storage layer, one sync
  engine and one backup cover all three.
- File metadata (size, SHA-256, MIME type, version, photo EXIF) is indexed in
  SQLite. The filesystem is the source of truth for file contents; a rescan
  rebuilds the index and records any changes made outside KumoKeep in the
  change journal (see *Rescans* under the sync API).
- Disk encryption (LUKS) protects data at rest. The app does not encrypt files
  itself, except the vault (end-to-end, see below).

## Users and authorization

- **Multi-user** with two roles: `admin` and `user`. Per-user storage quotas and
  language preference (`locale`).
- **Registration by invitation only.** An admin creates an invite link (random
  token, expiry, optional email). The first admin is created with
  `kumokeep admin create`.
- **Authorization is enforced in one place.** Every handler gets the current user
  from the request context, and every query on user-owned data filters by
  `user_id`. Shared resources go through one `authz` check. This prevents the
  most common multi-user bug: reading another user's data by changing an ID.
- All IDs exposed in the API are random UUIDs.

## Authentication

| Client | Mechanism |
|---|---|
| Web app | Session cookie `__Host-kk_session` (`HttpOnly`, `Secure`, `SameSite=Lax`, `Path=/`). 30-day sliding expiry. |
| Mobile app | Username or email and password typed into the app, plus an authenticator or recovery code if two-step sign-in is on (see [App sign-in](#app-sign-in)). Then a short-lived access token (15 min) + rotating refresh token (30 days), both opaque, stored in the Android Keystore / iOS Keychain. Reuse of an old refresh token revokes the whole device session. |
| Desktop client | Approved from the browser (see [Desktop login](#desktop-login)), then the same access + rotating refresh tokens as mobile, stored in the Secret Service keyring. |
| WebDAV clients | Per-app **app passwords** (`kkp_…`, HTTP Basic over TLS, with the username or email). Shown once, stored hashed, revocable, at most 50. Work only on `/dav`: not for the web app or the API. Failed attempts are rate-limited per IP. |
| Bitwarden apps | The Bitwarden protocol's own login, against a **separate master password**. See below. |

- Passwords are hashed with **Argon2id** (`golang.org/x/crypto/argon2`), parameters
  stored in the hash string so they can be raised later.
- Tokens are 256-bit random values. Only their **SHA-256 hash** is stored, so a
  database leak doesn't leak usable sessions.
- **Second factor:** passkeys (WebAuthn) and authenticator codes (TOTP), with
  recovery codes; see [Two-step sign-in](#two-step-sign-in). Optional;
  administrators without one see a reminder.
- **Brute-force protection:** rate limits per IP and per account, with
  increasing delays, and audit-log entries for failures.
- Every user has a **Devices** page (`/devices`) listing signed-in apps with
  their permissions and last activity, and app passwords with their last
  use, each revocable. Browser sessions will be listed there too.

### Two-step sign-in

Set up on the web app's **Security** page (`/security`). Every change there
asks for the account password again; wrong passwords count toward a limit
per account (10 per 15 minutes).

- **Second steps:** passkeys (up to 20, named, renamable) and one
  authenticator app (TOTP: SHA-1, 6 digits, 30 s, shared with the vault's
  code in `server/internal/totp`; each code works once). Adding the first
  one creates **ten recovery codes** (50 bits each, shown once, only their
  SHA-256 kept, each signs in once; new ones can be made at any time) and
  signs out the account's other browsers. Removing the last one removes the
  recovery codes.
- **Sign-in:** a right password for an account with a second step gives a
  pending sign-in (`second_step`, 5 minutes, stored hashed in
  `login_challenges`) instead of a session, finished with a code, a
  recovery code or a passkey. Five wrong tries end a pending sign-in, and
  wrong codes count per account across sign-ins (10 per 15 minutes), so
  signing in again with the password doesn't buy more guesses.
- **Passkeys** (`github.com/go-webauthn/webauthn`): the relying party is the
  host of `KUMOKEEP_BASE_URL`, which must be a domain name (browsers don't
  allow IP addresses; `localhost` works for development, and in development
  the Vite dev server's origin is allowed too). They're created as
  discoverable credentials where the device can, so **"Sign in with a
  passkey"** on the sign-in page works without the username or password
  (user verification required); after a password, a passkey of that account
  is asked for. The user handle is the user ID; the credential record,
  signature counter and backup flags are stored, and a counter that goes
  back (a cloned authenticator) refuses the sign-in.
- **Not affected:** device tokens (desktop and mobile apps already
  approved, and new approvals happen in a signed-in browser), app passwords
  for WebDAV, and the vault, which has its own two-step login and master
  password.
- **Locked out:** `kumokeep admin reset-two-step --username NAME` removes a
  user's second steps and recovery codes, so the password alone signs in.
- Audit events: `login.password_ok`, `login.second_step_failed`,
  `login.passkey_failed`, `login.success` (with the method),
  `two_step.totp_added` / `_removed`, `two_step.passkey_added` / `_removed`,
  `two_step.recovery_codes_replaced`, `two_step.reset_cli`.
- Tested end to end with a software authenticator (P-256, no attestation)
  in Go and in the browser, and authenticator codes computed independently.

### Activity and audit log

Security events go to the `audit_log` table (`auth.Service.Audit`): the
user, a dotted event name, the client IP and user agent, a small JSON
detail and the time. Writing never fails the action being audited.

- **Your activity:** the Security page lists the signed-in user's own
  events (`GET /api/v1/account/activity`).
- **Everyone's:** administrators get an Activity page
  (`GET /api/v1/admin/activity`) with a username filter. Sign-ins with a
  username that doesn't exist have no user; the name tried is in
  `detail.login`. Refusals after the sign-in limit still name the account
  when it exists.
- Both lists page newest first (`before` = the previous page's `next`, up to
  200 a page) and filter by group: sign-ins, two-step, devices and app
  passwords, sharing, vault, accounts and invites, or refused/suspicious
  events from any group.
- Clients turn event names and details into sentences; unknown names show
  as they are, so new events need no client update to appear.
- Events are kept indefinitely; there's no retention setting yet.

## Web security

- **Content-Security-Policy:** `default-src 'self'`, no inline scripts except
  SvelteKit's bootstrap script, allowed by its SHA-256 hash, and no inline
  styles except the style attribute of SvelteKit's route announcer (for
  screen readers), allowed by its hash with `'unsafe-hashes'`; the build
  reads that hash from the installed SvelteKit. SvelteKit writes
  that policy as a `<meta>` tag at build time (`csp` in `web/vite.config.ts`);
  the server adds `frame-ancestors 'none'; object-src 'none'; base-uri 'none'`
  as a header. API responses get `default-src 'none'`.
- Other headers: `Strict-Transport-Security`, `X-Content-Type-Options: nosniff`,
  `Referrer-Policy: same-origin`, `Permissions-Policy`, `Cross-Origin-Opener-Policy`.
- **CSRF:** state-changing browser requests must be same-origin (Go's
  `http.CrossOriginProtection`, which checks `Sec-Fetch-Site` / `Origin`), and
  JSON endpoints require `Content-Type: application/json`. Session cookies are
  `SameSite=Lax`.
- **User-uploaded content** is never served as active content from the main
  origin. Previews are served from a separate content origin when
  `KUMOKEEP_CONTENT_URL` is configured; otherwise as `Content-Disposition: attachment`
  with a sandboxing CSP.
- Request body limits everywhere; uploads only through tus or WebDAV.
- **Fuzz tests** (Go's native fuzzing) for code that handles untrusted
  input: file names and generated names (restore and conflict copies),
  Markdown notes and their front matter, photo EXIF, the metadata of shared
  photos and videos (`geostrip`), tus upload metadata and `If-Match`, vault
  items from the apps; and in the desktop client, ignore
  patterns, names from the server, encrypted vault values and backup files.
  Their seed inputs run in `make test`; `make fuzz` runs each one for
  `FUZZTIME` (30 s by default), and a failing input is saved under the
  package's `testdata/fuzz` to stay as a regression test. WebDAV XML is
  parsed by `golang.org/x/net/webdav`, fuzzed upstream.
- `govulncheck` and dependency updates in CI.
- An **audit log** records security events: logins, failures, 2FA changes,
  invites, admin actions, device revocations. Users see their own on the
  Security page, administrators everyone's (see
  [Activity and audit log](#activity-and-audit-log)).

## Localisation

Supported languages: **English** (`en`, source language and fallback) and
**Italian** (`it`). Adding a language means adding one catalog file per client
and its code to the supported lists (`server/internal/locale`,
`web/project.inlang/settings.json`, `scripts/check-i18n.mjs`).

### Principles

- **English is the source.** Every string is written in English first; other
  languages translate from it. A missing translation falls back to English, and
  CI (`scripts/check-i18n.mjs`) fails if a catalog is missing keys, has extra
  or empty ones, or uses different `{placeholders}` than English.
- **Keys are stable identifiers** in snake_case, prefixed by area
  (`login_submit`, `error_email_taken`), never the English text, so fixing
  English wording doesn't invalidate translations. (Paraglide turns each key
  into a function, `m.login_submit()`, so keys must be valid identifiers.)
- **Plurals and parameters use ICU MessageFormat** (`{count, plural, one {# elemento} other {# elementi}}`),
  never string concatenation, because word order and plural rules differ between languages.
- **Dates, numbers and sizes** are formatted by the platform's locale APIs
  (`Intl` in the browser, `intl` in Flutter, `golang.org/x/text` in Go), never by hand.
  Italian uses `1.234,5` and `28/11/2026`.
- **Data is never translated.** Folder names on disk stay `Notes/` and `Photos/`
  in every language (the UI shows them as "Note" and "Foto"), so paths, sync and
  the API don't depend on anyone's language. Conflict-copy filenames also use one
  fixed format so every client can recognise them.

### Choosing the language

1. The user's saved preference (`users.locale`, set in account settings).
2. Otherwise, the best match from the browser's or device's languages
   (`Accept-Language`, `navigator.languages`, the OS locale, `LANG` on Linux).
   The web app remembers the first detected or chosen language in
   `localStorage`.
3. Otherwise, English.

The preference is stored on the server, so it follows the user across web,
mobile and desktop. The login and registration pages, shown before the server
knows who the user is, use step 2 and offer a language switcher.

### Per component

| Component | Library | Catalogs |
|---|---|---|
| Web app | **Paraglide JS** (inlang) with the ICU MessageFormat plugin: compiled, type-safe message functions; only used messages end up in the bundle | `web/messages/{en,it}.json` |
| Desktop window (Wails) | Paraglide JS, same setup as the web app; the language comes from the system like the tray's | `desktop/ui/messages/{en,it}.json` |
| Desktop daemon, CLI, tray menu and notifications | **go-i18n** with catalogs embedded via `go:embed`; language from `LANGUAGE` / `LC_ALL` / `LC_MESSAGES` / `LANG` | `desktop/internal/i18n/{en,it}.toml` |
| Server (invite and notification emails, later) | go-i18n, using the recipient's `users.locale` | `server/internal/i18n/{en,it}.toml` |
| Mobile app | Flutter `gen-l10n` (official, ARB files) | `mobile/lib/l10n/app_{en,it}.arb` |
| Vault | Not ours: the Bitwarden apps have their own translations, Italian included | |

The inlang plugin is installed from npm (pinned in `package-lock.json`) and
loaded from `node_modules`, not from the CDN URL the docs suggest, so builds
never execute code fetched at build time.

The web app's guide (`/help`, how to use the web, desktop and mobile apps
and the password vault) is longer prose, so it's Markdown per language,
`web/src/lib/help/{en,it}.md`, rendered without raw HTML, with `{origin}`
for the server's address. The key check also compares the guides: the same
number of sections and placeholders, and links only to their own sections.

Each client has its own catalog in its platform's native format. Sharing one
catalog across Svelte, Go and Flutter would need conversion tooling that isn't
worth it at this size; the CI key check keeps them consistent.

### API errors

The API never returns text for users to read. Errors carry a stable machine
`error` code and, where needed, the field and parameters; clients turn those
into translated messages:

```json
{ "error": "password_too_short", "message": "password must be at least 12 characters",
  "field": "password", "params": { "min": 12 } }
```

`message` is English, for developers and logs only. Generic codes such as
`invalid_input` are split into specific ones (`invalid_username`,
`invalid_email`, `password_too_short`, ...), each documented in `api/openapi.yaml`.

### Other details

- **Search:** the notes FTS5 index uses the `unicode61 remove_diacritics 2`
  tokenizer, so `citta` finds `città` and accents don't break search.
- **Sorting:** file and note names are sorted by locale-aware collation
  (`Intl.Collator`, `golang.org/x/text/collate`), so accented names sort where
  Italian readers expect them.
- **Desktop defaults:** the suggested local photo folder uses the XDG Pictures
  directory (`xdg-user-dir PICTURES`), which is already localised, e.g. `~/Immagini`.
- **HTML `lang`** is set to the active language for screen readers and hyphenation.

## Features

### Files

- Web UI (`/files/<path>`, `/trash`): browse, upload (button or drag and
  drop; resumable tus uploads in 8 MiB chunks, two at a time, with
  Replace/Skip on name conflicts), download, rename, move by dragging onto a
  folder or breadcrumb, trash with undo. Clicking a file asks before
  downloading it (the download button doesn't). The `Notes` and `Photos`
  folders, which have their own pages, are left out of the top level unless
  "Show Notes and Photos" is on (remembered in the browser); they're still
  there for sync and WebDAV, and reachable by path. The Trash page restores or deletes
  items one at a time or selected together (shift-click for a range), and
  empties the trash (`DELETE /api/v1/trash`), each permanent deletion after
  a confirmation. The page follows `/sync/events`, so changes from other
  devices appear without reloading. The sidebar shows the storage used (with
  a meter against the quota, if there is one), kept current the same way.
  A tab holds one event stream, shared by the sidebar and the page
  (`web/src/lib/changes.ts`): each stream holds a connection, and browsers
  allow six per site over HTTP/1.1.
- **WebDAV** at `/dav/` for file managers (Dolphin, GNOME Files), rclone and
  phone apps, authenticated with app passwords. It is a thin adapter
  (`internal/dav`) over the files service, so WebDAV changes get the same
  name rules, quotas and atomic writes, and appear in the change journal:
  - PUT streams to a temporary file and replaces the target only when the
    body arrived complete (an interrupted upload never truncates a file).
    WebDAV has no version check, so PUT is last-writer-wins; sync clients use
    the API, which has one.
  - DELETE moves to the trash; overwriting MOVE/COPY trash the destination.
  - Size and quota are checked before a PUT starts (413 / 507).
  - GET responses are attachments with a sandboxing CSP, like API downloads.
  - Locks are kept in memory, per user.
- **Share links** (`/s/<token>`): read-only public links to a file,
  folder or photo album, created from the Files page or an album and listed
  under Shared links. A link points to a node or an album (`shares.node_id`
  or `shares.album_id`, exactly one).
  - 144-bit random token. It is stored (not only hashed) so the owner can
    copy the link again; it grants read access to content the database
    already holds, and can be revoked at any time.
  - Optional password (Argon2id, at least 6 characters) and expiry date.
    Unlocking returns a one-hour access token kept in memory as a hash;
    10 wrong passwords per IP and link are rate-limited. Until unlocked, a
    protected link reveals nothing, not even the name.
  - Visitors' paths are resolved from the shared item downwards, one
    validated name at a time, so nothing outside it is reachable.
  - A link follows its item through renames and moves, pauses while it is in
    the trash, and is deleted with it.
  - An **album link** shows the album as it is when opened, in its order:
    photos added later are in it, removed ones aren't. Visitors get a
    gallery like the Photos page (grid, viewer, infinite scroll), with no
    path, place or camera in what they're sent. Every thumbnail and file is
    asked for by photo ID and checked to be in the album. The file
    endpoints (`children`, `content?path=`) don't apply to album links.
  - **Zip downloads**: "Download all" for a folder (or subfolder) or album,
    and the selected photos of an album (a form post, so the browser saves
    the stream). Streamed with no temporary copy; photos, videos and other
    compressed types stored, the rest deflated; names that clash get
    " (2)"; each file goes through the location stripping below. Counted as
    one download.
  - Downloads are sandboxed attachments, counted for the owner. Public
    responses carry `X-Robots-Tag: noindex`, tokens are masked in logs, and
    repeated misses from one IP are throttled.
  - **Where a photo was taken is left out** of files downloaded through a
    link (`internal/geostrip`), for any file in it, not only under
    `/Photos`. The location is overwritten in place as the file is
    served, so it keeps its size and everything else (date taken,
    orientation, camera), ranges and video seeking work, and nothing is
    re-encoded or stored twice; the ETag gets `-nogps`. It covers EXIF GPS
    (the GPS IFD is emptied) in JPEG, PNG, WebP, TIFF-based raw files and
    HEIC/HEIF/AVIF; XMP location properties (`exif:GPS…`,
    `photoshop:City`, `Iptc4xmpCore:Location`…, blanked with spaces); PNG
    text chunks holding location (compressed ones become empty chunks that
    decoders skip); and the location boxes of MP4/MOV (`©xyz`, `loci`,
    QuickTime's `com.apple.quicktime.location.*`), zeroed and made `free`.
    Checked against files from ImageMagick and ffmpeg, read back with both.
    Files it can't parse are served unchanged. The owner's own downloads,
    sync and WebDAV keep the location (the photo timeline uses it).
- Quotas checked on every write.

### Notes

- A note is a **Markdown file** under `Notes/`; subfolders are notebooks. Tags
  and other metadata live in optional YAML front matter (`tags: [work, ideas]`).
  Images go next to the note or in an `attachments/` subfolder and are linked
  with relative paths, so notes render correctly in any Markdown editor.
- A note is a `.md` or `.markdown` file; folders and files whose names start
  with `.` (editor settings such as `.obsidian/`) are left out, and folders
  named `attachments` hold images rather than being listed as notebooks.
  The title is the front matter `title`, else the file name, so renaming a
  note renames its file.
- The server keeps an SQLite **FTS5 index** (`internal/notes`) of titles,
  tags and text (Markdown reduced to plain text, code kept, table rows as
  their cells' text), plus each note's snippet, notebook and tags. The files are the truth, changed by
  any client: before every read the index compares the user's position in
  the change journal with its own; if anything changed, it lists the
  `/Notes` subtree (one query) and re-reads only notes whose version or path
  changed. Notebook renames, moves out of `/Notes`, the trash, rescans and
  pruned journals need no special cases, and an index format number makes a
  new format rebuild itself.
- Search: every word must appear, as a word or the start of one, accents
  ignored; title hits rank first, then tags, then text (BM25). What the user
  types is never FTS syntax. Results carry the matching text with hits
  marked as segments, so no HTML comes from the server.
- API (`/api/v1/notes`, files scope): list/search, overview (notebooks and
  tags), create (named after the title, `" 2"` if taken), read, save
  (`PUT …/content` with a required `If-Match`), create notebook,
  attachment images for the preview (raster images inside `/Notes` only,
  inline, sandboxed), and adding an image (below). Rename, move and delete
  use the files API.
- **Adding images:** `POST /api/v1/notes/{id}/attachments?name=…` with the
  image as the body (PNG, JPEG, GIF, WebP or AVIF, told from the content,
  at most 25 MiB) saves it in the `attachments` folder next to the note,
  made if needed, with the extension of its type and `" 2"` if the name is
  taken. It returns the escaped relative link (`attachments/Pasted%20image.png`);
  the client puts `![alt](link)` in the text and saves the note as usual,
  so the server never edits a note behind the editor's back. The link is
  plain relative Markdown, so the image shows in any editor too.
- **Links between notes:** a wiki link, `[[Plan]]`, `[[Plan|the plan]]`,
  `[[Plan#Goals]]` or `[[Work/Plan]]`, or a relative Markdown link to the
  file, `[the plan](Plan.md)`, so links work in other editors too (the
  `![[…]]` embeds of some editors are images, not links). Every client
  reduces a link to a key and resolves keys by the same rules
  (`internal/notes/links.go`, `web/src/lib/notelinks.ts`,
  `mobile/lib/notes/links.dart`, checked against shared vectors in
  `internal/notes/testdata/link_keys.json`):
  - `path:work/plan`: wiki links with a `/` and Markdown links, from the
    top of Notes (Markdown links relative to the linking note unless they
    start with `/`), lower case, without the extension. Links that climb
    out of Notes point nowhere.
  - `name:plan`: other wiki links; the note whose title or file name it is,
    case ignored. With several, the one in the linking note's notebook,
    else the one nearest the top, else the first by path.

  The index keeps each note's keys (`note_links`), not the notes they found,
  so a link to a note that doesn't exist yet starts working when it's made
  and renames need no rewriting. Reading a note returns its resolved links
  and the notes that link to it ("Linked from"), checked against the same
  rules so a name that finds another note from elsewhere doesn't count.
  Code blocks and code spans are left out. In the editors, typing `[[` (or
  a button) opens a picker of notes that writes the shortest target that
  finds the note (the title, else its path); text typed there with no
  match, or finished with `]]`, links to a note that doesn't exist yet.
  In the preview such links are marked, and following one makes the note:
  in the linking note's notebook, or at the path the link gives.
- Edited in the web app, the mobile app (offline-first, see
  [Notes in the mobile app](#notes-in-the-mobile-app)) and **any local
  editor** via the desktop client, which syncs `Notes/` to a local folder.
  Every write is conditional on the version read, so concurrent edits produce
  conflict copies, never lost text: the web editor offers "keep both" (saves
  its text as `Title (conflict 2026-12-05 14.24)`) or "use the other version".
- Web editor: notebooks and tags (a notebook is deleted by moving its
  folder, sub-notebooks and all, to the trash, with undo), a searchable list, Markdown with a preview
  (raw HTML shown as text, relative images through the attachment endpoint,
  links to other sites in a new tab), autosave a moment after typing stops
  and on leaving the note, live updates from the event stream. Images are
  pasted, dropped or picked with a button; each holds its place in the text
  with a placeholder while it uploads, so typing meanwhile doesn't move it.
  Pasted images (all called `image.png` by browsers) are named
  `Pasted image <date and time>`.
- Not end-to-end encrypted, so server-side search works. An optional end-to-end
  "locked note" may be added later.

### Photos

- A timeline and albums view over image and video files under `Photos/`
  (JPEG, PNG, GIF, WebP, HEIC/HEIF, AVIF, TIFF; MP4, MOV, WebM, MKV, 3GP,
  AVI), recognised by extension. A photo is a file; the photos feature
  (`internal/photos`) adds an index on top. Dot-folders are left out.
- The index follows `/Photos` like the notes index follows `/Notes`: when
  the change journal moved on, the subtree is listed and new or changed media
  get a `photo` job. The files service's change events start this a moment
  after every change (uploads, WebDAV, sync, rescans), and every read
  catches up first, so the timeline never misses a file.
- The `photo` job reads metadata (EXIF date taken, camera, GPS, size with
  orientation applied; `ffprobe` for videos) and makes WebP thumbnails, 400
  and 1600 px on the long side, never enlarged, with `vipsthumbnail`; video
  posters come from `ffmpeg`. Without vips, a pure-Go fallback makes JPEG
  thumbnails of JPEG/PNG/GIF/WebP/TIFF (EXIF orientation applied, at most 50
  megapixels). Files that can't be read are marked `failed` and shown without
  one (browsers show the original of common types).
- External programs get the file as an inherited descriptor (`/dev/fd/3`),
  opened through the user's `os.Root`: no user-chosen file name reaches
  their argument parsing, and they run with a time limit and a minimal
  environment.
- Dates: EXIF times are the camera's wall clock with no zone, so they are
  shown exactly as recorded; file times and video creation times are
  instants, shown in the viewer's zone. The API marks the difference
  (`taken_at` with or without `Z`). Photos without either use the file time.
- Thumbnail URLs carry the thumbnail version, so browsers cache them for
  good; they're served under a sandboxing CSP. The cache can be deleted at
  any time: missing thumbnails are made again.
- Albums are stored in SQLite and reference files by node id, so they don't
  duplicate data and survive renames and moves; a photo moved out of
  `/Photos` drops out of albums until it comes back. An album keeps its
  photos in the order they were added (a position each, new ones after the
  rest, in the order given), shown without month headings; it can be set
  to sort by date taken instead. The cover is chosen, else the first photo
  in the album's order.
- Web app: timeline grouped by month with infinite scroll, a viewer (arrow
  keys, video playback, details, map link), multi-select (shift-click for a
  range) to add to albums, remove or trash with undo, albums, a filter for
  the photos in no album (`?no_album=true`), to sort them into albums, and
  uploads into `Photos/<year>/<month>/`. Uploading from an album also adds
  the photos to it, in the order picked: the upload queue does it as files
  finish (one still uploading holds back those after it, so a large first
  photo stays first), and keeps going if the user leaves the page.
- The desktop client syncs `Photos/` **two-way** to a local folder, like any other
  folder. Thumbnails and the photo index are server-side only and never synced.
- The mobile app backs up the phone's photos into `Photos/<year>/<month>/`
  of the date taken, deduplicated by content hash (see
  [Photo backup](#photo-backup)).
- Albums can be shared by link, with the same password and expiry options
  as files; visitors view the photos and download some or all as a zip.
  Shared links leave out where photos and videos were taken (see
  [Files](#files)).

### Password manager

KumoKeep implements a **subset of the Bitwarden client–server protocol**, so the
official, open-source Bitwarden apps (iOS, Android, browser extensions, desktop,
CLI) work against it, including mobile autofill. This is the approach Vaultwarden
takes; its source and issue tracker are the main reference, since Bitwarden does
not publish a spec for third-party servers.

- **Zero-knowledge.** Clients derive keys from the master password (PBKDF2 or
  Argon2id, per account settings) and encrypt everything before upload. The
  server stores only ciphertext and a server-side Argon2id hash of the client's
  master password hash.
- **Separate master password.** The vault password is not the KumoKeep login
  password. Only existing KumoKeep users can create a vault account (the
  Bitwarden registration endpoint requires a valid KumoKeep invite or a
  registration token from the web app).
- Mounted under `/vault`. Users enter `https://<host>/vault` as the self-hosted
  server URL in Bitwarden apps, which then call `/vault/api`, `/vault/identity`,
  `/vault/notifications` and `/vault/icons`.
- All accounts are reported as premium (TOTP, attachments).
- **Setting up:** on the web app's Passwords page the user allows creating
  their vault account for an hour; then, in any Bitwarden app pointed at
  `https://<host>/vault`, they create the account with their KumoKeep email
  and a new master password. The apps generate all keys; registration
  without that window, or for another email, is refused. Both registration
  shapes the apps use are accepted (the older flat one and the current
  `masterPasswordAuthentication`/`masterPasswordUnlock` one, after
  `send-verification-email`, which answers with a signed token since the
  email is already known).
- **Signing in:** `identity/connect/token` with the password grant (the
  master password hash; PBKDF2 ≥ 100,000 iterations or Argon2id) and the
  refresh grant. Access tokens are HS256 JWTs (1 hour) with the claims the
  apps read; each request also checks the device is still signed in and the
  account's security stamp. Refresh tokens are stored hashed, kept across
  refreshes (the apps share one between processes) and expire after 30 days
  without use. Prelogin answers unknown emails with default KDF settings,
  and failed sign-ins are rate limited per IP and account and take as long
  as successful ones. The web app lists signed-in apps and signs them out.
- **Data:** items ("ciphers") and folders are stored as the apps send them:
  encrypted fields as JSON, with type and dates kept apart; folder and
  favorite are each user's own (`vault_cipher_prefs`), since a shared item
  has several readers. An edit made from an out-of-date copy (`lastKnownRevisionDate`) is
  refused, so the app syncs instead of overwriting. Supported: sync, items
  (create, edit, move, favorite, archive, trash, restore, delete, bulk
  operations, import, purge), folders, profile, revision date, devices
  (the list, and an app's own entry by its identifier), known-device
  check, config, domains (empty). Archiving is each user's own, like
  folder and favorite (`archived_ms` in `vault_cipher_prefs`); items in
  the trash can't be archived. Browser extensions get CORS for their
  `chrome-extension://`-style origins, and `/vault` is exempt from the
  cookie CSRF check (it never uses cookies).
- **Account settings live on the Passwords page**, not in the apps: the
  Bitwarden apps leave master password changes, two-factor set-up and the
  like to Bitwarden's web vault, which KumoKeep doesn't serve.
- **Changing the master password** happens in the browser
  (`web/src/lib/vaultcrypto.ts`, Web Crypto only). It derives the current
  master key, proves it with the master password hash to get the wrapped
  user key (`POST /api/v1/vault/unlock-key`), unwraps it, wraps the same
  key with the new master key, checks the result opens, and sends the new
  hash and wrapped key (`PUT /api/v1/vault/master-password`). The server
  checks the current hash again, the shapes of the new hash and key, and
  then signs every app out (new security stamp, devices removed). Items are
  untouched, since the user key doesn't change. Wrong passwords count
  toward the same limit as app sign-ins. The KDF settings stay as they are;
  Argon2id vaults can't change their password here yet (it needs a WASM
  Argon2, and the apps only create PBKDF2 vaults).
- **Two-step login** (authenticator codes, TOTP: SHA-1, 6 digits, 30 s) is
  set up on the Passwords page. The master password (proved by its hash)
  unlocks set-up; the page shows a QR code and the key; a code from the
  authenticator turns it on and brings a recovery code, shown once (only
  its hash is kept). At sign-in, the password alone gets "two factor
  required" and the apps ask for a code. Codes from the current step or
  one either side are accepted, each step once. "Remember me" gives the
  device a token (stored hashed, 30 days) that skips the code there. The
  recovery code, entered in an app instead of a code, signs in once and
  turns two-step login off; it can also be turned off on the Passwords
  page with the master password. Failed codes count toward the sign-in
  limit, which resets only after a full sign-in. Tables `vault_two_factor`
  and `vault_two_factor_setup` (10-minute set-up); the TOTP secret is
  stored as is, since the server must compute codes.
- **Attachments:** the apps encrypt each file with its own key and upload
  the ciphertext, which is stored as is under
  `<data>/vault/attachments/<item>/<attachment>` (table
  `vault_attachments`; up to 500 MB each). Current apps create the record
  first (`POST /ciphers/{id}/attachment/v2`) and then upload to the URL it
  returns; older ones upload key and file in one request. The size must
  match what the app announced (within 1 MiB). Downloads use signed links
  valid for 5 minutes, since the apps fetch the file without their token.
  Attachments count toward the user's storage quota, with files (the
  usage figure includes them). Deleting an attachment, or an item for good,
  or purging the vault, removes the files; a clean-up at start and then
  daily removes records whose upload never came (after a day) and files
  without a record (such as after a user is deleted).
- **Live notifications:** apps (browser extensions, desktop, web clients)
  keep a WebSocket open to `/vault/notifications/hub` (token in the
  `access_token` query parameter or the `Authorization` header) and speak
  ASP.NET Core SignalR with its MessagePack protocol, without the negotiate
  step. The server answers the handshake, pings every 15 s, drops a
  connection silent for 30 s, and sends `ReceiveMessage` invocations: item
  created, updated (also move, trash, restore, attachments) and deleted,
  folder created, updated and deleted, a full sync after an import, a
  purge or a bulk change of more than 20 items, and "logged out" when the
  web app signs the app out or the master password changes (then it hangs
  up). `ContextId` is the acting app's identifier, so it skips its own
  change. Connections live in memory (`server/internal/vault/notifications.go`,
  library `github.com/coder/websocket`), at most 25 per user; one that
  falls 32 messages behind is dropped, and its app syncs when it
  reconnects. Any origin may connect, since the token is not a cookie. The
  apps need HTTPS for this. Mobile push (Bitwarden's relay) is not used.
  Changes to a shared item go to everyone who can see it, and membership
  or collection changes send "sync organization keys".
- **Shared vaults** ("organizations" in the apps): an item owned by a
  shared vault instead of a user (`vault_ciphers.org_id`), shown to its
  members through collections. Managed on the Passwords page, where the
  user unlocks with the master password (the browser gets the user key and
  RSA private key, `POST /api/v1/vault/unlock-key`) and the browser does
  all key work (`web/src/lib/vaultcrypto.ts`):
  - *Creating* one makes a 64-byte vault key, an RSA-2048 key pair whose
    private key is wrapped with the vault key, and a first collection; the
    owner's copy of the vault key is wrapped with their public key
    (RSA-OAEP, type 4). Collection names are encrypted with the vault key.
  - *Adding someone* (owners and admins): they pick a KumoKeep user who
    has a vault (`GET .../candidate?email=`), and the browser wraps the
    vault key with that user's public key there and then. The new member
    sees an invitation on their Passwords page and accepts or declines;
    there is no separate confirm step, since the key is already theirs.
  - *Roles:* owner (everything, including renaming and deleting the vault,
    which needs the master password), admin (people other than owners, and
    collections), user (only the collections given, each optionally
    read-only and/or with passwords hidden; hiding is done by the apps).
    The last owner can't leave or be demoted.
  - *In the apps:* sync lists accepted vaults in `profile.organizations`
    (and `organizationsNew`, which newer apps read first) and the
    collections each member sees, with per-item `edit` and `viewPassword`.
    Items are shared with `PUT /ciphers/{id}/share` (re-encrypted with the
    vault key by the app, attachments' keys included), moved between
    collections with `/ciphers/{id}/collections`, created straight into a
    vault with `POST /ciphers/create`; members leave with
    `POST /organizations/{id}/leave`. Org admin screens of the apps
    (Bitwarden's web vault) aren't served.
  - A shared item's attachments count toward the storage of whoever
    uploaded them, and stay when that person leaves.
- Not yet: other two-step methods (email, security keys), site icons
  (apps show generic ones, which also keeps your list of sites private),
  KDF changes, emergency access, Send; for shared vaults, groups, policies,
  custom roles, invites by email for people without a vault, and
  account recovery.
- **Implementation order:**
  1. `prelogin`, registration, `identity/connect/token` (password + refresh grants)
  2. `sync`, ciphers CRUD, folders
  3. Two-factor (TOTP), attachments, websocket notifications
  4. Organizations / collections for sharing between users
- Never use the "Bitwarden" name for KumoKeep; "compatible with Bitwarden
  clients" is fine. Do not copy code from Bitwarden's server (AGPL + Bitwarden
  License); implement from client behaviour and public documentation.
- The apps only talk to HTTPS servers, even on localhost: test behind a TLS
  proxy (Caddy in production). The Android app trusts CA certificates the
  user installed, so a test CA works on the emulator (the emulator reaches
  the computer at `10.0.2.2`). The browser extension can be driven in a
  throwaway headless Chromium profile (`--load-extension`, plus
  `--ignore-certificate-errors` for a test certificate), but needs a
  normal Chrome user agent: it takes `HeadlessChrome` for Safari and its
  background worker hangs. Locking or signing out reloads the extension,
  which a command-line-loaded extension doesn't survive: restart the
  browser on the same profile.
- Tested with the official clients: CLI 2026.11.1, Android app 2026.11.1
  (the F-Droid build) and Chrome extension 2026.11.0.
- The Android app doesn't use the notifications hub: it syncs when opened,
  on Sync now, and on pull to refresh when that's turned on. Its request
  for Bitwarden's subscription page (`/account/billing/...`) gets a 404,
  which it ignores.
- Risk: client updates can change the protocol. Track Vaultwarden releases and
  update the tested versions above.

## Sync API

Used by the desktop client and the mobile app (notes, photo upload). WebDAV stays
for browsing and third-party clients, but it has no change feed, so it isn't the
basis for reliable two-way sync.

**Server model**

- `nodes` table: one row per file or folder: id (UUID, stable across renames
  and moves), user, parent, name (Unicode NFC), kind, size, SHA-256, MIME type,
  mtime, `version` (incremented on every change) and `trashed_at`.
- `changes` table: an append-only journal. Each change gets a monotonically
  increasing `seq` and records the node and operation (`create`, `update`,
  `move`, `delete`, `restore`, `purge`). The feed is **state-based**: a client
  gets the current state of each node changed since its cursor, once.
- **Journal pruning** (hourly): compaction keeps only each node's latest
  entry, which no cursor can tell apart, so the journal stays at about one
  row per node. Records of permanently deleted nodes are kept for 90 days;
  dropping them raises the user's `journal_floor`, and a cursor below it gets
  `410 cursor_expired` (it might have missed a deletion), after which the
  client syncs again from a snapshot. The current cursor never drops below
  the floor.
- Changes for one user are serialised by a per-user lock: disk operation, index
  update and journal entry happen together, and the disk step is undone if the
  transaction fails.
- All writes (web, WebDAV, sync, mobile upload, rescans of external edits) go
  through the files package, which updates `nodes` and appends to `changes` in
  the same transaction.

**Endpoints** (full details in `api/openapi.yaml`)

| Endpoint | Purpose |
|---|---|
| `GET /api/v1/sync/snapshot?path=` (or `id=`) | Paged listing of a subtree plus the cursor taken before the first page. Used for the first sync, and when a folder enters a client's scope (its contents aren't in the feed). |
| `GET /api/v1/sync/changes?cursor=&limit=` | Nodes changed after `cursor` (current state; `deleted` for trashed or purged), a new cursor and `has_more`. |
| `GET /api/v1/sync/events` | Server-Sent Events stream that only says "something changed" (with the new cursor). Clients then call `changes`. Avoids polling. |
| `GET /api/v1/files?path=`, `GET /api/v1/files/{id}`, `GET /api/v1/files/{id}/children` | Look up and list. |
| `POST /api/v1/files/{id}/children` | Create a folder. |
| `PATCH /api/v1/files/{id}`, `DELETE /api/v1/files/{id}` | Move/rename and delete (to trash), with optional `If-Match: "<version>"`. |
| `GET /api/v1/files/{id}/content` | Download, with `Range`. Always an attachment with a sandboxing CSP. |
| `GET /api/v1/trash`, `DELETE /api/v1/trash`, `POST /api/v1/trash/{id}/restore`, `DELETE /api/v1/trash/{id}` | Trash: list, empty, restore, delete permanently. |
| tus `/api/v1/uploads` | Create or replace a file. Metadata: `parent_id`, `name`, `base_version` (0 for new), `sha256`, `mtime_ms`. |

**Optimistic concurrency.** Writes name the version they were based on (uploads
always: `base_version`, 0 = "must not exist"; moves and deletes via `If-Match`).
If the server's version has moved on, the write is rejected with `409
version_conflict` and `current_version`, and the client resolves it (below).
The server never merges or overwrites silently, including files placed on disk
outside KumoKeep, which block the name instead of being clobbered.

**Uploads** are hashed on completion, checked against the client's SHA-256 if
given, re-checked for version and quota, fsynced, then atomically renamed into
place. Bytes received before a dropped connection are kept for 24 hours.

**Hashes.** SHA-256 of the content lets clients skip uploads of unchanged files,
detect local renames (same hash, new path) and verify downloads.

**Rescans** pick up changes made directly in `users/<uuid>/files` (an admin
copying files in, a restore from backup). They run at startup, every
`KUMOKEEP_RESCAN_INTERVAL` (6 hours by default) and on `SIGHUP`
(`docker kill -s HUP kumokeep` after copying files in). Every difference goes
through the journal like any other change:

- New files and folders are indexed. Names that aren't NFC (copied from
  macOS) are renamed to NFC on disk if that name is free.
- Files whose size or mtime changed are re-hashed; different content is an
  `update`, a bare timestamp change only refreshes `mtime_ms`.
- Indexed items gone from disk, and trashed items whose `.trash` data is
  gone, are purged. An item that changed kind is purged and re-added.
- Skipped, and left alone: symlinks, sockets and devices, names KumoKeep
  doesn't allow, and files modified in the last 5 seconds (maybe still being
  written; the next rescan gets them).

Unchanged files cost one `stat`. Hashing runs without the user's lock, and
each change is applied under the lock only if neither the disk entry nor the
index moved in between, so a rescan never undoes a concurrent upload, move or
delete. Quotas aren't enforced on files added this way; they count towards
usage from then on.

## Desktop client (Linux)

Linux only for now; the engine is plain Go, so Windows and macOS can follow.

### Components

```
┌──────────────────────┐  Unix socket   ┌───────────────────────────┐   HTTPS
│ kumokeep-desktop     │◄──────────────►│ kumokeep-sync (daemon)    │◄─────────► server
│ Wails: tray + window │  (JSON-RPC,    │ systemd --user service    │  /api/v1/sync
│ status, settings,    │   mode 0600)   │ sync engine, watcher,     │  /uploads
│ conflicts, login     │                │ state DB, vault backups   │
└──────────────────────┘                └───────────────────────────┘
```

- **`kumokeep-sync`** does all the work and runs as a systemd user service, so
  sync continues when the window is closed, starts at login, and also works on a
  headless machine. It has a CLI for setup and status: `login <server>`,
  `logout`, `add <local> <server>` / `add --defaults`, `remove`, `status`,
  `sync` (once), `pause` / `resume`, `allow-deletes`, `vault` (password
  vault backups: list, `backup`, `export`, `restore`) and `run` (the daemon).
  A lock file makes sure only one process uses the device's tokens (two
  refreshing at once would trip reuse detection and revoke the device), so
  while the daemon runs, the CLI asks it to do the work over the control
  socket; without a daemon, the CLI does it itself.
- The daemon owns the sign-in and the config. Signed out (never signed in,
  signed out, or revoked by the server), it keeps running and waits for a
  sign-in over the socket, so the app can sign in again without restarting
  anything. Signing out also revokes the device on the server
  (`DELETE /api/v1/devices/current`), so it leaves the Devices page.
- **`kumokeep-desktop`** is a thin Wails v3 app: a tray icon whose picture and
  menu follow the daemon (up to date, syncing, paused, needs a look, service
  stopped; open, open folder, open on the web, sync now, pause/resume, quit),
  and a window with Folders (pairs, held deletions, conflicts), Activity
  (recent changes), Settings (account, start at login) and Help (a short
  guide, with a button to the web app's Help page). It never touches
  tokens, the state DB or synced files; quitting it doesn't stop syncing.
  Desktop notifications for new conflicts, held deletions, and the server
  signing the device out. A second launch opens the existing window;
  `--hidden` (used by the autostart entry) starts in the tray.
- If the daemon isn't running, the window says so and offers to start it
  (`systemctl --user enable --now kumokeep-sync`).
- Tray uses StatusNotifierItem: works on KDE, waybar and most desktops; GNOME
  needs the AppIndicator extension. The window works everywhere regardless.
- Wails v3 on Linux uses GTK 4 and WebKitGTK 6.0 (cgo). `make test` and
  `make vet` build the app with Wails' `purego` mode, so they need no GTK
  headers; `make desktop-app` and CI build the real binary.

### Control socket

`internal/control`: newline-delimited JSON over
`$XDG_RUNTIME_DIR/kumokeep/sync.sock`. The socket is created with mode 0600,
and the daemon also checks the peer's uid (`SO_PEERCRED`).

- Request `{"id":1,"method":"add_pair","params":{…}}`, reply with the same id
  and `result` or `error` (`{"code":"pair_overlap","message":…,"detail":…}`).
  Codes are stable and translated by the clients, like the server's API errors.
- Methods: `status`, `subscribe`, `sync` (optionally waiting for a full pass
  that starts after the request), `pause`, `resume`, `login`, `cancel_login`,
  `logout`, `add_pair`, `add_defaults`, `remove_pair`, `allow_deletes`,
  `remote_folders` (server folders from the mirror, for choosing a pair).
- After `subscribe`, the daemon sends `{"event":"status","result":Status}` on
  every change: right away, at the start and end of each pass, for each change
  a pass makes (at most every 250 ms), and on sign-in and config changes.
  One goroutine sends them all, so they arrive in order.
- The status has the daemon's state (`idle`, `syncing`, `paused`, `offline`,
  `signed_out`), the sign-in in progress, each pair's last sync, error, held
  deletions and conflict copies, and the last 100 changes (activity).
- Changes that can't overlap a pass (removing a pair, pausing, signing in or
  out) cancel the running pass and wait for it; the next pass picks up where
  it stopped. Pausing is saved in the config, so it survives restarts.

### Folder pairs

The user maps local folders to server folders. Defaults offered on first run:

| Local | Server | |
|---|---|---|
| `~/KumoKeep` | `/` (excluding `Notes/` and `Photos/`) | files |
| `~/Notes` | `/Notes` | notes as Markdown, editable in any editor |
| `~/Pictures/KumoKeep` | `/Photos` | photos, two-way |

- All pairs are **two-way**. Pairs may not overlap; a pair on a parent folder
  automatically excludes server folders covered by a more specific pair.
- Ignore rules: built-in defaults (`*.part`, `*.swp`, `*~`, `.~lock.*`,
  `.git/`, `.Trash-*/`, the client's own `.kumokeep-*` temporary files) plus
  an optional `.kumokeepignore` at a pair's root (gitignore syntax). The file
  itself is synced, so all devices share the rules. Ignored items are left
  alone on both sides. Server folders covered by another pair, and the local
  folders with the same names, are skipped by the outer pair.
- Symlinks are not followed; they are skipped with a warning.

### Sync engine

- **State DB** (SQLite, `$XDG_STATE_HOME/kumokeep/sync.db`): a mirror of the
  account's server tree (one snapshot, then the changes feed from one
  account-wide cursor; folders that reappear from the trash are listed with a
  subtree snapshot), and per pair, for each synced item, the path, size,
  mtime, SHA-256 and server node id/version at the last successful sync (the
  *base*). On `410 cursor_expired` the client takes a fresh snapshot and runs
  the same three-way comparison against it, so nothing is lost, only
  re-checked. Unchanged files (same size and mtime as the base) aren't read.
- **Three-way comparison** of the last synced state against the current local
  file and the current server node decides each action:

  | Local | Server | Action |
  |---|---|---|
  | changed | unchanged | upload with `base_version` |
  | unchanged | changed | download |
  | changed | changed, same hash | record as synced |
  | changed | changed, different hash | **conflict** |
  | deleted | unchanged | delete on server (to trash) |
  | unchanged | deleted | delete locally (to `~/.local/share/Trash`) |
  | deleted | changed | download again (an edit wins over a delete) |

- **Folders** are created top-down before transfers. A folder deleted on one
  side is deleted as one item (one trash entry) when nothing inside it
  changed on the other side; otherwise it is kept for what changed, and the
  unchanged rest is deleted.
- **Renames** are detected, so they don't re-transfer content: a local file
  that disappeared and a new local file with the same SHA-256 become a server
  move (`PATCH`), and a server node that moved (same id, same hash) is renamed
  locally. Folder renames therefore cost one request per file, no transfers.
- **Conflicts** keep both versions: the server version keeps the name, the local
  one is renamed `name (conflict from <hostname> 2026-11-28 14.03).ext` and
  uploaded too. `kumokeep-sync status` lists conflicts until the copy is
  deleted or renamed; the app will too.
- **Local changes** are detected with inotify (`fsnotify`, one watch per
  directory) and a full rescan at startup and every 15 minutes, because inotify
  events can be dropped. If the inotify watch limit is too low, the app says so
  and falls back to periodic rescans.
- **Remote changes** arrive via the SSE stream, then `sync/changes`.
- **Safe writes:** downloads go to a temporary file in the same folder, are
  checked against the SHA-256, then atomically renamed into place, and only if
  the destination is still exactly what the scan saw. A file modified in the
  last 3 seconds may still be being written: that path is left alone in both
  directions (never overwritten by a download) and the pass is retried
  shortly. Every action re-checks the local item first; anything that moved
  in between waits for the next pass.
- **Missing roots:** if a pair's local folder is gone (unmounted disk) or its
  server folder is gone (renamed or deleted), the pair pauses with an error
  instead of reading it as "everything was deleted".
- **Mass-delete guard:** if one pass would delete more than 50 files, or at
  least 10 files and more than 20% of a pair, on either side, sync of that pair
  pauses until the user approves (`kumokeep-sync allow-deletes <pair>`, later
  the app). This protects against a mistaken `rm -r` wiping the server, or a
  wiped server emptying every device, which matters most for two-way photo
  sync. Each device asks for itself.
- Deletes in both directions go to a trash (server trash, local XDG trash), so
  everything is recoverable.
- Disk space is checked before downloads; large pairs (photos) sync newest first.

### Desktop login

Follows the OAuth pattern for native apps (RFC 8252, loopback redirect + PKCE,
RFC 7636). Used by the desktop app; the mobile app signs in with a password
instead (see [App sign-in](#app-sign-in)).

1. The daemon listens on a random `127.0.0.1` port, and the app or CLI opens the browser to
   `https://<host>/devices/authorize?device_name=…&device_kind=desktop&scope=files
   vault.backup&redirect_uri=http://127.0.0.1:<port>/callback&code_challenge=…
   &code_challenge_method=S256&state=…`.
2. The user signs in if needed (the login page returns to the approval page),
   sees the device name (editable), what it will be able to do and a warning
   not to approve requests received by email, and clicks **Allow** or **Deny**.
   Vault backup is an opt-in checkbox, never pre-ticked.
3. The browser is sent to the loopback port with a one-time code (2 minutes),
   which the daemon exchanges at `POST /api/v1/devices/token` with the PKCE
   verifier for an access token (`kka_…`, 15 minutes) and a refresh token
   (`kkr_…`, 30 days).

Rules that make it safe:

- **Loopback only.** The redirect URI must be `http://127.0.0.1:<port>` or
  `http://[::1]:<port>`; `localhost` and anything else are refused, on Deny too,
  so the page is never an open redirect. A code can therefore only reach a
  program on the computer where the user clicked Allow.
- **PKCE and single use.** A code is consumed before the verifier is checked, so
  a wrong guess burns it. The redirect URI must match the approved one.
- **Refresh rotation with reuse detection.** Each refresh returns a new pair
  and invalidates the old refresh token. If a used refresh token is presented
  again, it was copied: the device is revoked and the event audited.
- **Scopes.** Device tokens only reach routes for their scopes (`files` covers
  files, trash, usage, sync and uploads). Account administration and device
  management need a browser session, so a stolen device token can't approve
  new devices or sign out the others.
- Tokens and codes are stored as SHA-256 hashes; the `kka_`/`kkr_` prefixes
  make leaked tokens recognisable to secret scanners.

The KumoKeep password is never typed into the desktop app. Tokens are stored via
the Secret Service API (GNOME Keyring, KWallet) using `go-keyring`. On machines
without a keyring, the daemon falls back to a 0600 file and warns about it. The
device appears on the user's Devices page and can be revoked there.

### Password backups

The server only stores the vault encrypted, so the desktop client can back it up
without ever knowing the master password.

- **Permission.** Backups need the `vault.backup` permission, a separate
  checkbox (never pre-ticked) when the computer is approved in the browser;
  the client always asks for it. A computer approved without it is told so
  and has to sign in again to allow it.
- **Backup:** while signed in, the daemon downloads the vault
  (`GET /api/v1/vault/backup`) when the newest backup is a day old (checked
  hourly, and right after signing in) and saves it to
  `$XDG_DATA_HOME/kumokeep/vault-backups/vault-<UTC time>.json` (folder 0700,
  files 0600, written atomically). It keeps the newest backup of each day for
  30 days, then the newest of each month for 12 months. `kumokeep-sync vault
  backup` and the window's "Back up now" make one at once.
- **The file** (`server/internal/vault/backup.go`) holds everything the user
  can see, still encrypted, plus what it takes to open it with the master
  password: the key derivation settings and email (the salt), the user key
  wrapped by the master key, the private key wrapped by the user key, and each
  shared vault's key wrapped with the user's public key. Items are in the
  apps' sync shape, trash included; attachment files are not backed up.
- **Decryption** is in Go (`desktop/internal/vault`): PBKDF2-SHA256 or
  Argon2id, HKDF stretching, AES-256-CBC with HMAC-SHA256 (type 2), RSA-OAEP
  (types 3, 4, and 5/6 without their MAC) and per-item keys. Unit tests build
  vaults the way the apps do, and the master password hash matches an
  independent implementation. Nothing decrypted is written to disk except an
  export the user asks for, and the passwords are used once and never stored.
- **Export** (`kumokeep-sync vault export <file>`, or the window's
  Passwords tab, which decrypts in the app itself): the apps' JSON import
  format, password-protected by default (the apps' "password protected"
  format: PBKDF2 600,000 rounds over a random salt) or plain with `--plain`.
  Items from shared vaults become personal items and the trash is left out,
  as in the apps' own exports. An export never replaces an existing file.
- **Restore** (`kumokeep-sync vault restore`, or the window): the daemon
  opens the backup with the master password it was made under, downloads the
  current vault and opens it with today's master password, re-encrypts the
  items (not the trash) and folders from one user key to the other, and sends
  them to `POST /api/v1/vault/restore` with the current master password's
  hash, which the server checks like any web app request. Items are added as
  new personal items; nothing is removed or replaced, so items still in the
  vault end up twice, and items go into the vault's folder of the same name
  when there is one. This covers a deleted item, a new master password, and
  a vault set up again after losing the server.
- Checked with the official Bitwarden CLI: a backup of items it made opens,
  both exports import into another account with their fields, folders and
  card data, and after a master password change on the Passwords page a
  restore brings a permanently deleted item back, readable by the CLI with
  the new password.
- Day-to-day password use on Linux is the official Bitwarden desktop app and
  browser extension pointed at `/vault`; the KumoKeep client only does backups.

### Packaging

- AUR (`desktop/packaging/aur/`): `kumokeep-client` builds a release tag,
  `kumokeep-client-git` the latest commit. Each is a split package:
  `kumokeep-sync` (daemon, CLI and systemd user unit; no GTK, so it fits a
  headless machine) and `kumokeep-desktop` (tray app, `.desktop` file and
  icon; depends on the same version of `kumokeep-sync`, GTK 4 and WebKitGTK
  6.0). They follow the Arch Go guidelines (PIE, `-trimpath`, the system's
  C flags for cgo) and run the unit tests in `check()`; the end-to-end tests
  need the server's modules and stay in CI. Pacman can't enable user
  services, so the install message says how. CI builds the -git package in
  an Arch container on every push and checks that each `.SRCINFO` matches
  its PKGBUILD (`make aur-srcinfo` regenerates them).
- Releasing: tag `vX.Y.Z` (see [Releases](#releases)), then in
  `kumokeep-client` set `pkgver`, run `updpkgsums` and `make aur-srcinfo`,
  and push both folders to their AUR repositories.
- AppImage later. The app id `io.kumokeep.Desktop` names the window (Wayland
  app id), the `.desktop` file and the single-instance lock.
- Not Flatpak for now: its sandbox can't freely access arbitrary sync folders.
- Paths follow XDG: config in `$XDG_CONFIG_HOME/kumokeep/`, state in
  `$XDG_STATE_HOME/kumokeep/`, data in `$XDG_DATA_HOME/kumokeep/`.

## Mobile app (Flutter)

One Flutter codebase for Android and iOS in `mobile/` (`io.kumokeep.app`),
English and Italian, light and dark like the system.

- **Now:** sign-in, and a file browser: folders, open a file (downloaded to
  the app's cache, keyed by version, then handed to another app), upload
  files with tus (8 MiB pieces, resumed after a dropped connection; an
  existing name asks Replace or Skip, as on the web), new folder, rename,
  move (a folder picker), move to trash, and the trash: restore (back where
  it was, or to the top if that folder is gone; a taken name gets a number)
  or delete forever. An account sheet shows the user, server, storage used,
  Help (a short guide to the app, with a button to the web app's Help page)
  and Sign out (which also removes the device on the server).
- **Photos tab:** the timeline by month (pages of 200 as you scroll),
  thumbnails cached on disk by photo and thumbnail version (six fetched at a
  time, the latest asked for first), and a viewer: swipe, pinch or
  double-tap to zoom, details, and the original (or a video) opened in
  another app. Photo backup, below.
- **Notes tab:** every note kept on the phone, so they can be read, searched
  and edited offline (see [Notes in the mobile app](#notes-in-the-mobile-app)).
- **Later:** playing videos in the app, sharing links.
- Passwords are handled by the official Bitwarden apps, not this app.
- The API client is hand-written (`mobile/lib/api`), following
  `api/openapi.yaml`, like the desktop client's.
- Debug builds may use plain HTTP (the emulator reaches a development server
  on the computer at `http://10.0.2.2:8080`); release builds need HTTPS.

### Notes in the mobile app

The app keeps a copy of every note under `Notes/`: the text in a file per
note, the rest (server id, notebook, title, tags, the server version the
text is based on, pending changes) in an index, all in the app's private
storage (`mobile/lib/notes/notes_store.dart`). The list, search (every
word in the title, tags or text, case and accents ignored) and the editor
work from that copy, with or without a connection.

- **Preview:** existing notes open rendered (`mobile/lib/notes/markdown_view.dart`),
  new ones in the editor; a button switches. The rules match the web
  preview: GitHub-flavoured Markdown (tables, task lists, strikethrough),
  front matter left out, raw HTML shown as text, relative images through
  the attachment endpoint (kept on disk, so a note opened offline still
  shows them), images from other sites as links, and links to other sites
  opened in the browser. It's the `markdown` package's syntax tree drawn
  with Flutter widgets, so no HTML or web view is involved.
- **Links** resolve on the phone from its copy, by the server's rules
  (see [Notes](#notes)), so they work offline: the preview opens linked
  notes, makes missing ones (the cursor starts in the text, the title
  being the link's), and lists the notes that link to this one.
- **Images** are added from the photo picker and uploaded at once, then
  linked at the cursor, so it needs a connection: a note made offline is
  synced first. The picker names files by media id, so those are named
  `Image <date and time>`.
- **Editing** saves on the phone at once (a moment after typing stops) and
  syncs two seconds later. Changing the title renames the file, as on the
  web; a title from front matter can't be changed in the app.
- **A sync** runs when the app starts or comes back to the foreground,
  every minute while it's open, after edits, and from the sync button or
  pulling the list down. It first sends the changes made here, each
  conditional on the version they were based on: new notes
  (`POST /api/v1/notes`), text (`PUT …/content` with `If-Match`), renames
  and deletions (files API, `If-Match`). Then it lists the notes and fetches
  the text of those whose version changed, four at a time.
- **Conflicts:** a note changed on both sides keeps the server's text, and
  this phone's becomes a new note next to it, `Plan (conflict 2026-12-06
  14.24)`, as the web editor's "keep both". A note deleted on the server but
  edited here is created again; one deleted here but changed on the server
  stays. No text is lost.
- Each local edit bumps a counter, so a sync never marks as saved text typed
  while it was sending.
- Signing out deletes the copy; the sign-out dialog says how many notes
  aren't synced yet.

### Photo backup

Turned on from the Photos tab, for all the photos already on the phone or
only those taken from then on; Wi-Fi only (default) and videos (default
on) are options. It runs when the app opens or comes back to the
foreground, from **Back up now**, and on Android in the background: a
WorkManager periodic task every 30 minutes, when the battery isn't low and
on an unmetered network if Wi-Fi only. iOS backs up only while the app is
open.

A run (`mobile/lib/photos/backup.dart`):

1. lists the library through `photo_manager`, newest first, skipping
   photos it backed up already (kept in a state file as asset id →
   modification time, so an edited photo is looked at again);
2. hashes a batch of 20 and asks `POST /api/v1/photos/known` which the
   user already has, **anywhere and including the trash**: those are done.
   A photo synced from a computer isn't uploaded twice, and one deleted on
   purpose stays deleted;
3. uploads the rest with tus into the folder from
   `POST /api/v1/photos/upload-folder?month=YYYY-MM` for the date taken,
   with the `sha256` metadata, which the server checks. A different file
   with the same name gets a numbered name, `IMG_1234 (2).jpg`.

A background run stops after 8 minutes (Android allows about 10) and the
next carries on. Signing out turns the backup off and forgets its state, as
another account may sign in.

The UI and the background task are different isolates, perhaps different
processes, sharing the device tokens. A refresh token works once and a
second use revokes the device, so **a refresh holds a lock shared by both**
and first re-reads the stored tokens: if the other side has refreshed
meanwhile, it takes those instead of spending the old refresh token. The
lock (`mobile/lib/util/app_lock.dart`) is a name in Dart's
`IsolateNameServer` within a process plus an exclusive file lock across
processes (POSIX file locks belong to a process, so they can't keep two
isolates apart). The same kind of lock keeps two backup runs from
overlapping, and the holder answers pings with its progress, which the UI
shows for a run in the background.

### App sign-in

The app asks for the server address, the username or email and the
password, unlike the desktop client, which is approved in the browser. A
phone's browser and the app are on the same device, so the browser approval
adds little there, and a password form is what people expect from an app.

1. The app checks `GET /api/v1/health` at the address (`cloud.example.com`
   means `https://`), then sends `POST /api/v1/devices/login` with the
   login, password and its name (`Google Pixel 9`, from the device).
2. Without two-step sign-in, the answer is device tokens, as from
   `/devices/token`. With it, the answer is a pending sign-in (5 minutes),
   finished at `POST /api/v1/devices/login/second-step` with an
   authenticator or recovery code. Passkeys aren't offered: the app can't
   answer them yet, so an account whose only second step is a passkey is
   told to add an authenticator app.
3. Tokens go into the Android Keystore / iOS Keychain; the app refreshes the
   access token before it expires, one refresh at a time (a refresh token
   works once, and using one twice revokes the device). When the server
   refuses the refresh (revoked on the Devices page, or unused for 30
   days), the app returns to sign-in and says why.

Rules:

- Same password check, rate limits (per IP and per account), second-step
  limits and audit events as the web sign-in (`login.success` records the
  device name), plus `device.added`. No cookie is set.
- A pending app sign-in can't be finished as a web sign-in or the other way
  round (separate purposes in `login_challenges`); it keeps the device to
  create, so the second step can't change it.
- The device gets the `files` scope only. Vault backups need the browser
  approval, where that permission is a separate choice.
- The app's user agent is `kumokeep-mobile/<version> (<OS> <version>)`, shown
  as "KumoKeep · Android" in activity lists.

## Background jobs

A small queue in SQLite (`jobs` table, `internal/jobs`) with a pool of
goroutines (half the CPUs, 1 to 4). A job is a kind and a key, such as
`photo` and a node id: at most one waits per key, and enqueueing it again
just makes it due now (if it is running, it runs once more afterwards).
Workers lease jobs for 10 minutes, so a crashed server's jobs run again.
Failures are retried with exponential backoff (30 s up to 6 h) and dropped
after 6 attempts; handlers can mark an error permanent, and a panic counts
as one. Handlers are idempotent. No external scheduler. Used for photo
metadata and thumbnails; periodic cleanups (sessions, uploads, trash,
journal) still run from a simple hourly loop.

## Configuration

Environment variables (a config file may be added later):

| Variable | Default | Meaning |
|---|---|---|
| `KUMOKEEP_ADDR` | `127.0.0.1:8080` | Listen address. Keep it on localhost behind Caddy. |
| `KUMOKEEP_DATA_DIR` | `./data` | Data directory (database, files, cache). |
| `KUMOKEEP_BASE_URL` | `http://localhost:8080` | Public URL, used for links, cookies and origin checks. |
| `KUMOKEEP_CONTENT_URL` | *(empty)* | Optional separate origin for serving user content. |
| `KUMOKEEP_TRUST_PROXY` | `false` | Take the client IP from the rightmost `X-Forwarded-For` entry. Enable only behind your own proxy. |
| `KUMOKEEP_MAX_UPLOAD_BYTES` | `68719476736` (64 GiB) | Largest single file accepted. |
| `KUMOKEEP_RESCAN_INTERVAL` | `6h` | How often to rescan users' files for changes made outside KumoKeep (at least `1m`; `0` disables, leaving startup and `SIGHUP` rescans). |
| `KUMOKEEP_DEV` | `false` | Development mode: human-readable debug logs. Cookies get `Secure` whenever the base URL is `https`. |

## Deployment

- Run `kumokeep serve` behind Caddy (example in `deploy/Caddyfile`), or use the
  Docker image (example in `deploy/compose.yaml`).
- The image, `ghcr.io/andrei-soimu/kumokeep`, is built from `deploy/Dockerfile`
  by `.github/workflows/docker.yml` for `linux/amd64` and `linux/arm64`:
  - Tags: `1.2.3` and `1.2` for each version tag, `latest` for the newest
    version, `edge` for the latest commit on `main`. Pull requests that change
    the Dockerfile only build it.
  - Alpine with `vipsthumbnail` and `ffmpeg` for photos. Runs as UID 65532 with
    data in the `/data` volume. A bind-mounted folder must be writable by that
    UID (`chown 65532:65532`).
  - `HEALTHCHECK` runs `kumokeep health`, which asks the server's
    `/api/v1/health`; successful health checks aren't logged.
  - Before publishing, CI starts the amd64 image and checks that it turns
    healthy and serves the web app. Each image carries an SBOM and signed
    build provenance (`gh attestation verify oci://ghcr.io/andrei-soimu/kumokeep:latest --owner andrei-soimu`).
- Back up with Litestream for `kumokeep.db` and restic for `users/`.

### Releases

- A version tag, `vX.Y.Z` (or `vX.Y.Z-rc.N` for a pre-release), is the
  release. `git describe` gives every build its version: the server and
  Linux client get it through `-X main.version` (`kumokeep version`,
  `kumokeep-sync version`), the Docker image through its build argument.
- The Android app's version name is the tag without the `v`, and its
  version code (which must grow with every update a phone may install) is
  computed by `scripts/mobile-version.sh`: major, minor and patch three
  digits each, then 99 for a release or the pre-release number, so
  `v1.2.3` is `100200399` and `v1.2.3-rc.2` comes before it. Builds that
  aren't from a tag use `pubspec.yaml`'s version, which is also set to the
  release's before tagging (`scripts/mobile-version.sh --pubspec vX.Y.Z`):
  F-Droid builds from the tagged source and reads the version there, so
  the release workflow fails if the two differ. The app reads its version
  at runtime (User-Agent, and under Sign out).
- `.github/workflows/release.yml` runs on the tag: the CI workflow first,
  then it builds the downloads and publishes a GitHub release with them,
  `SHA256SUMS` and signed build provenance for each file:
  - `kumokeep-<v>-linux-{amd64,arm64}.tar.gz`: the server, web app embedded
    (static binaries).
  - `kumokeep-client-<v>-linux-amd64.tar.gz`: `kumokeep-sync`,
    `kumokeep-desktop`, the systemd unit, `.desktop` file and icon.
    `kumokeep-desktop` links GTK 4 and WebKitGTK 6.0 from Ubuntu 24.04, so
    it's amd64 only; `kumokeep-sync-<v>-linux-arm64.tar.gz` has the sync
    daemon alone for arm64.
  - `kumokeep-<v>.apk`: the Android app, one APK for every ABI, signed
    with the release key from the repository secrets. The build refuses to
    fall back to the debug key (`KUMOKEEP_RELEASE=1`), and the workflow
    checks the signature and puts the certificate's SHA-256 in the release
    notes, so people installing it outside a store can check it.
- The release key is made once and kept safe outside the repository: an
  update must be signed with the same key, so losing it means every phone
  has to uninstall and reinstall. Setup is in `mobile/README.md`.
- **F-Droid** builds the app itself from the tag, with the recipe in
  `mobile/packaging/fdroid/io.kumokeep.app.yml` (a copy goes in
  fdroiddata), and takes the listing (texts, icon, screenshots, changelog
  per version code) from `mobile/fastlane/metadata/android`. It builds
  unsigned (`KUMOKEEP_UNSIGNED=1`) and signs with F-Droid's own key, so
  its APK and the GitHub one can't update each other: switching means
  reinstalling. Reproducible builds (F-Droid publishing our signed APK when
  its build matches byte for byte) could fix that later. The Android
  dependencies are all free software (no Google Play services or
  Firebase), and the Flutter version is pinned in the workflows and the
  recipe, which must agree.
- iOS isn't released: it needs an Apple developer account and a Mac.

## Roadmap

1. **Foundation:** config, SQLite + migrations, users, invites, sessions, login,
   security middleware, web app shell. *(scaffolded)*
   Localisation set up: Paraglide with `en`/`it`, translated login and
   registration pages, `users.locale` with a language switcher, specific API
   error codes, CI catalog check. *(done)*
2. **Files + sync API:** *(done)*
   - *Done:* node index, change journal, files/trash/usage API, sync snapshot,
     changes and events, tus uploads, quotas, trash expiry.
   - *Done:* device login (browser approval, PKCE, rotating tokens, scopes)
     and the Devices page. Web Files and Trash pages: browse, folders,
     resumable uploads with conflict handling, rename, drag-to-move, trash
     with undo, live updates via the event stream.
     App passwords and WebDAV (tested with KDE's KIO client).
     Share links with optional password and expiry, a Shared links page and
     a public share page.
   - *Done:* rescans for files changed on disk outside KumoKeep (startup,
     interval, SIGHUP) and journal pruning with `410 cursor_expired`.
3. **Linux desktop client v1:** *(done)*
   - *Done:* `kumokeep-sync` daemon and CLI: browser login (keyring, file
     fallback), two-way folder pairs (files, `Notes/`, `Photos/`) with nested
     pair exclusion, three-way sync with conflicts and rename detection,
     ignore rules, desktop trash, mass-delete guard, inotify + event stream +
     periodic rescans, systemd user unit, English and Italian CLI. End-to-end
     tests run against the real server.
   - *Done:* control socket; the daemon waits for a sign-in instead of
     exiting; CLI through the daemon, `pause` / `resume`, sign-out revokes the
     device. `kumokeep-desktop` (Wails v3, GTK 4): tray with status and menu,
     window for sign-in, folders, held deletions, conflicts, activity and
     settings, notifications, start at login, English and Italian.
   - *Done:* AUR packages (release and -git, split into `kumokeep-sync` and
     `kumokeep-desktop`), built in CI.
   Notes and photos already sync as plain folders at this point.
4. **Notes:**
   - *Done:* Markdown index with FTS5 search (accents folded), notebooks and
     tags from folders and front matter, notes API, web editor with preview,
     autosave and conflict copies.
   - *Done:* offline-first notes in the mobile app.
   - *Done:* images in notes: pasted, dropped or picked on the web, picked
     on the phone, saved in `attachments` next to the note (see
     [Notes](#notes)).
   - *Done:* links between notes: wiki and relative Markdown links, a
     picker, "Linked from", missing notes made from their links, on the web
     and the phone (see [Notes](#notes)).
5. **Photos:**
   - *Done:* job queue; index over `Photos/` with EXIF/ffprobe metadata;
     WebP thumbnails via `vipsthumbnail` (Go fallback) and video posters via
     `ffmpeg`; timeline and albums API; web timeline, viewer, selection,
     albums and uploads. Docker image ships vips and ffmpeg.
   - *Done:* mobile backup with deduplication by content hash (with the
     mobile app).
   - *Done:* shared links leave out where photos and videos were taken
     (EXIF and XMP location in images, location boxes in videos).
   - *Done:* album links (password, expiry) with a public gallery; zip
     downloads of albums, selected photos and shared folders.
6. **Vault:**
   - *Done:* steps 1 and 2 of the order above: registration gated by the
     web app, prelogin, password and refresh sign-in, sync, items and
     folders, imports; the Passwords page (set-up, signed-in apps). Tested
     end to end with a client-side implementation of the key scheme, and by
     hand with the official Bitwarden CLI 2026.11.1 (sign in, unlock,
     folders, items, edit, trash, restore, delete, export).
   - *Done:* master password change on the Passwords page (re-wrapped in
     the browser; checked with the CLI: old session and password refused,
     the new one opens the same items).
   - *Done:* two-step login with an authenticator app (set up on the
     Passwords page; checked with the CLI: code required, wrong and reused
     codes refused, recovery code signs in and turns it off; the QR code
     scans).
   - *Done:* attachments (checked with the CLI: upload, download identical,
     delete, files gone after deleting the item).
   - *Done:* live notifications over the SignalR WebSocket hub (tested with
     a MessagePack client following the apps' protocol; message shapes
     checked against the apps' source).
   - *Done:* shared vaults (organizations and collections; checked with
     the CLI: the org and its collection decrypt, an item moved into it
     shows and decrypts for the other member after they accept, and their
     edit reaches the owner).
   - *Done:* checked with the Android app and the Chrome extension (see
     the tested versions under [Password manager](#password-manager)):
     creating the account from the app, sign-in, sync, items with TOTP,
     folders, edits both ways, devices, live updates to the extension,
     lock, unlock and sign-out. Added what they needed: the Devices page's
     own-device lookup, and archiving items.
   - *Later:* the iOS app and the desktop app.
7. **Desktop client v2:**
   - *Done:* encrypted vault backups (daily, kept 30 days then monthly for a
     year), export to the apps' import format (password-protected or plain)
     and restore into the current vault, in the CLI and in a Passwords tab of
     the window. Checked with the official Bitwarden CLI (see
     [Password backups](#password-backups)).
8. **Hardening:**
   - *Done:* two-step sign-in for accounts: passkeys (also on their own),
     authenticator codes and recovery codes, on a Security page, with a
     reminder for administrators and an admin CLI reset (see
     [Two-step sign-in](#two-step-sign-in)).
   - *Done:* activity lists from the audit log: each user's on the Security
     page, everyone's for administrators (see
     [Activity and audit log](#activity-and-audit-log)).
   - *Done:* fuzz tests for untrusted input (see [Web security](#web-security)).
     They found three bugs, now fixed: desktop ignore patterns with
     non-ASCII characters never matched, and conflict copies and files
     restored into an occupied name could get names over 255 bytes.
   - *Done:* publishing the Docker image to GitHub's container registry for
     amd64 and arm64, with a health check and a Compose example (see
     [Deployment](#deployment)).
9. **Mobile app:**
   - *Done:* Flutter app for Android and iOS: sign-in with password and
     two-step codes (see [App sign-in](#app-sign-in)) and a file browser
     with uploads, downloads, new folder, rename and trash. Tested on the
     Android emulator against a local server; iOS builds need a Mac.
   - *Done:* Photos tab: timeline, viewer, and photo backup in the app and
     in the background on Android (see [Photo backup](#photo-backup)).
     Tested on the Android emulator.
   - *Done:* Notes tab: notes kept on the phone, searchable and editable
     offline, synced with conflict copies (see
     [Notes in the mobile app](#notes-in-the-mobile-app)). Tested on the
     Android emulator, offline and back.
   - *Done:* Markdown preview for notes; moving files and folders; the
     trash (restore, delete forever).
   - *Done:* releases: version numbers from the tag, a release-signed APK,
     and a GitHub release with the server, Linux client and Android app
     (see [Releases](#releases)).
   - *Done:* ready for F-Droid: an adaptive and themed launcher icon, the
     store listing in English and Italian with screenshots, an unsigned
     build mode and the build recipe (see [Releases](#releases)).
   - *Next:* submit the recipe to fdroiddata after the first tagged
     release; later, the Play Store and an iOS build on TestFlight.
