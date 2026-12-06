import 'dart:io';

import 'package:flutter/gestures.dart';
import 'package:markdown/markdown.dart' as md;
import 'package:material_ui/material_ui.dart';
import 'package:url_launcher/url_launcher.dart';

import 'links.dart';

/// The text after "---\n…\n---" front matter, if there is any (as the web
/// app's stripFrontMatter).
String stripFrontMatter(String text) {
  final m = RegExp(r'^﻿?---[ \t]*\r?\n[\s\S]*?\r?\n(?:---|\.\.\.)[ \t]*(?:\r?\n|$)').firstMatch(text);
  return m == null ? text : text.substring(m.end);
}

final _extensions = md.ExtensionSet(md.ExtensionSet.gitHubFlavored.blockSyntaxes, [
  _WikiLinkSyntax(),
  md.StrikethroughSyntax(),
  md.AutolinkExtensionSyntax(),
]);

/// [[Target]], [[Target|label]], [[Target#Heading]]: a link to another note,
/// as an <a> with the target in "note-target". ![[embeds]] stay text.
class _WikiLinkSyntax extends md.InlineSyntax {
  _WikiLinkSyntax() : super(r'(?<!!)\[\[([^\[\]\n]+?)\]\]', startCharacter: 0x5b);

  @override
  bool onMatch(md.InlineParser parser, Match match) {
    final inner = match[1]!;
    final bar = inner.indexOf('|');
    final target = bar < 0 ? inner : inner.substring(0, bar);
    if (wikiKey(target).isEmpty) {
      parser.addNode(md.Text(match[0]!));
      return true;
    }
    var label = (bar < 0 ? target.split('#').first : inner.substring(bar + 1)).trim();
    if (label.isEmpty) label = target.trim();
    parser.addNode(md.Element('a', [md.Text(label)])..attributes['note-target'] = target);
    return true;
  }
}

/// How a note's preview handles links to other notes.
class NoteLinks {
  const NoteLinks({required this.path, required this.exists, required this.open});

  /// The note's path under Notes, for relative links.
  final String path;

  /// Whether a link key finds a note.
  final bool Function(String key) exists;

  /// Opens the note a link finds, or makes it ([target] says where).
  final void Function(String key, String target) open;
}

final _external = RegExp(r'^[a-z][a-z0-9+.-]*:', caseSensitive: false);

/// A note's Markdown as widgets, like the web app's preview: raw HTML is
/// shown as text, relative images come from [loadImage] (the note's
/// attachments), and links to other sites open in the browser. Front matter
/// is left out.
class MarkdownView extends StatefulWidget {
  const MarkdownView({
    super.key,
    required this.markdown,
    this.loadImage,
    this.openLink = _openExternally,
    this.noteLinks,
  });

  final String markdown;

  /// Loads an image the note links to with a relative path.
  final Future<File?> Function(String src)? loadImage;

  /// Opens a link to another site.
  final void Function(Uri) openLink;

  /// Links to other notes; without it they're plain text.
  final NoteLinks? noteLinks;

  static void _openExternally(Uri uri) => launchUrl(uri, mode: LaunchMode.externalApplication);

  @override
  State<MarkdownView> createState() => _MarkdownViewState();
}

class _MarkdownViewState extends State<MarkdownView> {
  final List<TapGestureRecognizer> _taps = [];
  late TextTheme _t;
  late ColorScheme _c;

  @override
  void dispose() {
    _disposeTaps();
    super.dispose();
  }

  void _disposeTaps() {
    for (final r in _taps) {
      r.dispose();
    }
    _taps.clear();
  }

  @override
  Widget build(BuildContext context) {
    _disposeTaps();
    _t = Theme.of(context).textTheme;
    _c = Theme.of(context).colorScheme;
    final doc = md.Document(extensionSet: _extensions, encodeHtml: false);
    final nodes = doc.parseLines(stripFrontMatter(widget.markdown).replaceAll('\r\n', '\n').split('\n'));
    return SelectionArea(
      child: Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: _blocks(nodes)),
    );
  }

  TextStyle get _body => _t.bodyLarge!.copyWith(height: 1.45);
  TextStyle get _mono => TextStyle(fontFamily: 'monospace', fontSize: _body.fontSize! * 0.9, color: _c.onSurface);

  // ---- Blocks ---------------------------------------------------------------

  List<Widget> _blocks(List<md.Node> nodes) {
    final out = <Widget>[];
    final inline = <md.Node>[];
    void flush() {
      if (inline.isEmpty) return;
      out.add(_para(List.of(inline), _body));
      inline.clear();
    }

    for (final n in nodes) {
      if (n is md.Element && _blockTags.contains(n.tag)) {
        flush();
        out.add(_block(n));
      } else {
        inline.add(n);
      }
    }
    flush();
    return out;
  }

  static const _blockTags = {
    'h1', 'h2', 'h3', 'h4', 'h5', 'h6', 'p', 'blockquote', 'pre', 'ul', 'ol', 'hr', 'table', 'section', 'div', //
  };

  Widget _gap(Widget w, [double below = 12]) => Padding(
    padding: EdgeInsets.only(bottom: below),
    child: w,
  );

  Widget _para(List<md.Node> nodes, TextStyle style) =>
      _gap(Text.rich(TextSpan(style: style, children: _inline(nodes, style))));

  Widget _block(md.Element e) {
    final kids = e.children ?? const <md.Node>[];
    switch (e.tag) {
      case 'h1' || 'h2' || 'h3' || 'h4' || 'h5' || 'h6':
        final style = switch (e.tag) {
          'h1' => _t.headlineSmall,
          'h2' => _t.titleLarge,
          'h3' => _t.titleMedium,
          _ => _t.titleSmall,
        }!.copyWith(fontWeight: FontWeight.w600);
        return Padding(padding: const EdgeInsets.only(top: 4), child: _para(kids, style));
      case 'p':
        return _para(kids, _body);
      case 'blockquote':
        return _gap(
          Container(
            padding: const EdgeInsetsDirectional.only(start: 12),
            decoration: BoxDecoration(
              border: BorderDirectional(start: BorderSide(color: _c.outlineVariant, width: 3)),
            ),
            child: DefaultTextStyle.merge(
              style: TextStyle(color: _c.onSurfaceVariant),
              child: Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: _blocks(kids)),
            ),
          ),
        );
      case 'pre':
        return _gap(
          Container(
            padding: const EdgeInsets.all(12),
            decoration: BoxDecoration(color: _c.surfaceContainerHighest, borderRadius: BorderRadius.circular(8)),
            child: SingleChildScrollView(
              scrollDirection: Axis.horizontal,
              child: Text(e.textContent.replaceFirst(RegExp(r'\n$'), ''), style: _mono),
            ),
          ),
        );
      case 'ul' || 'ol':
        return _gap(_list(e), 8);
      case 'hr':
        return _gap(const Divider());
      case 'table':
        return _gap(_table(e));
      default: // footnotes and the like
        return Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: _blocks(kids));
    }
  }

  Widget _list(md.Element e) {
    final ordered = e.tag == 'ol';
    var n = int.tryParse(e.attributes['start'] ?? '') ?? 1;
    final items = <Widget>[];
    for (final li in (e.children ?? const <md.Node>[]).whereType<md.Element>()) {
      var kids = li.children ?? const <md.Node>[];
      Widget marker;
      final box = kids.isNotEmpty && kids.first is md.Element && (kids.first as md.Element).tag == 'input'
          ? kids.first as md.Element
          : null;
      if (box != null) {
        kids = kids.sublist(1);
        final checked = box.attributes['checked'] == 'true';
        marker = Icon(
          checked ? Icons.check_box : Icons.check_box_outline_blank,
          size: 20,
          color: checked ? _c.primary : _c.onSurfaceVariant,
        );
      } else {
        marker = Text(ordered ? '${n++}.' : '•', style: _body);
      }
      final content = _blocks(kids);
      items.add(
        Row(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            SizedBox(
              width: 28,
              child: Padding(padding: const EdgeInsets.only(top: 2), child: marker),
            ),
            Expanded(
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.stretch,
                // Items of a tight list are single paragraphs: less space.
                children: [
                  for (final w in content)
                    w is Padding ? Padding(padding: const EdgeInsets.only(bottom: 4), child: w.child) : w,
                ],
              ),
            ),
          ],
        ),
      );
    }
    return Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: items);
  }

  Widget _table(md.Element e) {
    final rows = <TableRow>[];
    for (final section in (e.children ?? const <md.Node>[]).whereType<md.Element>()) {
      for (final tr in (section.children ?? const <md.Node>[]).whereType<md.Element>()) {
        final head = section.tag == 'thead';
        rows.add(
          TableRow(
            decoration: head ? BoxDecoration(color: _c.surfaceContainerHighest) : null,
            children: [
              for (final cell in (tr.children ?? const <md.Node>[]).whereType<md.Element>())
                Padding(
                  padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 6),
                  child: Text.rich(
                    TextSpan(
                      style: head ? _body.copyWith(fontWeight: FontWeight.w600) : _body,
                      children: _inline(cell.children ?? const [], _body),
                    ),
                  ),
                ),
            ],
          ),
        );
      }
    }
    if (rows.isEmpty) return const SizedBox.shrink();
    final cols = rows.map((r) => r.children.length).reduce((a, b) => a > b ? a : b);
    for (var i = 0; i < rows.length; i++) {
      // Rows short of cells would break the table.
      final missing = cols - rows[i].children.length;
      if (missing > 0) {
        rows[i] = TableRow(
          decoration: rows[i].decoration,
          children: [...rows[i].children, for (var k = 0; k < missing; k++) const SizedBox()],
        );
      }
    }
    return SingleChildScrollView(
      scrollDirection: Axis.horizontal,
      child: Table(
        defaultColumnWidth: const IntrinsicColumnWidth(),
        border: TableBorder.all(color: _c.outlineVariant),
        children: rows,
      ),
    );
  }

  // ---- Inline ---------------------------------------------------------------

  List<InlineSpan> _inline(List<md.Node> nodes, TextStyle style) {
    final out = <InlineSpan>[];
    for (final n in nodes) {
      if (n is md.Text) {
        out.add(TextSpan(text: n.text));
        continue;
      }
      if (n is! md.Element) continue;
      final kids = n.children ?? const <md.Node>[];
      switch (n.tag) {
        case 'em':
          out.add(
            TextSpan(
              style: const TextStyle(fontStyle: FontStyle.italic),
              children: _inline(kids, style),
            ),
          );
        case 'strong':
          out.add(
            TextSpan(
              style: const TextStyle(fontWeight: FontWeight.w700),
              children: _inline(kids, style),
            ),
          );
        case 'del':
          out.add(
            TextSpan(
              style: const TextStyle(decoration: TextDecoration.lineThrough),
              children: _inline(kids, style),
            ),
          );
        case 'code':
          out.add(
            TextSpan(
              text: n.textContent,
              style: _mono.copyWith(backgroundColor: _c.surfaceContainerHighest),
            ),
          );
        case 'br':
          out.add(const TextSpan(text: '\n'));
        case 'a':
          final target = n.attributes['note-target'];
          out.add(target != null
              ? _noteLink(wikiKey(target), target.split('#').first.trim(), _inline(kids, style))
              : _link(n.attributes['href'] ?? '', _inline(kids, style)));
        case 'img':
          out.add(_image(n.attributes['src'] ?? '', n.attributes['alt'] ?? ''));
        default:
          out.addAll(_inline(kids, style));
      }
    }
    return out;
  }

  /// Links to other sites open in the browser, links to notes open them;
  /// others are just text.
  InlineSpan _link(String href, List<InlineSpan> children) {
    final links = widget.noteLinks;
    if (links != null) {
      final to = hrefPath(href, links.path);
      if (to.isNotEmpty) return _noteLink('path:${to.substring(1).toLowerCase()}', to, children);
    }
    final uri = Uri.tryParse(href);
    final opens = uri != null && const {'http', 'https', 'mailto'}.contains(uri.scheme);
    if (!opens) return TextSpan(children: children);
    final tap = TapGestureRecognizer()..onTap = () => widget.openLink(uri);
    _taps.add(tap);
    return TextSpan(
      style: TextStyle(color: _c.primary, decoration: TextDecoration.underline, decorationColor: _c.primary),
      // Taps go to the span holding the text, not its parents.
      children: [for (final c in children) _tappable(c, tap)],
    );
  }

  /// A link to another note: tapping opens it. One to a note that doesn't
  /// exist yet is dimmed with a dashed underline, and tapping makes it.
  InlineSpan _noteLink(String key, String target, List<InlineSpan> children) {
    final links = widget.noteLinks;
    if (links == null || key.isEmpty) return TextSpan(children: children);
    final exists = links.exists(key);
    final tap = TapGestureRecognizer()..onTap = () => links.open(key, target);
    _taps.add(tap);
    final color = exists ? _c.primary : _c.onSurfaceVariant;
    return TextSpan(
      style: TextStyle(
        color: color,
        decoration: TextDecoration.underline,
        decorationColor: color,
        decorationStyle: exists ? TextDecorationStyle.solid : TextDecorationStyle.dashed,
      ),
      children: [for (final c in children) _tappable(c, tap)],
    );
  }

  static InlineSpan _tappable(InlineSpan s, GestureRecognizer tap) => s is TextSpan
      ? TextSpan(
          text: s.text,
          style: s.style,
          recognizer: tap,
          children: s.children == null ? null : [for (final c in s.children!) _tappable(c, tap)],
        )
      : s;

  InlineSpan _image(String src, String alt) {
    final load = widget.loadImage;
    if (src.isEmpty || _external.hasMatch(src) || src.startsWith('//') || load == null) {
      // Images from elsewhere aren't loaded (nor on the web): a link instead.
      return _link(src, [TextSpan(text: alt.isEmpty ? src : alt)]);
    }
    return WidgetSpan(
      child: _NoteImage(future: load(src), alt: alt),
    );
  }
}

class _NoteImage extends StatelessWidget {
  const _NoteImage({required this.future, required this.alt});

  final Future<File?> future;
  final String alt;

  @override
  Widget build(BuildContext context) {
    final c = Theme.of(context).colorScheme;
    return FutureBuilder<File?>(
      future: future,
      builder: (context, snap) {
        final f = snap.data;
        if (f == null) {
          final done = snap.connectionState == ConnectionState.done;
          return Container(
            padding: const EdgeInsets.all(8),
            color: c.surfaceContainerHighest,
            child: Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                Icon(done ? Icons.broken_image_outlined : Icons.image_outlined, size: 18, color: c.onSurfaceVariant),
                if (alt.isNotEmpty) ...[const SizedBox(width: 6), Flexible(child: Text(alt))],
              ],
            ),
          );
        }
        return ConstrainedBox(
          constraints: const BoxConstraints(maxHeight: 480),
          child: Image.file(
            f,
            fit: BoxFit.contain,
            semanticLabel: alt,
            errorBuilder: (_, _, _) => Icon(Icons.broken_image_outlined, color: c.onSurfaceVariant),
          ),
        );
      },
    );
  }
}
