import 'dart:typed_data';

import 'client.dart';
import 'models.dart';

/// A photo or video in the timeline (photoDTO on the server).
class Photo {
  Photo({
    required this.id,
    required this.name,
    required this.kind,
    required this.mime,
    required this.size,
    required this.version,
    required this.takenAt,
    required this.width,
    required this.height,
    required this.durationMs,
    required this.camera,
    required this.state,
    required this.thumbVersion,
  });

  final String id;
  final String name;
  final String kind; // "image" or "video"
  final String mime;
  final int size;
  final int version;

  /// When it was taken, in local time. A camera's wall-clock time (no zone)
  /// is shown as it is.
  final DateTime takenAt;
  final int width;
  final int height;
  final int durationMs;
  final String camera;
  final String state; // "pending", "ready" or "failed"
  final int thumbVersion;

  bool get isVideo => kind == 'video';
  bool get hasThumb => thumbVersion > 0;

  /// The file, for downloading the original.
  Node get node => Node(
      id: id, parentId: null, name: name, kind: 'file', size: size, mime: mime, mtime: takenAt, version: version);

  factory Photo.fromJson(Map<String, dynamic> j) {
    // "…Z" is an instant; without it, DateTime.parse reads local time,
    // which is what a wall-clock time should be shown as.
    final t = DateTime.tryParse(j['taken_at'] as String? ?? '')?.toLocal() ?? DateTime.fromMillisecondsSinceEpoch(0);
    return Photo(
      id: j['id'] as String,
      name: j['name'] as String,
      kind: j['kind'] as String? ?? 'image',
      mime: j['mime'] as String? ?? '',
      size: (j['size'] as num?)?.toInt() ?? 0,
      version: (j['version'] as num?)?.toInt() ?? 0,
      takenAt: t,
      width: (j['width'] as num?)?.toInt() ?? 0,
      height: (j['height'] as num?)?.toInt() ?? 0,
      durationMs: (j['duration_ms'] as num?)?.toInt() ?? 0,
      camera: j['camera'] as String? ?? '',
      state: j['state'] as String? ?? 'pending',
      thumbVersion: (j['thumb_version'] as num?)?.toInt() ?? 0,
    );
  }
}

/// A page of the timeline, newest first.
class TimelinePage {
  TimelinePage(this.photos, this.next, this.processing);

  final List<Photo> photos;

  /// The cursor of the next page; null on the last.
  final String? next;

  /// Photos the server hasn't finished reading yet.
  final int processing;
}

enum ThumbSize { small, large }

/// The photo timeline and what the backup needs, over [ApiClient].
class PhotosApi {
  PhotosApi(this.api);

  final ApiClient api;

  Future<TimelinePage> timeline({String? cursor, int limit = 200}) async {
    final j = await api.getJson('/photos', {'limit': '$limit', 'cursor': ?cursor});
    return TimelinePage(
      [for (final p in j['photos'] as List) Photo.fromJson(p as Map<String, dynamic>)],
      j['next'] as String?,
      (j['processing'] as num?)?.toInt() ?? 0,
    );
  }

  /// A thumbnail's bytes: WebP, or JPEG where the server lacks vips.
  Future<Uint8List> thumbnail(Photo p, ThumbSize size) async {
    final resp = await api.authed((h) => api.httpClient.get(
        api.url('/photos/${p.id}/thumbnail', {'size': size == ThumbSize.small ? 's' : 'l', 'v': '${p.thumbVersion}'}),
        headers: h));
    if (resp.statusCode != 200) throw ApiClient.errorOf(resp);
    return resp.bodyBytes;
  }

  /// Of these SHA-256 hashes (hex, at most 500), those of contents the
  /// user already has anywhere, the trash included.
  Future<Set<String>> known(List<String> sha256) async {
    final j = await api.sendJson('POST', '/photos/known', {'sha256': sha256});
    return {for (final h in j['known'] as List) h as String};
  }

  /// The folder for photos taken in [month]: `/Photos/<year>/<month>`.
  Future<Node> uploadFolder(DateTime month) async {
    final m = '${month.year.toString().padLeft(4, '0')}-${month.month.toString().padLeft(2, '0')}';
    return Node.fromJson(await api.sendJson('POST', '/photos/upload-folder', null, query: {'month': m}));
  }
}
