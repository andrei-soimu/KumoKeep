import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import '../api/client.dart';
import '../api/models.dart';
import '../l10n/gen/app_localizations.dart';
import '../ui/format.dart';
import '../ui/logo.dart';
import 'session.dart';

/// Signs in with the server address, username or email and password, then
/// an authenticator or recovery code when two-step sign-in is on.
class SignInPage extends StatefulWidget {
  const SignInPage({super.key, required this.session});

  final Session session;

  @override
  State<SignInPage> createState() => _SignInPageState();
}

class _SignInPageState extends State<SignInPage> {
  final _form = GlobalKey<FormState>();
  late final _server = TextEditingController(text: widget.session.lastServer);
  final _login = TextEditingController();
  final _password = TextEditingController();
  final _code = TextEditingController();

  bool _showPassword = false;
  bool _busy = false;
  String? _error;

  // The second step, once the password is right.
  ApiClient? _client;
  PendingSignIn? _pending;
  bool _recovery = false;

  @override
  void dispose() {
    _server.dispose();
    _login.dispose();
    _password.dispose();
    _code.dispose();
    super.dispose();
  }

  Future<void> _run(Future<void> Function() f) async {
    FocusScope.of(context).unfocus();
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      await f();
    } catch (e) {
      if (!mounted) return;
      final l = AppLocalizations.of(context);
      setState(() => _error = errorText(l, e));
      if (e is ApiException && e.code == 'wrong_two_step_code') _code.clear();
      if (e is ApiException && e.code == 'login_expired') _back();
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Future<void> _signIn() async {
    if (!_form.currentState!.validate()) return;
    final server = Session.parseServer(_server.text)!;
    await _run(() async {
      final client = widget.session.clientFor(server);
      await client.checkServer();
      final r = await client.signIn(_login.text.trim(), _password.text, widget.session.deviceName);
      await _finish(client, r);
    });
  }

  Future<void> _verify() async {
    final code = _code.text.trim();
    if (code.isEmpty) return;
    await _run(() async {
      final r = await _client!.finishSecondStep(_pending!.token, _recovery ? 'recovery_code' : 'totp', code);
      await _finish(_client!, r);
    });
  }

  Future<void> _finish(ApiClient client, SignInResult r) async {
    if (r.pending != null) {
      setState(() {
        _client = client;
        _pending = r.pending;
        _recovery = !r.pending!.methods.contains('totp');
        _code.clear();
      });
      return;
    }
    _password.clear();
    await widget.session.signedIn(client, r.tokens!);
  }

  void _back() => setState(() {
        _client?.close();
        _client = null;
        _pending = null;
        _code.clear();
      });

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    return Scaffold(
      body: SafeArea(
        child: Center(
          child: SingleChildScrollView(
            padding: const EdgeInsets.all(24),
            child: ConstrainedBox(
              constraints: const BoxConstraints(maxWidth: 420),
              child: AutofillGroup(
                child: _pending == null ? _passwordStep(l) : _secondStep(l, _pending!),
              ),
            ),
          ),
        ),
      ),
    );
  }

  Widget _header(String title, String? subtitle) {
    final t = Theme.of(context).textTheme;
    return Column(children: [
      const Logo(size: 56),
      const SizedBox(height: 16),
      Text(title, style: t.headlineSmall, textAlign: TextAlign.center),
      if (subtitle != null) ...[
        const SizedBox(height: 4),
        Text(subtitle, style: t.bodyMedium?.copyWith(color: Theme.of(context).colorScheme.onSurfaceVariant)),
      ],
      const SizedBox(height: 24),
    ]);
  }

  Widget _errorBox(String text) {
    final c = Theme.of(context).colorScheme;
    return Container(
      margin: const EdgeInsets.only(bottom: 16),
      padding: const EdgeInsets.all(12),
      decoration: BoxDecoration(color: c.errorContainer, borderRadius: BorderRadius.circular(8)),
      child: Text(text, style: TextStyle(color: c.onErrorContainer)),
    );
  }

  Widget _passwordStep(AppLocalizations l) {
    final c = Theme.of(context).colorScheme;
    return Form(
      key: _form,
      child: Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
        _header(l.signInTitle, l.signInSubtitle),
        if (widget.session.signedOutByServer && _error == null) _errorBox(l.signedOutByServer),
        if (_error != null) _errorBox(_error!),
        TextFormField(
          controller: _server,
          decoration: InputDecoration(labelText: l.serverLabel, hintText: l.serverHint, border: const OutlineInputBorder()),
          keyboardType: TextInputType.url,
          autocorrect: false,
          textInputAction: TextInputAction.next,
          validator: (v) => Session.parseServer(v ?? '') == null ? l.errServerAddress : null,
        ),
        const SizedBox(height: 16),
        TextFormField(
          controller: _login,
          decoration: InputDecoration(labelText: l.loginLabel, border: const OutlineInputBorder()),
          autofillHints: const [AutofillHints.username, AutofillHints.email],
          keyboardType: TextInputType.emailAddress,
          autocorrect: false,
          textInputAction: TextInputAction.next,
          validator: (v) => (v ?? '').trim().isEmpty ? l.errRequired : null,
        ),
        const SizedBox(height: 16),
        TextFormField(
          controller: _password,
          decoration: InputDecoration(
            labelText: l.passwordLabel,
            border: const OutlineInputBorder(),
            suffixIcon: IconButton(
              tooltip: _showPassword ? l.hidePassword : l.showPassword,
              icon: Icon(_showPassword ? Icons.visibility_off_outlined : Icons.visibility_outlined),
              onPressed: () => setState(() => _showPassword = !_showPassword),
            ),
          ),
          obscureText: !_showPassword,
          autofillHints: const [AutofillHints.password],
          textInputAction: TextInputAction.done,
          onFieldSubmitted: (_) => _busy ? null : _signIn(),
          validator: (v) => (v ?? '').isEmpty ? l.errRequired : null,
        ),
        const SizedBox(height: 24),
        FilledButton(
          onPressed: _busy ? null : _signIn,
          style: FilledButton.styleFrom(minimumSize: const Size.fromHeight(48)),
          child: _busy
              ? const SizedBox(width: 20, height: 20, child: CircularProgressIndicator(strokeWidth: 2))
              : Text(l.signInButton),
        ),
        const SizedBox(height: 16),
        Text(l.deviceNote(widget.session.deviceName),
            textAlign: TextAlign.center, style: TextStyle(color: c.onSurfaceVariant, fontSize: 13)),
      ]),
    );
  }

  Widget _secondStep(AppLocalizations l, PendingSignIn p) {
    final canTotp = p.methods.contains('totp');
    final canRecovery = p.methods.contains('recovery_code');
    if (!canTotp && !canRecovery) {
      return Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
        _header(l.secondStepTitle, null),
        Text(l.passkeyOnly),
        const SizedBox(height: 24),
        OutlinedButton(onPressed: _back, child: Text(l.backButton)),
      ]);
    }
    return Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
      _header(l.secondStepTitle, null),
      if (_error != null) _errorBox(_error!),
      Text(_recovery ? l.recoveryPrompt : l.totpPrompt),
      const SizedBox(height: 16),
      TextField(
        key: ValueKey(_recovery),
        controller: _code,
        autofocus: true,
        decoration: InputDecoration(
          labelText: _recovery ? l.recoveryLabel : l.totpLabel,
          border: const OutlineInputBorder(),
        ),
        keyboardType: _recovery ? TextInputType.visiblePassword : TextInputType.number,
        autofillHints: _recovery ? null : const [AutofillHints.oneTimeCode],
        inputFormatters: _recovery ? null : [FilteringTextInputFormatter.digitsOnly, LengthLimitingTextInputFormatter(6)],
        autocorrect: false,
        onChanged: (v) {
          if (!_recovery && v.length == 6 && !_busy) _verify();
        },
        onSubmitted: (_) => _busy ? null : _verify(),
      ),
      const SizedBox(height: 24),
      FilledButton(
        onPressed: _busy ? null : _verify,
        style: FilledButton.styleFrom(minimumSize: const Size.fromHeight(48)),
        child: _busy
            ? const SizedBox(width: 20, height: 20, child: CircularProgressIndicator(strokeWidth: 2))
            : Text(l.verifyButton),
      ),
      const SizedBox(height: 8),
      if (canTotp && canRecovery)
        TextButton(
          onPressed: _busy
              ? null
              : () => setState(() {
                    _recovery = !_recovery;
                    _error = null;
                    _code.clear();
                  }),
          child: Text(_recovery ? l.useAuthenticator : l.useRecoveryCode),
        ),
      TextButton(onPressed: _busy ? null : _back, child: Text(l.backButton)),
    ]);
  }
}
