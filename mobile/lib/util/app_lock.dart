import 'dart:async';
import 'dart:io';
import 'dart:isolate';
import 'dart:ui' show IsolateNameServer;

import 'package:path_provider/path_provider.dart';

/// A lock shared by the app's isolates and processes: the UI, and the
/// background backup that Android may start in the same process (another
/// isolate) or in a process of its own.
///
/// Within a process, holding the lock means owning a name in the
/// [IsolateNameServer], which registers a name only once. Across
/// processes it's an exclusive lock on a file. A file lock alone isn't
/// enough: POSIX locks belong to the process, so two isolates would both
/// get it.
///
/// The holder answers pings with [status], so a waiter can tell a live
/// holder from one whose isolate died holding the name, and the UI can
/// show what a background backup is doing.
class AppLock {
  AppLock._(this._name, this._port, this._file);

  final String _name;
  final ReceivePort _port;
  final RandomAccessFile _file;

  /// What the holder is doing, sent to whoever pings it.
  Object? Function()? status;

  static String _portName(String name) => 'kumokeep.lock.$name';

  /// Takes the lock, or returns null at once if someone holds it.
  static Future<AppLock?> tryTake(String name) async {
    final port = ReceivePort();
    if (!IsolateNameServer.registerPortWithName(port.sendPort, _portName(name))) {
      if (await ping(name) != null) {
        port.close();
        return null;
      }
      // The holder's isolate died without letting go.
      IsolateNameServer.removePortNameMapping(_portName(name));
      if (!IsolateNameServer.registerPortWithName(port.sendPort, _portName(name))) {
        port.close();
        return null;
      }
    }
    RandomAccessFile? file;
    try {
      final dir = await getApplicationSupportDirectory();
      file = await File('${dir.path}/$name.lock').open(mode: FileMode.append);
      await file.lock(FileLock.exclusive); // throws if another process holds it
    } catch (_) {
      await file?.close();
      IsolateNameServer.removePortNameMapping(_portName(name));
      port.close();
      return null;
    }
    final lock = AppLock._(name, port, file);
    port.listen((msg) {
      if (msg is SendPort) msg.send(_Alive(lock.status?.call()));
    });
    return lock;
  }

  /// Takes the lock, waiting for it up to [timeout].
  static Future<AppLock> take(String name, {Duration timeout = const Duration(seconds: 60)}) async {
    final until = DateTime.now().add(timeout);
    var wait = const Duration(milliseconds: 20);
    while (true) {
      final l = await tryTake(name);
      if (l != null) return l;
      if (DateTime.now().isAfter(until)) throw TimeoutException('lock $name', timeout);
      await Future<void>.delayed(wait);
      if (wait < const Duration(milliseconds: 500)) wait *= 2;
    }
  }

  /// Runs [f] holding the lock.
  static Future<T> run<T>(String name, Future<T> Function() f) async {
    final l = await take(name);
    try {
      return await f();
    } finally {
      await l.release();
    }
  }

  /// Asks this process's holder of [name] what it's doing: null if no
  /// isolate here holds it, else a [LockHolder] with its status.
  static Future<LockHolder?> ping(String name, {Duration timeout = const Duration(seconds: 2)}) async {
    final holder = IsolateNameServer.lookupPortByName(_portName(name));
    if (holder == null) return null;
    final reply = ReceivePort();
    try {
      holder.send(reply.sendPort);
      final msg = await reply.first.timeout(timeout);
      return msg is _Alive ? LockHolder(msg.status) : null;
    } on TimeoutException {
      return null;
    } finally {
      reply.close();
    }
  }

  Future<void> release() async {
    try {
      await _file.unlock();
    } finally {
      await _file.close();
      IsolateNameServer.removePortNameMapping(_portName(_name));
      _port.close();
    }
  }
}

class LockHolder {
  LockHolder(this.status);
  final Object? status;
}

class _Alive {
  _Alive(this.status);
  final Object? status;
}
