import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:math';

import 'package:flutter/foundation.dart';

import '../api/client.dart';
import '../api/notes_api.dart';
import 'attachments.dart';
import 'links.dart';

/// A note on the phone: its text is in a file of its own, the rest here.
class LocalNote {
  LocalNote({
    required this.key,
    this.id,
    this.notebook = '',
    required this.title,
    this.ext = '.md',
    this.titleEditable = true,
    this.stem,
    this.tags = const [],
    this.snippet = '',
    required this.mtime,
    this.version = 0,
  });

  /// Stays the same for the note's life here, before and after the server
  /// knows it.
  final String key;

  /// The server's id; null until the note is created there.
  String? id;
  String notebook;
  String title;
  String ext;

  /// False when the title comes from front matter rather than the file
  /// name, so renaming the file wouldn't change it.
  bool titleEditable;

  /// The file name without extension, as the server has it, when the title
  /// comes from front matter (else the file is named after the title).
  String? stem;
  List<String> tags;
  String snippet;
  DateTime mtime;

  /// The server version the text here is based on.
  int version;

  /// Changed here and not yet saved on the server.
  bool dirty = false;
  bool renamed = false;
  bool deleted = false;

  /// Counts local edits, so a sync knows whether the user typed while it
  /// was saving.
  int rev = 0;

  bool get pending => id == null || dirty || renamed || deleted;

  /// The file's path under Notes: "Work/Plan.md".
  String get path => '${notebook.isEmpty ? '' : '$notebook/'}${titleEditable ? title : (stem ?? title)}$ext';

  Map<String, dynamic> toJson() => {
        'key': key,
        'id': id,
        'notebook': notebook,
        'title': title,
        'ext': ext,
        'title_editable': titleEditable,
        if (stem != null) 'stem': stem,
        'tags': tags,
        'snippet': snippet,
        'mtime_ms': mtime.millisecondsSinceEpoch,
        'version': version,
        'dirty': dirty,
        'renamed': renamed,
        'deleted': deleted,
      };

  factory LocalNote.fromJson(Map<String, dynamic> j) => LocalNote(
        key: j['key'] as String,
        id: j['id'] as String?,
        notebook: j['notebook'] as String? ?? '',
        title: j['title'] as String? ?? '',
        ext: j['ext'] as String? ?? '.md',
        titleEditable: j['title_editable'] as bool? ?? true,
        stem: j['stem'] as String?,
        tags: [for (final t in (j['tags'] as List? ?? const [])) t as String],
        snippet: j['snippet'] as String? ?? '',
        mtime: DateTime.fromMillisecondsSinceEpoch((j['mtime_ms'] as num?)?.toInt() ?? 0),
        version: (j['version'] as num?)?.toInt() ?? 0,
      )
        ..dirty = j['dirty'] as bool? ?? false
        ..renamed = j['renamed'] as bool? ?? false
        ..deleted = j['deleted'] as bool? ?? false;
}

/// Notes kept on the phone, so they can be read and edited offline, and
/// synced with the server's `Notes/` folder (docs/ARCHITECTURE.md, Notes in
/// the mobile app).
///
/// Edits are saved here at once. A sync first sends what changed here, each
/// write conditional on the version it was based on, then fetches what
/// changed on the server. A note changed on both sides keeps the server's
/// text, and this phone's becomes a copy, "Title (conflict 2026-12-06
/// 14.24)", as the web app's Keep both does: no text is ever lost.
class NotesStore extends ChangeNotifier {
  NotesStore(this.api, this.dir, {this.conflictTitle = defaultConflictTitle});

  final NotesApi api;

  /// Images the notes link to, for the preview.
  late final NoteAttachments attachments = NoteAttachments(api);

  /// Where the notes are kept.
  final Directory dir;

  /// The title of the copy made when a note changed on both sides; the
  /// notes page sets it in the user's language.
  String Function(String title, DateTime at) conflictTitle;

  final Map<String, LocalNote> _notes = {};
  final Map<String, String> _text = {};
  List<String> _serverNotebooks = [];

  bool loaded = false;
  bool syncing = false;
  DateTime? lastSync;

  /// Why the last sync failed; null if it didn't.
  ApiException? lastError;

  /// The key of a note whose text a sync replaced, for an open editor.
  final StreamController<String> _replaced = StreamController.broadcast();
  Stream<String> get replaced => _replaced.stream;

  Future<void>? _sync;
  bool _again = false;
  Timer? _saveTimer;
  Timer? _syncTimer;
  bool _disposed = false;

  static String defaultConflictTitle(String title, DateTime d) => '$title (conflict ${conflictDate(d)})';

  /// "2026-12-06 14.24", as the web app writes it (no colons: they're not
  /// allowed in file names everywhere).
  static String conflictDate(DateTime d) {
    String two(int n) => n.toString().padLeft(2, '0');
    return '${d.year}-${two(d.month)}-${two(d.day)} ${two(d.hour)}.${two(d.minute)}';
  }

  File get _index => File('${dir.path}/index.json');
  File _file(String key) => File('${dir.path}/text/$key.md');

  // ---- Reading ------------------------------------------------------------

  /// The notes to show, newest change first.
  List<LocalNote> get notes =>
      _notes.values.where((n) => !n.deleted).toList()..sort((a, b) => b.mtime.compareTo(a.mtime));

  LocalNote? note(String key) => _notes[key];

  String text(String key) => _text[key] ?? '';

  /// Notebooks with notes, and those the server has without.
  List<String> get notebooks {
    final s = {..._serverNotebooks, for (final n in _notes.values) if (!n.deleted && n.notebook.isNotEmpty) n.notebook};
    return s.toList()..sort((a, b) => a.toLowerCase().compareTo(b.toLowerCase()));
  }

  // ---- Links between notes (links.dart) ------------------------------------

  List<LinkTarget<LocalNote>> get _targets =>
      [for (final n in notes) LinkTarget(n, path: n.path, notebook: n.notebook, title: n.title)];

  /// The note a link key finds from a note in [notebook]; null if there's
  /// none (yet).
  LocalNote? linkedNote(String key, String notebook) => resolveLink(key, notebook, _targets)?.note;

  /// What to write between [[ ]] in a note in [notebook] to link to [to].
  String wikiTargetFor(LocalNote to, String notebook) {
    final all = _targets;
    final t = all.firstWhere((x) => identical(x.note, to));
    return wikiTarget(t, notebook, all);
  }

  /// The link keys in each note, kept while its text and path stay the same.
  final Map<String, (String, String, List<String>)> _keys = {};

  List<String> _linkKeysOf(LocalNote n) {
    final text = this.text(n.key), path = n.path;
    final cached = _keys[n.key];
    if (cached != null && identical(cached.$1, text) && cached.$2 == path) return cached.$3;
    final keys = linkKeys(stripFrontMatterText(text), path);
    _keys[n.key] = (text, path, keys);
    return keys;
  }

  /// The notes that link to [target], newest first.
  List<LocalNote> linkedFrom(LocalNote target) {
    final all = _targets;
    return [
      for (final n in notes)
        if (!identical(n, target) &&
            _linkKeysOf(n).any((k) => identical(resolveLink(k, n.notebook, all)?.note, target)))
          n
    ];
  }

  /// The text after front matter.
  static String stripFrontMatterText(String text) {
    final m = RegExp(r'^\uFEFF?---[ \t]*\r?\n[\s\S]*?\r?\n(?:---|\.\.\.)[ \t]*(?:\r?\n|$)').firstMatch(text);
    return m == null ? text : text.substring(m.end);
  }

  /// Notes with changes not on the server yet.
  int get pendingCount => _notes.values.where((n) => n.pending).length;

  /// Notes in [notebook] (null: all) with every word of [query] in their
  /// title or text, accents and case ignored.
  List<LocalNote> search(String query, {String? notebook}) {
    final words = fold(query).split(RegExp(r'\s+')).where((w) => w.isNotEmpty).toList();
    return [
      for (final n in notes)
        if ((notebook == null || n.notebook == notebook || n.notebook.startsWith('$notebook/')) &&
            (words.isEmpty || _matches(n, words)))
          n
    ];
  }

  bool _matches(LocalNote n, List<String> words) {
    final hay = fold('${n.title}\n${n.tags.join(' ')}\n${text(n.key)}');
    return words.every(hay.contains);
  }

  static const _accents = {
    'à': 'a', 'á': 'a', 'â': 'a', 'ä': 'a', 'ã': 'a', 'å': 'a', 'è': 'e', 'é': 'e', 'ê': 'e', 'ë': 'e', //
    'ì': 'i', 'í': 'i', 'î': 'i', 'ï': 'i', 'ò': 'o', 'ó': 'o', 'ô': 'o', 'ö': 'o', 'õ': 'o', 'ù': 'u',
    'ú': 'u', 'û': 'u', 'ü': 'u', 'ñ': 'n', 'ç': 'c', 'ß': 'ss',
  };

  /// Lower case without accents.
  @visibleForTesting
  static String fold(String s) {
    final b = StringBuffer();
    for (final ch in s.toLowerCase().split('')) {
      b.write(_accents[ch] ?? ch);
    }
    return b.toString();
  }

  // ---- Loading and saving here -------------------------------------------

  Future<void> load() async {
    try {
      final j = jsonDecode(await _index.readAsString()) as Map<String, dynamic>;
      for (final n in (j['notes'] as List)) {
        final note = LocalNote.fromJson(n as Map<String, dynamic>);
        _notes[note.key] = note;
        final f = _file(note.key);
        _text[note.key] = f.existsSync() ? await f.readAsString() : '';
      }
      _serverNotebooks = [for (final n in (j['notebooks'] as List? ?? const [])) n as String];
      final at = j['last_sync_ms'] as num?;
      if (at != null) lastSync = DateTime.fromMillisecondsSinceEpoch(at.toInt());
    } on PathNotFoundException {
      // Nothing synced yet.
    } catch (e) {
      debugPrint('notes index: $e');
    }
    loaded = true;
    _notify();
  }

  Future<void> _saveIndex() async {
    await dir.create(recursive: true);
    final tmp = File('${_index.path}.tmp');
    await tmp.writeAsString(jsonEncode({
      'notes': [for (final n in _notes.values) n.toJson()],
      'notebooks': _serverNotebooks,
      'last_sync_ms': lastSync?.millisecondsSinceEpoch,
    }));
    await tmp.rename(_index.path);
  }

  void _saveIndexSoon() {
    _saveTimer?.cancel();
    _saveTimer = Timer(const Duration(milliseconds: 300), () => _saveIndex().ignore());
  }

  Future<void> _writeText(String key, String text) async {
    final f = _file(key);
    await f.parent.create(recursive: true);
    final tmp = File('${f.path}.tmp');
    await tmp.writeAsString(text, flush: true);
    await tmp.rename(f.path);
  }

  // ---- Changes made here --------------------------------------------------

  static final _rand = Random.secure();
  static String _newKey() => 'n${DateTime.now().microsecondsSinceEpoch}${_rand.nextInt(1 << 30)}';

  /// A new, empty note in [notebook], not on the server until it syncs.
  Future<LocalNote> create(String notebook, String title) async {
    final n = LocalNote(key: _newKey(), notebook: notebook, title: title, mtime: DateTime.now())..dirty = true;
    _notes[n.key] = n;
    _text[n.key] = '';
    await _writeText(n.key, '');
    await _saveIndex();
    _notify();
    return n;
  }

  /// Saves the note's text here, and syncs it a moment later.
  Future<void> setText(String key, String text) async {
    final n = _notes[key];
    if (n == null || _text[key] == text) return;
    _text[key] = text;
    n
      ..dirty = true
      ..rev += 1
      ..mtime = DateTime.now()
      ..snippet = snippetOf(text);
    await _writeText(key, text);
    _saveIndexSoon();
    _notify();
    syncSoon();
  }

  Future<void> setTitle(String key, String title) async {
    final n = _notes[key];
    title = title.trim();
    if (n == null || title.isEmpty || title == n.title) return;
    n
      ..title = title
      ..renamed = n.id != null
      ..rev += 1
      ..mtime = DateTime.now();
    _saveIndexSoon();
    _notify();
    syncSoon();
  }

  /// Moves the note to the trash (on the server at the next sync); a note
  /// the server never had is just dropped.
  Future<void> delete(String key) async {
    final n = _notes[key];
    if (n == null) return;
    if (n.id == null) {
      _drop(key);
    } else {
      n.deleted = true;
    }
    await _saveIndex();
    _notify();
    syncSoon();
  }

  void _drop(String key) {
    _notes.remove(key);
    _text.remove(key);
    final f = _file(key);
    if (f.existsSync()) f.deleteSync();
  }

  /// The note's text without front matter and Markdown marks, shortened.
  static String snippetOf(String text) {
    var t = text;
    if (t.startsWith('---\n')) {
      final end = t.indexOf('\n---', 4);
      if (end > 0) t = t.substring(end + 4);
    }
    // Table rows read as their cells' text; the |---|---| row has none.
    t = t.split('\n').map((line) {
      final l = line.trim();
      if (!l.startsWith('|')) return line;
      if (l.replaceAll(RegExp(r'[|:\-\s]'), '').isEmpty) return '';
      return l.split('|').map((c) => c.trim()).where((c) => c.isNotEmpty).join(' ');
    }).join('\n');
    t = t.replaceAll(RegExp(r'^\s*(#{1,6}|>|[-*+]|\d+\.)\s+(\[[ xX]\]\s+)?', multiLine: true), '');
    // [[Plan|the plan]] reads "the plan"; ![[embeds]] and images go; links
    // read as their text.
    t = t.replaceAllMapped(RegExp(r'(!?)\[\[(?:[^\[\]|\n]*\|)?([^\[\]|\n]*)\]\]'), (m) => m[1]!.isEmpty ? m[2]! : '');
    t = t.replaceAll(RegExp(r'!\[[^\]]*\]\([^)]*\)'), '');
    t = t.replaceAllMapped(RegExp(r'\[([^\]]*)\]\([^)]*\)'), (m) => m[1]!);
    t = t.replaceAll(RegExp(r'[*_`]'), '').replaceAll(RegExp(r'\s+'), ' ').trim();
    return t.length > 160 ? '${t.substring(0, 160)}…' : t;
  }

  // ---- Sync ---------------------------------------------------------------

  /// Syncs a couple of seconds from now, after typing pauses.
  void syncSoon({Duration delay = const Duration(seconds: 2)}) {
    _syncTimer?.cancel();
    _syncTimer = Timer(delay, () => sync().ignore());
  }

  /// Syncs now; a sync asked for while one runs follows it.
  Future<void> sync() {
    if (_sync != null) {
      _again = true;
      return _sync!;
    }
    return _sync = () async {
      try {
        do {
          _again = false;
          await _syncOnce();
        } while (_again && !_disposed);
      } finally {
        _sync = null;
      }
    }();
  }

  Future<void> _syncOnce() async {
    syncing = true;
    _notify();
    try {
      await _push();
      await _pull();
      lastError = null;
      lastSync = DateTime.now();
    } on ApiException catch (e) {
      lastError = e;
    } finally {
      syncing = false;
      if (!_disposed) {
        await _saveIndex();
        _notify();
      }
    }
  }

  Future<void> _push() async {
    for (final n in _notes.values.toList()) {
      if (_disposed) return;
      if (n.deleted) {
        await _pushDelete(n);
      } else if (n.id == null) {
        await _pushCreate(n);
      } else {
        if (n.dirty) await _pushText(n);
        if (n.renamed && n.id != null) await _pushTitle(n);
      }
    }
  }

  Future<void> _pushCreate(LocalNote n) async {
    final rev = n.rev;
    final title = n.title;
    final m = await api.create(n.notebook, title, text(n.key));
    n
      ..id = m.id
      ..version = m.version;
    // The server may have added " 2"; a title changed meanwhile is a rename.
    n.renamed = n.title != title;
    if (n.rev == rev) n.dirty = false;
    _applyMeta(n, m, keepTitle: n.renamed);
  }

  Future<void> _pushText(LocalNote n) async {
    final rev = n.rev;
    final text = this.text(n.key);
    try {
      final m = await api.save(n.id!, n.version, text);
      n.version = m.version;
      if (n.rev == rev) n.dirty = false;
      _applyMeta(n, m, keepTitle: n.renamed);
    } on ApiException catch (e) {
      if (e.code == 'version_conflict') {
        // Changed on the server too: this text becomes a copy, and the
        // note takes the server's.
        final copy = await api.create(n.notebook, conflictTitle(n.title, DateTime.now()), text);
        await _adopt(copy, text);
        await _fetch(n.id!, into: n, force: true);
      } else if (e.code == 'not_found') {
        // Deleted on the server: keep this text as a new note.
        n
          ..id = null
          ..renamed = false;
        await _pushCreate(n);
      } else {
        rethrow;
      }
    }
  }

  Future<void> _pushTitle(LocalNote n) async {
    try {
      n.version = await api.rename(n.id!, n.version, '${n.title}${n.ext}');
      n.renamed = false;
    } on ApiException catch (e) {
      switch (e.code) {
        case 'version_conflict':
          return; // the pull brings the new version; renamed next time
        case 'name_taken' || 'invalid_name' || 'not_found':
          n.renamed = false; // the pull restores the server's title
          lastError = e;
        default:
          rethrow;
      }
    }
  }

  Future<void> _pushDelete(LocalNote n) async {
    try {
      await api.trash(n.id!, n.version);
      _drop(n.key);
    } on ApiException catch (e) {
      if (e.code == 'not_found') {
        _drop(n.key);
      } else if (e.code == 'version_conflict') {
        n.deleted = false; // changed on the server meanwhile: keep it
      } else {
        rethrow;
      }
    }
  }

  Future<void> _pull() async {
    final server = await api.list();
    try {
      _serverNotebooks = await api.notebooks();
    } on ApiException catch (e) {
      debugPrint('notebooks: $e');
    }
    final byId = {for (final m in server) m.id: m};
    final local = {for (final n in _notes.values) if (n.id != null) n.id!: n};

    // Gone from the server (trashed, or moved out of Notes).
    for (final n in local.values) {
      if (byId.containsKey(n.id)) continue;
      if (n.dirty || n.renamed) {
        n
          ..id = null
          ..renamed = false
          ..dirty = true; // created again at the next sync
        _again = true;
      } else {
        _drop(n.key);
      }
    }

    final fetch = <(String, LocalNote?)>[];
    for (final m in server) {
      final n = local[m.id];
      if (n == null) {
        fetch.add((m.id, null));
      } else if (!n.dirty && !n.deleted && m.version != n.version) {
        fetch.add((m.id, n));
      } else if (!n.dirty) {
        _applyMeta(n, m, keepTitle: n.renamed);
      }
    }
    // A few at a time.
    var i = 0;
    Future<void> worker() async {
      while (i < fetch.length && !_disposed) {
        final (id, n) = fetch[i++];
        await _fetch(id, into: n);
      }
    }

    await Future.wait([for (var w = 0; w < 4; w++) worker()]);
  }

  /// Fetches a note's text from the server into [into], or a new note;
  /// leaves alone a note edited meanwhile unless [force].
  Future<void> _fetch(String id, {LocalNote? into, bool force = false}) async {
    final rev = into?.rev;
    final NoteMeta m;
    final String content;
    try {
      (m, content) = await api.get(id);
    } on ApiException catch (e) {
      if (e.code == 'not_found') return;
      rethrow;
    }
    if (into == null) {
      await _adopt(m, content);
      return;
    }
    if (!force && into.rev != rev) return; // typed meanwhile: a conflict next time
    into
      ..version = m.version
      ..dirty = false
      ..renamed = false
      ..mtime = m.mtime;
    _applyMeta(into, m);
    _text[into.key] = content;
    await _writeText(into.key, content);
    _replaced.add(into.key);
  }

  Future<void> _adopt(NoteMeta m, String content) async {
    final n = LocalNote(key: _newKey(), id: m.id, title: m.title, mtime: m.mtime, version: m.version);
    _applyMeta(n, m);
    _notes[n.key] = n;
    _text[n.key] = content;
    await _writeText(n.key, content);
  }

  void _applyMeta(LocalNote n, NoteMeta m, {bool keepTitle = false}) {
    n
      ..notebook = m.notebook
      ..ext = _ext(m.path)
      ..tags = m.tags
      ..snippet = m.snippet
      ..titleEditable = _stem(m.path) == m.title
      ..stem = _stem(m.path);
    if (!keepTitle) n.title = m.title;
  }

  static String _base(String path) => path.substring(path.lastIndexOf('/') + 1);
  static String _ext(String path) {
    final b = _base(path);
    final dot = b.lastIndexOf('.');
    return dot > 0 ? b.substring(dot) : '.md';
  }

  static String _stem(String path) {
    final b = _base(path);
    final dot = b.lastIndexOf('.');
    return dot > 0 ? b.substring(0, dot) : b;
  }

  /// Deletes everything kept here (signing out).
  Future<void> wipe() async {
    _disposed = true;
    _syncTimer?.cancel();
    _saveTimer?.cancel();
    if (dir.existsSync()) await dir.delete(recursive: true);
  }

  void _notify() {
    if (!_disposed) notifyListeners();
  }

  @override
  void dispose() {
    _disposed = true;
    _syncTimer?.cancel();
    _saveTimer?.cancel();
    _replaced.close();
    super.dispose();
  }
}
