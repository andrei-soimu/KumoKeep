/// Links between notes, resolved on the phone with the server's rules
/// (server/internal/notes/links.go documents them; web/src/lib/notelinks.ts
/// is the same): "name:plan" for [[Plan]], "path:work/plan" for [[Work/Plan]]
/// and Markdown links to Plan.md files.
library;

final _noteExt = RegExp(r'\.(md|markdown)$', caseSensitive: false);
final _scheme = RegExp(r'^[a-z][a-z0-9+.-]*:', caseSensitive: false);
final _wikiLink = RegExp(r'(!?)\[\[([^\[\]\n]+?)\]\]');
final _mdLink = RegExp(r'(!?)\[[^\]\n]*\]\(\s*(?:<([^>\n]+)>|([^)\s]+))(?:\s+"[^"\n]*")?\s*\)');
final _codeSpan = RegExp(r'`+[^`\n]*`+');

String _withoutExt(String p) => p.replaceFirst(_noteExt, '');

/// The key of a wiki link's target: "Plan", "Work/Plan#Goals".
String wikiKey(String target) {
  final t = target.split('#').first.trim();
  if (t.isEmpty) return '';
  if (t.contains('/')) {
    // Leading ".." can't climb above the top, as on the server.
    final parts = <String>[];
    for (final part in t.split('/')) {
      if (part.isEmpty || part == '.') continue;
      if (part == '..') {
        if (parts.isNotEmpty) parts.removeLast();
      } else {
        parts.add(part);
      }
    }
    final p = parts.join('/');
    return p.isEmpty ? '' : 'path:${_withoutExt(p).toLowerCase()}';
  }
  return 'name:${_withoutExt(t).toLowerCase()}';
}

/// "a/./b/../c" → "a/c"; null if it climbs out of the top.
String? _clean(String p) {
  final out = <String>[];
  for (final part in p.split('/')) {
    if (part.isEmpty || part == '.') continue;
    if (part == '..') {
      if (out.isEmpty) return null;
      out.removeLast();
    } else {
      out.add(part);
    }
  }
  return out.join('/');
}

/// Where a Markdown link from the note at [rel] ("Work/Ideas.md") points,
/// from the top of Notes without the extension ("/Work/Plan"); '' if it
/// isn't to a note.
String hrefPath(String href, String rel) {
  if (href.isEmpty || _scheme.hasMatch(href) || href.startsWith('#') || href.startsWith('//')) return '';
  var h = href.split('#').first.split('?').first;
  try {
    h = Uri.decodeComponent(h);
  } on ArgumentError {
    // Not encoded.
  }
  if (!_noteExt.hasMatch(h)) return '';
  final slash = rel.lastIndexOf('/');
  final dir = slash < 0 ? '' : rel.substring(0, slash);
  final p = h.startsWith('/') ? _clean(h) : _clean(dir.isEmpty ? h : '$dir/$h');
  return p == null || p.isEmpty ? '' : '/${_withoutExt(p)}';
}

/// The key of a Markdown link from the note at [rel]; '' if it isn't to a
/// note.
String hrefKey(String href, String rel) {
  final p = hrefPath(href, rel);
  return p.isEmpty ? '' : 'path:${p.substring(1).toLowerCase()}';
}

/// The keys of the links in a note (code left out), each once.
List<String> linkKeys(String body, String rel) {
  final keys = <String>[];
  void add(String k) {
    if (k.isNotEmpty && !keys.contains(k)) keys.add(k);
  }

  var inCode = false;
  for (var line in body.split('\n')) {
    final t = line.trim();
    if (t.startsWith('```') || t.startsWith('~~~')) {
      inCode = !inCode;
      continue;
    }
    if (inCode || line.startsWith('    ') || line.startsWith('\t')) continue;
    line = line.replaceAll(_codeSpan, '');
    for (final m in _wikiLink.allMatches(line)) {
      if (m[1]!.isEmpty) add(wikiKey(m[2]!.split('|').first));
    }
    for (final m in _mdLink.allMatches(line)) {
      if (m[1]!.isEmpty) add(hrefKey(m[2] ?? m[3] ?? '', rel));
    }
  }
  return keys;
}

/// What resolving needs to know about a note.
class LinkTarget<T> {
  LinkTarget(this.note, {required this.path, required this.notebook, required this.title});

  final T note;

  /// Under Notes, with the extension: "Work/Plan.md".
  final String path;
  final String notebook;
  final String title;

  String get _pathKey => _withoutExt(path).toLowerCase();
  String get _base {
    final p = _pathKey;
    return p.substring(p.lastIndexOf('/') + 1);
  }
}

/// The note [key] finds from a note in [notebook]: a path exactly; a name by
/// title or file name, the same notebook first, then the one nearest the
/// top, then the first by path.
LinkTarget<T>? resolveLink<T>(String key, String notebook, Iterable<LinkTarget<T>> all) {
  final colon = key.indexOf(':');
  if (colon < 0) return null;
  final kind = key.substring(0, colon), k = key.substring(colon + 1);
  if (kind == 'path') {
    for (final n in all) {
      if (n._pathKey == k) return n;
    }
    return null;
  }
  LinkTarget<T>? best;
  int compare(LinkTarget<T> a, LinkTarget<T> b) {
    int same(LinkTarget<T> n) => n.notebook.toLowerCase() == notebook.toLowerCase() ? 0 : 1;
    final c = same(a) - same(b);
    if (c != 0) return c;
    final d = '/'.allMatches(a.path).length - '/'.allMatches(b.path).length;
    if (d != 0) return d;
    return a.path.compareTo(b.path);
  }

  for (final n in all) {
    if (n.title.toLowerCase() != k && n._base != k) continue;
    if (best == null || compare(n, best) < 0) best = n;
  }
  return best;
}

/// What to write between [[ ]] to link to [to] from a note in [notebook]:
/// its title, or its path when the title would find another note.
String wikiTarget<T>(LinkTarget<T> to, String notebook, Iterable<LinkTarget<T>> all) {
  final plain = !RegExp(r'[\[\]|#/]').hasMatch(to.title);
  if (plain && identical(resolveLink('name:${to.title.toLowerCase()}', notebook, all)?.note, to.note)) {
    return to.title;
  }
  final p = _withoutExt(to.path);
  return p.contains('/') ? p : '/$p';
}

/// Where a new note for a link that points nowhere goes: a target with a "/"
/// is a path from the top of Notes, else a title in the linking note's
/// notebook.
({String notebook, String title}) newNoteFor(String target, String notebook) {
  final t = _withoutExt(target.split('#').first.trim());
  if (!t.contains('/')) return (notebook: notebook, title: t);
  final parts = t.split('/').where((p) => p.isNotEmpty && p != '.').toList();
  final title = parts.isEmpty ? t : parts.removeLast();
  return (notebook: parts.join('/'), title: title);
}
