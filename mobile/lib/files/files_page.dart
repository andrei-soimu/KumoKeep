import 'dart:async';
import 'dart:io';

import 'package:file_picker/file_picker.dart';
import 'package:material_ui/material_ui.dart';
import 'package:open_filex/open_filex.dart';
import 'package:path_provider/path_provider.dart';

import '../api/client.dart';
import '../api/files_api.dart';
import '../api/models.dart';
import '../auth/session.dart';
import '../l10n/gen/app_localizations.dart';
import '../ui/format.dart';
import 'account_sheet.dart';
import 'move_page.dart';
import 'trash_page.dart';
import 'uploads.dart';
import 'uploads_sheet.dart';

/// The signed-in app: the root folder, with folders opened in a nested
/// navigator so signing out drops them all.
class FilesHome extends StatefulWidget {
  const FilesHome({super.key, required this.session, this.active = true});

  final Session session;

  /// Whether the Files tab is showing, so Back goes up a folder.
  final bool active;

  @override
  State<FilesHome> createState() => _FilesHomeState();
}

class _FilesHomeState extends State<FilesHome> {
  final _nav = GlobalKey<NavigatorState>();
  Future<Node>? _root;

  @override
  void initState() {
    super.initState();
    _root = widget.session.files!.root();
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    return FutureBuilder<Node>(
      future: _root,
      builder: (context, snap) {
        if (snap.hasError) {
          return Scaffold(
            appBar: AppBar(title: Text(l.filesTitle)),
            body: ErrorView(
              text: errorText(l, snap.error!),
              onRetry: () => setState(() => _root = widget.session.files!.root()),
            ),
          );
        }
        if (!snap.hasData) return const Scaffold(body: Center(child: CircularProgressIndicator()));
        return NavigatorPopHandler(
          enabled: widget.active,
          onPopWithResult: (_) => _nav.currentState?.maybePop(),
          child: Navigator(
            key: _nav,
            onGenerateRoute: (_) => MaterialPageRoute(
              builder: (_) => FolderPage(session: widget.session, folder: snap.data!, isRoot: true),
            ),
          ),
        );
      },
    );
  }
}

/// One folder's contents.
class FolderPage extends StatefulWidget {
  const FolderPage({super.key, required this.session, required this.folder, this.isRoot = false});

  final Session session;
  final Node folder;
  final bool isRoot;

  @override
  State<FolderPage> createState() => _FolderPageState();
}

class _FolderPageState extends State<FolderPage> {
  List<Node>? _items;
  Object? _error;
  StreamSubscription<String>? _uploaded;

  FilesApi get _files => widget.session.files!;
  Uploads get _uploads => widget.session.uploads!;

  @override
  void initState() {
    super.initState();
    _load();
    _uploaded = _uploads.finished.where((id) => id == widget.folder.id).listen((_) => _load());
  }

  @override
  void dispose() {
    _uploaded?.cancel();
    super.dispose();
  }

  Future<void> _load() async {
    try {
      final items = await _files.children(widget.folder.id);
      items.sort((a, b) {
        if (a.isDir != b.isDir) return a.isDir ? -1 : 1;
        return a.name.toLowerCase().compareTo(b.name.toLowerCase());
      });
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

  void _snack(String text) {
    ScaffoldMessenger.of(context)
      ..hideCurrentSnackBar()
      ..showSnackBar(SnackBar(content: Text(text)));
  }

  /// Runs a change, then reloads; errors that mean the list is stale
  /// reload too.
  Future<void> _change(Future<void> Function() f, {String? done}) async {
    final l = AppLocalizations.of(context);
    try {
      await f();
      if (done != null) _snack(done);
    } catch (e) {
      _snack(errorText(l, e));
    }
    await _load();
  }

  // ---- Actions -----------------------------------------------------------

  Future<void> _open(Node n) async {
    if (n.isDir) {
      await Navigator.of(context).push(MaterialPageRoute(
        builder: (_) => FolderPage(session: widget.session, folder: n),
      ));
      return;
    }
    await openFile(context, _files, n);
  }

  Future<void> _newFolder() async {
    final l = AppLocalizations.of(context);
    final name = await _askName(title: l.newFolder, action: l.createButton);
    if (name == null) return;
    await _change(() => _files.createFolder(widget.folder.id, name));
  }

  Future<void> _rename(Node n) async {
    final l = AppLocalizations.of(context);
    final name = await _askName(title: l.rename, action: l.saveButton, initial: n.name);
    if (name == null || name == n.name) return;
    await _change(() => _files.rename(n, name));
  }

  Future<void> _move(Node n) async {
    final l = AppLocalizations.of(context);
    final to = await Navigator.of(context, rootNavigator: true).push<Node>(MaterialPageRoute(
      fullscreenDialog: true,
      builder: (_) => MovePage(files: _files, node: n),
    ));
    if (to == null) return;
    await _change(() => _files.move(n, to.id), done: l.movedTo(n.name, to.parentId == null ? l.filesTitle : to.name));
  }

  Future<void> _trash(Node n) async {
    final l = AppLocalizations.of(context);
    final ok = await showDialog<bool>(
      context: context,
      builder: (context) => AlertDialog(
        title: Text(l.trashConfirmTitle(n.name)),
        content: Text(l.trashConfirmBody),
        actions: [
          TextButton(onPressed: () => Navigator.pop(context, false), child: Text(l.cancelButton)),
          FilledButton(onPressed: () => Navigator.pop(context, true), child: Text(l.moveToTrash)),
        ],
      ),
    );
    if (ok != true) return;
    await _change(() => _files.trash(n), done: l.movedToTrash(n.name));
  }

  Future<void> _upload() async {
    final picked = await FilePicker.pickFiles();
    final tasks = <UploadTask>[];
    for (final f in picked) {
      final path = f.path;
      if (path == null) continue;
      final size = f.lengthSync() ?? await f.length() ?? File(path).lengthSync();
      tasks.add(UploadTask(File(path), f.name, size, widget.folder.id)..deleteWhenDone = true);
    }
    if (tasks.isEmpty || !mounted) return;
    _uploads.add(tasks);
    showUploadsSheet(context, _uploads);
  }

  Future<String?> _askName({required String title, required String action, String initial = ''}) {
    final l = AppLocalizations.of(context);
    final c = TextEditingController(text: initial);
    // Select the name without its extension, as file managers do.
    final dot = initial.lastIndexOf('.');
    c.selection = TextSelection(baseOffset: 0, extentOffset: dot > 0 ? dot : initial.length);
    return showDialog<String>(
      context: context,
      builder: (context) {
        void submit() {
          final v = c.text.trim();
          if (v.isNotEmpty) Navigator.pop(context, v);
        }

        return AlertDialog(
          title: Text(title),
          content: TextField(
            controller: c,
            autofocus: true,
            decoration: InputDecoration(labelText: l.nameLabel),
            onSubmitted: (_) => submit(),
          ),
          actions: [
            TextButton(onPressed: () => Navigator.pop(context), child: Text(l.cancelButton)),
            FilledButton(onPressed: submit, child: Text(action)),
          ],
        );
      },
    );
  }

  void _addMenu() {
    final l = AppLocalizations.of(context);
    showModalBottomSheet<void>(
      context: context,
      showDragHandle: true,
      builder: (context) => SafeArea(
        child: Column(mainAxisSize: MainAxisSize.min, children: [
          ListTile(
            leading: const Icon(Icons.upload_file_outlined),
            title: Text(l.uploadFiles),
            onTap: () {
              Navigator.pop(context);
              _upload();
            },
          ),
          ListTile(
            leading: const Icon(Icons.create_new_folder_outlined),
            title: Text(l.newFolder),
            onTap: () {
              Navigator.pop(context);
              _newFolder();
            },
          ),
        ]),
      ),
    );
  }

  // ---- Layout ------------------------------------------------------------

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    return Scaffold(
      appBar: AppBar(
        title: Text(widget.isRoot ? l.filesTitle : widget.folder.name),
        actions: [
          UploadsButton(uploads: _uploads),
          if (widget.isRoot)
            IconButton(
              tooltip: l.trashTitle,
              icon: const Icon(Icons.delete_outline),
              onPressed: () async {
                await Navigator.of(context).push(MaterialPageRoute(builder: (_) => TrashPage(files: _files)));
                _load(); // something may be back
              },
            ),
          IconButton(
            tooltip: l.accountTitle,
            icon: const Icon(Icons.account_circle_outlined),
            onPressed: () => showAccountSheet(context, widget.session),
          ),
        ],
      ),
      floatingActionButton: FloatingActionButton(
        tooltip: '${l.uploadFiles} / ${l.newFolder}',
        onPressed: _addMenu,
        child: const Icon(Icons.add),
      ),
      body: _body(l),
    );
  }

  Widget _body(AppLocalizations l) {
    final items = _items;
    if (items == null) {
      if (_error != null) return ErrorView(text: errorText(l, _error!), onRetry: _load);
      return const Center(child: CircularProgressIndicator());
    }
    return RefreshIndicator(
      onRefresh: _load,
      child: items.isEmpty
          ? ListView(children: [
              const SizedBox(height: 120),
              Icon(Icons.folder_open_outlined, size: 48, color: Theme.of(context).colorScheme.onSurfaceVariant),
              const SizedBox(height: 12),
              Text(l.emptyFolder, textAlign: TextAlign.center),
            ])
          : ListView.builder(
              padding: const EdgeInsets.only(bottom: 88),
              itemCount: items.length,
              itemBuilder: (context, i) => _tile(l, items[i]),
            ),
    );
  }

  Widget _tile(AppLocalizations l, Node n) {
    final locale = Localizations.localeOf(context).toLanguageTag();
    final date = formatDate(n.mtime, locale);
    return ListTile(
      leading: Icon(iconFor(n), color: n.isDir ? Theme.of(context).colorScheme.primary : null),
      title: Text(n.name, maxLines: 1, overflow: TextOverflow.ellipsis),
      subtitle: Text(n.isDir ? l.folderSubtitle(date) : l.fileSubtitle(formatBytes(n.size, locale), date)),
      onTap: () => _open(n),
      trailing: PopupMenuButton<String>(
        onSelected: (v) => switch (v) {
          'rename' => _rename(n),
          'move' => _move(n),
          _ => _trash(n),
        },
        itemBuilder: (_) => [
          PopupMenuItem(value: 'rename', child: Text(l.rename)),
          PopupMenuItem(value: 'move', child: Text(l.moveTo)),
          PopupMenuItem(value: 'trash', child: Text(l.moveToTrash)),
        ],
      ),
    );
  }
}

/// Downloads a file into the cache, unless it's there already, and opens
/// it in another app.
Future<void> openFile(BuildContext context, FilesApi files, Node n) async {
  final l = AppLocalizations.of(context);
  final messenger = ScaffoldMessenger.of(context);
  void snack(String text) => messenger
    ..hideCurrentSnackBar()
    ..showSnackBar(SnackBar(content: Text(text)));
  final cache = await getTemporaryDirectory();
  // Keyed by version, so a changed file is downloaded again.
  final dest = File('${cache.path}/downloads/${n.id}-${n.version}/${n.name}');
  if (!dest.existsSync()) {
    if (!context.mounted) return;
    final ok = await showDialog<bool>(
      context: context,
      barrierDismissible: false,
      builder: (_) => _DownloadDialog(files: files, node: n, dest: dest),
    );
    if (ok != true) return;
  }
  final r = await OpenFilex.open(dest.path, type: n.mime.isEmpty ? null : n.mime);
  if (r.type == ResultType.noAppToOpen) {
    snack(l.noAppToOpen);
  } else if (r.type != ResultType.done) {
    snack(l.errUnexpected(r.message));
  }
}

IconData iconFor(Node n) {
  if (n.isDir) return Icons.folder;
  final m = n.mime;
  if (m.startsWith('image/')) return Icons.image_outlined;
  if (m.startsWith('video/')) return Icons.movie_outlined;
  if (m.startsWith('audio/')) return Icons.audiotrack_outlined;
  if (m == 'application/pdf') return Icons.picture_as_pdf_outlined;
  if (m.startsWith('text/') || n.name.endsWith('.md')) return Icons.description_outlined;
  if (m.contains('zip') || m.contains('compressed') || m.contains('tar')) return Icons.folder_zip_outlined;
  return Icons.insert_drive_file_outlined;
}

class ErrorView extends StatelessWidget {
  const ErrorView({super.key, required this.text, required this.onRetry});

  final String text;
  final VoidCallback onRetry;

  @override
  Widget build(BuildContext context) {
    return Center(
      child: Padding(
        padding: const EdgeInsets.all(24),
        child: Column(mainAxisSize: MainAxisSize.min, children: [
          Icon(Icons.cloud_off_outlined, size: 48, color: Theme.of(context).colorScheme.onSurfaceVariant),
          const SizedBox(height: 12),
          Text(text, textAlign: TextAlign.center),
          const SizedBox(height: 16),
          OutlinedButton(onPressed: onRetry, child: Text(AppLocalizations.of(context).retryButton)),
        ]),
      ),
    );
  }
}

/// Downloads a file before opening it; pops true when done.
class _DownloadDialog extends StatefulWidget {
  const _DownloadDialog({required this.files, required this.node, required this.dest});

  final FilesApi files;
  final Node node;
  final File dest;

  @override
  State<_DownloadDialog> createState() => _DownloadDialogState();
}

class _DownloadDialogState extends State<_DownloadDialog> {
  final _cancel = Completer<void>();
  int _received = 0;
  int _total = 0;
  Object? _error;

  @override
  void initState() {
    super.initState();
    _start();
  }

  Future<void> _start() async {
    try {
      await widget.files.download(widget.node, widget.dest, cancel: _cancel.future, onProgress: (r, t) {
        if (mounted) {
          setState(() {
            _received = r;
            _total = t;
          });
        }
      });
      if (mounted) Navigator.pop(context, true);
    } on DownloadCancelled {
      // Popped already.
    } catch (e) {
      if (mounted) setState(() => _error = e);
    }
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final locale = Localizations.localeOf(context).toLanguageTag();
    final err = _error;
    return AlertDialog(
      title: Text(l.opening(widget.node.name)),
      content: err != null
          ? Text(errorText(l, err is ApiException ? err : ApiException('network', '$err')))
          : Column(mainAxisSize: MainAxisSize.min, crossAxisAlignment: CrossAxisAlignment.stretch, children: [
              LinearProgressIndicator(value: _total > 0 ? _received / _total : null),
              const SizedBox(height: 8),
              Text(l.uploadProgress(formatBytes(_received, locale), formatBytes(_total, locale)),
                  style: Theme.of(context).textTheme.bodySmall),
            ]),
      actions: [
        TextButton(
          onPressed: () {
            if (!_cancel.isCompleted) _cancel.complete();
            Navigator.pop(context, false);
          },
          child: Text(err != null ? l.dismissButton : l.cancelButton),
        ),
      ],
    );
  }
}
