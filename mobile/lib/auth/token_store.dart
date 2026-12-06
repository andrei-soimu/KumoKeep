import 'package:flutter_secure_storage/flutter_secure_storage.dart';

import '../api/client.dart';
import '../util/app_lock.dart';

/// The server address and device tokens, in the Android Keystore / iOS
/// Keychain. Shared by the UI and the background backup, which run in
/// different isolates and may each need to refresh.
class TokenStore {
  const TokenStore([this._storage = const FlutterSecureStorage()]);

  final FlutterSecureStorage _storage;

  static const _kServer = 'server';
  static const _kAccess = 'access_token';
  static const _kRefresh = 'refresh_token';
  static const _kExpires = 'access_expires_ms';

  /// The last server signed in to (kept after signing out).
  Future<String> server() async => await _storage.read(key: _kServer) ?? '';

  /// The stored tokens, or null when signed out.
  Future<Tokens?> tokens() async {
    final all = await _storage.readAll();
    final refresh = all[_kRefresh];
    if (refresh == null) return null;
    final expires = int.tryParse(all[_kExpires] ?? '') ?? 0;
    return Tokens(all[_kAccess] ?? '', refresh, DateTime.fromMillisecondsSinceEpoch(expires));
  }

  Future<void> save(String server, Tokens t) => Future.wait([
        _storage.write(key: _kServer, value: server),
        _storage.write(key: _kAccess, value: t.access),
        _storage.write(key: _kRefresh, value: t.refresh),
        _storage.write(key: _kExpires, value: '${t.expiresAt.millisecondsSinceEpoch}'),
      ]);

  Future<void> clear() => Future.wait([
        _storage.delete(key: _kAccess),
        _storage.delete(key: _kRefresh),
        _storage.delete(key: _kExpires),
      ]);

  /// Wires [client] to this store: rotated tokens are saved, and a refresh
  /// holds a lock shared with the other isolates and first checks whether
  /// one of them already refreshed. Each refresh token works once and a
  /// second use revokes the device, so two isolates must never both spend
  /// the same one.
  void attach(ApiClient client, {required void Function() onSignedOut}) {
    client
      ..onTokens = ((t) => save(client.baseUrl.toString(), t))
      ..onSignedOut = onSignedOut
      ..storedTokens = tokens
      ..refreshLock = (f) => AppLock.run('refresh', f);
  }
}
