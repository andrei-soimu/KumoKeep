import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:http/http.dart' as http;

import 'models.dart';

/// An error from the server (its `error` code, see ErrorCode in
/// api/openapi.yaml), or `network` when it couldn't be reached.
class ApiException implements Exception {
  ApiException(this.code, this.message, {this.status = 0, this.params = const {}});

  final String code;
  final String message;
  final int status;
  final Map<String, dynamic> params;

  bool get isNetwork => code == 'network';

  @override
  String toString() => 'ApiException($code, $status): $message';
}

/// Device tokens (docs/ARCHITECTURE.md#app-sign-in). The refresh token
/// rotates on every use, so a new pair must be saved before it's used.
class Tokens {
  Tokens(this.access, this.refresh, this.expiresAt);

  final String access;
  final String refresh;
  final DateTime expiresAt;

  factory Tokens.fromJson(Map<String, dynamic> j) => Tokens(
        j['access_token'] as String,
        j['refresh_token'] as String,
        DateTime.now().add(Duration(seconds: (j['expires_in'] as num).toInt())),
      );
}

/// The answer to a sign-in: tokens, or a second step to finish.
class SignInResult {
  SignInResult.tokens(this.tokens, this.deviceId) : pending = null;
  SignInResult.secondStep(this.pending)
      : tokens = null,
        deviceId = null;

  final Tokens? tokens;
  final String? deviceId;
  final PendingSignIn? pending;
}

/// Talks to one KumoKeep server's /api/v1.
class ApiClient {
  ApiClient(this.baseUrl, {required this.userAgent, http.Client? client})
      : _http = client ?? http.Client();

  /// The server's address, e.g. https://cloud.example.com (no trailing /).
  final Uri baseUrl;
  final String userAgent;
  final http.Client _http;

  Tokens? tokens;

  /// The HTTP client, for requests made with [authed].
  http.Client get httpClient => _http;

  /// Saves rotated tokens; set by the session. Awaited before the new
  /// tokens are used, so a crash can't lose the only valid refresh token.
  Future<void> Function(Tokens)? onTokens;

  /// Called when the server no longer accepts the device (revoked, or the
  /// refresh token expired).
  void Function()? onSignedOut;

  /// The tokens in storage, which another isolate may have refreshed.
  Future<Tokens?> Function()? storedTokens;

  /// Runs a refresh holding the lock shared with the other isolates.
  Future<Tokens> Function(Future<Tokens> Function() refresh)? refreshLock;

  Future<Tokens>? _refreshing;

  static const _timeout = Duration(seconds: 30);

  Uri url(String path, [Map<String, String>? query]) =>
      baseUrl.replace(path: '${baseUrl.path}/api/v1$path', queryParameters: query);

  Map<String, String> get _jsonHeaders => {
        'Content-Type': 'application/json',
        'Accept': 'application/json',
        'User-Agent': userAgent,
      };

  // ---- Unauthenticated -------------------------------------------------

  /// Checks that a KumoKeep server answers at [baseUrl].
  Future<void> checkServer() async {
    final resp = await _send(() => _http.get(url('/health'), headers: _jsonHeaders));
    final body = _decode(resp);
    if (resp.statusCode != 200 || body['status'] != 'ok') {
      throw ApiException('not_kumokeep', 'no KumoKeep server at this address', status: resp.statusCode);
    }
  }

  Future<SignInResult> signIn(String login, String password, String deviceName) async {
    final resp = await _send(() => _http.post(url('/devices/login'),
        headers: _jsonHeaders,
        body: jsonEncode({
          'login': login,
          'password': password,
          'device_name': deviceName,
          'device_kind': 'mobile',
        })));
    return _signInResult(resp);
  }

  Future<SignInResult> finishSecondStep(String token, String method, String code) async {
    final resp = await _send(() => _http.post(url('/devices/login/second-step'),
        headers: _jsonHeaders, body: jsonEncode({'token': token, 'method': method, 'code': code})));
    return _signInResult(resp);
  }

  SignInResult _signInResult(http.Response resp) {
    final body = _check(resp);
    final second = body['second_step'];
    if (second is Map<String, dynamic>) {
      return SignInResult.secondStep(PendingSignIn.fromJson(second));
    }
    return SignInResult.tokens(Tokens.fromJson(body), (body['device'] as Map)['id'] as String);
  }

  // ---- Authenticated ---------------------------------------------------

  Future<Map<String, dynamic>> getJson(String path, [Map<String, String>? query]) async =>
      _check(await authed((h) => _http.get(url(path, query), headers: {...h, 'Accept': 'application/json'})));

  Future<Map<String, dynamic>> sendJson(String method, String path, Object? body,
      {Map<String, String> headers = const {}, Map<String, String>? query}) async {
    final resp = await authed((h) {
      final req = http.Request(method, url(path, query))
        ..headers.addAll({..._jsonHeaders, ...h, ...headers});
      if (body != null) req.body = jsonEncode(body);
      return _http.send(req).then(http.Response.fromStream);
    });
    return _check(resp);
  }

  /// Runs [request] with a fresh access token, refreshing once and retrying
  /// if the server says the token expired.
  Future<http.Response> authed(Future<http.Response> Function(Map<String, String> headers) request) async {
    var t = await _validTokens();
    var resp = await _send(() => request(_authHeaders(t)));
    if (resp.statusCode == 401) {
      t = await _refresh(t);
      resp = await _send(() => request(_authHeaders(t)));
    }
    return resp;
  }

  /// The headers for a streamed request made outside [authed] (downloads,
  /// uploads); refreshes first if needed.
  Future<Map<String, String>> authHeaders() async => _authHeaders(await _validTokens());

  /// Refreshes after a 401 on a streamed request.
  Future<void> refreshAfter401() async {
    final t = tokens;
    if (t != null) await _refresh(t);
  }

  Map<String, String> _authHeaders(Tokens t) => {'Authorization': 'Bearer ${t.access}', 'User-Agent': userAgent};

  Future<Tokens> _validTokens() async {
    final t = tokens;
    if (t == null) throw ApiException('unauthenticated', 'not signed in', status: 401);
    if (DateTime.now().isAfter(t.expiresAt.subtract(const Duration(seconds: 30)))) {
      return _refresh(t);
    }
    return t;
  }

  /// One refresh at a time: concurrent requests share it, since a refresh
  /// token works once and a second use would revoke the device.
  Future<Tokens> _refresh(Tokens old) {
    if (!identical(tokens, old) && tokens != null) return Future.value(tokens);
    return _refreshing ??= () async {
      try {
        final lock = refreshLock;
        return await (lock == null ? _refreshNow(old) : lock(() => _refreshNow(old)));
      } finally {
        _refreshing = null;
      }
    }();
  }

  Future<Tokens> _refreshNow(Tokens old) async {
    final load = storedTokens;
    if (load != null) {
      final stored = await load();
      if (stored == null) {
        // Signed out in another isolate.
        tokens = null;
        onSignedOut?.call();
        throw ApiException('unauthenticated', 'signed out', status: 401);
      }
      if (stored.refresh != old.refresh) {
        // Another isolate refreshed meanwhile; its tokens are the valid ones.
        tokens = stored;
        return stored;
      }
    }
    final resp = await _send(() => _http.post(url('/devices/token'),
        headers: _jsonHeaders,
        body: jsonEncode({'grant_type': 'refresh_token', 'refresh_token': old.refresh})));
    if (resp.statusCode == 400 || resp.statusCode == 401) {
      final err = _error(resp);
      if (err.code == 'invalid_grant') {
        tokens = null;
        onSignedOut?.call();
      }
      throw err;
    }
    final t = Tokens.fromJson(_check(resp));
    await onTokens?.call(t);
    tokens = t;
    return t;
  }

  // ---- Helpers ---------------------------------------------------------

  Future<http.Response> _send(Future<http.Response> Function() f) async {
    try {
      return await f().timeout(_timeout);
    } on SocketException catch (e) {
      throw ApiException('network', e.message);
    } on HandshakeException catch (e) {
      throw ApiException('tls', e.message);
    } on TimeoutException {
      throw ApiException('network', 'timed out');
    } on http.ClientException catch (e) {
      throw ApiException('network', e.message);
    }
  }

  static Map<String, dynamic> _decode(http.Response resp) {
    if (resp.body.isEmpty) return {};
    try {
      final v = jsonDecode(utf8.decode(resp.bodyBytes));
      return v is Map<String, dynamic> ? v : {};
    } on FormatException {
      return {};
    }
  }

  static ApiException _error(http.Response resp) {
    final body = _decode(resp);
    final code = body['error'] as String?;
    if (code == null) {
      return ApiException(resp.statusCode >= 500 ? 'server' : 'not_kumokeep', 'HTTP ${resp.statusCode}',
          status: resp.statusCode);
    }
    return ApiException(code, body['message'] as String? ?? code,
        status: resp.statusCode, params: (body['params'] as Map<String, dynamic>?) ?? const {});
  }

  /// The decoded body of a 2xx answer, or throws its error.
  static Map<String, dynamic> _check(http.Response resp) {
    if (resp.statusCode >= 200 && resp.statusCode < 300) return _decode(resp);
    throw _error(resp);
  }

  static ApiException errorOf(http.Response resp) => _error(resp);

  /// The decoded body of a 2xx answer, or throws its error.
  static Map<String, dynamic> checkJson(http.Response resp) => _check(resp);

  void close() => _http.close();
}
