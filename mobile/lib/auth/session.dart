import 'dart:io';

import 'package:device_info_plus/device_info_plus.dart';
import 'package:flutter/foundation.dart';
import 'package:flutter_secure_storage/flutter_secure_storage.dart';

import '../api/client.dart';
import '../api/files_api.dart';
import '../api/models.dart';
import '../files/uploads.dart';

const appVersion = '0.1.0';

enum SessionState { loading, signedOut, signedIn }

/// Who is signed in, to which server. The server address and device tokens
/// are kept in the Android Keystore / iOS Keychain.
class Session extends ChangeNotifier {
  Session({FlutterSecureStorage? storage}) : _storage = storage ?? const FlutterSecureStorage();

  final FlutterSecureStorage _storage;

  SessionState state = SessionState.loading;
  ApiClient? api;
  FilesApi? files;
  Uploads? uploads;

  /// The last server signed in to, offered again on the sign-in page.
  String lastServer = '';

  /// Set when the server signed this device out (revoked or expired).
  bool signedOutByServer = false;

  late final String deviceName;
  late final String userAgent;

  static const _kServer = 'server';
  static const _kAccess = 'access_token';
  static const _kRefresh = 'refresh_token';
  static const _kExpires = 'access_expires_ms';

  Future<void> load() async {
    await _describeDevice();
    final all = await _storage.readAll();
    lastServer = all[_kServer] ?? '';
    final refresh = all[_kRefresh];
    if (lastServer.isEmpty || refresh == null) {
      state = SessionState.signedOut;
    } else {
      final expires = int.tryParse(all[_kExpires] ?? '') ?? 0;
      _start(Uri.parse(lastServer), Tokens(all[_kAccess] ?? '', refresh, DateTime.fromMillisecondsSinceEpoch(expires)));
    }
    notifyListeners();
  }

  Future<void> _describeDevice() async {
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
    deviceName = name.trim().isEmpty ? 'Phone' : name.trim();
    userAgent = 'kumokeep-mobile/$appVersion ($os)';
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
    await _save(client.baseUrl.toString(), tokens);
    lastServer = client.baseUrl.toString();
    signedOutByServer = false;
    _start(client.baseUrl, tokens, client: client);
    notifyListeners();
  }

  void _start(Uri server, Tokens tokens, {ApiClient? client}) {
    final c = client ?? clientFor(server);
    c
      ..tokens = tokens
      ..onTokens = ((t) => _save(server.toString(), t))
      ..onSignedOut = (() => _signedOut(byServer: true));
    api = c;
    files = FilesApi(c);
    uploads = Uploads(c);
    state = SessionState.signedIn;
  }

  Future<void> _save(String server, Tokens t) => Future.wait([
        _storage.write(key: _kServer, value: server),
        _storage.write(key: _kAccess, value: t.access),
        _storage.write(key: _kRefresh, value: t.refresh),
        _storage.write(key: _kExpires, value: '${t.expiresAt.millisecondsSinceEpoch}'),
      ]);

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
    await Future.wait([
      _storage.delete(key: _kAccess),
      _storage.delete(key: _kRefresh),
      _storage.delete(key: _kExpires),
    ]);
    for (final t in uploads?.tasks ?? <UploadTask>[]) {
      if (t.active) uploads!.cancel(t);
    }
    uploads?.dispose();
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
