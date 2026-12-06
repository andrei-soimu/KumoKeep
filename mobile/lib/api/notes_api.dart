import 'dart:typed_data';

import 'client.dart';

/// A note as the server indexes it (noteDTO).
class NoteMeta {
  NoteMeta({
    required this.id,
    required this.path,
    required this.notebook,
    required this.title,
    required this.tags,
    required this.snippet,
    required this.mtime,
    required this.version,
  });

  final String id;

  /// The file's path under Notes, e.g. "Work/Plan.md".
  final String path;

  /// The folder under Notes, "" for the top.
  final String notebook;
  final String title;
  final List<String> tags;
  final String snippet;
  final DateTime mtime;
  final int version;

  factory NoteMeta.fromJson(Map<String, dynamic> j) => NoteMeta(
        id: j['id'] as String,
        path: j['path'] as String? ?? '',
        notebook: j['notebook'] as String? ?? '',
        title: j['title'] as String? ?? '',
        tags: [for (final t in (j['tags'] as List? ?? const [])) t as String],
        snippet: j['snippet'] as String? ?? '',
        mtime: DateTime.fromMillisecondsSinceEpoch((j['mtime_ms'] as num?)?.toInt() ?? 0),
        version: (j['version'] as num?)?.toInt() ?? 0,
      );
}

/// The notes API (`/api/v1/notes`) and the files calls notes need.
class NotesApi {
  NotesApi(this.api);

  final ApiClient api;

  /// Every note, without its text.
  Future<List<NoteMeta>> list() async {
    final j = await api.getJson('/notes');
    return [for (final n in j['notes'] as List) NoteMeta.fromJson(n as Map<String, dynamic>)];
  }

  /// The notebooks, empty ones included.
  Future<List<String>> notebooks() async {
    final j = await api.getJson('/notes/overview');
    return [for (final n in j['notebooks'] as List) (n as Map<String, dynamic>)['path'] as String];
  }

  Future<(NoteMeta, String)> get(String id) async {
    final j = await api.getJson('/notes/$id');
    return (NoteMeta.fromJson(j['note'] as Map<String, dynamic>), j['content'] as String? ?? '');
  }

  /// Creates a note named after [title] (" 2" added if taken).
  Future<NoteMeta> create(String notebook, String title, String content) async => NoteMeta.fromJson(
      await api.sendJson('POST', '/notes', {'notebook': notebook, 'title': title, 'content': content}));

  /// Saves a note's text; fails with version_conflict if it changed since
  /// [version].
  Future<NoteMeta> save(String id, int version, String content) async {
    final resp = await api.authed((h) => api.httpClient.put(api.url('/notes/$id/content'),
        headers: {...h, 'Content-Type': 'text/markdown; charset=utf-8', 'If-Match': '"$version"'}, body: content));
    return NoteMeta.fromJson(ApiClient.checkJson(resp));
  }

  /// Renames the note's file; returns its new version.
  Future<int> rename(String id, int version, String name) async {
    final j = await api.sendJson('PATCH', '/files/$id', {'name': name}, headers: {'If-Match': '"$version"'});
    return (j['version'] as num).toInt();
  }

  /// An image the note links to (relative [path]), for the preview.
  Future<Uint8List> attachment(String id, String path) async {
    final resp = await api.authed((h) => api.httpClient.get(api.url('/notes/$id/attachment', {'path': path}), headers: h));
    if (resp.statusCode != 200) throw ApiClient.errorOf(resp);
    return resp.bodyBytes;
  }

  /// Saves an image in the attachments folder next to the note. Returns the
  /// link to it, relative to the note, and an alt text: the note itself
  /// isn't changed.
  Future<({String link, String alt})> addImage(String id, Uint8List bytes, String name) async {
    final resp = await api.authed((h) => api.httpClient.post(api.url('/notes/$id/attachments', {'name': name}),
        headers: {...h, 'Content-Type': 'application/octet-stream'}, body: bytes));
    final j = ApiClient.checkJson(resp);
    return (link: j['link'] as String, alt: j['alt'] as String? ?? '');
  }

  /// Moves the note to the trash.
  Future<void> trash(String id, int version) async {
    await api.sendJson('DELETE', '/files/$id', null, headers: {'If-Match': '"$version"'});
  }
}
