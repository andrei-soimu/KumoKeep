import 'dart:convert';
import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:kumokeep/notes/links.dart';
import 'package:kumokeep/notes/markdown_view.dart';
import 'package:kumokeep/notes/notes_store.dart';
import 'package:material_ui/material_ui.dart';

void main() {
  // Shared with the server and the web app.
  test('link keys match the server', () {
    final v = jsonDecode(File('../server/internal/notes/testdata/link_keys.json').readAsStringSync()) as Map;
    for (final c in v['wiki'] as List) {
      expect(wikiKey(c[0] as String), c[1], reason: 'wiki ${c[0]}');
    }
    for (final c in v['href'] as List) {
      expect(hrefKey(c[0] as String, c[1] as String), c[2], reason: 'href ${c[0]} from ${c[1]}');
    }
  });

  test('link keys in a note', () {
    expect(
      linkKeys('See [[Plan]], [[plan|again]], ![[photo.png]], [b](Budget%202026.md), `[[code]]`\n```\n[[fenced]]\n```\n', 'Work/Ideas.md'),
      ['name:plan', 'path:work/budget 2026'],
    );
  });

  // The same cases as the server's TestResolve.
  test('resolving', () {
    LinkTarget<String> n(String id, String path, String nb, String title) =>
        LinkTarget(id, path: path, notebook: nb, title: title);
    final all = [
      n('1', 'Plan.md', '', 'Plan'),
      n('2', 'Work/Plan.md', 'Work', 'Plan'),
      n('3', 'Home/Garden plan.md', 'Home', 'Garden plan'),
      n('4', 'Home/2026-05-01.md', 'Home', 'Saturday'),
      n('5', 'Travel/Plan.md', 'Travel', 'Plan'),
    ];
    for (final c in [
      ['name:plan', 'Work', '2'],
      ['name:plan', 'Home', '1'],
      ['name:plan', 'Other', '1'],
      ['name:garden plan', '', '3'],
      ['name:saturday', 'Work', '4'],
      ['name:2026-05-01', '', '4'],
      ['path:travel/plan', '', '5'],
      ['path:plan', 'Work', '1'],
      ['name:nothing', '', ''],
    ]) {
      expect(resolveLink(c[0], c[1], all)?.note ?? '', c[2], reason: '${c[0]} from ${c[1]}');
    }
    expect(wikiTarget(all[1], 'Work', all), 'Plan');
    expect(wikiTarget(all[0], 'Work', all), '/Plan');
    expect(wikiTarget(all[4], 'Home', all), 'Travel/Plan');
    expect(newNoteFor('Ideas', 'Work'), (notebook: 'Work', title: 'Ideas'));
    expect(newNoteFor('/Trips/Rome.md', 'Work'), (notebook: 'Trips', title: 'Rome'));
  });

  test('snippets read links as text', () {
    expect(NotesStore.snippetOf('Read [[Plan|the plan]], [[Goals]] ![[x.png]] and [docs](a.md) ![i](i.png)'),
        'Read the plan, Goals and docs');
  });

  testWidgets('tapping links to notes', (t) async {
    final opened = <String>[];
    await t.pumpWidget(MaterialApp(
      home: Scaffold(
        body: MarkdownView(
          markdown: 'See [[Plan|the plan]], [[Missing]], ![[photo.png]] and [budget](Budget.md).',
          noteLinks: NoteLinks(
            path: 'Work/Ideas.md',
            exists: (k) => k == 'name:plan',
            open: (k, target) => opened.add('$k $target'),
          ),
        ),
      ),
    ));
    final text = [for (final e in t.widgetList<RichText>(find.byType(RichText))) e.text.toPlainText()].join();
    expect(text, contains('See the plan, Missing, ![[photo.png]] and budget.'));
    await t.tapOnText(find.textRange.ofSubstring('the plan'));
    await t.tapOnText(find.textRange.ofSubstring('Missing'));
    await t.tapOnText(find.textRange.ofSubstring('budget'));
    expect(opened, ['name:plan Plan', 'name:missing Missing', 'path:work/budget /Work/Budget']);
  });
}
