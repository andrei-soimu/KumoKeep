import 'dart:async';

import 'package:intl/intl.dart';
import 'package:material_ui/material_ui.dart';

import '../api/photos_api.dart';
import '../auth/session.dart';
import '../files/account_sheet.dart';
import '../files/files_page.dart' show ErrorView;
import '../l10n/gen/app_localizations.dart';
import '../ui/format.dart';
import 'backup.dart';
import 'backup_controller.dart';
import 'backup_page.dart';
import 'thumbs.dart';
import 'viewer.dart';

/// The photo timeline, newest first, by month.
class PhotosPage extends StatefulWidget {
  const PhotosPage({super.key, required this.session});

  final Session session;

  @override
  State<PhotosPage> createState() => _PhotosPageState();
}

class _PhotosPageState extends State<PhotosPage> {
  late final ThumbCache _thumbs = ThumbCache(_api);
  final _scroll = ScrollController();

  List<Photo>? _photos;
  String? _next;
  int _processing = 0;
  Object? _error;
  bool _loadingMore = false;
  Timer? _recheck;
  bool _wasRunning = false;

  PhotosApi get _api => widget.session.photos!;
  BackupController get _backup => widget.session.backup!;

  static const _pageSize = 200;

  @override
  void initState() {
    super.initState();
    _load();
    _scroll.addListener(_maybeLoadMore);
    _backup.addListener(_backupChanged);
  }

  @override
  void dispose() {
    _recheck?.cancel();
    _backup.removeListener(_backupChanged);
    _scroll.dispose();
    super.dispose();
  }

  /// Shows what a finished backup run uploaded.
  void _backupChanged() {
    final running = _backup.running;
    if (_wasRunning && !running && (_backup.last?.uploaded ?? 0) > 0) _load();
    _wasRunning = running;
  }

  Future<void> _load() async {
    try {
      final page = await _api.timeline(limit: _pageSize);
      if (!mounted) return;
      setState(() {
        _photos = page.photos;
        _next = page.next;
        _processing = page.processing;
        _error = null;
      });
      _scheduleRecheck();
    } catch (e) {
      if (mounted) setState(() => _error = e);
    }
  }

  /// While the server is still reading new photos, look again soon for
  /// their dates and thumbnails, unless the user has scrolled past the
  /// first page.
  void _scheduleRecheck() {
    _recheck?.cancel();
    if (_processing > 0 && (_photos?.length ?? 0) <= _pageSize) {
      _recheck = Timer(const Duration(seconds: 5), _load);
    }
  }

  Future<void> _maybeLoadMore() async {
    if (_loadingMore || _next == null || _scroll.position.extentAfter > 1500) return;
    _loadingMore = true;
    try {
      final page = await _api.timeline(cursor: _next, limit: _pageSize);
      if (!mounted) return;
      setState(() {
        _photos = [..._photos!, ...page.photos];
        _next = page.next;
      });
    } catch (e) {
      debugPrint('more photos: $e');
    } finally {
      _loadingMore = false;
    }
  }

  void _open(int index) {
    Navigator.of(context).push(MaterialPageRoute(
      builder: (_) => PhotoViewer(session: widget.session, thumbs: _thumbs, photos: _photos!, index: index),
    ));
  }

  void _openBackup() {
    Navigator.of(context).push(MaterialPageRoute(builder: (_) => BackupPage(backup: _backup)));
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    return Scaffold(
      appBar: AppBar(
        title: Text(l.photosTitle),
        actions: [
          ListenableBuilder(
            listenable: _backup,
            builder: (context, _) => IconButton(
              tooltip: l.backupTitle,
              icon: Icon(!_backup.settings.enabled
                  ? Icons.cloud_off_outlined
                  : _backup.running
                      ? Icons.cloud_sync_outlined
                      : Icons.cloud_done_outlined),
              onPressed: _openBackup,
            ),
          ),
          IconButton(
            tooltip: l.accountTitle,
            icon: const Icon(Icons.account_circle_outlined),
            onPressed: () => showAccountSheet(context, widget.session),
          ),
        ],
      ),
      body: _body(l),
    );
  }

  Widget _body(AppLocalizations l) {
    final photos = _photos;
    if (photos == null) {
      if (_error != null) return ErrorView(text: errorText(l, _error!), onRetry: _load);
      return const Center(child: CircularProgressIndicator());
    }
    final locale = Localizations.localeOf(context).toLanguageTag();
    final slivers = <Widget>[
      SliverToBoxAdapter(child: _BackupBanner(backup: _backup, onOpen: _openBackup)),
      if (_processing > 0)
        SliverToBoxAdapter(
          child: Padding(
            padding: const EdgeInsets.fromLTRB(16, 4, 16, 4),
            child: Text(l.processingPhotos(_processing), style: Theme.of(context).textTheme.bodySmall),
          ),
        ),
    ];
    if (photos.isEmpty) {
      slivers.add(SliverFillRemaining(
        hasScrollBody: false,
        child: Center(
          child: Padding(
            padding: const EdgeInsets.all(32),
            child: Column(mainAxisSize: MainAxisSize.min, children: [
              Icon(Icons.photo_library_outlined, size: 48, color: Theme.of(context).colorScheme.onSurfaceVariant),
              const SizedBox(height: 12),
              Text(l.noPhotos, style: Theme.of(context).textTheme.titleMedium),
              const SizedBox(height: 4),
              Text(l.noPhotosBody, textAlign: TextAlign.center),
            ]),
          ),
        ),
      ));
    }
    // Months, newest first, as the server sorts them.
    final month = DateFormat.yMMMM(locale);
    var start = 0;
    while (start < photos.length) {
      final t = photos[start].takenAt;
      var end = start + 1;
      while (end < photos.length && photos[end].takenAt.year == t.year && photos[end].takenAt.month == t.month) {
        end++;
      }
      final first = start;
      slivers
        ..add(SliverToBoxAdapter(
          child: Padding(
            padding: const EdgeInsets.fromLTRB(16, 16, 16, 8),
            child: Text(toBeginningOfSentenceCase(month.format(t), locale),
                style: Theme.of(context).textTheme.titleSmall),
          ),
        ))
        ..add(SliverGrid.builder(
          gridDelegate: const SliverGridDelegateWithMaxCrossAxisExtent(
              maxCrossAxisExtent: 128, mainAxisSpacing: 2, crossAxisSpacing: 2),
          itemCount: end - start,
          itemBuilder: (context, i) => _tile(photos[first + i], first + i),
        ));
      start = end;
    }
    if (_next != null) {
      slivers.add(const SliverToBoxAdapter(
        child: Padding(padding: EdgeInsets.all(24), child: Center(child: CircularProgressIndicator())),
      ));
    }
    return RefreshIndicator(
      onRefresh: () async {
        await _load();
        unawaited(_backup.runNow());
      },
      child: CustomScrollView(
        controller: _scroll,
        physics: const AlwaysScrollableScrollPhysics(),
        slivers: [...slivers, const SliverPadding(padding: EdgeInsets.only(bottom: 24))],
      ),
    );
  }

  Widget _tile(Photo p, int index) {
    return GestureDetector(
      onTap: () => _open(index),
      child: Stack(fit: StackFit.expand, children: [
        Hero(tag: 'photo-${p.id}', child: PhotoThumb(cache: _thumbs, photo: p)),
        if (p.isVideo)
          Positioned(
            right: 4,
            bottom: 4,
            child: Row(children: [
              if (p.durationMs > 0)
                Text(formatDuration(p.durationMs),
                    style: const TextStyle(color: Colors.white, fontSize: 12, shadows: [Shadow(blurRadius: 4)])),
              const Icon(Icons.play_circle_fill, color: Colors.white, size: 18, shadows: [Shadow(blurRadius: 4)]),
            ]),
          ),
      ]),
    );
  }
}

/// "1:05", or "1:02:05".
String formatDuration(int ms) {
  final s = ms ~/ 1000;
  String two(int n) => n.toString().padLeft(2, '0');
  return s >= 3600 ? '${s ~/ 3600}:${two(s ~/ 60 % 60)}:${two(s % 60)}' : '${s ~/ 60}:${two(s % 60)}';
}

/// At the top of the timeline: an offer to turn the backup on, or how the
/// backup is going.
class _BackupBanner extends StatelessWidget {
  const _BackupBanner({required this.backup, required this.onOpen});

  final BackupController backup;
  final VoidCallback onOpen;

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final t = Theme.of(context).textTheme;
    return ListenableBuilder(
      listenable: backup,
      builder: (context, _) {
        if (!backup.loaded) return const SizedBox.shrink();
        if (!backup.settings.enabled) {
          return Card(
            margin: const EdgeInsets.fromLTRB(12, 8, 12, 4),
            child: Padding(
              padding: const EdgeInsets.fromLTRB(16, 12, 8, 8),
              child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
                Text(l.backupPromptTitle, style: t.titleSmall),
                const SizedBox(height: 4),
                Text(l.backupPromptBody, style: t.bodyMedium),
                Align(
                  alignment: AlignmentDirectional.centerEnd,
                  child: TextButton(onPressed: onOpen, child: Text(l.turnOnButton)),
                ),
              ]),
            ),
          );
        }
        final p = backup.progress;
        if (p != null) {
          return InkWell(
            onTap: onOpen,
            child: Padding(
              padding: const EdgeInsets.fromLTRB(16, 8, 16, 4),
              child: Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
                Text(p.total == 0 ? l.backupPreparing : l.backupRunning(p.done, p.total), style: t.bodySmall),
                const SizedBox(height: 4),
                LinearProgressIndicator(value: p.total == 0 ? null : p.done / p.total),
              ]),
            ),
          );
        }
        final last = backup.last;
        final problem = last == null ? null : backupProblem(l, last);
        if (problem == null) return const SizedBox.shrink();
        return ListTile(
          dense: true,
          leading: const Icon(Icons.info_outline),
          title: Text(problem),
          onTap: onOpen,
        );
      },
    );
  }
}

/// What to tell the user about a run that stopped short; null if it didn't.
String? backupProblem(AppLocalizations l, BackupResult r) => switch (r.stop) {
      BackupStop.none => null,
      BackupStop.noPermission => l.backupNoPermission,
      BackupStop.waitingForWifi => l.backupWaitingWifi,
      BackupStop.offline => l.backupOffline,
      BackupStop.quota => l.errQuota,
      BackupStop.signedOut => null,
      BackupStop.error => l.backupError(r.error ?? ''),
    };
