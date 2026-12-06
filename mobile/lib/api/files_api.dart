import 'dart:async';
import 'dart:io';

import 'package:http/http.dart' as http;

import 'client.dart';
import 'models.dart';

/// Files, folders and the account, over [ApiClient].
class FilesApi {
  FilesApi(this.api);

  final ApiClient api;

  Future<Node> root() async => Node.fromJson(await api.getJson('/files', {'path': '/'}));

  Future<List<Node>> children(String folderId) async {
    final j = await api.getJson('/files/$folderId/children');
    return [for (final c in j['children'] as List) Node.fromJson(c as Map<String, dynamic>)];
  }

  Future<Node> createFolder(String parentId, String name) async =>
      Node.fromJson(await api.sendJson('POST', '/files/$parentId/children', {'name': name, 'kind': 'dir'}));

  /// Renames [node]; fails with version_conflict if it changed meanwhile.
  Future<Node> rename(Node node, String name) async => Node.fromJson(
      await api.sendJson('PATCH', '/files/${node.id}', {'name': name}, headers: {'If-Match': '"${node.version}"'}));

  /// Moves [node] to the trash.
  Future<void> trash(Node node) async {
    await api.sendJson('DELETE', '/files/${node.id}', null, headers: {'If-Match': '"${node.version}"'});
  }

  Future<Me> me() async => Me.fromJson(await api.getJson('/me'));

  Future<Usage> usage() async => Usage.fromJson(await api.getJson('/usage'));

  /// Signs this device out on the server (it disappears from the Devices page).
  Future<void> signOutDevice() async {
    await api.sendJson('DELETE', '/devices/current', null);
  }

  /// Downloads [node] into [dest], reporting bytes received. Completing
  /// [cancel] stops it and deletes the partial file.
  Future<File> download(Node node, File dest,
      {void Function(int received, int total)? onProgress, Future<void>? cancel}) async {
    final client = http.Client();
    var cancelled = false;
    cancel?.then((_) {
      cancelled = true;
      client.close();
    });
    final part = File('${dest.path}.part');
    try {
      Future<http.StreamedResponse> get() async {
        final req = http.Request('GET', api.url('/files/${node.id}/content'))..headers.addAll(await api.authHeaders());
        return client.send(req);
      }

      var resp = await get();
      if (resp.statusCode == 401) {
        await resp.stream.drain<void>();
        await api.refreshAfter401();
        resp = await get();
      }
      if (resp.statusCode != 200) {
        throw ApiClient.errorOf(await http.Response.fromStream(resp));
      }
      final total = resp.contentLength ?? node.size;
      await part.parent.create(recursive: true);
      final sink = part.openWrite();
      var received = 0;
      try {
        await for (final chunk in resp.stream) {
          sink.add(chunk);
          received += chunk.length;
          onProgress?.call(received, total);
        }
      } finally {
        await sink.close();
      }
      return await part.rename(dest.path);
    } on http.ClientException catch (e) {
      if (part.existsSync()) part.deleteSync();
      if (cancelled) throw const DownloadCancelled();
      throw ApiException('network', e.message);
    } on SocketException catch (e) {
      if (part.existsSync()) part.deleteSync();
      if (cancelled) throw const DownloadCancelled();
      throw ApiException('network', e.message);
    } catch (_) {
      if (part.existsSync()) part.deleteSync();
      if (cancelled) throw const DownloadCancelled();
      rethrow;
    } finally {
      client.close();
    }
  }
}

class DownloadCancelled implements Exception {
  const DownloadCancelled();
}
