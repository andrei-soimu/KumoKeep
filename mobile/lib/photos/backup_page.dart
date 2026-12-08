import 'package:material_ui/material_ui.dart';
import 'package:photo_manager/photo_manager.dart';

import '../l10n/gen/app_localizations.dart';
import '../ui/format.dart';
import 'backup.dart';
import 'backup_folders_page.dart';
import 'backup_controller.dart';
import 'photos_page.dart' show backupProblem;

/// Turns the photo backup on and off, and shows how it's going.
class BackupPage extends StatelessWidget {
  const BackupPage({super.key, required this.backup});

  final BackupController backup;

  Future<void> _toggle(BuildContext context, bool on) async {
    final l = AppLocalizations.of(context);
    if (!on) {
      await backup.disable();
      return;
    }
    final existing = await showDialog<bool>(
      context: context,
      builder: (context) => AlertDialog(
        title: Text(l.backupWhichTitle),
        content: Text(l.backupWhichBody),
        actions: [
          TextButton(onPressed: () => Navigator.pop(context, false), child: Text(l.backupNewOnly)),
          FilledButton(onPressed: () => Navigator.pop(context, true), child: Text(l.backupAll)),
        ],
      ),
    );
    if (existing == null) return;
    if (!await backup.enable(existing: existing) && context.mounted) {
      ScaffoldMessenger.of(context).showSnackBar(SnackBar(
        content: Text(l.backupNoPermission),
        action: SnackBarAction(label: l.openSettings, onPressed: PhotoManager.openSetting),
      ));
    }
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    return Scaffold(
      appBar: AppBar(title: Text(l.backupTitle)),
      body: ListenableBuilder(
        listenable: backup,
        builder: (context, _) {
          if (!backup.loaded) return const Center(child: CircularProgressIndicator());
          final s = backup.settings;
          final muted = TextStyle(color: Theme.of(context).colorScheme.onSurfaceVariant);
          return ListView(children: [
            SwitchListTile(
              title: Text(l.backupSwitch),
              subtitle: Text(l.backupWhere),
              value: s.enabled,
              onChanged: (v) => _toggle(context, v),
            ),
            SwitchListTile(
              title: Text(l.wifiOnly),
              value: s.wifiOnly,
              onChanged: s.enabled ? backup.setWifiOnly : null,
            ),
            SwitchListTile(
              title: Text(l.includeVideos),
              value: s.videos,
              onChanged: s.enabled ? backup.setVideos : null,
            ),
            // Open while the backup is off too, to leave folders out before
            // the first run.
            ListTile(
              leading: const Icon(Icons.folder_outlined),
              title: Text(l.backupFolders),
              subtitle: Text(s.excluded.isEmpty ? l.backupFoldersAll : l.backupFoldersSome(s.excluded.length)),
              trailing: const Icon(Icons.chevron_right),
              onTap: () =>
                  Navigator.of(context).push(MaterialPageRoute(builder: (_) => BackupFoldersPage(backup: backup))),
            ),
            const Divider(),
            if (s.enabled) ...[
              _Status(backup: backup),
              Padding(
                padding: const EdgeInsets.fromLTRB(16, 8, 16, 16),
                child: FilledButton.tonalIcon(
                  onPressed: backup.running ? null : backup.runNow,
                  icon: const Icon(Icons.backup_outlined),
                  label: Text(l.backupNow),
                ),
              ),
            ],
            Padding(
              padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 8),
              child: Text(backgroundBackup ? l.backupBackgroundAndroid : l.backupBackgroundIos, style: muted),
            ),
            Padding(
              padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 8),
              child: Text(l.backupKnownNote, style: muted),
            ),
          ]);
        },
      ),
    );
  }
}

class _Status extends StatelessWidget {
  const _Status({required this.backup});

  final BackupController backup;

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final locale = Localizations.localeOf(context).toLanguageTag();
    final p = backup.progress;
    if (p != null) {
      return ListTile(
        leading: const Icon(Icons.cloud_sync_outlined),
        title: Text(p.total == 0 ? l.backupPreparing : l.backupRunning(p.done, p.total)),
        subtitle: Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
          const SizedBox(height: 8),
          LinearProgressIndicator(value: p.total == 0 ? null : p.done / p.total),
          if (p.current != null) ...[
            const SizedBox(height: 4),
            Text(p.current!, maxLines: 1, overflow: TextOverflow.ellipsis),
          ],
        ]),
      );
    }
    final last = backup.last;
    if (last == null) return ListTile(leading: const Icon(Icons.cloud_queue), title: Text(l.backupNever));
    final problem = backupProblem(l, last);
    final lines = [
      if (problem == null && last.remaining == 0) l.backupUpToDate,
      l.backupCounts(last.uploaded, last.skipped),
      if (last.failed > 0) l.backupFailed(last.failed),
      if (last.remaining > 0) l.backupRemaining(last.remaining),
      ?problem,
    ];
    return Column(children: [
      ListTile(
        leading: Icon(problem != null
            ? Icons.error_outline
            : last.remaining > 0
                ? Icons.cloud_queue
                : Icons.cloud_done_outlined),
        title: Text(l.backupLast(formatDate(last.at, locale))),
        subtitle: Text(lines.join('\n')),
      ),
      if (last.stop == BackupStop.noPermission)
        Align(
          alignment: AlignmentDirectional.centerStart,
          child: Padding(
            padding: const EdgeInsetsDirectional.only(start: 56),
            child: TextButton(onPressed: PhotoManager.openSetting, child: Text(l.openSettings)),
          ),
        ),
    ]);
  }
}
