# KumoKeep mobile app (Flutter)

KumoKeep for Android and iOS: sign in; browse, open, upload, rename, move
and trash your files, and restore them from the trash; write and read
notes (Markdown, offline too, with images); see your photo timeline and
back up the phone's photos, in the background on Android. Design:
[docs/ARCHITECTURE.md](../docs/ARCHITECTURE.md#mobile-app-flutter).

Passwords are handled by the official Bitwarden apps pointed at `https://<host>/vault`.

## Development

Needs Flutter 3.50+ (`flutter doctor`), and the Android SDK for Android.
iOS builds need a Mac with Xcode.

```bash
flutter pub get
flutter analyze && flutter test   # or `make mobile-test` from the repository root
flutter run                       # on a connected phone or a running emulator
```

From the Android emulator, a development server on your computer
(`make dev-server`) is at `http://10.0.2.2:8080`. Debug builds allow plain
HTTP for that; release builds need HTTPS.

On the emulator, photos pushed with `adb push` show up in the library after
`adb shell content call --uri content://media --method scan_volume --arg external_primary`.
Android ignores an EXIF date without a time zone (`OffsetTimeOriginal`, which
cameras write) unless it's within a day of the file's time; such a photo is
dated when it was added. To run
the background backup now instead of waiting for WorkManager:
`adb shell cmd jobscheduler run -f -n androidx.work.systemjobscheduler io.kumokeep.app 1`
(the job id is in `adb shell dumpsys jobscheduler`).

Strings are in `lib/l10n/app_{en,it}.arb`; `flutter gen-l10n` (or any build)
regenerates `lib/l10n/gen`. `node scripts/check-i18n.mjs` checks both
catalogs have the same keys.

## Release builds

`make mobile` from the repository root builds the release APK, with the
version of the tag on HEAD (`scripts/mobile-version.sh`; otherwise
`pubspec.yaml`'s). It's signed with the key in `android/key.properties`, or
the debug key when there's none. Tagged releases are built and signed by
`.github/workflows/release.yml` (see
[Releases](../docs/ARCHITECTURE.md#releases)).

Before tagging `vX.Y.Z`, set `version:` in `pubspec.yaml` to the output of
`scripts/mobile-version.sh --pubspec vX.Y.Z` and add
`fastlane/metadata/android/en-US/changelogs/<version code>.txt` (and
`it-IT`). The release workflow checks the version, since F-Droid reads it
from the tagged `pubspec.yaml`.

`KUMOKEEP_UNSIGNED=1 flutter build apk --release` builds an unsigned APK
(`build/app/outputs/flutter-apk/app-release.apk`), the way F-Droid does.

The launcher, store and iOS icons are drawn from the desktop icon and
`packaging/icon/ios.svg`; `make mobile-icons` renders the PNGs again (needs
`rsvg-convert` and ImageMagick). Android 8+ uses the vector adaptive icon in
`android/app/src/main/res/drawable/ic_launcher_foreground.xml`.

## F-Droid

The store listing is in `fastlane/metadata/android` (title, descriptions,
icon, screenshots, changelogs) and F-Droid reads it from the repository.
To publish, after the first tagged release:

1. Fork https://gitlab.com/fdroid/fdroiddata and copy
   `packaging/fdroid/io.kumokeep.app.yml` to `metadata/io.kumokeep.app.yml`
   (check `versionName`, `versionCode` and `commit` match the tag).
2. Check it builds: `fdroid readmeta`, `fdroid lint io.kumokeep.app` and
   `fdroid build -v -l io.kumokeep.app` (fdroidserver, or its Docker image).
3. Open a merge request following fdroiddata's template.

After that, F-Droid finds new `v*` tags itself (`UpdateCheckMode`) and
builds them. Its APK is signed with F-Droid's key, not ours.

## Release key

The release key is made once. Keep the keystore and its password safe
(a password manager, plus an offline copy): every update must be signed
with the same key, so losing it means everyone has to uninstall the app and
install it again.

```bash
keytool -genkeypair -v -keystore ~/kumokeep-release.jks -storetype PKCS12 \
  -alias kumokeep -keyalg RSA -keysize 4096 -validity 10000
```

For local release builds, `android/key.properties` (ignored by git):

```properties
storeFile=/home/you/kumokeep-release.jks
storePassword=…
keyAlias=kumokeep
keyPassword=…
```

For CI, the repository secrets (Settings → Secrets and variables → Actions)
`ANDROID_KEYSTORE_BASE64` (the output of `base64 -w0 ~/kumokeep-release.jks`),
`ANDROID_KEYSTORE_PASSWORD`, `ANDROID_KEY_ALIAS` and `ANDROID_KEY_PASSWORD`
(with a PKCS12 keystore, the same as the store password). The release
workflow fails without them rather than publish a debug-signed APK.
