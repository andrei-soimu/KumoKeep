# KumoKeep

A small cloud for the things you keep.

KumoKeep is a self-hosted home for your files, notes, photos and passwords.
One lightweight Go binary serves several people, keeps everything as plain
files on disk, and comes with a web app, a Linux desktop client and an
Android app. The password vault works with the official Bitwarden apps.

- [The apps](#the-apps)
- [Installing](#installing)
- [Developers](#developers)
- [License](#license)

## The apps

### Web

The web app is built into the server. Everything is here: files, notes,
photos and passwords, plus shared links, the trash, your devices and
two-step sign-in. A Help page in the app explains each part.

![Files in the web app](docs/screenshots/web-files.png)

- **Files**: upload by dragging, move by dragging onto a folder, and download.
  Large uploads resume after a dropped connection. Deleted files stay in the
  trash for 30 days.
- **Notes**: Markdown files in a `Notes` folder, grouped into notebooks.
  Link notes with `[[Title]]` and see which notes link back.
- **Photos**: a timeline by month, albums, and a full-screen viewer with
  when, where and with what camera a photo was taken. Videos too.
- **Passwords**: an encrypted vault for the Bitwarden apps on your phone,
  browser and computer, with shared vaults for people on the same server.
- **Shared links**: share a file, a folder or an album, with an optional
  password and expiry date. Where photos were taken is left out of
  everything downloaded through a link.

| Notes | Photos |
|---|---|
| ![A note in the web app](docs/screenshots/web-notes.png) | ![The photo timeline in the web app](docs/screenshots/web-photos.png) |

An album shared by link, as a visitor sees it:

![A shared album](docs/screenshots/web-shared-album.png)

### Desktop (Linux)

The Linux client keeps folders on your computer the same as folders in
KumoKeep, both ways. `kumokeep-sync` does the syncing in the background as a
systemd user service, and the KumoKeep window and tray icon show what it's
doing. Files stay ordinary files, so any program can use them. Conflicting
changes keep both versions, and large deletions wait for you to confirm them.
If you choose, it also keeps encrypted backups of your password vault.

| Folders | Activity |
|---|---|
| ![Synced folders in the desktop app](docs/screenshots/desktop-folders.png) | ![Recent activity in the desktop app](docs/screenshots/desktop-activity.png) |

### Mobile (Android)

The Android app has your files, photos and notes. Notes are kept on the phone,
so you can read and write them offline. Photo backup uploads the photos you
take, by default over Wi-Fi only, and never uploads a photo twice. For
passwords, use the Bitwarden app.

| Files | Notes | A note | Photos |
|---|---|---|---|
| ![Files](mobile/fastlane/metadata/android/en-US/images/phoneScreenshots/1.png) | ![Notes](mobile/fastlane/metadata/android/en-US/images/phoneScreenshots/2.png) | ![A note](mobile/fastlane/metadata/android/en-US/images/phoneScreenshots/3.png) | ![Photos](mobile/fastlane/metadata/android/en-US/images/phoneScreenshots/4.png) |

## Installing

Each release on the [Releases page](https://github.com/andrei-soimu/KumoKeep/releases)
has:

| File | What |
|---|---|
| `kumokeep-<version>-linux-{amd64,arm64}.tar.gz` | The server, with the web app built in |
| `kumokeep-client-<version>-linux-amd64.tar.gz` | The Linux client: `kumokeep-sync` and `kumokeep-desktop` |
| `kumokeep-sync-<version>-linux-arm64.tar.gz` | `kumokeep-sync` alone, for a computer without a desktop |
| `kumokeep-<version>.apk` | The Android app |
| `SHA256SUMS` | Checksums of all of the above |

### 1. The server

KumoKeep should sit behind a reverse proxy that handles TLS, such as Caddy
([`deploy/Caddyfile`](deploy/Caddyfile)). Set `KUMOKEEP_BASE_URL` to the
address people will use.

With Docker (amd64 or arm64):

```bash
docker run -d --name kumokeep --restart unless-stopped \
  -e KUMOKEEP_BASE_URL=https://cloud.example.com \
  -p 127.0.0.1:8080:8080 -v kumokeep-data:/data \
  ghcr.io/andrei-soimu/kumokeep:latest
```

Or with Compose: [`deploy/compose.yaml`](deploy/compose.yaml). The `latest`
tag is the newest release, and `edge` is the latest commit on `main`.

Without Docker, unpack the server from a release and run it. Photo
thumbnails and videos need `vipsthumbnail` (libvips) and `ffmpeg`:

```bash
KUMOKEEP_BASE_URL=https://cloud.example.com KUMOKEEP_DATA_DIR=/var/lib/kumokeep kumokeep serve
```

Then create the first administrator. It prompts for a password:

```bash
docker exec -it kumokeep kumokeep admin create --username admin --email you@example.com
```

Without Docker, run `kumokeep admin create` with the same `KUMOKEEP_DATA_DIR`.

Sign in to the web app and set up two-step sign-in on the Security page.
Passkeys need `KUMOKEEP_BASE_URL` to use a domain name. If someone loses every
second step and recovery code:

```bash
kumokeep admin reset-two-step --username NAME
```

### 2. Passwords

On the web app's **Passwords** page, choose **Allow for one hour**. Then, in
any Bitwarden app, choose a self-hosted server, enter
`https://cloud.example.com/vault`, and create an account with your KumoKeep
email and a new master password. The master password can't be recovered.

### 3. The Linux client

The desktop window needs GTK 4 and WebKitGTK 6.0 (`webkitgtk-6.0` on Arch).

On Arch, build the packages from
[`desktop/packaging/aur/`](desktop/packaging/aur/) (`kumokeep-client` for a
release, `kumokeep-client-git` for the latest commit). They make two
packages: `kumokeep-sync`, and `kumokeep-desktop` for the window. Install
`kumokeep-sync` alone on a computer without a desktop.

```bash
cd desktop/packaging/aur/kumokeep-client && makepkg -si
systemctl --user enable --now kumokeep-sync
```

Elsewhere, unpack `kumokeep-client-<version>-linux-amd64.tar.gz` and, from
inside it:

```bash
install -Dm755 kumokeep-sync ~/.local/bin/kumokeep-sync
install -Dm755 kumokeep-desktop ~/.local/bin/kumokeep-desktop
install -Dm644 kumokeep-sync.service ~/.config/systemd/user/kumokeep-sync.service
install -Dm644 io.kumokeep.Desktop.desktop ~/.local/share/applications/io.kumokeep.Desktop.desktop
install -Dm644 io.kumokeep.Desktop.svg ~/.local/share/icons/hicolor/scalable/apps/io.kumokeep.Desktop.svg
systemctl --user enable --now kumokeep-sync
```

Open **KumoKeep** from your applications, enter the server's address, approve
the computer in your browser, and choose the folders to sync.

Without a desktop, the CLI does the same:

```bash
kumokeep-sync login https://cloud.example.com   # approve in the browser
kumokeep-sync add --defaults                     # ~/KumoKeep, ~/Notes, ~/Pictures/KumoKeep
kumokeep-sync status
```

If you allowed vault backups when approving the computer, the client keeps a
daily encrypted backup of your password vault (for 30 days, then monthly for a
year). Only your master password opens it:

```bash
kumokeep-sync vault                    # list backups
kumokeep-sync vault export vault.json  # decrypt into a file the apps can import
kumokeep-sync vault restore            # add the newest backup's items back to the vault
```

### 4. The Android app

Install `kumokeep-<version>.apk` from a release. Sign in with the server's
address, your username or email, and your password.

## Developers

Design and decisions are in [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md).

| Path | What |
|---|---|
| `server/` | Go backend (the `kumokeep` binary) |
| `web/` | SvelteKit web app, embedded into the binary |
| `desktop/` | Linux client: the `kumokeep-sync` daemon and CLI, and the `kumokeep-desktop` tray app (Wails) |
| `mobile/` | Flutter app |
| `api/openapi.yaml` | API contract |
| `deploy/` | Dockerfile, Compose file, Caddyfile |

### Server and web app

Requires Go 1.26+ and Node 22+.

```bash
make generate                # sqlc code from SQL (after changing migrations or queries)
make dev-server              # API on 127.0.0.1:8080, data in ./data
make dev-web                 # web app with hot reload, proxies /api
```

Create the first admin for development (prompts for a password):

```bash
cd server && KUMOKEEP_DATA_DIR=../data go run ./cmd/kumokeep admin create --username admin --email you@example.com
```

`localhost` works for passkeys during development.

Build a single binary with the web app embedded, and test:

```bash
make web server              # → server/bin/kumokeep
make test                    # Go tests, type checks and translations
make fuzz                    # every fuzz test, 30 s each (FUZZTIME=5m for longer)
```

### Linux client

Building the tray app needs GTK 4 and WebKitGTK 6.0 (`libwebkitgtk-6.0-dev` on
Debian and Ubuntu).

```bash
make desktop                 # → desktop/bin/kumokeep-sync and kumokeep-desktop
make desktop-sync            # kumokeep-sync alone (pure Go)
```

To run your build, use the `install` commands above with `desktop/bin/` and
`desktop/packaging/` in place of the unpacked folder.

### Mobile app

Requires Flutter 3.50+.

```bash
make mobile                  # release APK; or `cd mobile && flutter run` with a phone connected
make mobile-test
```

See [mobile/README.md](mobile/README.md) for more.

## License

AGPL-3.0. See [LICENSE](LICENSE).
