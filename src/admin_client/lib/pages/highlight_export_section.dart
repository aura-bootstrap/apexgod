import 'package:flutter/material.dart';

import '../config_def.dart';
import '../highlight_params.dart';
import '../params_store.dart';
import '../theme.dart';

/// 成片时长上下限：highlight.export 子域投影，与其余高光配置共用一次自动保存。
class HighlightExportSection extends StatefulWidget {
  final ConfigStore store;
  const HighlightExportSection({super.key, required this.store});

  @override
  State<HighlightExportSection> createState() => _HighlightExportSectionState();
}

class _HighlightExportSectionState extends State<HighlightExportSection> {
  final _controllers = <String, TextEditingController>{
    for (final key in ['min', 'max']) key: TextEditingController(),
  };

  ConfigStore get store => widget.store;

  @override
  void initState() {
    super.initState();
    store.addListener(_changed);
    store.ensureLoaded();
    _sync();
  }

  void _sync() {
    for (final entry in _controllers.entries) {
      final value = getPath(store.data, highlightExportPath(entry.key)) ??
          highlightExportDefaults[entry.key];
      final text = '$value';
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
    if (store.lastOrigin == EditOrigin.remote) _sync();
    setState(() {});
  }

  @override
  void didUpdateWidget(HighlightExportSection oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.store != store) {
      oldWidget.store.removeListener(_changed);
      store.addListener(_changed);
      store.ensureLoaded();
      _sync();
    }
  }

  @override
  void dispose() {
    store.removeListener(_changed);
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
    store.editManyFromForm({
      highlightExportPath('min'): min ?? text['min'],
      highlightExportPath('max'): max ?? text['max'],
      // 线上协议要求 default 字段；界面不提供默认时长选项，保存时取上限。
      highlightExportPath('default'): max ?? text['max'],
    });
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final enabled = !highlightIsLegacy(store.data);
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