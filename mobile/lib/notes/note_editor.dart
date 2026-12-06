import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../l10n/gen/app_localizations.dart';
import 'notes_page.dart' show NotesSyncButton, confirmDeleteNote;
import 'markdown_view.dart';
import 'notes_store.dart';

/// Edits a note's title and Markdown. Every change is kept on the phone at
/// once and synced when typing pauses.
class NoteEditor extends StatefulWidget {
  const NoteEditor({super.key, required this.store, required this.noteKey, this.isNew = false});

  final NotesStore store;
  final String noteKey;

  /// Just created: the title is selected, and an untouched note is dropped
  /// on leaving.
  final bool isNew;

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

  LocalNote? get _note => widget.store.note(widget.noteKey);

  @override
  void initState() {
    super.initState();
    if (widget.isNew) {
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
    return SingleChildScrollView(
      padding: const EdgeInsets.fromLTRB(16, 16, 16, 32),
      child: MarkdownView(
        markdown: _text.text,
        loadImage: id == null ? null : (src) => widget.store.attachments.get(id, src),
      ),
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
