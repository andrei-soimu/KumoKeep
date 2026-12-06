import 'dart:async';
import 'dart:io';

import 'package:flutter/foundation.dart';

import '../api/client.dart';
import '../api/tus.dart';

enum UploadStatus { queued, uploading, done, conflict, error, cancelled }

/// One file being uploaded into a folder.
class UploadTask {
  UploadTask(this.file, this.name, this.size, this.parentId);

  final File file;
  final String name;
  final int size;
  final String parentId;

  UploadStatus status = UploadStatus.queued;
  int sent = 0;

  /// Version of the existing file this replaces; 0 for a new file.
  int baseVersion = 0;

  /// On conflict: the version of the file that's already there.
  int existingVersion = 0;

  ApiException? error;

  /// The file is the picker's copy in the app's cache: delete it once
  /// it's uploaded or abandoned.
  bool deleteWhenDone = false;

  TusUpload? _tus;

  double get progress => size == 0 ? 1 : sent / size;
  bool get active => status == UploadStatus.queued || status == UploadStatus.uploading;
}

/// The uploads the user started, two at a time, with [TusUpload]. The
/// server never overwrites a file the app hasn't seen: an existing name is
/// a conflict until the user chooses Replace.
class Uploads extends ChangeNotifier {
  Uploads(this.api);

  final ApiClient api;
  final List<UploadTask> tasks = [];

  /// Called when an upload into a folder finishes, to refresh it.
  final StreamController<String> _finished = StreamController.broadcast();
  Stream<String> get finished => _finished.stream;

  static const _parallel = 2;

  bool get hasActive => tasks.any((t) => t.active);
  bool get needsAttention => tasks.any((t) => t.status == UploadStatus.conflict || t.status == UploadStatus.error);

  void add(Iterable<UploadTask> items) {
    tasks.addAll(items);
    notifyListeners();
    _pump();
  }

  void replace(UploadTask t) {
    t.baseVersion = t.existingVersion;
    _requeue(t);
  }

  void retry(UploadTask t) => _requeue(t);

  void _requeue(UploadTask t) {
    t
      ..status = UploadStatus.queued
      ..error = null;
    notifyListeners();
    _pump();
  }

  void cancel(UploadTask t) {
    t.status = UploadStatus.cancelled;
    _cleanUp(t);
    t._tus?.cancel();
    t._tus = null;
    notifyListeners();
    _pump();
  }

  void dismiss(UploadTask t) {
    tasks.remove(t);
    _cleanUp(t);
    notifyListeners();
  }

  void clearFinished() {
    tasks.removeWhere((t) => t.status == UploadStatus.done || t.status == UploadStatus.cancelled);
    notifyListeners();
  }

  void _cleanUp(UploadTask t) {
    if (t.deleteWhenDone && !t.active) {
      // The picker puts each copy in a folder of its own.
      t.file.delete().then((_) => t.file.parent.delete()).ignore();
    }
  }

  void _pump() {
    var running = tasks.where((t) => t.status == UploadStatus.uploading).length;
    for (final t in tasks) {
      if (running >= _parallel) break;
      if (t.status != UploadStatus.queued) continue;
      running++;
      t.status = UploadStatus.uploading;
      _run(t).whenComplete(() {
        notifyListeners();
        _pump();
      });
    }
    notifyListeners();
  }

  Future<void> _run(UploadTask t) async {
    final tus = t._tus ??= TusUpload(api,
        file: t.file, size: t.size, parentId: t.parentId, name: t.name, baseVersion: t.baseVersion);
    try {
      await tus.run(onProgress: (sent) {
        t.sent = sent;
        notifyListeners();
      });
      t.status = UploadStatus.done;
      _cleanUp(t);
      _finished.add(t.parentId);
    } on ApiException catch (e) {
      if (t.status == UploadStatus.cancelled) return;
      t._tus = null; // the server discards a failed upload
      final current = (e.params['current_version'] as num?)?.toInt() ?? 0;
      if (e.code == 'version_conflict' && current > 0) {
        t.existingVersion = current;
        t.status = UploadStatus.conflict;
      } else {
        t.error = e;
        t.status = UploadStatus.error;
      }
    } on FileSystemException catch (e) {
      t._tus = null;
      t.error = ApiException('file_unreadable', e.message);
      t.status = UploadStatus.error;
    }
  }

  @override
  void dispose() {
    for (final t in tasks) {
      t._tus?.cancel();
    }
    _finished.close();
    super.dispose();
  }
}
