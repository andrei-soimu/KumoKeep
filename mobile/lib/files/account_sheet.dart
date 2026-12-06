import 'package:material_ui/material_ui.dart';

import '../api/models.dart';
import '../auth/session.dart';
import '../l10n/gen/app_localizations.dart';
import '../ui/format.dart';
import '../ui/help_page.dart';

/// Who is signed in, where, how much space is used, Help and Sign out.
void showAccountSheet(BuildContext context, Session session) {
  showModalBottomSheet<void>(
    context: context,
    showDragHandle: true,
    builder: (context) => _AccountSheet(session: session),
  );
}

class _AccountSheet extends StatefulWidget {
  const _AccountSheet({required this.session});

  final Session session;

  @override
  State<_AccountSheet> createState() => _AccountSheetState();
}

class _AccountSheetState extends State<_AccountSheet> {
  late final Future<(Me, Usage)> _info =
      Future.wait([widget.session.loadMe(), widget.session.files!.usage()]).then((r) => (r[0] as Me, r[1] as Usage));
  final Future<String> _version = appVersion();

  Future<void> _signOut() async {
    final l = AppLocalizations.of(context);
    final ok = await showDialog<bool>(
      context: context,
      builder: (context) => AlertDialog(
        title: Text(l.signOutConfirm),
        content: Text([
          l.signOutBody,
          if ((widget.session.notes?.pendingCount ?? 0) > 0) l.signOutUnsyncedNotes(widget.session.notes!.pendingCount),
        ].join('\n\n')),
        actions: [
          TextButton(onPressed: () => Navigator.pop(context, false), child: Text(l.cancelButton)),
          FilledButton(onPressed: () => Navigator.pop(context, true), child: Text(l.signOut)),
        ],
      ),
    );
    if (ok != true || !mounted) return;
    Navigator.pop(context);
    await widget.session.signOut();
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final locale = Localizations.localeOf(context).toLanguageTag();
    final c = Theme.of(context).colorScheme;
    final server = widget.session.api?.baseUrl.host ?? '';
    return SafeArea(
      child: Padding(
        padding: const EdgeInsets.fromLTRB(24, 0, 24, 16),
        child: FutureBuilder<(Me, Usage)>(
          future: _info,
          builder: (context, snap) {
            final me = snap.data?.$1;
            final usage = snap.data?.$2;
            return Column(mainAxisSize: MainAxisSize.min, crossAxisAlignment: CrossAxisAlignment.stretch, children: [
              Text(l.accountTitle, style: Theme.of(context).textTheme.titleMedium),
              const SizedBox(height: 16),
              ListTile(
                contentPadding: EdgeInsets.zero,
                leading: const Icon(Icons.account_circle_outlined),
                title: Text(me?.username ?? '…'),
                subtitle: Text(me == null ? server : '${me.email}\n$server'),
                isThreeLine: me != null,
              ),
              if (usage != null) ...[
                const SizedBox(height: 8),
                if (usage.quota != null) LinearProgressIndicator(value: (usage.used / usage.quota!).clamp(0, 1)),
                const SizedBox(height: 6),
                Text(
                  usage.quota == null
                      ? l.storageUsed(formatBytes(usage.used, locale))
                      : l.storageUsedOf(formatBytes(usage.used, locale), formatBytes(usage.quota!, locale)),
                  style: TextStyle(color: c.onSurfaceVariant),
                ),
              ],
              if (snap.hasError) Text(errorText(l, snap.error!), style: TextStyle(color: c.error)),
              const SizedBox(height: 24),
              if (widget.session.api != null) ...[
                OutlinedButton.icon(
                  onPressed: () {
                    final server = widget.session.api!.baseUrl;
                    final nav = Navigator.of(context);
                    nav.pop();
                    nav.push(MaterialPageRoute<void>(builder: (_) => HelpPage(server: server)));
                  },
                  icon: const Icon(Icons.help_outline),
                  label: Text(l.helpButton),
                ),
                const SizedBox(height: 8),
              ],
              OutlinedButton.icon(
                onPressed: _signOut,
                icon: const Icon(Icons.logout),
                label: Text(l.signOut),
              ),
              const SizedBox(height: 12),
              FutureBuilder<String>(
                future: _version,
                builder: (context, v) => Text(
                  v.hasData ? l.appVersionLabel(v.data!) : '',
                  textAlign: TextAlign.center,
                  style: Theme.of(context).textTheme.bodySmall?.copyWith(color: c.onSurfaceVariant),
                ),
              ),
            ]);
          },
        ),
      ),
    );
  }
}
