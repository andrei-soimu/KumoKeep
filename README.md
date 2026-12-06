# KumoKeep
A small cloud for the things you keep.

Self-hosted, multi-user files, notes, photos and a password vault (compatible with
Bitwarden clients), in one lightweight Go binary. Design and decisions:
[docs/ARCHITECTURE.md](docs/ARCHITECTURE.md).

## Layout

| Path | What |
|---|---|
| `server/` | Go backend (`kumokeep` binary) |
| `web/` | SvelteKit web app, embedded into the binary |
| `mobile/` | Flutter app for Android and iOS |
| `desktop/` | Linux client: `kumokeep-sync` daemon and CLI, `kumokeep-desktop` tray app |
| `api/openapi.yaml` | API contract |
| `deploy/` | Dockerfile, Caddyfile |

## Download

Each release on the [Releases page](https://github.com/andrei-soimu/KumoKeep/releases)
has the server for Linux (amd64 and arm64), the Linux client, and the
Android app (`kumokeep-<version>.apk`), with `SHA256SUMS`. The server is
also a Docker image, below.

## Running it

With Docker (amd64 or arm64), behind a reverse proxy with TLS such as Caddy
(`deploy/Caddyfile`):

```bash
docker run -d --name kumokeep --restart unless-stopped \
  -e KUMOKEEP_BASE_URL=https://cloud.example.com \
  -p 127.0.0.1:8080:8080 -v kumokeep-data:/data \
  ghcr.io/andrei-soimu/kumokeep:latest
docker exec -it kumokeep kumokeep admin create --username admin --email you@example.com
```

Or with Compose: `deploy/compose.yaml`. `latest` is the newest release, `edge`
the latest commit on `main`.

## Development

Requires Go 1.26+ and Node 22+.

```bash
make generate                # sqlc code from SQL (after changing migrations/queries)
make dev-server              # API on 127.0.0.1:8080, data in ./data
make dev-web                 # web app with hot reload, proxies /api
```

Create the first admin (prompts for a password):

```bash
cd server && KUMOKEEP_DATA_DIR=../data go run ./cmd/kumokeep admin create --username admin --email you@example.com
```

Turn on two-step sign-in (passkeys or an authenticator app) on the web app's
Security page, which also lists your recent sign-ins and security changes
(administrators see everyone's on the Activity page). Passkeys need `KUMOKEEP_BASE_URL` to use a domain name
(`localhost` is fine for development). If someone loses every second step
and recovery code:

```bash
kumokeep admin reset-two-step --username NAME
```

Build a single binary with the web app embedded:

```bash
make web server              # → server/bin/kumokeep
make test
make fuzz                    # every fuzz test, 30 s each (FUZZTIME=5m for longer)
```

## Mobile app

The Android and iOS app in `mobile/` signs in with your server address,
username and password (and a code if two-step sign-in is on). It has your
files, notes (offline too) and photo timeline, and backs up the phone's
photos. Install the APK from a release, or build it with Flutter 3.50+:

```bash
make mobile          # release APK; or `cd mobile && flutter run` with a phone connected
```

See [mobile/README.md](mobile/README.md) for development.

## Linux client

Two programs: `kumokeep-sync` does the syncing as a systemd user service,
and `kumokeep-desktop` is the tray icon and window. The tray app needs GTK 4
and WebKitGTK 6.0 (`webkitgtk-6.0` on Arch, `libwebkitgtk-6.0-dev` to build on
Debian/Ubuntu).

On Arch, build the packages from `desktop/packaging/aur/` (`kumokeep-client`
for a release, `kumokeep-client-git` for the latest commit). Install
`kumokeep-sync` alone for a machine without a desktop.

```bash
cd desktop/packaging/aur/kumokeep-client-git && makepkg -si
systemctl --user enable --now kumokeep-sync
```

From source (or from a release's `kumokeep-client-<version>-linux-amd64.tar.gz`:
the same `install` commands with the unpacked folder in place of
`desktop/bin` and `desktop/packaging`):

```bash
make desktop
install -Dm755 desktop/bin/kumokeep-sync ~/.local/bin/kumokeep-sync
install -Dm755 desktop/bin/kumokeep-desktop ~/.local/bin/kumokeep-desktop
install -Dm644 desktop/packaging/kumokeep-sync.service ~/.config/systemd/user/kumokeep-sync.service
install -Dm644 desktop/packaging/io.kumokeep.Desktop.desktop ~/.local/share/applications/io.kumokeep.Desktop.desktop
install -Dm644 desktop/packaging/io.kumokeep.Desktop.svg ~/.local/share/icons/hicolor/scalable/apps/io.kumokeep.Desktop.svg
systemctl --user enable --now kumokeep-sync
kumokeep-desktop             # sign in and choose folders in the window
```

Without a desktop, the CLI does the same:

```bash
kumokeep-sync login https://cloud.example.com   # approve in the browser
kumokeep-sync add --defaults                     # ~/KumoKeep, ~/Notes, ~/Pictures/KumoKeep
kumokeep-sync status
```

If you allowed it when approving the computer, the client also keeps a daily
encrypted backup of your password vault (30 days, then monthly for a year).
Only your master password opens it:

```bash
kumokeep-sync vault                    # list backups
kumokeep-sync vault export vault.json  # decrypt into a file the apps can import
kumokeep-sync vault restore            # add the newest backup's items back to the vault
```

## License

AGPL-3.0. See [LICENSE](LICENSE).
