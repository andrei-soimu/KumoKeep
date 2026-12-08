import 'dart:typed_data';

import 'package:material_ui/material_ui.dart';
import 'package:photo_manager/photo_manager.dart';

import '../l10n/gen/app_localizations.dart';
import 'backup.dart' show backupPermission;
import 'backup_controller.dart';

/// Picks which of the device's photo folders (albums on iOS) are backed up,
/// for leaving out the ones apps fill (messages, screenshots, downloads).
class BackupFoldersPage extends StatefulWidget {
  const BackupFoldersPage({super.key, required this.backup});

  final BackupController backup;

  @override
  State<BackupFoldersPage> createState() => _BackupFoldersPageState();
}

class _NoAccess implements Exception {
  const _NoAccess();
}

class _Folder {
  _Folder(this.path, this.count);

  final AssetPathEntity path;
  final int count;
  late final Future<Uint8List?> cover = path
      .getAssetListRange(start: 0, end: 1)
      .then((a) => a.isEmpty ? null : a.first.thumbnailDataWithSize(const ThumbnailSize.square(144)));
}

class _BackupFoldersPageState extends State<BackupFoldersPage> {
  late final Future<List<_Folder>> _folders = _load();

  Future<List<_Folder>> _load() async {
    final perm = await PhotoManager.requestPermissionExtend(requestOption: backupPermission);
    if (!perm.hasAccess) throw const _NoAccess();
    final paths = await PhotoManager.getAssetPathList(
      hasAll: false,
      type: widget.backup.settings.videos ? RequestType.common : RequestType.image,
    );
    final out = [for (final p in paths) _Folder(p, await p.assetCountAsync)]..removeWhere((f) => f.count == 0);
    // The biggest first: usually the camera, then what's worth a look.
    out.sort((a, b) => b.count.compareTo(a.count));
    return out;
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final muted = TextStyle(color: Theme.of(context).colorScheme.onSurfaceVariant);
    return Scaffold(
      appBar: AppBar(title: Text(l.backupFoldersTitle)),
      body: FutureBuilder(
        future: _folders,
        builder: (context, snap) {
          if (snap.error is _NoAccess) {
            return Center(
              child: Padding(
                padding: const EdgeInsets.all(24),
                child: Column(
                  mainAxisSize: MainAxisSize.min,
                  children: [
                    Text(l.backupNoPermission, textAlign: TextAlign.center),
                    const SizedBox(height: 12),
                    TextButton(onPressed: PhotoManager.openSetting, child: Text(l.openSettings)),
                  ],
                ),
              ),
            );
          }
          if (snap.hasError) return Center(child: Text(l.backupFoldersError));
          final folders = snap.data;
          if (folders == null) return const Center(child: CircularProgressIndicator());
          return ListenableBuilder(
            listenable: widget.backup,
            builder: (context, _) {
              final excluded = widget.backup.settings.excluded;
              return ListView(
                children: [
                  Padding(
                    padding: const EdgeInsets.fromLTRB(16, 12, 16, 8),
                    child: Text(l.backupFoldersNote, style: muted),
                  ),
                  if (folders.isEmpty) Padding(padding: const EdgeInsets.all(16), child: Text(l.backupFoldersNone)),
                  for (final f in folders)
                    CheckboxListTile(
                      secondary: _Cover(f),
                      title: Text(f.path.name.isEmpty ? '—' : f.path.name),
                      subtitle: Text(l.backupFolderItems(f.count)),
                      value: !excluded.contains(f.path.id),
                      onChanged: (v) => widget.backup.setFolder(f.path.id, backUp: v ?? true),
                    ),
                ],
              );
            },
          );
        },
      ),
    );
  }
}

class _Cover extends StatelessWidget {
  const _Cover(this.folder);

  final _Folder folder;

  @override
  Widget build(BuildContext context) {
    final bg = Theme.of(context).colorScheme.surfaceContainerHighest;
    return ClipRRect(
      borderRadius: BorderRadius.circular(8),
      child: SizedBox.square(
        dimension: 48,
        child: FutureBuilder(
          future: folder.cover,
          builder: (context, snap) => snap.data == null
              ? ColoredBox(color: bg, child: const Icon(Icons.photo_library_outlined))
              : Image.memory(snap.data!, fit: BoxFit.cover, gaplessPlayback: true),
        ),
      ),
    );
  }
}
