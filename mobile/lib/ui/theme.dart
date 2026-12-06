import 'package:material_ui/material_ui.dart';

// The web app's accent (--accent in web/src/app.css).
const _accent = Color(0xFF7CA7FF);

ThemeData lightTheme() => ThemeData(
      colorScheme: ColorScheme.fromSeed(seedColor: _accent),
    );

/// Dark, with the web app's background and surfaces.
ThemeData darkTheme() {
  final scheme = ColorScheme.fromSeed(seedColor: _accent, brightness: Brightness.dark).copyWith(
    primary: _accent,
    onPrimary: const Color(0xFF0B0D10),
    surface: const Color(0xFF0B0D10),
    surfaceContainerLowest: const Color(0xFF0B0D10),
    surfaceContainerLow: const Color(0xFF0E1114),
    surfaceContainer: const Color(0xFF111418),
    surfaceContainerHigh: const Color(0xFF15191E),
    surfaceContainerHighest: const Color(0xFF1C2128),
    onSurface: const Color(0xFFE6E9ED),
    onSurfaceVariant: const Color(0xFF8E98A5),
    outlineVariant: const Color(0xFF1E232A),
    error: const Color(0xFFF5A3A3),
    errorContainer: const Color(0xFF2A1A1C),
    onErrorContainer: const Color(0xFFF5A3A3),
  );
  return ThemeData(colorScheme: scheme, scaffoldBackgroundColor: scheme.surface);
}
