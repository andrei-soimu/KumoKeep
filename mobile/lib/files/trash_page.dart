import 'package:material_ui/material_ui.dart';

import '../api/files_api.dart';
import '../api/models.dart';
import '../l10n/gen/app_localizations.dart';
import '../ui/format.dart';
import 'files_page.dart' show ErrorView, iconFor;

/// What's in the trash: restore it, or delete it for good.
class TrashPage extends StatefulWidget {
  const TrashPage({super.key, required this.files});

  final FilesApi files;

  @override
  State<TrashPage> createState() => _TrashPageState();
}

class _TrashPageState extends State<TrashPage> {
  List<TrashItem>? _items;
  Object? _error;

  static const _retentionDays = 30; // server: files.TrashRetention

  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load() async {
    try {
      final items = await widget.files.listTrash();
      items.sort((a, b) => b.trashedAt.compareTo(a.trashedAt));
      if (mounted) {
        setState(() {
          _items = items;
          _error = null;
        });
      }
    } catch (e) {
      if (mounted) setState(() => _error = e);
    }
  }

  void _snack(String text) => ScaffoldMessenger.of(context)
    ..hideCurrentSnackBar()
    ..showSnackBar(SnackBar(content: Text(text)));

  Future<void> _restore(TrashItem it) async {
    final l = AppLocalizations.of(context);
    try {
      final n = await widget.files.restore(it.node.id);
      final slash = n.path.lastIndexOf('/');
      _snack(l.restoredTo(n.name, slash <= 0 ? l.filesTitle : n.path.substring(0, slash)));
    } catch (e) {
      _snack(errorText(l, e));
    }
    await _load();
  }

  Future<void> _purge(TrashItem it) async {
    final l = AppLocalizations.of(context);
    final ok = await showDialog<bool>(
      context: context,
      builder: (context) => AlertDialog(
        title: Text(l.deleteForeverConfirm(it.node.name)),
        actions: [
          TextButton(onPressed: () => Navigator.pop(context, false), child: Text(l.cancelButton)),
          FilledButton(
            style: FilledButton.styleFrom(backgroundColor: Theme.of(context).colorScheme.error),
            onPressed: () => Navigator.pop(context, true),
            child: Text(l.deleteForever),
          ),
        ],
      ),
    );
    if (ok != true) return;
    try {
      await widget.files.purge(it.node.id);
    } catch (e) {
      _snack(errorText(l, e));
    }
    await _load();
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    return Scaffold(appBar: AppBar(title: Text(l.trashTitle)), body: _body(l));
  }

  Widget _body(AppLocalizations l) {
    final items = _items;
    if (items == null) {
      if (_error != null) return ErrorView(text: errorText(l, _error!), onRetry: _load);
      return const Center(child: CircularProgressIndicator());
    }
    final locale = Localizations.localeOf(context).toLanguageTag();
    final muted = Theme.of(context).colorScheme.onSurfaceVariant;
    return RefreshIndicator(
      onRefresh: _load,
      child: ListView(
        padding: const EdgeInsets.only(bottom: 24),
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(16, 8, 16, 8),
            child: Text(l.trashIntro(_retentionDays), style: TextStyle(color: muted)),
          ),
          if (items.isEmpty)
            Padding(padding: const EdgeInsets.all(32), child: Text(l.trashEmpty, textAlign: TextAlign.center)),
          for (final it in items)
            ListTile(
              leading: Icon(iconFor(it.node)),
              title: Text(it.node.name, maxLines: 1, overflow: TextOverflow.ellipsis),
              subtitle: Text(
                [
                  it.originalPath,
                  l.deletedOn(formatDate(it.trashedAt, locale)),
                  if (!it.node.isDir) formatBytes(it.node.size, locale),
                ].join(' · '),
                maxLines: 2,
                overflow: TextOverflow.ellipsis,
              ),
              trailing: PopupMenuButton<String>(
                onSelected: (v) => v == 'restore' ? _restore(it) : _purge(it),
                itemBuilder: (_) => [
                  PopupMenuItem(value: 'restore', child: Text(l.restore)),
                  PopupMenuItem(value: 'purge', child: Text(l.deleteForever)),
                ],
              ),
              onTap: () => _restore(it),
            ),
        ],
      ),
    );
  }
}
