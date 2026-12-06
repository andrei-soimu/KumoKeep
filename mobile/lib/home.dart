import 'package:material_ui/material_ui.dart';

import 'auth/session.dart';
import 'files/files_page.dart';
import 'l10n/gen/app_localizations.dart';
import 'photos/photos_page.dart';

/// The signed-in app: Files and Photos tabs. Each keeps its place while
/// the other shows.
class HomeShell extends StatefulWidget {
  const HomeShell({super.key, required this.session});

  final Session session;

  @override
  State<HomeShell> createState() => _HomeShellState();
}

class _HomeShellState extends State<HomeShell> {
  int _tab = 0;
  late final AppLifecycleListener _life;

  @override
  void initState() {
    super.initState();
    // Back up whenever the app comes back to the foreground.
    _life = AppLifecycleListener(onResume: () => widget.session.backup?.runNow());
  }

  @override
  void dispose() {
    _life.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    return PopScope(
      // Back on Photos goes to Files; on Files, FilesHome goes up a folder.
      canPop: _tab == 0,
      onPopInvokedWithResult: (didPop, _) {
        if (!didPop && _tab != 0) setState(() => _tab = 0);
      },
      child: Scaffold(
        body: IndexedStack(index: _tab, children: [
          FilesHome(session: widget.session, active: _tab == 0),
          PhotosPage(session: widget.session),
        ]),
        bottomNavigationBar: NavigationBar(
          selectedIndex: _tab,
          onDestinationSelected: (i) => setState(() => _tab = i),
          destinations: [
            NavigationDestination(icon: const Icon(Icons.folder_outlined), selectedIcon: const Icon(Icons.folder), label: l.filesTitle),
            NavigationDestination(
                icon: const Icon(Icons.photo_library_outlined), selectedIcon: const Icon(Icons.photo_library), label: l.photosTitle),
          ],
        ),
      ),
    );
  }
}
