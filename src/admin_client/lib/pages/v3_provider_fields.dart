import 'package:flutter/material.dart';

import '../api.dart';
import '../config_def.dart';
import '../params_store.dart';
import '../theme.dart';

class V3PolicyExtras extends StatelessWidget {
  final ConfigStore store;
  const V3PolicyExtras({super.key, required this.store});

  @override
  Widget build(BuildContext context) {
    return Column(
      children: [
        V3TemplateSummary(store: store),
        const SizedBox(height: 16),
        Card(
          key: const Key('v3-provider-secrets'),
          child: Padding(
            padding: const EdgeInsets.all(20),
            child: LayoutBuilder(
              builder: (context, constraints) {
                final width = constraints.maxWidth >= 760
                    ? (constraints.maxWidth - 24) / 2
                    : constraints.maxWidth;
                return Wrap(
                  spacing: 24,
                  runSpacing: 20,
                  children: [
                    SizedBox(
                      width: width,
                      child: ProviderSecretField(
                        store: store,
                        provider: Provider.deepseek,
                        title: 'DeepSeek Key',
                      ),
                    ),
                    SizedBox(
                      width: width,
                      child: ProviderSecretField(
                        store: store,
                        provider: Provider.minimax,
                        title: 'MiniMax H3 Key',
                      ),
                    ),
                  ],
                );
              },
            ),
          ),
        ),
      ],
    );
  }
}

class V3TemplateSummary extends StatelessWidget {
  final ConfigStore store;
  const V3TemplateSummary({super.key, required this.store});

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final raw = getPath(store.data, 'server.templates');
    final templates = raw is List ? raw : const [];
    return Card(
      key: const Key('v3-template-summary'),
      child: Padding(
        padding: const EdgeInsets.all(20),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text(
              '文本模板',
              style: TextStyle(
                fontSize: 14,
                fontWeight: FontWeight.w700,
                color: t.ink,
              ),
            ),
            const SizedBox(height: 6),
            Text(
              '已配置 ${templates.length} 个模板；完整六字段列表请使用本页 JSON 编辑',
              style: TextStyle(fontSize: 12, color: t.faint),
            ),
            for (final item in templates.take(3))
              if (item is Map)
                Padding(
                  padding: const EdgeInsets.only(top: 8),
                  child: Text(
                    '${item['id'] ?? ''} · v${item['version'] ?? ''} · ${item['name'] ?? ''}',
                    key: Key('v3-template-${item['id'] ?? ''}'),
                    style: TextStyle(fontSize: 12.5, color: t.dim),
                  ),
                ),
          ],
        ),
      ),
    );
  }
}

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
      _controller.clear();
      _resetRevision = widget.store.secretResetRevision;
      widget.store.addListener(_onStoreChanged);
    }
  }

  void _onStoreChanged() {
    if (!mounted) return;
    if (_resetRevision != widget.store.secretResetRevision) {
      _resetRevision = widget.store.secretResetRevision;
      _controller.clear();
    }
    setState(() {});
  }

  Future<void> _save() async {
    final saved = await widget.store.saveProviderKey(
      widget.provider,
      _controller.text,
    );
    if (saved && mounted) _controller.clear();
  }

  @override
  void dispose() {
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
          status.isSet ? '已设置：${status.maskedKey}' : '未设置',
          key: Key('provider-key-status-$name'),
          style: TextStyle(fontSize: 12, color: t.faint),
        ),
        const SizedBox(height: 9),
        LayoutBuilder(
          builder: (context, constraints) {
            final button = FilledButton(
              key: Key('provider-key-save-$name'),
              onPressed: saving ? null : _save,
              child: Text(saving ? '保存中…' : status.isSet ? '替换 Key' : '设置 Key'),
            );
            final input = TextField(
              key: Key('provider-key-input-$name'),
              controller: _controller,
              obscureText: true,
              enableSuggestions: false,
              autocorrect: false,
              decoration: const InputDecoration(hintText: '输入新 Key'),
            );
            if (constraints.maxWidth < 360) {
              return Column(
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: [input, const SizedBox(height: 8), button],
              );
            }
            return Row(
              children: [
                Expanded(child: input),
                const SizedBox(width: 8),
                button,
              ],
            );
          },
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
