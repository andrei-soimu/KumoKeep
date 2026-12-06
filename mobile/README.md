# KumoKeep mobile app (Flutter)

KumoKeep for Android and iOS: sign in; browse, open, upload, rename, move
and trash your files, and restore them from the trash; write and read
notes (Markdown, offline too); see your photo timeline and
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

A release APK: `flutter build apk --release` (signed with the debug key
until a release key is set up in `android/app/build.gradle.kts`).
