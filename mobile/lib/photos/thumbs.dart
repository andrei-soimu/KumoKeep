import 'dart:async';
import 'dart:io';

import 'package:material_ui/material_ui.dart';
import 'package:path_provider/path_provider.dart';

import '../api/photos_api.dart';

/// Thumbnails kept on disk by photo and thumbnail version, so they're
/// fetched once. Fetches a few at a time, the latest asked for first: while
/// scrolling fast, those are the ones on screen.
class ThumbCache {
  ThumbCache(this.api);

  final PhotosApi api;

  static const _parallel = 6;

  final Map<String, Future<File?>> _files = {};
  final List<Completer<void>> _waiting = [];
  int _active = 0;
  Directory? _dir;

  Future<File?> get(Photo p, ThumbSize size) {
    if (!p.hasThumb) return Future.value();
    final key = '${size == ThumbSize.small ? 's' : 'l'}/${p.id}-${p.thumbVersion}';
    return _files[key] ??= _fetch(p, size, key).then((f) {
      if (f == null) _files.remove(key); // try again next time
      return f;
    });
  }

  Future<File?> _fetch(Photo p, ThumbSize size, String key) async {
    final dir = _dir ??= Directory('${(await getApplicationCacheDirectory()).path}/thumbs');
    final f = File('${dir.path}/$key');
    if (f.existsSync()) return f;
    if (_active >= _parallel) {
      final c = Completer<void>();
      _waiting.add(c);
      await c.future;
    }
    _active++;
    try {
      final bytes = await api.thumbnail(p, size);
      await f.parent.create(recursive: true);
      final tmp = File('${f.path}.tmp');
      await tmp.writeAsBytes(bytes, flush: true);
      return await tmp.rename(f.path);
    } catch (e) {
      debugPrint('thumbnail ${p.id}: $e');
      return null;
    } finally {
      _active--;
      if (_waiting.isNotEmpty) _waiting.removeLast().complete();
    }
  }
}

/// A photo's thumbnail, filling its box.
class PhotoThumb extends StatefulWidget {
  const PhotoThumb({super.key, required this.cache, required this.photo, this.size = ThumbSize.small, this.fit = BoxFit.cover});

  final ThumbCache cache;
  final Photo photo;
  final ThumbSize size;
  final BoxFit fit;

  @override
  State<PhotoThumb> createState() => _ThumbState();
}

class _ThumbState extends State<PhotoThumb> {
  late Future<File?> _file;

  @override
  void initState() {
    super.initState();
    _file = widget.cache.get(widget.photo, widget.size);
  }

  @override
  void didUpdateWidget(PhotoThumb old) {
    super.didUpdateWidget(old);
    if (old.photo.id != widget.photo.id || old.photo.thumbVersion != widget.photo.thumbVersion || old.size != widget.size) {
      _file = widget.cache.get(widget.photo, widget.size);
    }
  }

  @override
  Widget build(BuildContext context) {
    final c = Theme.of(context).colorScheme;
    final p = widget.photo;
    if (!p.hasThumb) {
      return ColoredBox(
        color: c.surfaceContainerHighest,
        child: Icon(p.state == 'failed' ? Icons.broken_image_outlined : Icons.hourglass_empty, color: c.onSurfaceVariant),
      );
    }
    return FutureBuilder<File?>(
      future: _file,
      builder: (context, snap) {
        final f = snap.data;
        if (f == null) {
          return ColoredBox(
            color: c.surfaceContainerHighest,
            child: snap.connectionState == ConnectionState.done
                ? Icon(Icons.image_not_supported_outlined, color: c.onSurfaceVariant)
                : null,
          );
        }
        return Image.file(f, fit: widget.fit, gaplessPlayback: true,
            errorBuilder: (_, _, _) => ColoredBox(color: c.surfaceContainerHighest));
      },
    );
  }
}
