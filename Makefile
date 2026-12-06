.PHONY: all web server mobile mobile-icons mobile-test desktop desktop-sync desktop-app desktop-ui desktop-icons aur-srcinfo generate test fuzz vet vuln i18n-check dev-server dev-web clean

DIST := server/internal/web/dist
BIN  := server/bin/kumokeep
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

all: web server

## web: build the SvelteKit app and copy it into the Go embed directory
web:
	cd web && npm ci && npm run build
	find $(DIST) -mindepth 1 ! -name .placeholder -delete
	cp -r web/build/. $(DIST)/

## server: build the kumokeep binary (embeds whatever is in $(DIST))
server:
	cd server && CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o bin/kumokeep ./cmd/kumokeep

## desktop: build the Linux client: kumokeep-sync and kumokeep-desktop
desktop: desktop-sync desktop-app

## desktop-sync: the sync daemon and CLI (pure Go)
desktop-sync:
	cd desktop && CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o bin/kumokeep-sync ./cmd/kumokeep-sync

## desktop-app: the tray and window app (cgo; needs GTK 4 and WebKitGTK 6.0)
desktop-app: desktop-ui
	cd desktop && go build -tags production -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o bin/kumokeep-desktop ./cmd/kumokeep-desktop

## desktop-ui: build the app's window (desktop/ui) into its embed directory
desktop-ui:
	cd desktop/ui && npm ci && npm run build

## desktop-icons: render the tray and app icons from their SVGs
desktop-icons:
	cd desktop/cmd/kumokeep-desktop/icons && for f in idle syncing paused alert off; do rsvg-convert -w 64 -h 64 $$f.svg -o $$f.png; done
	rsvg-convert -w 256 -h 256 desktop/packaging/io.kumokeep.Desktop.svg -o desktop/cmd/kumokeep-desktop/icons/app.png

## aur-srcinfo: regenerate the AUR .SRCINFO files after changing a PKGBUILD
aur-srcinfo:
	for d in desktop/packaging/aur/*/; do (cd $$d && makepkg --printsrcinfo > .SRCINFO); done

## mobile: the Android release APK, versioned from the tag on HEAD (else
## pubspec.yaml) and signed with android/key.properties' key (else the debug key)
mobile:
	cd mobile && flutter build apk --release $$(../scripts/mobile-version.sh)

## mobile-icons: render the app's PNG icons (Android, iOS, store) from the SVGs
mobile-icons:
	scripts/mobile-icons.sh

## mobile-test: analyze and test the Flutter app (needs Flutter; not part of `make test`)
mobile-test:
	cd mobile && flutter analyze && flutter test

## generate: regenerate sqlc code from internal/db/{migrations,queries}
generate:
	cd server && go run github.com/sqlc-dev/sqlc/cmd/sqlc@v1.30.0 generate

## test: all tests. The desktop module builds with Wails' purego mode here,
## so it needs no GTK headers; desktop-app builds the real (cgo) binary.
test: i18n-check
	cd server && go test -race ./...
	cd desktop && go test -race -tags purego ./...
	cd desktop/ui && npm run check
	cd web && npm run check

## i18n-check: every catalog has the same keys and placeholders as English
i18n-check:
	node scripts/check-i18n.mjs

vet:
	cd server && go vet ./...
	cd desktop && go vet -tags purego ./...

## fuzz: run every fuzz test for FUZZTIME each (default 30s); a failing
## input is saved under the package's testdata/fuzz and then runs in make test
fuzz:
	FUZZTIME=$(or $(FUZZTIME),30s) scripts/fuzz.sh

vuln:
	cd server && go run golang.org/x/vuln/cmd/govulncheck@latest ./...
	cd desktop && go run golang.org/x/vuln/cmd/govulncheck@latest -tags purego ./...

## dev-server: run the API on :8080 with a local ./data dir
dev-server:
	cd server && KUMOKEEP_DEV=true KUMOKEEP_DATA_DIR=../data go run ./cmd/kumokeep serve

## dev-web: run the Vite dev server (proxies /api to dev-server)
dev-web:
	cd web && npm run dev

clean:
	rm -rf server/bin desktop/bin web/build
	find $(DIST) -mindepth 1 ! -name .placeholder -delete
	find desktop/ui/dist -mindepth 1 ! -name .placeholder -delete
