import 'package:intl/intl.dart';

import '../api/client.dart';
import '../l10n/gen/app_localizations.dart';

/// "1.4 MB", with the locale's decimal separator; powers of 1000 like the
/// web app.
String formatBytes(int bytes, String locale) {
  const units = ['B', 'kB', 'MB', 'GB', 'TB'];
  var v = bytes.toDouble();
  var i = 0;
  while (v >= 1000 && i < units.length - 1) {
    v /= 1000;
    i++;
  }
  final f = NumberFormat(i == 0 || v >= 100 ? '0' : '0.#', locale);
  return '${f.format(v)} ${units[i]}';
}

/// "4 Dec 2026", or the time for today.
String formatDate(DateTime t, String locale) {
  final now = DateTime.now();
  if (t.year == now.year && t.month == now.month && t.day == now.day) {
    return DateFormat.Hm(locale).format(t);
  }
  return DateFormat.yMMMd(locale).format(t);
}

/// What to tell the user about an error from the server.
String errorText(AppLocalizations l, Object e) {
  if (e is! ApiException) return l.errUnexpected('$e');
  switch (e.code) {
    case 'network':
      return l.errNetwork;
    case 'tls':
      return l.errTls;
    case 'not_kumokeep':
      return l.errNotKumoKeep;
    case 'invalid_credentials':
      return l.errInvalidCredentials;
    case 'rate_limited':
      final secs = (e.params['retry_after_seconds'] as num?)?.toInt() ?? 900;
      return l.errRateLimited((secs / 60).ceil());
    case 'wrong_two_step_code':
      return l.errWrongCode;
    case 'login_expired':
      return l.errLoginExpired;
    case 'name_taken':
      return l.errNameTaken;
    case 'invalid_name':
      return l.errInvalidName;
    case 'version_conflict':
      return l.errVersionConflict;
    case 'not_found':
      return l.errNotFound;
    case 'quota_exceeded':
      return l.errQuota;
    case 'upload_too_large':
      return l.errTooLarge;
    case 'not_an_image':
      return l.errNotAnImage;
    case 'file_unreadable':
      return l.errFileUnreadable;
    case 'upload_expired':
      return l.errUploadExpired;
    case 'server':
    case 'internal':
      return l.errServer;
    default:
      return l.errUnexpected(e.message);
  }
}
