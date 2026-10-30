import 'dart:async';

import 'package:flutter/material.dart';

import '../api.dart';
import '../params_store.dart';
import '../theme.dart';

class ProviderSecretField extends StatefulWidget {
  final ConfigStore store;
  final Provider provider;
  final String title;
  const ProviderSecretField({
    super.key,
    required this.store,
    required this.provider,
    required this.title,
  });

  @override
  State<ProviderSecretField> createState() => _ProviderSecretFieldState();
}

class _ProviderSecretFieldState extends State<ProviderSecretField> {
  final TextEditingController _controller = TextEditingController();
  late int _resetRevision;
  Timer? _debounce;
  bool _obscure = true;

  @override
  void initState() {
    super.initState();
    _resetRevision = widget.store.secretResetRevision;
    widget.store.addListener(_onStoreChanged);
  }

  @override
  void didUpdateWidget(ProviderSecretField oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.store != widget.store) {
      oldWidget.store.removeListener(_onStoreChanged);
      _debounce?.cancel();
      _controller.clear();
      _resetRevision = widget.store.secretResetRevision;
      widget.store.addListener(_onStoreChanged);
    }
  }

  void _onStoreChanged() {
    if (!mounted) return;
    if (_resetRevision != widget.store.secretResetRevision) {
      _resetRevision = widget.store.secretResetRevision;
      _debounce?.cancel();
      _controller.clear();
    }
    setState(() {});
  }

  void _onChanged(String key) {
    _debounce?.cancel();
    if (key.isEmpty) return;
    _debounce = Timer(const Duration(seconds: 1), _save);
  }

  Future<void> _save() async {
    await widget.store.saveProviderKey(widget.provider, _controller.text);
  }

  @override
  void dispose() {
    _debounce?.cancel();
    widget.store.removeListener(_onStoreChanged);
    _controller.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final status = widget.store.providerSecretStatus(widget.provider);
    final saving = widget.store.providerSecretSaving(widget.provider);
    final error = widget.store.providerSecretError(widget.provider);
    final name = widget.provider.name;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Text(
          widget.title,
          style: TextStyle(
            fontSize: 13,
            fontWeight: FontWeight.w700,
            color: t.ink,
          ),
        ),
        const SizedBox(height: 6),
        Text(
          status.isSet ? '已设置' : '未设置',
          key: Key('provider-key-status-$name'),
          style: TextStyle(fontSize: 12, color: t.faint),
        ),
        const SizedBox(height: 9),
        TextField(
          key: Key('provider-key-input-$name'),
          controller: _controller,
          enabled: !saving,
          obscureText: _obscure,
          enableSuggestions: false,
          autocorrect: false,
          onChanged: _onChanged,
          decoration: InputDecoration(
            hintText: '********',
            suffixIcon: IconButton(
              key: Key('provider-key-visibility-$name'),
              tooltip: _obscure ? '显示 Key' : '隐藏 Key',
              icon: Icon(
                _obscure ? Icons.visibility_off : Icons.visibility,
                size: 18,
              ),
              onPressed: () => setState(() => _obscure = !_obscure),
            ),
          ),
        ),
        if (error.isNotEmpty)
          Padding(
            padding: const EdgeInsets.only(top: 6),
            child: Text(
              error,
              key: Key('provider-key-error-$name'),
              style: TextStyle(fontSize: 12, color: t.danger),
            ),
          ),
      ],
    );
  }
}
