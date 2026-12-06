import 'package:material_ui/material_ui.dart';

/// The KumoKeep mark: a cloud on the accent colour, as in the web app.
class Logo extends StatelessWidget {
  const Logo({super.key, this.size = 28});

  final double size;

  @override
  Widget build(BuildContext context) {
    final c = Theme.of(context).colorScheme;
    return Container(
      width: size,
      height: size,
      decoration: BoxDecoration(color: c.primary, borderRadius: BorderRadius.circular(size * 0.29)),
      child: Icon(Icons.cloud_outlined, color: c.onPrimary, size: size * 0.6),
    );
  }
}
