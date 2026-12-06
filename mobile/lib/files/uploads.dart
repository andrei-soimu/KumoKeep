import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:math';

import 'package:flutter/foundation.dart';
import 'package:http/http.dart' as http;

import '../api/client.dart';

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

  Uri? _url;
  http.Client? _client;

  double get progress => size == 0 ? 1 : sent / size;
  bool get active => status == UploadStatus.queued || status == UploadStatus.uploading;
}

/// Uploads with tus (docs/ARCHITECTURE.md, Resumable uploads): create,
/// then PATCH in pieces; after a dropped connection, HEAD says where to
/// resume. The server never overwrites a file the app hasn't seen: an
/// existing name is a conflict until the user chooses Replace.
class Uploads extends ChangeNotifier {
  Uploads(this.api);

  final ApiClient api;
  final List<UploadTask> tasks = [];

  /// Called when an upload into a folder finishes, to refresh it.
  final StreamController<String> _finished = StreamController.broadcast();
  Stream<String> get finished => _finished.stream;

  static const _parallel = 2;
  static const _piece = 8 << 20; // bytes per PATCH
  static const _maxRetries = 5;
  static const _tus = {'Tus-Resumable': '1.0.0'};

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
    t._client?.close();
    final url = t._url;
    t._url = null;
    if (url != null) {
      api.authHeaders().then((h) => http.delete(url, headers: {...h, ..._tus})).ignore();
    }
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
    t._client = http.Client();
    try {
      if (t._url == null) {
        t.sent = 0;
        t._url = await _create(t);
      }
      var offset = t.sent > 0 ? await _head(t) : 0;
      var retries = 0;
      while (offset < t.size) {
        if (t.status == UploadStatus.cancelled) return;
        try {
          offset = await _patch(t, offset);
          t.sent = offset;
          retries = 0;
        } on ApiException catch (e) {
          if (t.status == UploadStatus.cancelled) return;
          if ((e.isNetwork || e.code == 'internal') && retries < _maxRetries) {
            retries++;
            await Future<void>.delayed(Duration(milliseconds: 500 * pow(2, retries).toInt()));
            offset = await _head(t);
            continue;
          }
          if (e.code == 'upload_offset_mismatch') {
            offset = await _head(t);
            continue;
          }
          rethrow;
        }
      }
      t.status = UploadStatus.done;
      _cleanUp(t);
      _finished.add(t.parentId);
    } on ApiException catch (e) {
      if (t.status == UploadStatus.cancelled) return;
      t._url = null; // the server discards a failed upload
      final current = (e.params['current_version'] as num?)?.toInt() ?? 0;
      if (e.code == 'version_conflict' && current > 0) {
        t.existingVersion = current;
        t.status = UploadStatus.conflict;
      } else {
        t.error = e;
        t.status = UploadStatus.error;
      }
    } on FileSystemException catch (e) {
      t.error = ApiException('file_unreadable', e.message);
      t.status = UploadStatus.error;
    } finally {
      t._client?.close();
      t._client = null;
    }
  }

  static String _b64(String s) => base64.encode(utf8.encode(s));

  Future<http.Response> _authed(UploadTask t, Future<http.StreamedResponse> Function(Map<String, String> h) send) async {
    Future<http.Response> once() async {
      try {
        return await http.Response.fromStream(await send({...await api.authHeaders(), ..._tus}));
      } on http.ClientException catch (e) {
        throw ApiException('network', e.message);
      } on SocketException catch (e) {
        throw ApiException('network', e.message);
      }
    }

    var resp = await once();
    if (resp.statusCode == 401) {
      await api.refreshAfter401();
      resp = await once();
    }
    return resp;
  }

  Future<Uri> _create(UploadTask t) async {
    final stat = await t.file.stat();
    final meta = {
      'parent_id': t.parentId,
      'name': t.name,
      'base_version': '${t.baseVersion}',
      'mtime_ms': '${stat.modified.millisecondsSinceEpoch}',
    };
    final resp = await _authed(t, (h) {
      final req = http.Request('POST', api.url('/uploads'))
        ..headers.addAll({
          ...h,
          'Upload-Length': '${t.size}',
          'Upload-Metadata': meta.entries.map((e) => '${e.key} ${_b64(e.value)}').join(','),
        });
      return t._client!.send(req);
    });
    if (resp.statusCode != 201) throw ApiClient.errorOf(resp);
    final loc = resp.headers['location'];
    if (loc == null) throw ApiException('server', 'no upload location');
    return api.baseUrl.resolve(loc);
  }

  Future<int> _head(UploadTask t) async {
    final resp = await _authed(t, (h) => t._client!.send(http.Request('HEAD', t._url!)..headers.addAll(h)));
    if (resp.statusCode != 200) {
      t._url = null;
      throw ApiException('upload_expired', 'the upload is gone; start again', status: resp.statusCode);
    }
    return int.parse(resp.headers['upload-offset'] ?? '0');
  }

  /// Sends one piece from [offset]; returns the server's new offset.
  Future<int> _patch(UploadTask t, int offset) async {
    final length = min(_piece, t.size - offset);
    final resp = await _authed(t, (h) async {
      final req = http.StreamedRequest('PATCH', t._url!)
        ..headers.addAll({...h, 'Content-Type': 'application/offset+octet-stream', 'Upload-Offset': '$offset'})
        ..contentLength = length;
      final sent = t._client!.send(req);
      final raf = await t.file.open();
      try {
        await raf.setPosition(offset);
        var done = 0;
        while (done < length) {
          final chunk = await raf.read(min(256 << 10, length - done));
          if (chunk.isEmpty) throw const FileSystemException('the file got shorter while uploading');
          req.sink.add(chunk);
          done += chunk.length;
          t.sent = offset + done;
          notifyListeners();
        }
      } finally {
        await raf.close();
        req.sink.close();
      }
      return sent;
    });
    if (resp.statusCode != 204) {
      t.sent = offset;
      throw ApiClient.errorOf(resp);
    }
    return int.parse(resp.headers['upload-offset'] ?? '$offset');
  }

  @override
  void dispose() {
    for (final t in tasks) {
      t._client?.close();
    }
    _finished.close();
    super.dispose();
  }
}
