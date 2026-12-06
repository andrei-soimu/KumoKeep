import 'package:flutter_localizations/flutter_localizations.dart' show GlobalWidgetsLocalizations;
import 'package:material_ui/material_ui.dart';

import 'auth/session.dart';
import 'auth/sign_in_page.dart';
import 'files/files_page.dart';
import 'l10n/gen/app_localizations.dart';
import 'ui/logo.dart';
import 'ui/theme.dart';

void main() {
  WidgetsFlutterBinding.ensureInitialized();
  final session = Session();
  runApp(KumoKeepApp(session: session));
  session.load();
}

class KumoKeepApp extends StatelessWidget {
  const KumoKeepApp({super.key, required this.session});

  final Session session;

  @override
  Widget build(BuildContext context) {
    return MaterialApp(
      onGenerateTitle: (context) => AppLocalizations.of(context).appTitle,
      theme: lightTheme(),
      darkTheme: darkTheme(),
      localizationsDelegates: const [
        AppLocalizations.delegate,
        GlobalMaterialLocalizations.delegate,
        GlobalWidgetsLocalizations.delegate,
      ],
      supportedLocales: AppLocalizations.supportedLocales,
      home: ListenableBuilder(
        listenable: session,
        builder: (context, _) => switch (session.state) {
          SessionState.loading => const Scaffold(body: Center(child: Logo(size: 56))),
          SessionState.signedOut => SignInPage(session: session),
          // A new key per sign-in drops the old session's pages.
          SessionState.signedIn => FilesHome(key: ObjectKey(session.api), session: session),
        },
      ),
    );
  }
}
