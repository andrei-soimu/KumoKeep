import 'dart:async';
import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:kumokeep/api/client.dart';
import 'package:kumokeep/api/notes_api.dart';
import 'package:kumokeep/notes/notes_store.dart';

/// The server's Notes folder, in memory.
class FakeNotes extends NotesApi {
  FakeNotes() : super(ApiClient(Uri.parse('https://kk.test'), userAgent: 'test'));

  final Map<String, ({String path, String text, int version})> files = {};
  var _next = 0;
  final calls = <String>[];

  /// Completes the next save when set, to type during a sync.
  Completer<void>? holdSave;

  NoteMeta _meta(String id) {
    final f = files[id]!;
    final slash = f.path.lastIndexOf('/');
    final name = f.path.substring(slash + 1);
    return NoteMeta(
        id: id,
        path: f.path,
        notebook: slash < 0 ? '' : f.path.substring(0, slash),
        title: name.substring(0, name.lastIndexOf('.')),
        tags: const [],
        snippet: '',
        mtime: DateTime(2026),
        version: f.version);
  }

  String add(String path, String text) {
    final id = 'id${++_next}';
    files[id] = (path: path, text: text, version: 1);
    return id;
  }

  void edit(String id, String text) {
    final f = files[id]!;
    files[id] = (path: f.path, text: text, version: f.version + 1);
  }

  ApiException _conflict(String id) =>
      ApiException('version_conflict', 'changed', status: 409, params: {'current_version': files[id]!.version});

  @override
  Future<List<NoteMeta>> list() async => [for (final id in files.keys) _meta(id)];

  @override
  Future<List<String>> notebooks() async => [];

  @override
  Future<(NoteMeta, String)> get(String id) async {
    if (!files.containsKey(id)) throw ApiException('not_found', 'gone', status: 404);
    return (_meta(id), files[id]!.text);
  }

  @override
  Future<NoteMeta> create(String notebook, String title, String content) async {
    calls.add('create $title');
    var name = title;
    for (var n = 2; files.values.any((f) => f.path == (notebook.isEmpty ? '$name.md' : '$notebook/$name.md')); n++) {
      name = '$title $n';
    }
    return _meta(add(notebook.isEmpty ? '$name.md' : '$notebook/$name.md', content));
  }

  @override
  Future<NoteMeta> save(String id, int version, String content) async {
    calls.add('save $id@$version');
    if (holdSave != null) await holdSave!.future;
    if (!files.containsKey(id)) throw ApiException('not_found', 'gone', status: 404);
    if (files[id]!.version != version) throw _conflict(id);
    edit(id, content);
    return _meta(id);
  }

  @override
  Future<int> rename(String id, int version, String name) async {
    calls.add('rename $id $name');
    final f = files[id]!;
    if (f.version != version) throw _conflict(id);
    final slash = f.path.lastIndexOf('/');
    files[id] = (path: '${f.path.substring(0, slash + 1)}$name', text: f.text, version: f.version + 1);
    return f.version + 1;
  }

  @override
  Future<void> trash(String id, int version) async {
    calls.add('trash $id');
    if (!files.containsKey(id)) throw ApiException('not_found', 'gone', status: 404);
    if (files[id]!.version != version) throw _conflict(id);
    files.remove(id);
  }
}

void main() {
  late Directory dir;
  late FakeNotes server;
  late NotesStore store;

  setUp(() async {
    dir = await Directory.systemTemp.createTemp('notes');
    server = FakeNotes();
    store = NotesStore(server, dir, conflictTitle: (t, _) => '$t (conflict)');
    await store.load();
  });
  tearDown(() async {
    store.dispose();
    await dir.delete(recursive: true);
  });

  LocalNote byTitle(String t) => store.notes.firstWhere((n) => n.title == t);

  test('fetches the notes, and keeps them for next time', () async {
    server.add('Shopping.md', '- milk');
    server.add('Work/Plan.md', '# Plan');
    await store.sync();
    expect(store.notes.map((n) => n.title), containsAll(['Shopping', 'Plan']));
    expect(store.text(byTitle('Plan').key), '# Plan');
    expect(byTitle('Plan').notebook, 'Work');
    expect(store.notebooks, ['Work']);

    final again = NotesStore(server, dir);
    await again.load();
    expect(again.text(again.notes.firstWhere((n) => n.title == 'Plan').key), '# Plan');
    expect(again.pendingCount, 0);
    again.dispose();
  });

  test('edits made offline are saved on the version they were based on', () async {
    final id = server.add('Shopping.md', '- milk');
    await store.sync();
    final n = byTitle('Shopping');
    await store.setText(n.key, '- milk\n- eggs');
    expect(store.pendingCount, 1);
    await store.sync();
    expect(server.calls, contains('save $id@1'));
    expect(server.files[id]!.text, '- milk\n- eggs');
    expect(store.pendingCount, 0);
  });

  test('a note changed on both sides keeps both texts', () async {
    final id = server.add('Plan.md', 'v1');
    await store.sync();
    final n = byTitle('Plan');
    await store.setText(n.key, 'phone');
    server.edit(id, 'web');
    await store.sync();
    expect(store.text(n.key), 'web');
    final copy = byTitle('Plan (conflict)');
    expect(store.text(copy.key), 'phone');
    expect(server.files.values.map((f) => f.text), containsAll(['web', 'phone']));
    expect(store.pendingCount, 0);
  });

  test('typing while a save is on its way stays to be saved', () async {
    final id = server.add('Plan.md', 'v1');
    await store.sync();
    final n = byTitle('Plan');
    await store.setText(n.key, 'a');
    server.holdSave = Completer();
    final running = store.sync();
    await Future<void>.delayed(Duration.zero);
    await store.setText(n.key, 'ab');
    server.holdSave!.complete();
    server.holdSave = null;
    await running;
    expect(server.files[id]!.text, 'a');
    expect(store.pendingCount, 1); // still to save, on the version just saved
    await store.sync();
    expect(server.calls.last, 'save $id@2');
    expect(server.files[id]!.text, 'ab');
    expect(store.pendingCount, 0);
  });

  test('new notes, renames and deletions', () async {
    server.add('Ideas.md', 'old');
    await store.sync();
    final fresh = await store.create('', 'Ideas');
    await store.setText(fresh.key, 'new');
    await store.sync();
    expect(fresh.title, 'Ideas 2'); // the server's name
    expect(fresh.id, isNotNull);

    await store.setTitle(fresh.key, 'Better');
    await store.sync();
    expect(server.files[fresh.id]!.path, 'Better.md');

    final old = byTitle('Ideas');
    final oldId = old.id!;
    await store.delete(old.key);
    expect(store.notes.map((n) => n.title), isNot(contains('Ideas')));
    await store.sync();
    expect(server.files.containsKey(oldId), isFalse);

    // Never synced: just dropped.
    final draft = await store.create('', 'Draft');
    await store.delete(draft.key);
    await store.sync();
    expect(server.calls.where((c) => c.contains('Draft')), isEmpty);
  });

  test('deleted on the server: gone here, unless edited here', () async {
    final a = server.add('A.md', 'a');
    final b = server.add('B.md', 'b');
    await store.sync();
    await store.setText(byTitle('B').key, 'b edited');
    server.files.remove(a);
    server.files.remove(b);
    await store.sync();
    expect(store.notes.map((n) => n.title), ['B']);
    expect(server.files.values.single.text, 'b edited'); // created again
  });

  test('search ignores case and accents', () async {
    server.add('Caffè.md', 'Perché no');
    server.add('Other.md', 'nothing');
    await store.sync();
    expect(store.search('caffe perche').map((n) => n.title), ['Caffè']);
    expect(store.search('').length, 2);
  });

  test('snippets skip front matter and marks', () {
    expect(NotesStore.snippetOf('---\ntags: [a]\n---\n# Title\n- **one**\n- two'), 'Title one two');
    expect(NotesStore.snippetOf('Spring\n\n| Plant | Sow |\n|---|:--:|\n| *Tomato* | March |'), 'Spring Plant Sow Tomato March');
    expect(NotesStore.snippetOf('- [x] Flights\n- [ ] Hotel'), 'Flights Hotel');
  });
}
