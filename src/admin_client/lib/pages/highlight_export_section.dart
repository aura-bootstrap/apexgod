import 'package:flutter/material.dart';

import '../config_def.dart';
import '../highlight_params.dart';
import '../params_store.dart';
import '../theme.dart';
import '../widgets/param_field.dart';

/// 成片时长上下限：highlight.export 子域投影，双滑头区间控件，与其余高光配置共用一次自动保存。
class HighlightExportSection extends StatefulWidget {
  final ConfigStore store;
  const HighlightExportSection({super.key, required this.store});

  @override
  State<HighlightExportSection> createState() => _HighlightExportSectionState();
}

const _exportDef = FieldDef(
  'highlight-export',
  '成片时长区间',
  FieldKind.range,
  sliderMin: 3,
  sliderMax: 900,
  hardMin: 3,
  hardMax: 900,
  unit: '秒',
  rangeInteger: true,
);

class _HighlightExportSectionState extends State<HighlightExportSection> {
  ConfigStore get store => widget.store;

  @override
  void initState() {
    super.initState();
    store.addListener(_changed);
    store.ensureLoaded();
  }

  void _changed() {
    if (!mounted) return;
    // 区间控件自持编辑态：远端接管经 didUpdateWidget 回同步，编辑期间不回冲光标。
    setState(() {});
  }

  @override
  void didUpdateWidget(HighlightExportSection oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.store != store) {
      oldWidget.store.removeListener(_changed);
      store.addListener(_changed);
      store.ensureLoaded();
    }
  }

  @override
  void dispose() {
    store.removeListener(_changed);
    super.dispose();
  }

  void _edit(double lo, double hi) {
    final min = lo.round();
    final max = hi.round();
    store.editManyFromForm({
      highlightExportPath('min'): min,
      highlightExportPath('max'): max,
      // 线上协议要求 default 字段；界面不提供默认时长选项，保存时取上限。
      highlightExportPath('default'): max,
    });
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final disabled = highlightIsLegacy(store.data);
    final value = {
      'min': getPath(store.data, highlightExportPath('min')) ??
          highlightExportDefaults['min'],
      'max': getPath(store.data, highlightExportPath('max')) ??
          highlightExportDefaults['max'],
    };
    final control = FieldShell(
      def: _exportDef,
      child: RangeField(
        // 版本键：远端接管时重建控件强制回同步，本地编辑期间版本不变保留光标。
        key: ValueKey('hl-export-${store.version}'),
        def: _exportDef,
        value: value,
        onChanged: _edit,
      ),
    );
    return Padding(
      key: const Key('highlight-export-section'),
      padding: const EdgeInsets.symmetric(vertical: 4),
      child: Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
        IgnorePointer(
          ignoring: disabled,
          child: Opacity(opacity: disabled ? 0.45 : 1, child: control),
        ),
        const SizedBox(height: 8),
        Text('整数秒：3 ≤ 最小 ≤ 最大 ≤ 900；按内容自动选长，每条仅取单集连续区间',
            style: TextStyle(color: t.dim, fontSize: 12)),
      ]),
    );
  }
}