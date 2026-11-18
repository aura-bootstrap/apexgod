import 'dart:async';

import 'package:flutter/material.dart';

import '../../../theme.dart';
import '../../../widgets/top_toast.dart';
import '../app_state.dart';
import '../models.dart';
import 'styled_dropdown.dart';

/// 开发版独有区块:模板自动下载。向导单页化后生成选择由本地生成策略管辖,
/// 模板快照只冻结正文与自动下载,故按模板编辑仅保留此开关;
/// 显式保存追加模板版本,已创建任务沿用原快照。
class TemplateDeliverySection extends StatefulWidget {
  final AppState state;
  const TemplateDeliverySection({super.key, required this.state});

  @override
  State<TemplateDeliverySection> createState() => _TemplateDeliverySectionState();
}

class _TemplateDeliverySectionState extends State<TemplateDeliverySection> {
  TemplateDetail? _detail;
  bool _autoDownload = true;
  String _observedSelection = '';
  String _loadError = '';
  bool _loading = false;
  bool _busy = false;
  int _loadSerial = 0;

  AppState get st => widget.state;

  @override
  void initState() {
    super.initState();
    st.addListener(_onStateChanged);
    unawaited(_loadSelection());
  }

  @override
  void dispose() {
    _loadSerial++;
    st.removeListener(_onStateChanged);
    super.dispose();
  }

  String get _selectionKey {
    final id = st.selectedTemplateId;
    if (id.isEmpty) return '';
    for (final item in st.templates) {
      if (item.id == id) return item.selectionKey;
    }
    return id;
  }

  void _onStateChanged() {
    final next = _selectionKey;
    if (next != _observedSelection) unawaited(_loadSelection());
  }

  void _toast(String message, {bool error = false}) {
    if (!mounted) return;
    TopToast.show(context, message, error: error);
  }

  Future<void> _loadSelection() async {
    final id = st.selectedTemplateId;
    final selection = _selectionKey;
    _observedSelection = selection;
    final serial = ++_loadSerial;
    if (id.isEmpty) {
      setState(() {
        _detail = null;
        _loadError = '';
        _loading = false;
      });
      return;
    }
    setState(() {
      _loading = true;
      _loadError = '';
    });
    try {
      final detail = await st.templateDetail(id);
      if (!mounted || serial != _loadSerial) return;
      setState(() {
        _detail = detail;
        _autoDownload = detail.generation.autoDownload;
        _loading = false;
      });
    } catch (error) {
      if (!mounted || serial != _loadSerial) return;
      final message = error.toString().trim();
      setState(() {
        _detail = null;
        _loading = false;
        _loadError = message.isEmpty ? '操作失败，请重试' : message;
      });
      _toast('模板配置读取失败：$_loadError', error: true);
    }
  }

  void _selectTemplate(String? id) {
    if (id == null || id.isEmpty || _busy) return;
    if (id == st.selectedTemplateId) {
      if (_detail?.template.id != id && !_loading) unawaited(_loadSelection());
      return;
    }
    st.selectTemplate(id);
  }

  Future<void> _save() async {
    if (_busy) return;
    final detail = _detail;
    if (detail == null) {
      _toast('请先选择并加载一个模板', error: true);
      return;
    }
    setState(() => _busy = true);
    try {
      final saved = await st.saveGeneration(
        detail.template.id,
        detail.generation.copyWith(autoDownload: _autoDownload),
      );
      if (!mounted) return;
      setState(() {
        _detail = saved;
        _autoDownload = saved.generation.autoDownload;
        _observedSelection = saved.template.selectionKey;
      });
      _toast('模板自动下载已保存为 v${saved.template.version}；已创建任务沿用原快照');
    } catch (error) {
      _toast('模板自动下载保存失败：$error', error: true);
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  String _templateLabel(String id) {
    for (final item in st.templates) {
      if (item.id == id) return '${item.name} · $id · v${item.version}';
    }
    final selected = _detail;
    if (selected != null && selected.template.id == id) {
      return '${selected.template.name} · $id · v${selected.template.version}（已选模板）';
    }
    return '$id（已选模板）';
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return ListenableBuilder(
      listenable: st,
      builder: (context, _) {
        final options = <String>[
          if (st.selectedTemplateId.isNotEmpty &&
              !st.templates.any((item) => item.id == st.selectedTemplateId))
            st.selectedTemplateId,
          for (final item in st.templates) item.id,
        ];
        final selected = st.selectedTemplateId.isEmpty ? null : st.selectedTemplateId;
        final detail = _detail;
        return Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            StyledDropdown(
              key: const Key('generation-template-selector'),
              value: selected,
              options: options,
              labelOf: _templateLabel,
              showValue: selected != null,
              decoration: const InputDecoration(
                labelText: '文本模板',
                hintText: '请先在模板管理中创建模板',
              ),
              onChanged: _selectTemplate,
            ),
            if (_loading) ...[
              const SizedBox(height: 14),
              const LinearProgressIndicator(minHeight: 2),
            ],
            if (_loadError.isNotEmpty) ...[
              const SizedBox(height: 12),
              Row(children: [
                Expanded(
                  child: Text(
                    '模板配置读取失败：$_loadError',
                    style: TextStyle(fontSize: 12, color: t.danger),
                  ),
                ),
                TextButton(
                  onPressed: _busy ? null : _loadSelection,
                  child: const Text('重试'),
                ),
              ]),
            ],
            if (detail == null && !_loading && _loadError.isEmpty) ...[
              const SizedBox(height: 12),
              Text(
                '请先在「模板管理」创建本地模板；自动下载按模板保存。',
                style: TextStyle(fontSize: 12, color: t.faint),
              ),
            ],
            if (detail != null) ...[
              const SizedBox(height: 12),
              SwitchListTile(
                key: const Key('generation-auto-download'),
                value: _autoDownload,
                onChanged: _busy
                    ? null
                    : (value) => setState(() => _autoDownload = value),
                title: const Text('启用自动下载交付'),
                subtitle: const Text('远端生成完成后自动下载并交付到本地；关闭后可稍后手动下载。'),
                contentPadding: EdgeInsets.zero,
              ),
              const SizedBox(height: 8),
              Text(
                '当前编辑：${detail.template.name} · ${detail.template.id} · v${detail.template.version}。'
                '保存后生成新版本，历史版本与已创建任务的快照均不会被覆盖。',
                style: TextStyle(fontSize: 11.5, color: t.faint, height: 1.5),
              ),
              const SizedBox(height: 12),
              Align(
                alignment: Alignment.centerLeft,
                child: FilledButton.icon(
                  key: const Key('save-generation-button'),
                  onPressed: _busy || _loading ? null : _save,
                  icon: _busy
                      ? const SizedBox(
                          width: 16,
                          height: 16,
                          child: CircularProgressIndicator(strokeWidth: 2))
                      : const Icon(Icons.save_outlined, size: 17),
                  label: Text(_busy ? '保存中…' : '保存并追加版本'),
                ),
              ),
            ],
          ],
        );
      },
    );
  }
}