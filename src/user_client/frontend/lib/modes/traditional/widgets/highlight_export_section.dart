import 'package:flutter/material.dart';

import '../app_state.dart';
import '../highlight_params.dart';
import '../models.dart';
import '../../../theme.dart';

/// 成片时长上下限(管理版 HighlightExportSection 的用户版副本):highlight.export
/// 子域投影,与其余高光配置共用一次自动保存。稀疏覆盖:缺项留空=沿用服务器。
class HighlightExportSection extends StatefulWidget {
  final AppState state;
  const HighlightExportSection({super.key, required this.state});

  @override
  State<HighlightExportSection> createState() => _HighlightExportSectionState();
}

class _HighlightExportSectionState extends State<HighlightExportSection> {
  final _controllers = <String, TextEditingController>{
    for (final key in ['min', 'max']) key: TextEditingController(),
  };

  AppState get state => widget.state;

  @override
  void initState() {
    super.initState();
    state.addListener(_changed);
    _sync();
  }

  void _sync() {
    for (final entry in _controllers.entries) {
      final value = getPath(state.config, highlightExportPath(entry.key));
      final text = value == null ? '' : '$value';
      if (entry.value.text != text) {
        entry.value.value = TextEditingValue(
          text: text,
          selection: TextSelection.collapsed(offset: text.length),
        );
      }
    }
  }

  void _changed() {
    if (!mounted) return;
    if (state.lastOrigin == EditOrigin.remote) _sync();
    setState(() {});
  }

  @override
  void didUpdateWidget(HighlightExportSection oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.state != state) {
      oldWidget.state.removeListener(_changed);
      state.addListener(_changed);
      _sync();
    }
  }

  @override
  void dispose() {
    state.removeListener(_changed);
    for (final controller in _controllers.values) {
      controller.dispose();
    }
    super.dispose();
  }

  void _edit(String field, String raw) {
    final text = {
      for (final key in ['min', 'max'])
        key: key == field ? raw : _controllers[key]!.text,
    };
    final min = int.tryParse(text['min']!);
    final max = int.tryParse(text['max']!);
    state.editManyConfig({
      highlightExportPath('min'): min ?? text['min'],
      highlightExportPath('max'): max ?? text['max'],
      // 线上协议要求 default 字段；界面不提供默认时长选项，保存时取上限。
      highlightExportPath('default'): max ?? text['max'],
    });
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final enabled = !highlightIsLegacy(state.config);
    return Padding(
      key: const Key('highlight-export-section'),
      padding: const EdgeInsets.symmetric(vertical: 4),
      child: Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
        Wrap(spacing: 20, runSpacing: 16, children: [
          for (final entry in {'min': '最小成片时长（秒）', 'max': '最大成片时长（秒）'}.entries)
            SizedBox(width: 240, child: TextFormField(
              key: Key('highlight-export-${entry.key}'),
              controller: _controllers[entry.key],
              enabled: enabled,
              keyboardType: TextInputType.number,
              textInputAction: entry.key == 'max' ? TextInputAction.done : TextInputAction.next,
              decoration: InputDecoration(labelText: entry.value),
              onChanged: (raw) => _edit(entry.key, raw),
            )),
        ]),
        const SizedBox(height: 8),
        Text('整数秒：3 ≤ 最小 ≤ 最大 ≤ 60；按内容自动选长，每条仅取单集连续区间',
            style: TextStyle(color: t.dim, fontSize: 12)),
      ]),
    );
  }
}