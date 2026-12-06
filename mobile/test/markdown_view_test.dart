import 'package:flutter_test/flutter_test.dart';
import 'package:kumokeep/notes/markdown_view.dart';
import 'package:material_ui/material_ui.dart';

Future<void> render(WidgetTester t, String text) => t.pumpWidget(MaterialApp(
      home: Scaffold(body: SingleChildScrollView(child: MarkdownView(markdown: text))),
    ));

String shown(WidgetTester t) => [
      for (final e in t.widgetList<RichText>(find.byType(RichText))) e.text.toPlainText(),
    ].join('\n');

void main() {
  testWidgets('front matter is left out; Markdown is rendered', (t) async {
    await render(t, '---\ntags: [a]\n---\n# Plan\n\nShip **it** ~~now~~.\n\n- [x] done\n- [ ] todo\n\n1. one\n2. two\n');
    final s = shown(t);
    expect(s, isNot(contains('tags:')));
    expect(s, contains('Plan'));
    expect(s, contains('Ship it now.'));
    expect(s, isNot(contains('**')));
    expect(find.byIcon(Icons.check_box), findsOneWidget);
    expect(find.byIcon(Icons.check_box_outline_blank), findsOneWidget);
    expect(s, contains('2.'));
  });

  testWidgets('raw HTML is shown as text', (t) async {
    await render(t, 'Hi <b onclick="x()">there</b>\n\n<div>block</div>\n');
    final s = shown(t);
    expect(s, contains('<b onclick="x()">there</b>'));
    expect(s, contains('<div>block</div>'));
  });

  testWidgets('tables and code', (t) async {
    await render(t, '| a | b |\n|---|---|\n| 1 | 2 |\n| 3 |\n\n```\ncode here\n```\n');
    expect(find.byType(Table), findsOneWidget);
    expect(shown(t), contains('code here'));
  });

  testWidgets('links to other sites open', (t) async {
    final opened = <Uri>[];
    await t.pumpWidget(MaterialApp(
      home: Scaffold(body: MarkdownView(markdown: 'See [the docs](https://example.com/docs) and [a note](Other.md).', openLink: opened.add)),
    ));
    await t.tapOnText(find.textRange.ofSubstring('the docs'));
    await t.tapOnText(find.textRange.ofSubstring('a note'));
    expect(opened, [Uri.parse('https://example.com/docs')]);
  });

  test('front matter', () {
    expect(stripFrontMatter('---\na: 1\n---\nbody'), 'body');
    expect(stripFrontMatter('no front matter\n---\n'), 'no front matter\n---\n');
  });
}
