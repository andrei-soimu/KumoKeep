import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:math';

import 'package:http/http.dart' as http;

import 'client.dart';

/// One file uploaded with tus (docs/ARCHITECTURE.md, Resumable uploads):
/// create, then PATCH in pieces; after a dropped connection, HEAD says
/// where to resume. The server never overwrites a file the client hasn't
/// seen: an existing name fails with version_conflict unless
/// [baseVersion] is its current version.
class TusUpload {
  TusUpload(this.api,
      {required this.file,
      required this.size,
      required this.parentId,
      required this.name,
      this.baseVersion = 0,
      this.sha256,
      this.mtime});

  final ApiClient api;
  final File file;
  final int size;
  final String parentId;
  final String name;
  final int baseVersion;

  /// The content's SHA-256, hex: the server checks it.
  final String? sha256;

  /// The file's modification time; the file's own when null.
  final DateTime? mtime;

  /// Bytes the server has.
  int sent = 0;

  Uri? _url;
  http.Client? _client;
  bool _cancelled = false;

  static const _piece = 8 << 20; // bytes per PATCH
  static const _maxRetries = 5;
  static const _tus = {'Tus-Resumable': '1.0.0'};

  bool get cancelled => _cancelled;

  /// Uploads the file, resuming where an earlier [run] of this upload
  /// stopped; returns the new file's id. Throws [ApiException], or
  /// [FileSystemException] if the file can't be read.
  Future<String> run({void Function(int sent)? onProgress}) async {
    _client = http.Client();
    try {
      if (_url == null) {
        sent = 0;
        _url = await _create();
      }
      var offset = sent > 0 ? await _head() : 0;
      var retries = 0;
      String? nodeId;
      while (offset < size) {
        _checkCancelled();
        try {
          final r = await _patch(offset, onProgress);
          offset = r.$1;
          nodeId = r.$2 ?? nodeId;
          sent = offset;
          retries = 0;
        } on ApiException catch (e) {
          _checkCancelled();
          if ((e.isNetwork || e.code == 'internal') && retries < _maxRetries) {
            retries++;
            await Future<void>.delayed(Duration(milliseconds: 500 * pow(2, retries).toInt()));
            offset = await _head();
            continue;
          }
          if (e.code == 'upload_offset_mismatch') {
            offset = await _head();
            continue;
          }
          rethrow;
        }
      }
      return nodeId ?? _createdId ?? '';
    } on ApiException {
      _url = null; // the server discards a failed upload
      rethrow;
    } finally {
      _client?.close();
      _client = null;
    }
  }

  // An empty file is complete once created.
  String? _createdId;

  void _checkCancelled() {
    if (_cancelled) throw ApiException('cancelled', 'upload cancelled');
  }

  /// Stops the upload and tells the server to discard it.
  void cancel() {
    _cancelled = true;
    _client?.close();
    final url = _url;
    _url = null;
    if (url != null) {
      api.authHeaders().then((h) => http.delete(url, headers: {...h, ..._tus})).ignore();
    }
  }

  static String _b64(String s) => base64.encode(utf8.encode(s));

  Future<http.Response> _authed(Future<http.StreamedResponse> Function(Map<String, String> h) send) async {
    Future<http.Response> once() async {
      try {
        return await http.Response.fromStream(await send({...await api.authHeaders(), ..._tus}));
      } on http.ClientException catch (e) {
        _checkCancelled();
        throw ApiException('network', e.message);
      } on SocketException catch (e) {
        _checkCancelled();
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

  Future<Uri> _create() async {
    final modified = mtime ?? (await file.stat()).modified;
    final meta = {
      'parent_id': parentId,
      'name': name,
      'base_version': '$baseVersion',
      'mtime_ms': '${modified.millisecondsSinceEpoch}',
      'sha256': ?sha256,
    };
    final resp = await _authed((h) {
      final req = http.Request('POST', api.url('/uploads'))
        ..headers.addAll({
          ...h,
          'Upload-Length': '$size',
          'Upload-Metadata': meta.entries.map((e) => '${e.key} ${_b64(e.value)}').join(','),
        });
      return _client!.send(req);
    });
    if (resp.statusCode != 201) throw ApiClient.errorOf(resp);
    _createdId = resp.headers['kumokeep-node-id'];
    final loc = resp.headers['location'];
    if (loc == null) throw ApiException('server', 'no upload location');
    return api.baseUrl.resolve(loc);
  }

  Future<int> _head() async {
    final resp = await _authed((h) => _client!.send(http.Request('HEAD', _url!)..headers.addAll(h)));
    if (resp.statusCode != 200) {
      _url = null;
      throw ApiException('upload_expired', 'the upload is gone; start again', status: resp.statusCode);
    }
    return int.parse(resp.headers['upload-offset'] ?? '0');
  }

  /// Sends one piece from [offset]; returns the server's new offset, and
  /// the file's id once it's complete.
  Future<(int, String?)> _patch(int offset, void Function(int sent)? onProgress) async {
    final length = min(_piece, size - offset);
    final resp = await _authed((h) async {
      final req = http.StreamedRequest('PATCH', _url!)
        ..headers.addAll({...h, 'Content-Type': 'application/offset+octet-stream', 'Upload-Offset': '$offset'})
        ..contentLength = length;
      final pending = _client!.send(req);
      final raf = await file.open();
      try {
        await raf.setPosition(offset);
        var done = 0;
        while (done < length) {
          final chunk = await raf.read(min(256 << 10, length - done));
          if (chunk.isEmpty) throw const FileSystemException('the file got shorter while uploading');
          req.sink.add(chunk);
          done += chunk.length;
          sent = offset + done;
          onProgress?.call(sent);
        }
      } finally {
        await raf.close();
        req.sink.close();
      }
      return pending;
    });
    if (resp.statusCode != 204) {
      sent = offset;
      throw ApiClient.errorOf(resp);
    }
    return (int.parse(resp.headers['upload-offset'] ?? '$offset'), resp.headers['kumokeep-node-id']);
  }
}
