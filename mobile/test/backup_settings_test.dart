import 'dart:io';

import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:kumokeep/photos/backup.dart';

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();
  late Directory dir;

  setUp(() {
    dir = Directory.systemTemp.createTempSync('kk_backup_');
    TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger.setMockMethodCallHandler(
      const MethodChannel('plugins.flutter.io/path_provider'),
      (call) async => dir.path,
    );
  });
  tearDown(() => dir.deleteSync(recursive: true));

  test('folders left out are kept across a save and load', () async {
    final s = await BackupSettings.load();
    expect(s.excluded, isEmpty);
    s
      ..enabled = true
      ..excluded = {'-1739773001', '540528482'};
    await s.save();
    final again = await BackupSettings.load();
    expect(again.enabled, isTrue);
    expect(again.excluded, {'-1739773001', '540528482'});
  });

  test('settings saved before folders existed load with none left out', () async {
    File('${dir.path}/backup_settings.json').writeAsStringSync('{"enabled":true,"wifi_only":false,"videos":true}');
    final s = await BackupSettings.load();
    expect(s.enabled, isTrue);
    expect(s.wifiOnly, isFalse);
    expect(s.excluded, isEmpty);
  });
}
