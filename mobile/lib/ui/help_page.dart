import 'package:material_ui/material_ui.dart';
import 'package:url_launcher/url_launcher.dart';

import '../l10n/gen/app_localizations.dart';

/// A short guide to this app; the full one is the web app's Help page on
/// [server].
class HelpPage extends StatelessWidget {
  const HelpPage({super.key, required this.server});

  final Uri server;

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final t = Theme.of(context).textTheme;
    final c = Theme.of(context).colorScheme;
    final vault = server.resolve('/vault').toString();
    final points = [
      (Icons.folder_outlined, l.helpFiles),
      (Icons.photo_outlined, l.helpPhotos),
      (Icons.backup_outlined, l.helpBackground),
      (Icons.notes_outlined, l.helpNotes),
      (Icons.lock_outline, l.helpPasswords(vault)),
      (Icons.devices_outlined, l.helpDevices),
    ];
    return Scaffold(
      appBar: AppBar(title: Text(l.helpTitle)),
      body: SafeArea(
        child: ListView(
          padding: const EdgeInsets.fromLTRB(16, 8, 16, 24),
          children: [
            for (final (icon, text) in points)
              ListTile(
                contentPadding: const EdgeInsets.symmetric(horizontal: 4),
                leading: Icon(icon, color: c.primary),
                title: SelectableText(text, style: t.bodyMedium),
              ),
            const SizedBox(height: 16),
            Card(
              child: Padding(
                padding: const EdgeInsets.all(16),
                child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
                  Text(l.helpFullTitle, style: t.titleMedium),
                  const SizedBox(height: 6),
                  Text(l.helpFullBody, style: t.bodyMedium?.copyWith(color: c.onSurfaceVariant)),
                  const SizedBox(height: 12),
                  FilledButton.icon(
                    onPressed: () => launchUrl(server.resolve('/help'), mode: LaunchMode.externalApplication),
                    icon: const Icon(Icons.open_in_new),
                    label: Text(l.helpOpenGuide),
                  ),
                ]),
              ),
            ),
          ],
        ),
      ),
    );
  }
}
