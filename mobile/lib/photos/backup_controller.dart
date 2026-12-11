import 'dart:async';
import 'dart:io';

import 'package:flutter/foundation.dart';
import 'package:photo_manager/photo_manager.dart';
import 'package:workmanager/workmanager.dart';

import '../api/client.dart';
import '../auth/session.dart' show describeDevice;
import '../auth/token_store.dart';
import '../util/app_lock.dart';
import 'backup.dart';

const _taskName = 'photo-backup';
const _lockName = 'backup';

/// Whether this platform backs up in the background. iOS backs up only
/// while the app is open.
bool get backgroundBackup => Platform.isAndroid;

/// Runs from WorkManager in an isolate of its own, perhaps with the app
/// closed.
@pragma('vm:entry-point')
void backupCallbackDispatcher() {
  BackupRun? current;
  Workmanager().executeTask((task, input) async {
    try {
      await _backgroundRun((r) => current = r);
    } catch (e) {
      debugPrint('background backup: $e');
    }
    return true; // a failed run is retried at the next period
  }, onTaskStopped: (task, reason) async => current?.stop());
}

Future<void> _backgroundRun(void Function(BackupRun) started) async {
  final store = const TokenStore();
  final server = await store.server();
  final tokens = await store.tokens();
  final settings = await BackupSettings.load();
  if (server.isEmpty || tokens == null || !settings.enabled) {
    await Workmanager().cancelByUniqueName(_taskName);
    return;
  }
  final lock = await AppLock.tryTake(_lockName);
  if (lock == null) return; // the app is backing up
  final device = await describeDevice();
  final api = ApiClient(Uri.parse(server), userAgent: device.userAgent)..tokens = tokens;
  store.attach(api, onSignedOut: () {});
  try {
    final run = BackupRun(api, settings, deadline: DateTime.now().add(const Duration(minutes: 8)), inBackground: true);
    lock.status = () => run.progress.toMap();
    started(run);
    final r = await run.run();
    if (r.stop == BackupStop.signedOut) await Workmanager().cancelByUniqueName(_taskName);
  } finally {
    api.close();
    await lock.release();
  }
}

/// Initialises background work; call once at start-up.
Future<void> initBackgroundBackup() async {
  if (backgroundBackup) await Workmanager().initialize(backupCallbackDispatcher);
}

/// The backup as the UI sees it: settings, the run in this isolate or the
/// one in the background, and the last result.
class BackupController extends ChangeNotifier {
  BackupController(this.api);

  final ApiClient api;

  BackupSettings settings = BackupSettings();
  BackupResult? last;
  bool loaded = false;

  /// The run going on, here or in the background; null when idle.
  BackupProgress? progress;

  BackupRun? _run;
  Timer? _watch;
  bool _disposed = false;

  bool get running => progress != null;

  Future<void> load() async {
    settings = await BackupSettings.load();
    last = (await BackupState.load()).last;
    loaded = true;
    _notify();
    // Puts the background task back if it was lost (it's kept as it is
    // otherwise): until now it was only set up when the backup was turned
    // on or its Wi-Fi setting changed.
    await _schedule();
    await _watchBackground();
    unawaited(runNow());
  }

  /// Turns the backup on, asking for access to the photos first. With
  /// [existing], the photos already on the device are backed up too.
  /// Returns false if the user didn't allow access.
  Future<bool> enable({required bool existing}) async {
    final perm = await PhotoManager.requestPermissionExtend(requestOption: backupPermission);
    if (!perm.hasAccess) return false;
    settings
      ..enabled = true
      ..since = existing ? null : DateTime.now();
    await settings.save();
    await _schedule();
    _notify();
    unawaited(runNow());
    return true;
  }

  Future<void> disable() async {
    settings.enabled = false;
    await settings.save();
    _run?.stop();
    if (backgroundBackup) await Workmanager().cancelByUniqueName(_taskName);
    _notify();
  }

  Future<void> setWifiOnly(bool v) async {
    settings.wifiOnly = v;
    await settings.save();
    await _schedule();
    _notify();
    if (!v) unawaited(runNow());
  }

  Future<void> setVideos(bool v) async {
    settings.videos = v;
    await settings.save();
    _notify();
    if (v) unawaited(runNow());
  }

  /// Leaves the device folder [id] out of the backup, or puts it back.
  Future<void> setFolder(String id, {required bool backUp}) async {
    backUp ? settings.excluded.remove(id) : settings.excluded.add(id);
    await settings.save();
    _notify();
    if (backUp) unawaited(runNow());
  }

  Future<void> _schedule() async {
    if (!backgroundBackup || !settings.enabled) return;
    await Workmanager().registerPeriodicTask(
      _taskName,
      _taskName,
      frequency: const Duration(minutes: 30),
      constraints: Constraints(
        networkType: settings.wifiOnly ? NetworkType.unmetered : NetworkType.connected,
        requiresBatteryNotLow: true,
      ),
      existingWorkPolicy: ExistingPeriodicWorkPolicy.update,
    );
  }

  /// Backs up now, here, unless a run is going on already.
  Future<void> runNow() async {
    if (!settings.enabled || _run != null) return;
    final lock = await AppLock.tryTake(_lockName);
    if (lock == null) {
      await _watchBackground();
      return;
    }
    final run = _run = BackupRun(api, settings, onProgress: (p) {
      progress = p;
      _notify();
    });
    lock.status = () => run.progress.toMap();
    progress = BackupProgress(0, 0);
    _notify();
    try {
      last = await run.run();
    } finally {
      await lock.release();
      _run = null;
      progress = null;
      _notify();
    }
  }

  /// Follows a run in the background isolate, if there is one in this
  /// process (one in another process can't be seen until it's done).
  Future<void> _watchBackground() async {
    if (_run != null || _watch != null) return;
    Future<bool> check() async {
      final h = await AppLock.ping(_lockName);
      if (h == null) {
        if (progress != null) {
          progress = null;
          last = (await BackupState.load()).last;
          _notify();
        }
        return false;
      }
      progress = BackupProgress.fromMap(h.status) ?? BackupProgress(0, 0);
      _notify();
      return true;
    }

    if (!await check()) return;
    _watch = Timer.periodic(const Duration(seconds: 2), (t) async {
      if (_disposed || !await check()) {
        t.cancel();
        _watch = null;
      }
    });
  }

  /// Forgets the backup when signing out: another account may sign in.
  Future<void> reset() async {
    _run?.stop();
    if (backgroundBackup) await Workmanager().cancelByUniqueName(_taskName);
    await BackupSettings.delete();
    await BackupState.delete();
  }

  void _notify() {
    if (!_disposed) notifyListeners();
  }

  @override
  void dispose() {
    _disposed = true;
    _watch?.cancel();
    _run?.stop();
    super.dispose();
  }
}
