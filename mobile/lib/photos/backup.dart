import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:connectivity_plus/connectivity_plus.dart';
import 'package:crypto/crypto.dart';
import 'package:flutter/foundation.dart';
import 'package:flutter/services.dart' show PlatformException;
import 'package:path_provider/path_provider.dart';
import 'package:photo_manager/photo_manager.dart';

import '../api/client.dart';
import '../api/photos_api.dart';
import '../api/tus.dart';

/// What the user chose on the backup page. Written by the UI, read by the
/// background task too.
class BackupSettings {
  bool enabled = false;
  bool wifiOnly = true;
  bool videos = true;

  /// Only photos taken from then on; null backs up the whole library.
  DateTime? since;

  /// The device's folders (albums on iOS) left out, by [AssetPathEntity.id].
  /// Stored as those left out, not those kept, so a folder that shows up
  /// later (a new camera app's) is backed up until it's turned off.
  Set<String> excluded = {};

  static Future<File> _file() async => File('${(await getApplicationSupportDirectory()).path}/backup_settings.json');

  static Future<BackupSettings> load() async {
    final s = BackupSettings();
    try {
      final j = jsonDecode(await (await _file()).readAsString()) as Map<String, dynamic>;
      s
        ..enabled = j['enabled'] as bool? ?? false
        ..wifiOnly = j['wifi_only'] as bool? ?? true
        ..videos = j['videos'] as bool? ?? true
        ..since = j['since_ms'] == null ? null : DateTime.fromMillisecondsSinceEpoch((j['since_ms'] as num).toInt())
        ..excluded = {...?(j['excluded_folders'] as List?)?.cast<String>()};
    } on Object {
      // None saved yet.
    }
    return s;
  }

  Future<void> save() async => _writeAtomic(await _file(), {
        'enabled': enabled,
        'wifi_only': wifiOnly,
        'videos': videos,
        'since_ms': since?.millisecondsSinceEpoch,
        'excluded_folders': excluded.toList(),
      });

  static Future<void> delete() async {
    final f = await _file();
    if (f.existsSync()) await f.delete();
  }
}

/// Why a run stopped short.
enum BackupStop { none, noPermission, waitingForWifi, offline, quota, signedOut, error }

/// How the last run went.
class BackupResult {
  BackupResult({
    required this.at,
    this.uploaded = 0,
    this.skipped = 0,
    this.failed = 0,
    this.remaining = 0,
    this.stop = BackupStop.none,
    this.error,
  });

  final DateTime at;

  /// Photos uploaded, and those the server already had.
  int uploaded, skipped, failed;

  /// Photos still to back up when the run stopped (time's up, or [stop]).
  int remaining;
  BackupStop stop;
  String? error;

  Map<String, dynamic> toJson() => {
        'at_ms': at.millisecondsSinceEpoch,
        'uploaded': uploaded,
        'skipped': skipped,
        'failed': failed,
        'remaining': remaining,
        'stop': stop.name,
        'error': ?error,
      };

  factory BackupResult.fromJson(Map<String, dynamic> j) => BackupResult(
        at: DateTime.fromMillisecondsSinceEpoch((j['at_ms'] as num).toInt()),
        uploaded: (j['uploaded'] as num?)?.toInt() ?? 0,
        skipped: (j['skipped'] as num?)?.toInt() ?? 0,
        failed: (j['failed'] as num?)?.toInt() ?? 0,
        remaining: (j['remaining'] as num?)?.toInt() ?? 0,
        stop: BackupStop.values.asNameMap()[j['stop']] ?? BackupStop.none,
        error: j['error'] as String?,
      );
}

/// Where a run is: sent between isolates, so plain values.
class BackupProgress {
  BackupProgress(this.done, this.total, [this.current]);

  final int done, total;
  final String? current;

  Map<String, Object?> toMap() => {'done': done, 'total': total, 'current': current};

  static BackupProgress? fromMap(Object? m) => m is Map
      ? BackupProgress((m['done'] as int?) ?? 0, (m['total'] as int?) ?? 0, m['current'] as String?)
      : null;
}

/// The photos backed up already (asset id → its modification time, so an
/// edited photo is looked at again), and the last run's result. Only a run
/// holding the backup lock writes it.
class BackupState {
  Map<String, int> done = {};
  BackupResult? last;

  static Future<File> _file() async => File('${(await getApplicationSupportDirectory()).path}/backup_state.json');

  static Future<BackupState> load() async {
    final s = BackupState();
    try {
      final j = jsonDecode(await (await _file()).readAsString()) as Map<String, dynamic>;
      s.done = {for (final e in (j['done'] as Map<String, dynamic>).entries) e.key: (e.value as num).toInt()};
      if (j['last'] != null) s.last = BackupResult.fromJson(j['last'] as Map<String, dynamic>);
    } on Object {
      // Nothing backed up yet.
    }
    return s;
  }

  Future<void> save() async => _writeAtomic(await _file(), {'done': done, 'last': last?.toJson()});

  static Future<void> delete() async {
    final f = await _file();
    if (f.existsSync()) await f.delete();
  }
}

Future<void> _writeAtomic(File f, Object json) async {
  final tmp = File('${f.path}.tmp');
  await tmp.writeAsString(jsonEncode(json), flush: true);
  await tmp.rename(f.path);
}

/// The permission the backup needs: photos and videos, with their
/// location (Android strips it from photos otherwise).
const backupPermission = PermissionRequestOption(
  androidPermission: AndroidPermission(type: RequestType.common, mediaLocation: true),
);

/// One backup run over the device's photo library:
///
///  1. lists the photos (and videos) not backed up yet;
///  2. hashes a batch of them and asks the server which it already has,
///     anywhere, the trash included: those are done (so a photo synced
///     from a computer, or deleted on purpose, isn't uploaded again);
///  3. uploads the rest into `/Photos/<year>/<month>` of when each was taken,
///     with its hash, which the server checks. A different file with the
///     same name gets a numbered name, "IMG_1234 (2).jpg".
///
/// It stops at [deadline] (Android gives background work about ten
/// minutes) or when [stop] is called, and carries on next time.
class BackupRun {
  BackupRun(this.api, this.settings, {this.deadline, this.onProgress, this.inBackground = false});

  final ApiClient api;
  final BackupSettings settings;
  final DateTime? deadline;
  final void Function(BackupProgress)? onProgress;

  /// Run by WorkManager, with no screen of the app open.
  final bool inBackground;

  late final PhotosApi _photos = PhotosApi(api);
  final Map<String, String> _folders = {}; // "2026-11" → folder id
  bool _stopped = false;
  TusUpload? _upload;
  BackupProgress progress = BackupProgress(0, 0);

  static const _batch = 20;

  void stop() {
    _stopped = true;
    _upload?.cancel();
  }

  bool get _timeUp => _stopped || (deadline != null && DateTime.now().isAfter(deadline!));

  void _report(int done, int total, [String? current]) {
    progress = BackupProgress(done, total, current);
    onProgress?.call(progress);
  }

  Future<BackupResult> run() async {
    final state = await BackupState.load();
    final r = BackupResult(at: DateTime.now());
    try {
      await _run(state, r);
    } on ApiException catch (e) {
      r
        ..stop = switch (e.code) {
          'network' || 'tls' => BackupStop.offline,
          'quota_exceeded' => BackupStop.quota,
          'unauthenticated' || 'invalid_grant' => BackupStop.signedOut,
          _ => BackupStop.error,
        }
        ..error = e.code;
    } catch (e) {
      r
        ..stop = BackupStop.error
        ..error = '$e';
    }
    state.last = r;
    await state.save();
    return r;
  }

  Future<void> _run(BackupState state, BackupResult r) async {
    // photo_manager asks Android about access through the app's screen, and
    // throws without one: in the background, listing the photos is what
    // fails if access was taken away.
    if (!inBackground) {
      final perm = await PhotoManager.getPermissionState(requestOption: backupPermission);
      if (!perm.hasAccess) {
        r.stop = BackupStop.noPermission;
        return;
      }
    }
    if (settings.wifiOnly) {
      final c = await Connectivity().checkConnectivity();
      if (!c.contains(ConnectivityResult.wifi) && !c.contains(ConnectivityResult.ethernet)) {
        r.stop = BackupStop.waitingForWifi;
        return;
      }
    }

    final List<AssetEntity> todo;
    try {
      todo = await _pending(state);
    } on PlatformException catch (e) {
      if (!inBackground || !'$e'.contains('Permission') && !'$e'.contains('SecurityException')) rethrow;
      r.stop = BackupStop.noPermission;
      return;
    }
    r.remaining = todo.length;
    _report(0, todo.length);
    var done = 0;
    for (var i = 0; i < todo.length && !_timeUp; i += _batch) {
      final batch = todo.sublist(i, i + _batch > todo.length ? todo.length : i + _batch);
      final hashed = <(AssetEntity, File, String)>[];
      for (final a in batch) {
        if (_timeUp) break;
        final f = await a.originFile;
        if (f == null) {
          r.failed++;
          continue;
        }
        hashed.add((a, f, (await sha256.bind(f.openRead()).first).toString()));
      }
      final known = hashed.isEmpty ? <String>{} : await _photos.known([for (final h in hashed) h.$3]);
      for (final (a, f, sha) in hashed) {
        if (_timeUp) {
          await _dropCopy(f);
          continue;
        }
        _report(done, todo.length, a.title);
        try {
          if (known.contains(sha)) {
            r.skipped++;
          } else {
            await _uploadOne(a, f, sha);
            r.uploaded++;
          }
          state.done[a.id] = a.modifiedDateTime.millisecondsSinceEpoch;
        } on FileSystemException {
          r.failed++;
        } on ApiException catch (e) {
          if (_stopped) return;
          // Problems with this photo; anything else stops the run.
          if (!const {'upload_too_large', 'checksum_mismatch', 'invalid_name', 'file_unreadable'}.contains(e.code)) {
            rethrow;
          }
          r.failed++;
        } finally {
          await _dropCopy(f);
        }
        done++;
        r.remaining = todo.length - done;
        _report(done, todo.length);
      }
      await state.save();
    }
  }

  /// The photos not backed up yet, newest first.
  Future<List<AssetEntity>> _pending(BackupState state) async {
    final paths = await PhotoManager.getAssetPathList(
      onlyAll: true,
      type: settings.videos ? RequestType.common : RequestType.image,
      filterOption: FilterOptionGroup(orders: [const OrderOption(type: OrderOptionType.createDate, asc: false)]),
    );
    if (paths.isEmpty) return [];
    final skip = await _inExcludedFolders();
    final all = paths.first;
    final count = await all.assetCountAsync;
    final out = <AssetEntity>[];
    final seen = <String>{};
    for (var page = 0; page * 500 < count; page++) {
      for (final a in await all.getAssetListPaged(page: page, size: 500)) {
        seen.add(a.id);
        if (skip.contains(a.id)) continue;
        if (settings.since != null && a.createDateTime.isBefore(settings.since!)) continue;
        if (state.done[a.id] == a.modifiedDateTime.millisecondsSinceEpoch) continue;
        out.add(a);
      }
    }
    // Forget photos deleted from the device.
    state.done.removeWhere((id, _) => !seen.contains(id));
    return out;
  }

  /// The photos in the folders left out. On iOS a photo can be in several
  /// albums: one in any album left out is left out.
  Future<Set<String>> _inExcludedFolders() async {
    if (settings.excluded.isEmpty) return {};
    final paths = await PhotoManager.getAssetPathList(
      hasAll: false,
      type: settings.videos ? RequestType.common : RequestType.image,
    );
    final out = <String>{};
    for (final p in paths.where((p) => settings.excluded.contains(p.id))) {
      final count = await p.assetCountAsync;
      for (var page = 0; page * 500 < count; page++) {
        out.addAll((await p.getAssetListPaged(page: page, size: 500)).map((a) => a.id));
      }
    }
    return out;
  }

  Future<void> _uploadOne(AssetEntity a, File f, String sha) async {
    final taken = a.createDateTime;
    final month = '${taken.year}-${taken.month}';
    final folder = _folders[month] ??= (await _photos.uploadFolder(taken)).id;
    final name = await _name(a, f);
    final size = await f.length();
    for (var n = 1;; n++) {
      final up = _upload = TusUpload(api,
          file: f, size: size, parentId: folder, name: numbered(name, n), sha256: sha, mtime: taken);
      try {
        await up.run();
        return;
      } on ApiException catch (e) {
        // Another file has the name: try the next number.
        if (e.code == 'version_conflict' && n < 50) continue;
        rethrow;
      } finally {
        _upload = null;
      }
    }
  }

  static Future<String> _name(AssetEntity a, File f) async {
    var name = a.title ?? '';
    if (name.isEmpty) name = await a.titleAsync;
    if (name.isEmpty) name = f.uri.pathSegments.last;
    return name;
  }

  /// [name], or with " (n)" before its extension.
  @visibleForTesting
  static String numbered(String name, int n) {
    if (n <= 1) return name;
    final dot = name.lastIndexOf('.');
    return dot > 0 ? '${name.substring(0, dot)} ($n)${name.substring(dot)}' : '$name ($n)';
  }

  /// Deletes the copy of a photo the system made for the app (iOS, and
  /// Android for some files), not the photo itself.
  static Future<void> _dropCopy(File f) async {
    final dirs = [await getTemporaryDirectory(), if (Platform.isAndroid) await getApplicationCacheDirectory()];
    if (dirs.any((d) => f.path.startsWith('${d.path}/'))) {
      try {
        await f.delete();
      } on FileSystemException {
        // Already gone.
      }
    }
  }
}
