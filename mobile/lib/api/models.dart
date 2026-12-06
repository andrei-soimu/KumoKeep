/// A file or folder (nodeDTO on the server).
class Node {
  Node({
    required this.id,
    required this.parentId,
    required this.name,
    required this.kind,
    required this.size,
    required this.mime,
    required this.mtime,
    required this.version,
    this.path = '',
  });

  final String id;
  final String? parentId;
  final String name;
  final String kind; // "dir" or "file"
  final int size;
  final String mime;
  final DateTime mtime;
  final int version;

  /// Where it is, e.g. "/Work/report.pdf"; empty when not given.
  final String path;

  bool get isDir => kind == 'dir';

  factory Node.fromJson(Map<String, dynamic> j) => Node(
        id: j['id'] as String,
        parentId: j['parent_id'] as String?,
        name: j['name'] as String,
        kind: j['kind'] as String,
        size: (j['size'] as num?)?.toInt() ?? 0,
        mime: j['mime'] as String? ?? '',
        mtime: DateTime.fromMillisecondsSinceEpoch((j['mtime_ms'] as num?)?.toInt() ?? 0),
        version: (j['version'] as num?)?.toInt() ?? 0,
        path: j['path'] as String? ?? '',
      );
}

/// A sign-in waiting for its second step.
class PendingSignIn {
  PendingSignIn(this.token, this.methods);

  final String token;

  /// "totp" and/or "recovery_code"; empty when the account's only second
  /// step is a passkey, which the app can't use.
  final List<String> methods;

  factory PendingSignIn.fromJson(Map<String, dynamic> j) =>
      PendingSignIn(j['token'] as String, [for (final m in (j['methods'] as List? ?? const [])) m as String]);
}

/// The signed-in user.
class Me {
  Me(this.username, this.email);

  final String username;
  final String email;

  factory Me.fromJson(Map<String, dynamic> j) => Me(j['username'] as String, j['email'] as String? ?? '');
}

/// Storage used and the quota, if any.
class Usage {
  Usage(this.used, this.quota);

  final int used;
  final int? quota;

  factory Usage.fromJson(Map<String, dynamic> j) =>
      Usage((j['used_bytes'] as num).toInt(), (j['quota_bytes'] as num?)?.toInt());
}

/// Something in the trash, and where it was.
class TrashItem {
  TrashItem(this.node, this.originalPath, this.trashedAt);

  final Node node;
  final String originalPath;
  final DateTime trashedAt;

  factory TrashItem.fromJson(Map<String, dynamic> j) => TrashItem(
        Node.fromJson(j),
        j['original_path'] as String? ?? '',
        DateTime.tryParse(j['trashed_at'] as String? ?? '')?.toLocal() ?? DateTime.now(),
      );
}
