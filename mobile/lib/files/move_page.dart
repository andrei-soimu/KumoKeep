import 'package:material_ui/material_ui.dart';

import '../api/files_api.dart';
import '../api/models.dart';
import '../l10n/gen/app_localizations.dart';
import '../ui/format.dart';

/// Picks the folder to move [node] into; pops with it, or null.
class MovePage extends StatefulWidget {
  const MovePage({super.key, required this.files, required this.node});

  final FilesApi files;
  final Node node;

  @override
  State<MovePage> createState() => _MovePageState();
}

class _MovePageState extends State<MovePage> {
  /// The folders opened, from the top.
  final List<Node> _path = [];
  List<Node>? _folders;
  Object? _error;

  @override
  void initState() {
    super.initState();
    _start();
  }

  Future<void> _start() async {
    try {
      _path.add(await widget.files.root());
      await _load();
    } catch (e) {
      if (mounted) setState(() => _error = e);
    }
  }

  Future<void> _load() async {
    setState(() {
      _folders = null;
      _error = null;
    });
    try {
      final items = await widget.files.children(_path.last.id);
      // A folder can't go inside itself.
      final dirs = items.where((n) => n.isDir && n.id != widget.node.id).toList()
        ..sort((a, b) => a.name.toLowerCase().compareTo(b.name.toLowerCase()));
      if (mounted) setState(() => _folders = dirs);
    } catch (e) {
      if (mounted) setState(() => _error = e);
    }
  }

  void _open(Node folder) {
    _path.add(folder);
    _load();
  }

  void _up() {
    _path.removeLast();
    _load();
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final here = _path.isEmpty ? null : _path.last;
    final atTop = _path.length <= 1;
    return PopScope(
      canPop: atTop,
      onPopInvokedWithResult: (didPop, _) {
        if (!didPop) _up();
      },
      child: Scaffold(
        appBar: AppBar(
          leading: IconButton(
            tooltip: MaterialLocalizations.of(context).backButtonTooltip,
            icon: Icon(atTop ? Icons.close : Icons.arrow_back),
            onPressed: atTop ? () => Navigator.pop(context) : _up,
          ),
          title: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
            Text(l.moveTitle(widget.node.name), style: Theme.of(context).textTheme.titleMedium, maxLines: 1, overflow: TextOverflow.ellipsis),
            Text(atTop ? l.filesTitle : _path.skip(1).map((n) => n.name).join(' / '),
                style: Theme.of(context).textTheme.bodySmall, maxLines: 1, overflow: TextOverflow.ellipsis),
          ]),
        ),
        body: _body(l),
        bottomNavigationBar: SafeArea(
          child: Padding(
            padding: const EdgeInsets.all(12),
            child: FilledButton(
              // Where it is already: nothing to do.
              onPressed: here == null || here.id == widget.node.parentId ? null : () => Navigator.pop(context, here),
              style: FilledButton.styleFrom(minimumSize: const Size.fromHeight(48)),
              child: Text(l.moveHere),
            ),
          ),
        ),
      ),
    );
  }

  Widget _body(AppLocalizations l) {
    if (_error != null) {
      return Center(child: Padding(padding: const EdgeInsets.all(24), child: Text(errorText(l, _error!))));
    }
    final folders = _folders;
    if (folders == null) return const Center(child: CircularProgressIndicator());
    if (folders.isEmpty) return Center(child: Text(l.noFoldersHere));
    return ListView.builder(
      itemCount: folders.length,
      itemBuilder: (context, i) => ListTile(
        leading: Icon(Icons.folder, color: Theme.of(context).colorScheme.primary),
        title: Text(folders[i].name),
        trailing: const Icon(Icons.chevron_right),
        onTap: () => _open(folders[i]),
      ),
    );
  }
}
