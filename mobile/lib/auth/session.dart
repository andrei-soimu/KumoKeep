import 'dart:io';

import 'package:device_info_plus/device_info_plus.dart';
import 'package:flutter/foundation.dart';
import 'package:package_info_plus/package_info_plus.dart';
import 'package:path_provider/path_provider.dart';

import '../api/client.dart';
import '../api/files_api.dart';
import '../api/models.dart';
import '../api/notes_api.dart';
import '../api/photos_api.dart';
import '../files/uploads.dart';
import '../notes/notes_store.dart';
import '../photos/backup_controller.dart';
import 'token_store.dart';

/// The app's version, as built: `flutter build --build-name` (from the
/// release tag), else pubspec.yaml's.
Future<String> appVersion() async {
  try {
    return (await PackageInfo.fromPlatform()).version;
  } catch (_) {
    return 'dev';
  }
}

enum SessionState { loading, signedOut, signedIn }

/// Who is signed in, to which server. The server address and device tokens
/// are kept in the Android Keystore / iOS Keychain.
class Session extends ChangeNotifier {
  Session({TokenStore? store}) : _store = store ?? const TokenStore();

  final TokenStore _store;

  SessionState state = SessionState.loading;
  ApiClient? api;
  FilesApi? files;
  Uploads? uploads;
  PhotosApi? photos;
  BackupController? backup;
  NotesStore? notes;

  late final Directory _support;

  /// The last server signed in to, offered again on the sign-in page.
  String lastServer = '';

  /// Set when the server signed this device out (revoked or expired).
  bool signedOutByServer = false;

  late final String deviceName;
  late final String userAgent;

  Future<void> load() async {
    await _describeDevice();
    _support = await getApplicationSupportDirectory();
    lastServer = await _store.server();
    final tokens = await _store.tokens();
    if (lastServer.isEmpty || tokens == null) {
      state = SessionState.signedOut;
    } else {
      _start(Uri.parse(lastServer), tokens);
    }
    notifyListeners();
  }

  Future<void> _describeDevice() async {
    final d = await describeDevice();
    deviceName = d.name;
    userAgent = d.userAgent;
  }

  /// Normalises what the user typed: "cloud.example.com" means https.
  static Uri? parseServer(String input) {
    var s = input.trim();
    if (s.isEmpty) return null;
    if (!s.contains('://')) s = 'https://$s';
    final u = Uri.tryParse(s);
    if (u == null || (u.scheme != 'https' && u.scheme != 'http') || u.host.isEmpty) return null;
    var path = u.path;
    while (path.endsWith('/')) {
      path = path.substring(0, path.length - 1);
    }
    return Uri(scheme: u.scheme, host: u.host, port: u.hasPort ? u.port : null, path: path);
  }

  /// A client for signing in to [server]; becomes the session's on success.
  ApiClient clientFor(Uri server) => ApiClient(server, userAgent: userAgent);

  /// Called with the tokens from a finished sign-in.
  Future<void> signedIn(ApiClient client, Tokens tokens) async {
    await _store.save(client.baseUrl.toString(), tokens);
    lastServer = client.baseUrl.toString();
    signedOutByServer = false;
    _start(client.baseUrl, tokens, client: client);
    notifyListeners();
  }

  void _start(Uri server, Tokens tokens, {ApiClient? client}) {
    final c = (client ?? clientFor(server))..tokens = tokens;
    _store.attach(c, onSignedOut: () => _signedOut(byServer: true));
    api = c;
    files = FilesApi(c);
    uploads = Uploads(c);
    photos = PhotosApi(c);
    backup = BackupController(c)..load();
    notes = NotesStore(NotesApi(c), Directory('${_support.path}/notes'));
    notes!.load().then((_) => notes?.sync()).ignore();
    state = SessionState.signedIn;
  }

  /// Signs out here and on the server; signs out here even if the server
  /// can't be reached.
  Future<void> signOut() async {
    try {
      await files?.signOutDevice();
    } on ApiException catch (e) {
      debugPrint('sign out on the server: $e');
    }
    await _signedOut(byServer: false);
  }

  Future<void> _signedOut({required bool byServer}) async {
    if (state != SessionState.signedIn) return;
    await _store.clear();
    for (final t in uploads?.tasks ?? <UploadTask>[]) {
      if (t.active) uploads!.cancel(t);
    }
    uploads?.dispose();
    await backup?.reset();
    backup?.dispose();
    backup = null;
    photos = null;
    // Notes not synced yet are lost; the sign-out dialog says how many.
    await notes?.wipe();
    notes?.dispose();
    notes = null;
    api?.close();
    api = null;
    files = null;
    uploads = null;
    me = null;
    signedOutByServer = byServer;
    state = SessionState.signedOut;
    notifyListeners();
  }

  Me? me;

  Future<Me> loadMe() async => me ??= await files!.me();
}

/// This device's name, shown on the Devices page, and the app's User-Agent.
Future<({String name, String userAgent})> describeDevice() async {
  final info = DeviceInfoPlugin();
  var name = Platform.isIOS ? 'iPhone' : 'Android phone';
  var os = Platform.operatingSystem;
  try {
    if (Platform.isAndroid) {
      final a = await info.androidInfo;
      final maker = a.manufacturer.isEmpty ? '' : '${a.manufacturer[0].toUpperCase()}${a.manufacturer.substring(1)} ';
      name = a.model.toLowerCase().startsWith(a.manufacturer.toLowerCase()) ? a.model : '$maker${a.model}';
      os = 'Android ${a.version.release}';
    } else if (Platform.isIOS) {
      final i = await info.iosInfo;
      name = i.name.isEmpty ? i.model : i.name;
      os = 'iOS ${i.systemVersion}';
    }
  } catch (_) {
    // Keep the generic name.
  }
  return (name: name.trim().isEmpty ? 'Phone' : name.trim(), userAgent: 'kumokeep-mobile/${await appVersion()} ($os)');
}
