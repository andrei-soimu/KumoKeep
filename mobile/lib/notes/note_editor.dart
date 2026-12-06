import 'dart:async';
import 'dart:io';

import 'package:file_picker/file_picker.dart';
import 'package:material_ui/material_ui.dart';

import '../api/client.dart';
import '../l10n/gen/app_localizations.dart';
import '../ui/format.dart';
import 'notes_page.dart' show NotesSyncButton, confirmDeleteNote;
import 'links.dart';
import 'markdown_view.dart';
import 'notes_store.dart';

/// Edits a note's title and Markdown. Every change is kept on the phone at
/// once and synced when typing pauses.
class NoteEditor extends StatefulWidget {
  const NoteEditor({super.key, required this.store, required this.noteKey, this.isNew = false, this.titled = false});

  final NotesStore store;
  final String noteKey;

  /// Just created: the title is selected, and an untouched note is dropped
  /// on leaving.
  final bool isNew;

  /// A new note whose title is already right (made from a link): the cursor
  /// starts in the text.
  final bool titled;

  @override
  State<NoteEditor> createState() => _NoteEditorState();
}

class _NoteEditorState extends State<NoteEditor> {
  late final _title = TextEditingController(text: _note?.title ?? '');
  late final _text = TextEditingController(text: widget.store.text(widget.noteKey));
  final _titleFocus = FocusNode();
  final _textFocus = FocusNode();
  Timer? _typing;

  /// Showing the rendered Markdown; existing notes open this way.
  late bool _preview = !widget.isNew && _text.text.trim().isNotEmpty;
  StreamSubscription<String>? _replaced;
  bool _gone = false;
  bool _addingImage = false;

  LocalNote? get _note => widget.store.note(widget.noteKey);

  @override
  void initState() {
    super.initState();
    if (widget.isNew && widget.titled) {
      _textFocus.requestFocus();
    } else if (widget.isNew) {
      _titleFocus.requestFocus();
      _title.selection = TextSelection(baseOffset: 0, extentOffset: _title.text.length);
    }
    _titleFocus.addListener(() {
      if (!_titleFocus.hasFocus) _saveTitle();
    });
    _replaced = widget.store.replaced.where((k) => k == widget.noteKey).listen((_) => _reload());
    widget.store.addListener(_storeChanged);
  }

  @override
  void dispose() {
    widget.store.removeListener(_storeChanged);
    _replaced?.cancel();
    _typing?.cancel();
    _title.dispose();
    _text.dispose();
    _titleFocus.dispose();
    _textFocus.dispose();
    super.dispose();
  }

  /// The sync brought the server's text (changed elsewhere, or a conflict:
  /// then this phone's text is in a copy).
  void _reload() {
    final text = widget.store.text(widget.noteKey);
    if (_text.text != text) {
      _text.value = TextEditingValue(text: text, selection: TextSelection.collapsed(offset: text.length));
      if (_preview) setState(() {});
    }
    final title = _note?.title ?? '';
    if (!_titleFocus.hasFocus && _title.text != title) _title.text = title;
  }

  /// Deleted elsewhere while open.
  void _storeChanged() {
    if (_note == null && !_gone && mounted) {
      _gone = true;
      final l = AppLocalizations.of(context);
      Navigator.of(context).pop();
      ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(l.noteDeletedElsewhere)));
    } else if (mounted) {
      setState(() {});
    }
  }

  void _onTyping(String _) {
    _typing?.cancel();
    _typing = Timer(const Duration(milliseconds: 400), _saveText);
    // Typing "[[" (not "![[") opens the note picker.
    final v = _text.value;
    final at = v.selection.baseOffset;
    if (at >= 2 && v.text.substring(at - 2, at) == '[[' && (at < 3 || !'![' .contains(v.text[at - 3]))) {
      _pickLink(brackets: true);
    }
  }

  /// Picks a note and links to it at the cursor: [[Title]], or [[Notebook/Title]]
  /// when the title would find another note.
  Future<void> _pickLink({bool brackets = false}) async {
    final n = _note;
    if (n == null) return;
    final query = ValueNotifier('');
    // A note, or the text typed when it isn't one (yet).
    final picked = await showModalBottomSheet<Object>(
      context: context,
      isScrollControlled: true,
      showDragHandle: true,
      builder: (_) => _NotePicker(store: widget.store, exclude: n.key, query: query),
    );
    if (!mounted) return;
    final String insert;
    if (picked is LocalNote) {
      final target = widget.store.wikiTargetFor(picked, n.notebook);
      insert = brackets ? '$target]]' : '[[$target]]';
    } else if (picked is String) {
      insert = brackets ? '$picked]]' : '[[$picked]]';
    } else if (brackets && query.value.isNotEmpty) {
      insert = query.value; // dismissed after a typed "[[": keep what was typed
    } else {
      return;
    }
    if (_preview) setState(() => _preview = false);
    final v = _text.value;
    final sel = v.selection.isValid ? v.selection : TextSelection.collapsed(offset: v.text.length);
    final text = v.text.replaceRange(sel.start, sel.end, insert);
    _text.value = TextEditingValue(text: text, selection: TextSelection.collapsed(offset: sel.start + insert.length));
    await _saveText();
    _textFocus.requestFocus();
  }

  /// Opens the note a link finds, or makes it: in this note's notebook, or
  /// at the path the link gives.
  Future<void> _openLink(String key, String target) async {
    final n = _note;
    if (n == null) return;
    await _saveText();
    var to = widget.store.linkedNote(key, n.notebook);
    var isNew = false;
    if (to == null) {
      final where = newNoteFor(target, n.notebook);
      if (where.title.isEmpty) return;
      to = await widget.store.create(where.notebook, where.title);
      isNew = true;
    }
    if (!mounted) return;
    await Navigator.of(context).push(MaterialPageRoute(
      builder: (_) => NoteEditor(store: widget.store, noteKey: to!.key, isNew: isNew, titled: isNew),
    ));
    if (mounted) setState(() {}); // a note may have been made
  }

  Future<void> _saveText() async {
    _typing?.cancel();
    await widget.store.setText(widget.noteKey, _text.text);
  }

  Future<void> _saveTitle() async {
    final t = _title.text.trim();
    if (t.isEmpty) {
      _title.text = _note?.title ?? '';
      return;
    }
    await widget.store.setTitle(widget.noteKey, t);
  }

  Future<void> _leave() async {
    await _saveText();
    await _saveTitle();
    final n = _note;
    // A new note left empty isn't kept.
    if (widget.isNew && n != null && n.id == null && _text.text.trim().isEmpty) {
      await widget.store.delete(n.key);
    }
  }

  void _togglePreview() {
    if (!_preview) _saveText();
    setState(() => _preview = !_preview);
    if (!_preview) _textFocus.requestFocus();
  }

  Widget _previewBody(AppLocalizations l) {
    final id = _note?.id;
    if (_text.text.trim().isEmpty) {
      return Center(
        child: TextButton.icon(
          onPressed: _togglePreview,
          icon: const Icon(Icons.edit_outlined),
          label: Text(l.editNote),
        ),
      );
    }
    final n = _note;
    return SingleChildScrollView(
      padding: const EdgeInsets.fromLTRB(16, 16, 16, 32),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          MarkdownView(
            markdown: _text.text,
            loadImage: id == null ? null : (src) => widget.store.attachments.get(id, src),
            noteLinks: n == null
                ? null
                : NoteLinks(
                    path: n.path,
                    exists: (key) => widget.store.linkedNote(key, n.notebook) != null,
                    open: _openLink,
                  ),
          ),
          if (n != null) _linkedFrom(l, n),
        ],
      ),
    );
  }

  /// The notes that link to this one.
  Widget _linkedFrom(AppLocalizations l, LocalNote n) {
    final from = widget.store.linkedFrom(n);
    if (from.isEmpty) return const SizedBox.shrink();
    final t = Theme.of(context);
    return Padding(
      padding: const EdgeInsets.only(top: 24),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          const Divider(),
          Padding(
            padding: const EdgeInsets.symmetric(vertical: 8),
            child: Text(l.linkedFrom, style: t.textTheme.labelLarge?.copyWith(color: t.colorScheme.onSurfaceVariant)),
          ),
          Wrap(
            spacing: 8,
            runSpacing: 4,
            children: [
              for (final f in from)
                ActionChip(
                  avatar: const Icon(Icons.description_outlined, size: 18),
                  label: Text(f.title),
                  onPressed: () => Navigator.of(context).push(MaterialPageRoute(
                    builder: (_) => NoteEditor(store: widget.store, noteKey: f.key),
                  )),
                ),
            ],
          ),
        ],
      ),
    );
  }

  /// Picks images, saves them next to the note on the server and links them
  /// where the cursor is (or at the end), each on its own line. Needs a
  /// connection, and the note on the server: a new note is synced first.
  Future<void> _addImages() async {
    final l = AppLocalizations.of(context);
    final messenger = ScaffoldMessenger.of(context);
    final picked = await FilePicker.pickFiles(type: FileType.image);
    if (picked.isEmpty || !mounted) return;
    setState(() => _addingImage = true);
    try {
      await _saveText();
      var id = _note?.id;
      if (id == null) {
        await widget.store.sync();
        id = _note?.id;
      }
      if (id == null) {
        messenger.showSnackBar(SnackBar(content: Text(l.imageNeedsSync)));
        return;
      }
      final links = <String>[];
      for (final f in picked) {
        try {
          final bytes = await f.readAsBytes();
          final a = await widget.store.api.addImage(id, bytes, _imageName(l, f.name));
          links.add('![${a.alt.replaceAll(RegExp(r'[\[\]]'), '')}](${a.link})');
        } on ApiException catch (e) {
          messenger.showSnackBar(SnackBar(content: Text(errorText(l, e))));
        } finally {
          if (f.path != null) File(f.path!).delete().ignore(); // the picker's copy
        }
      }
      if (links.isEmpty || !mounted) return;
      _insertBlock(links.join('\n'));
      await _saveText();
      if (_preview) setState(() {});
    } finally {
      if (mounted) setState(() => _addingImage = false);
    }
  }

  /// Android's photo picker names files by their media id ("43.jpg"): name
  /// those after the time instead.
  static String _imageName(AppLocalizations l, String name) {
    final dot = name.lastIndexOf('.');
    final base = dot > 0 ? name.substring(0, dot) : name;
    if (!RegExp(r'^\d*$').hasMatch(base)) return name;
    final now = DateTime.now();
    String p(int x) => x.toString().padLeft(2, '0');
    final when = '${now.year}-${p(now.month)}-${p(now.day)} ${p(now.hour)}.${p(now.minute)}.${p(now.second)}';
    return '${l.imageFileName(when)}${dot > 0 ? name.substring(dot) : ''}';
  }

  /// Puts [block] at the cursor on lines of its own.
  void _insertBlock(String block) {
    final v = _text.value;
    final text = v.text;
    final sel = v.selection.isValid ? v.selection : TextSelection.collapsed(offset: text.length);
    final before = text.substring(0, sel.start);
    final after = text.substring(sel.end);
    final insert = '${before.isNotEmpty && !before.endsWith('\n') ? '\n' : ''}$block${after.startsWith('\n') ? '' : '\n'}';
    _text.value = TextEditingValue(
      text: before + insert + after,
      selection: TextSelection.collapsed(offset: before.length + insert.length),
    );
  }

  Future<void> _delete() async {
    final n = _note;
    if (n == null || !await confirmDeleteNote(context, n)) return;
    _gone = true;
    await widget.store.delete(n.key);
    if (mounted) Navigator.of(context).pop();
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final n = _note;
    final t = Theme.of(context).textTheme;
    return PopScope(
      onPopInvokedWithResult: (didPop, _) {
        if (didPop && !_gone) {
          _gone = true; // leaving: dropping an empty new note mustn't pop again
          _leave();
        }
      },
      child: Scaffold(
        appBar: AppBar(
          title: Text(n?.notebook.isNotEmpty == true ? n!.notebook : l.notesTitle, style: t.titleMedium),
          actions: [
            IconButton(
              tooltip: _preview ? l.editNote : l.previewNote,
              icon: Icon(_preview ? Icons.edit_outlined : Icons.visibility_outlined),
              onPressed: _togglePreview,
            ),
            IconButton(
              tooltip: l.linkToNote,
              icon: const Icon(Icons.link),
              onPressed: _pickLink,
            ),
            IconButton(
              tooltip: l.addImage,
              icon: const Icon(Icons.add_photo_alternate_outlined),
              onPressed: _addingImage ? null : _addImages,
            ),
            NotesSyncButton(store: widget.store),
            IconButton(tooltip: l.moveToTrash, icon: const Icon(Icons.delete_outline), onPressed: _delete),
          ],
        ),
        body: SafeArea(
          child: Column(
            children: [
              Padding(
                padding: const EdgeInsets.fromLTRB(16, 0, 16, 0),
                child: TextField(
                  controller: _title,
                  focusNode: _titleFocus,
                  readOnly: n?.titleEditable == false,
                  style: t.headlineSmall,
                  decoration: InputDecoration(border: InputBorder.none, hintText: l.titleLabel),
                  textInputAction: TextInputAction.next,
                  onSubmitted: (_) => _textFocus.requestFocus(),
                  maxLines: 1,
                ),
              ),
              if (n != null && n.tags.isNotEmpty)
                Padding(
                  padding: const EdgeInsets.symmetric(horizontal: 16),
                  child: Align(
                    alignment: AlignmentDirectional.centerStart,
                    child: Wrap(
                      spacing: 6,
                      children: [
                        for (final tag in n.tags) Chip(label: Text('#$tag'), visualDensity: VisualDensity.compact),
                      ],
                    ),
                  ),
                ),
              if (_addingImage)
                Semantics(label: l.addingImage, child: const LinearProgressIndicator(minHeight: 2))
              else
                const Divider(height: 1),
              Expanded(
                child: _preview
                    ? _previewBody(l)
                    : TextField(
                        controller: _text,
                        focusNode: _textFocus,
                        onChanged: _onTyping,
                        maxLines: null,
                        expands: true,
                        textAlignVertical: TextAlignVertical.top,
                        keyboardType: TextInputType.multiline,
                        style: t.bodyLarge?.copyWith(height: 1.4),
                        decoration: InputDecoration(
                          border: InputBorder.none,
                          contentPadding: const EdgeInsets.all(16),
                          hintText: l.noteHint,
                        ),
                      ),
              ),
            ],
          ),
        ),
      ),
    );
  }
}

/// A searchable list of the other notes, to link to one.
class _NotePicker extends StatefulWidget {
  const _NotePicker({required this.store, required this.exclude, required this.query});

  final NotesStore store;
  final String exclude;

  /// What is typed in the search box.
  final ValueNotifier<String> query;

  @override
  State<_NotePicker> createState() => _NotePickerState();
}

class _NotePickerState extends State<_NotePicker> {
  String _query = '';

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final notes = widget.store.search(_query).where((n) => n.key != widget.exclude).toList();
    final typed = _query.trim();
    return Padding(
      padding: EdgeInsets.only(bottom: MediaQuery.viewInsetsOf(context).bottom),
      child: ConstrainedBox(
        constraints: BoxConstraints(maxHeight: MediaQuery.sizeOf(context).height * 0.6),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 0, 16, 8),
              child: TextField(
                autofocus: true,
                decoration: InputDecoration(
                  hintText: l.findNote,
                  prefixIcon: const Icon(Icons.search),
                  border: const OutlineInputBorder(),
                ),
                onChanged: (v) {
                  widget.query.value = v;
                  // Typing the closing "]]" finishes the link as typed.
                  final end = v.indexOf(']]');
                  if (end >= 0) {
                    Navigator.pop(context, v.substring(0, end));
                  } else {
                    setState(() => _query = v);
                  }
                },
                onSubmitted: (_) {
                  if (notes.isNotEmpty) {
                    Navigator.pop(context, notes.first);
                  } else if (typed.isNotEmpty) {
                    Navigator.pop(context, typed);
                  }
                },
              ),
            ),
            Flexible(
              child: notes.isEmpty
                  ? typed.isEmpty
                      ? Padding(padding: const EdgeInsets.all(24), child: Text(l.noNotesFound))
                      : ListTile(
                          leading: const Icon(Icons.add_link),
                          title: Text(l.linkToNew(typed), maxLines: 1, overflow: TextOverflow.ellipsis),
                          onTap: () => Navigator.pop(context, typed),
                        )
                  : ListView(
                      shrinkWrap: true,
                      children: [
                        for (final n in notes)
                          ListTile(
                            leading: const Icon(Icons.description_outlined),
                            title: Text(n.title, maxLines: 1, overflow: TextOverflow.ellipsis),
                            subtitle: n.notebook.isEmpty ? null : Text(n.notebook),
                            onTap: () => Navigator.pop(context, n),
                          ),
                      ],
                    ),
            ),
          ],
        ),
      ),
    );
  }
}
