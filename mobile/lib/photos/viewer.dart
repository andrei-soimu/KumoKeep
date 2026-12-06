import 'package:intl/intl.dart';
import 'package:material_ui/material_ui.dart';

import '../api/photos_api.dart';
import '../auth/session.dart';
import '../files/files_page.dart' show openFile;
import '../l10n/gen/app_localizations.dart';
import '../ui/format.dart';
import 'photos_page.dart' show formatDuration;
import '../ui/theme.dart';
import 'thumbs.dart';

/// Photos full screen, swiping between them; pinch to zoom. Shows the
/// large thumbnail (1600 px); the original, and videos, open in another
/// app.
class PhotoViewer extends StatefulWidget {
  const PhotoViewer({super.key, required this.session, required this.thumbs, required this.photos, required this.index});

  final Session session;
  final ThumbCache thumbs;
  final List<Photo> photos;
  final int index;

  @override
  State<PhotoViewer> createState() => _PhotoViewerState();
}

class _PhotoViewerState extends State<PhotoViewer> {
  late final _pages = PageController(initialPage: widget.index);
  late int _index = widget.index;
  bool _chrome = true;
  bool _zoomed = false;

  Photo get _photo => widget.photos[_index];

  @override
  void dispose() {
    _pages.dispose();
    super.dispose();
  }

  void _openOriginal() => openFile(context, widget.session.files!, _photo.node);

  void _details() {
    final l = AppLocalizations.of(context);
    final locale = Localizations.localeOf(context).toLanguageTag();
    final p = _photo;
    showModalBottomSheet<void>(
      context: context,
      showDragHandle: true,
      builder: (context) => SafeArea(
        child: Column(mainAxisSize: MainAxisSize.min, children: [
          ListTile(leading: const Icon(Icons.insert_drive_file_outlined), title: Text(p.name), subtitle: Text(formatBytes(p.size, locale))),
          ListTile(
            leading: const Icon(Icons.event_outlined),
            title: Text(DateFormat.yMMMMEEEEd(locale).add_Hm().format(p.takenAt)),
          ),
          if (p.width > 0)
            ListTile(
              leading: const Icon(Icons.aspect_ratio),
              title: Text('${p.width} × ${p.height}'),
              subtitle: p.isVideo && p.durationMs > 0 ? Text(formatDuration(p.durationMs)) : null,
            ),
          if (p.camera.isNotEmpty) ListTile(leading: const Icon(Icons.photo_camera_outlined), title: Text(p.camera)),
          ListTile(
            leading: const Icon(Icons.open_in_new),
            title: Text(l.openOriginal),
            onTap: () {
              Navigator.pop(context);
              _openOriginal();
            },
          ),
        ]),
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final locale = Localizations.localeOf(context).toLanguageTag();
    final p = _photo;
    return Theme(
      data: darkTheme(),
      child: Scaffold(
        backgroundColor: Colors.black,
        extendBodyBehindAppBar: true,
        appBar: _chrome
            ? AppBar(
                backgroundColor: Colors.black54,
                title: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
                  Text(DateFormat.yMMMd(locale).format(p.takenAt), style: const TextStyle(fontSize: 16)),
                  Text(DateFormat.Hm(locale).format(p.takenAt), style: const TextStyle(fontSize: 12)),
                ]),
                actions: [
                  IconButton(tooltip: l.openOriginal, icon: const Icon(Icons.open_in_new), onPressed: _openOriginal),
                  IconButton(tooltip: l.detailsTitle, icon: const Icon(Icons.info_outline), onPressed: _details),
                ],
              )
            : null,
        body: PageView.builder(
          controller: _pages,
          physics: _zoomed ? const NeverScrollableScrollPhysics() : null,
          itemCount: widget.photos.length,
          onPageChanged: (i) => setState(() {
            _index = i;
            _zoomed = false;
          }),
          itemBuilder: (context, i) => _page(widget.photos[i]),
        ),
      ),
    );
  }

  Widget _page(Photo p) {
    final image = Stack(fit: StackFit.expand, children: [
      // The small one is cached already; the large one covers it.
      Hero(tag: 'photo-${p.id}', child: PhotoThumb(cache: widget.thumbs, photo: p, fit: BoxFit.contain)),
      PhotoThumb(cache: widget.thumbs, photo: p, size: ThumbSize.large, fit: BoxFit.contain),
    ]);
    return GestureDetector(
      onTap: () => setState(() => _chrome = !_chrome),
      child: p.isVideo
          ? Stack(fit: StackFit.expand, children: [
              image,
              Center(
                child: IconButton.filledTonal(
                  iconSize: 48,
                  icon: const Icon(Icons.play_arrow),
                  onPressed: () => openFile(context, widget.session.files!, p.node),
                ),
              ),
            ])
          : _Zoomable(
              onZoomed: (z) {
                if (z != _zoomed) setState(() => _zoomed = z);
              },
              child: image,
            ),
    );
  }
}

/// Pinch or double-tap to zoom; tells whether it's zoomed so swiping to
/// the next photo can wait.
class _Zoomable extends StatefulWidget {
  const _Zoomable({required this.child, required this.onZoomed});

  final Widget child;
  final ValueChanged<bool> onZoomed;

  @override
  State<_Zoomable> createState() => _ZoomableState();
}

class _ZoomableState extends State<_Zoomable> {
  final _t = TransformationController();
  TapDownDetails? _tap;

  @override
  void initState() {
    super.initState();
    _t.addListener(() => widget.onZoomed(_t.value.getMaxScaleOnAxis() > 1.01));
  }

  @override
  void dispose() {
    _t.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    return GestureDetector(
      onDoubleTapDown: (d) => _tap = d,
      onDoubleTap: () {
        if (_t.value.getMaxScaleOnAxis() > 1.01) {
          _t.value = Matrix4.identity();
        } else {
          final at = _tap?.localPosition ?? Offset.zero;
          _t.value = Matrix4.identity()
            ..translateByDouble(-at.dx * 1.5, -at.dy * 1.5, 0, 1)
            ..scaleByDouble(2.5, 2.5, 1, 1);
        }
      },
      child: InteractiveViewer(transformationController: _t, maxScale: 6, child: widget.child),
    );
  }
}
