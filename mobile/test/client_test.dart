import 'dart:async';
import 'dart:convert';

import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';
import 'package:kumokeep/api/client.dart';
import 'package:kumokeep/auth/session.dart';
import 'package:kumokeep/photos/backup.dart';
import 'package:kumokeep/ui/format.dart';

http.Response json(int status, Object body) =>
    http.Response(jsonEncode(body), status, headers: {'content-type': 'application/json'});

Map<String, dynamic> tokenBody(String n) => {
      'access_token': 'kka_$n',
      'refresh_token': 'kkr_$n',
      'token_type': 'Bearer',
      'expires_in': 900,
      'device': {'id': 'dev1'},
    };

void main() {
  test('server addresses', () {
    expect(Session.parseServer('cloud.example.com').toString(), 'https://cloud.example.com');
    expect(Session.parseServer(' https://cloud.example.com/kk/ ').toString(), 'https://cloud.example.com/kk');
    expect(Session.parseServer('http://10.0.2.2:8080').toString(), 'http://10.0.2.2:8080');
    expect(Session.parseServer(''), isNull);
    expect(Session.parseServer('ftp://x'), isNull);
    expect(Session.parseServer('https://'), isNull);
  });

  test('sizes', () {
    expect(formatBytes(0, 'en'), '0 B');
    expect(formatBytes(1500, 'en'), '1.5 kB');
    expect(formatBytes(1500000, 'it'), '1,5 MB');
    expect(formatBytes(250000000, 'en'), '250 MB');
  });

  test('sign in with and without a second step', () async {
    final seen = <String>[];
    final client = ApiClient(Uri.parse('https://kk.test'), userAgent: 'test',
        client: MockClient((req) async {
      seen.add('${req.method} ${req.url.path}');
      final body = jsonDecode(req.body) as Map<String, dynamic>;
      if (req.url.path == '/api/v1/devices/login') {
        expect(body['device_kind'], 'mobile');
        expect(req.headers['user-agent'], 'test');
        if (body['login'] == 'two') {
          return json(200, {
            'second_step': {'token': 'pend', 'methods': ['totp', 'recovery_code'], 'expires_at': ''}
          });
        }
        if (body['password'] != 'right') {
          return json(401, {'error': 'invalid_credentials', 'message': 'invalid username or password'});
        }
        return json(200, tokenBody('1'));
      }
      expect(req.url.path, '/api/v1/devices/login/second-step');
      expect(body, {'token': 'pend', 'method': 'totp', 'code': '123456'});
      return json(200, tokenBody('2'));
    }));

    final r = await client.signIn('alice', 'right', 'Pixel');
    expect(r.tokens!.access, 'kka_1');
    expect(r.deviceId, 'dev1');

    await expectLater(client.signIn('alice', 'wrong', 'Pixel'),
        throwsA(isA<ApiException>().having((e) => e.code, 'code', 'invalid_credentials')));

    final p = await client.signIn('two', 'right', 'Pixel');
    expect(p.pending!.methods, ['totp', 'recovery_code']);
    final done = await client.finishSecondStep('pend', 'totp', '123456');
    expect(done.tokens!.refresh, 'kkr_2');
    expect(seen.length, 4);
  });

  test('an expired access token is refreshed once for concurrent requests', () async {
    var refreshes = 0;
    final saved = <String>[];
    final gate = Completer<void>();
    final client = ApiClient(Uri.parse('https://kk.test'), userAgent: 'test',
        client: MockClient((req) async {
      if (req.url.path == '/api/v1/devices/token') {
        refreshes++;
        expect(jsonDecode(req.body), {'grant_type': 'refresh_token', 'refresh_token': 'kkr_old'});
        await gate.future;
        return json(200, tokenBody('new'));
      }
      expect(req.headers['authorization'], 'Bearer kka_new');
      return json(200, {'used_bytes': 1, 'quota_bytes': null});
    }));
    client.tokens = Tokens('kka_old', 'kkr_old', DateTime.now().subtract(const Duration(minutes: 1)));
    client.onTokens = (t) async => saved.add(t.refresh);

    final a = client.getJson('/usage');
    final b = client.getJson('/usage');
    await Future<void>.delayed(Duration.zero);
    gate.complete();
    await Future.wait([a, b]);
    expect(refreshes, 1);
    expect(saved, ['kkr_new']);
    expect(client.tokens!.access, 'kka_new');
  });

  test('a 401 refreshes and retries; a rejected refresh token signs out', () async {
    var signedOut = false;
    var calls = 0;
    final client = ApiClient(Uri.parse('https://kk.test'), userAgent: 'test',
        client: MockClient((req) async {
      calls++;
      if (req.url.path == '/api/v1/devices/token') {
        return json(400, {'error': 'invalid_grant', 'message': 'revoked'});
      }
      return json(401, {'error': 'unauthenticated', 'message': 'no'});
    }));
    client.tokens = Tokens('kka_a', 'kkr_a', DateTime.now().add(const Duration(minutes: 10)));
    client.onSignedOut = () => signedOut = true;

    await expectLater(client.getJson('/usage'),
        throwsA(isA<ApiException>().having((e) => e.code, 'code', 'invalid_grant')));
    expect(signedOut, isTrue);
    expect(client.tokens, isNull);
    expect(calls, 2);
  });

  test('network trouble is an ApiException', () async {
    final client = ApiClient(Uri.parse('https://kk.test'), userAgent: 'test',
        client: MockClient((req) async => throw http.ClientException('connection refused')));
    await expectLater(client.checkServer(), throwsA(isA<ApiException>().having((e) => e.isNetwork, 'network', true)));
  });

  test('a refresh uses tokens another isolate refreshed meanwhile', () async {
    var refreshes = 0;
    final client = ApiClient(Uri.parse('https://kk.test'), userAgent: 'test',
        client: MockClient((req) async {
      if (req.url.path == '/api/v1/devices/token') {
        refreshes++;
        return json(200, tokenBody('new'));
      }
      return json(req.headers['authorization'] == 'Bearer kka_bg' ? 200 : 401, {'error': 'unauthenticated'});
    }));
    Tokens? stored = Tokens('kka_bg', 'kkr_bg', DateTime.now().add(const Duration(minutes: 15)));
    var locked = 0;
    client
      ..tokens = Tokens('kka_old', 'kkr_old', DateTime.now().add(const Duration(minutes: 15)))
      ..storedTokens = (() async => stored)
      ..refreshLock = ((f) async {
        locked++;
        return f();
      });
    await client.getJson('/me');
    // The stored pair is newer: spending kkr_old would revoke the device.
    expect(refreshes, 0);
    expect(locked, 1);
    expect(client.tokens!.refresh, 'kkr_bg');

    // Signed out elsewhere: no refresh either.
    var signedOut = false;
    stored = null;
    client
      ..tokens = Tokens('kka_old', 'kkr_bg', DateTime.now().subtract(const Duration(minutes: 1)))
      ..onSignedOut = (() => signedOut = true);
    await expectLater(client.getJson('/me'), throwsA(isA<ApiException>()));
    expect(refreshes, 0);
    expect(signedOut, isTrue);
  });

  test('numbered names for photos whose name is taken', () {
    expect(BackupRun.numbered('IMG_1234.jpg', 1), 'IMG_1234.jpg');
    expect(BackupRun.numbered('IMG_1234.jpg', 2), 'IMG_1234 (2).jpg');
    expect(BackupRun.numbered('clip', 3), 'clip (3)');
    expect(BackupRun.numbered('.hidden', 2), '.hidden (2)');
  });
}
