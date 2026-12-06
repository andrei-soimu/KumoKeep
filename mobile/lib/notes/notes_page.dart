import 'package:material_ui/material_ui.dart';

import '../auth/session.dart';
import '../files/account_sheet.dart';
import '../l10n/gen/app_localizations.dart';
import '../ui/format.dart';
import 'note_editor.dart';
import 'notes_store.dart';

/// The notes kept on the phone: search, notebooks, and a new note.
class NotesPage extends StatefulWidget {
  const NotesPage({super.key, required this.session});

  final Session session;

  @override
  State<NotesPage> createState() => _NotesPageState();
}

class _NotesPageState extends State<NotesPage> {
  final _query = TextEditingController();
  String? _notebook; // null: all

  NotesStore get _store => widget.session.notes!;

  @override
  void dispose() {
    _query.dispose();
    super.dispose();
  }

  Future<void> _open(LocalNote n, {bool isNew = false}) async {
    await Navigator.of(context).push(MaterialPageRoute(
      builder: (_) => NoteEditor(store: _store, noteKey: n.key, isNew: isNew),
    ));
  }

  Future<void> _new() async {
    final l = AppLocalizations.of(context);
    final n = await _store.create(_notebook ?? '', l.untitledNote);
    if (mounted) await _open(n, isNew: true);
  }

  Future<void> _delete(LocalNote n) async {
    final l = AppLocalizations.of(context);
    final ok = await confirmDeleteNote(context, n);
    if (!ok) return;
    await _store.delete(n.key);
    if (mounted) {
      ScaffoldMessenger.of(context)
        ..hideCurrentSnackBar()
        ..showSnackBar(SnackBar(content: Text(l.movedToTrash(n.title))));
    }
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    _store.conflictTitle = (title, at) => l.noteConflictCopy(title, NotesStore.conflictDate(at));
    return ListenableBuilder(
      listenable: _store,
      builder: (context, _) => Scaffold(
        appBar: AppBar(
          title: Text(l.notesTitle),
          actions: [
            NotesSyncButton(store: _store),
            IconButton(
              tooltip: l.accountTitle,
              icon: const Icon(Icons.account_circle_outlined),
              onPressed: () => showAccountSheet(context, widget.session),
            ),
          ],
        ),
        floatingActionButton: FloatingActionButton(
          tooltip: l.newNote,
          onPressed: _store.loaded ? _new : null,
          child: const Icon(Icons.edit_outlined),
        ),
        body: !_store.loaded ? const Center(child: CircularProgressIndicator()) : _body(l),
      ),
    );
  }

  Widget _body(AppLocalizations l) {
    final notebooks = _store.notebooks;
    if (_notebook != null && !notebooks.contains(_notebook)) _notebook = null;
    final list = _store.search(_query.text, notebook: _notebook);
    final locale = Localizations.localeOf(context).toLanguageTag();
    final c = Theme.of(context).colorScheme;
    return RefreshIndicator(
      onRefresh: _store.sync,
      child: CustomScrollView(
        physics: const AlwaysScrollableScrollPhysics(),
        slivers: [
          SliverToBoxAdapter(
            child: Padding(
              padding: const EdgeInsets.fromLTRB(12, 4, 12, 4),
              child: SearchBar(
                controller: _query,
                hintText: l.searchNotes,
                leading: const Icon(Icons.search),
                elevation: const WidgetStatePropertyAll(0),
                trailing: [
                  if (_query.text.isNotEmpty)
                    IconButton(
                      tooltip: l.clearSearch,
                      icon: const Icon(Icons.close),
                      onPressed: () => setState(_query.clear),
                    ),
                ],
                onChanged: (_) => setState(() {}),
              ),
            ),
          ),
          if (notebooks.isNotEmpty)
            SliverToBoxAdapter(
              child: SizedBox(
                height: 48,
                child: ListView(
                  scrollDirection: Axis.horizontal,
                  padding: const EdgeInsets.symmetric(horizontal: 12),
                  children: [
                    for (final nb in [null, ...notebooks])
                      Padding(
                        padding: const EdgeInsets.only(right: 8),
                        child: ChoiceChip(
                          label: Text(nb ?? l.allNotes),
                          selected: _notebook == nb,
                          onSelected: (_) => setState(() => _notebook = nb),
                        ),
                      ),
                  ],
                ),
              ),
            ),
          if (list.isEmpty)
            SliverFillRemaining(
              hasScrollBody: false,
              child: Center(
                child: Padding(
                  padding: const EdgeInsets.all(32),
                  child: Column(mainAxisSize: MainAxisSize.min, children: [
                    Icon(Icons.sticky_note_2_outlined, size: 48, color: c.onSurfaceVariant),
                    const SizedBox(height: 12),
                    Text(_query.text.isEmpty ? l.noNotes : l.noNotesFound, textAlign: TextAlign.center),
                  ]),
                ),
              ),
            )
          else
            SliverList.builder(
              itemCount: list.length,
              itemBuilder: (context, i) {
                final n = list[i];
                return ListTile(
                  title: Text(n.title, maxLines: 1, overflow: TextOverflow.ellipsis),
                  subtitle: Text(
                    [if (_notebook == null && n.notebook.isNotEmpty) n.notebook, if (n.snippet.isNotEmpty) n.snippet]
                        .join(' · '),
                    maxLines: 2,
                    overflow: TextOverflow.ellipsis,
                  ),
                  trailing: Column(
                    mainAxisAlignment: MainAxisAlignment.center,
                    crossAxisAlignment: CrossAxisAlignment.end,
                    children: [
                      Text(formatDate(n.mtime, locale), style: Theme.of(context).textTheme.bodySmall),
                      if (n.pending)
                        Padding(
                          padding: const EdgeInsets.only(top: 4),
                          child: Icon(Icons.cloud_upload_outlined, size: 16, color: c.onSurfaceVariant,
                              semanticLabel: l.notSyncedYet),
                        ),
                    ],
                  ),
                  onTap: () => _open(n),
                  onLongPress: () => _delete(n),
                );
              },
            ),
          const SliverPadding(padding: EdgeInsets.only(bottom: 88)),
        ],
      ),
    );
  }
}

Future<bool> confirmDeleteNote(BuildContext context, LocalNote n) async {
  final l = AppLocalizations.of(context);
  return await showDialog<bool>(
        context: context,
        builder: (context) => AlertDialog(
          title: Text(l.trashConfirmTitle(n.title)),
          content: Text(l.trashConfirmBody),
          actions: [
            TextButton(onPressed: () => Navigator.pop(context, false), child: Text(l.cancelButton)),
            FilledButton(onPressed: () => Navigator.pop(context, true), child: Text(l.moveToTrash)),
          ],
        ),
      ) ??
      false;
}

/// Shows whether the notes are synced; tap to sync now.
class NotesSyncButton extends StatelessWidget {
  const NotesSyncButton({super.key, required this.store});

  final NotesStore store;

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    return ListenableBuilder(
      listenable: store,
      builder: (context, _) {
        final err = store.lastError;
        final pending = store.pendingCount;
        final String tip;
        final Widget icon;
        if (store.syncing) {
          tip = l.notesSyncing;
          icon = const SizedBox(width: 20, height: 20, child: CircularProgressIndicator(strokeWidth: 2));
        } else if (err != null) {
          tip = errorText(l, err);
          icon = Badge(isLabelVisible: pending > 0, label: Text('$pending'), child: const Icon(Icons.cloud_off_outlined));
        } else if (pending > 0) {
          tip = l.notesPending(pending);
          icon = Badge(label: Text('$pending'), child: const Icon(Icons.cloud_upload_outlined));
        } else {
          tip = l.notesSynced;
          icon = const Icon(Icons.cloud_done_outlined);
        }
        return IconButton(
          tooltip: tip,
          icon: icon,
          onPressed: () async {
            await store.sync();
            if (!context.mounted) return;
            final e = store.lastError;
            ScaffoldMessenger.of(context)
              ..hideCurrentSnackBar()
              ..showSnackBar(SnackBar(content: Text(e == null ? l.notesSynced : errorText(l, e))));
          },
        );
      },
    );
  }
}
