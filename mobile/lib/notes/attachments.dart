import 'dart:convert';
import 'dart:io';

import 'package:crypto/crypto.dart';
import 'package:path_provider/path_provider.dart';

import '../api/client.dart';
import '../api/notes_api.dart';

/// Images notes link to, for the preview. Fetched fresh once per run of the
/// app and kept on disk, so a note opened offline still shows what it
/// showed before.
class NoteAttachments {
  NoteAttachments(this.api);

  final NotesApi api;
  final Map<String, Future<File?>> _loaded = {};
  Directory? _dir;

  Future<File?> get(String noteId, String src) {
    var path = src.split(RegExp('[?#]')).first;
    try {
      path = Uri.decodeComponent(path);
    } on ArgumentError {
      // Not encoded.
    }
    final key = sha1.convert(utf8.encode('$noteId\n$path')).toString();
    return _loaded[key] ??= _load(noteId, path, key);
  }

  Future<File?> _load(String noteId, String path, String key) async {
    final dir = _dir ??= Directory('${(await getApplicationCacheDirectory()).path}/attachments');
    final f = File('${dir.path}/$key');
    try {
      final bytes = await api.attachment(noteId, path);
      await dir.create(recursive: true);
      await f.writeAsBytes(bytes, flush: true);
      return f;
    } on ApiException catch (e) {
      if (e.code == 'not_found') {
        if (f.existsSync()) await f.delete();
        return null;
      }
      _loaded.remove(key); // try again next time
      return f.existsSync() ? f : null;
    }
  }
}
