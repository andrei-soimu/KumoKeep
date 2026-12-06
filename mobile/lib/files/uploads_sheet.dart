import 'package:material_ui/material_ui.dart';

import '../l10n/gen/app_localizations.dart';
import '../ui/format.dart';
import 'uploads.dart';

/// The app bar's uploads icon: a spinner while uploading, a dot when an
/// upload needs a decision.
class UploadsButton extends StatelessWidget {
  const UploadsButton({super.key, required this.uploads});

  final Uploads uploads;

  @override
  Widget build(BuildContext context) {
    return ListenableBuilder(
      listenable: uploads,
      builder: (context, _) {
        if (uploads.tasks.isEmpty) return const SizedBox.shrink();
        final c = Theme.of(context).colorScheme;
        return IconButton(
          tooltip: AppLocalizations.of(context).uploadsButton,
          onPressed: () => showUploadsSheet(context, uploads),
          icon: Badge(
            isLabelVisible: uploads.needsAttention,
            backgroundColor: c.error,
            smallSize: 8,
            child: uploads.hasActive
                ? const SizedBox(width: 22, height: 22, child: CircularProgressIndicator(strokeWidth: 2.5))
                : const Icon(Icons.cloud_done_outlined),
          ),
        );
      },
    );
  }
}

void showUploadsSheet(BuildContext context, Uploads uploads) {
  showModalBottomSheet<void>(
    context: context,
    showDragHandle: true,
    isScrollControlled: true,
    builder: (context) => DraggableScrollableSheet(
      expand: false,
      initialChildSize: 0.5,
      minChildSize: 0.3,
      maxChildSize: 0.9,
      builder: (context, scroll) => ListenableBuilder(
        listenable: uploads,
        builder: (context, _) => _UploadsList(uploads: uploads, scroll: scroll),
      ),
    ),
  );
}

class _UploadsList extends StatelessWidget {
  const _UploadsList({required this.uploads, required this.scroll});

  final Uploads uploads;
  final ScrollController scroll;

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final locale = Localizations.localeOf(context).toLanguageTag();
    final tasks = uploads.tasks.reversed.toList();
    return Column(children: [
      Padding(
        padding: const EdgeInsets.fromLTRB(24, 0, 12, 8),
        child: Row(children: [
          Expanded(child: Text(l.uploadsTitle, style: Theme.of(context).textTheme.titleMedium)),
          if (tasks.any((t) => t.status == UploadStatus.done || t.status == UploadStatus.cancelled))
            TextButton(onPressed: uploads.clearFinished, child: Text(l.clearFinished)),
        ]),
      ),
      Expanded(
        child: tasks.isEmpty
            ? Center(child: Text(l.noUploads))
            : ListView.builder(
                controller: scroll,
                itemCount: tasks.length,
                itemBuilder: (context, i) => _tile(context, l, locale, tasks[i]),
              ),
      ),
    ]);
  }

  Widget _tile(BuildContext context, AppLocalizations l, String locale, UploadTask t) {
    final c = Theme.of(context).colorScheme;
    final (String status, Widget? icon) = switch (t.status) {
      UploadStatus.queued => (l.uploadQueued, null),
      UploadStatus.uploading => (l.uploadProgress(formatBytes(t.sent, locale), formatBytes(t.size, locale)), null),
      UploadStatus.done => (l.uploadDone, Icon(Icons.check_circle_outline, color: c.primary)),
      UploadStatus.conflict => (l.uploadConflict, Icon(Icons.error_outline, color: c.error)),
      UploadStatus.error => (errorText(l, t.error!), Icon(Icons.error_outline, color: c.error)),
      UploadStatus.cancelled => (l.uploadCancelled, const Icon(Icons.block)),
    };
    return Padding(
      padding: const EdgeInsets.symmetric(horizontal: 24, vertical: 8),
      child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        Row(children: [
          Expanded(child: Text(t.name, maxLines: 1, overflow: TextOverflow.ellipsis)),
          ?icon,
          if (t.active)
            IconButton(
              tooltip: l.cancelButton,
              visualDensity: VisualDensity.compact,
              icon: const Icon(Icons.close),
              onPressed: () => uploads.cancel(t),
            ),
        ]),
        if (t.active) ...[
          const SizedBox(height: 4),
          LinearProgressIndicator(value: t.status == UploadStatus.queued ? null : t.progress),
        ],
        const SizedBox(height: 4),
        Text(status, style: TextStyle(color: c.onSurfaceVariant, fontSize: 13)),
        if (t.status == UploadStatus.conflict || t.status == UploadStatus.error)
          Wrap(spacing: 8, children: [
            if (t.status == UploadStatus.conflict)
              FilledButton.tonal(onPressed: () => uploads.replace(t), child: Text(l.replaceButton))
            else
              FilledButton.tonal(onPressed: () => uploads.retry(t), child: Text(l.retryButton)),
            TextButton(
              onPressed: () => uploads.dismiss(t),
              child: Text(t.status == UploadStatus.conflict ? l.skipButton : l.dismissButton),
            ),
          ]),
      ]),
    );
  }
}
