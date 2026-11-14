import 'package:flutter/material.dart';

import '../app_state.dart';
import '../highlight_params.dart';
import '../models.dart';
import '../../../theme.dart';
import 'param_field.dart';

/// 成片时长上下限(管理版 HighlightExportSection 的用户版副本):highlight.export
/// 子域投影,双滑头区间控件与管理版逐字同构,与其余高光配置共用一次自动保存。
/// 稀疏覆盖:缺项=沿用服务器,界面以默认表回显(不淡化不留空);编辑即写本地覆盖,
/// 有覆盖时右上角"恢复沿用"可清回缺项。
class HighlightExportSection extends StatefulWidget {
  final AppState state;
  const HighlightExportSection({super.key, required this.state});

  @override
  State<HighlightExportSection> createState() => _HighlightExportSectionState();
}

const _exportDef = FieldDef(
  'highlight-export',
  '成片时长区间',
  FieldKind.range,
  sliderMin: 3,
  sliderMax: 60,
  hardMin: 0,
  hardMax: 600,
  unit: '秒',
  rangeInteger: true,
);

class _HighlightExportSectionState extends State<HighlightExportSection> {
  AppState get state => widget.state;

  @override
  void initState() {
    super.initState();
    state.addListener(_changed);
  }

  void _changed() {
    if (!mounted) return;
    setState(() {});
  }

  @override
  void didUpdateWidget(HighlightExportSection oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.state != state) {
      oldWidget.state.removeListener(_changed);
      state.addListener(_changed);
    }
  }

  @override
  void dispose() {
    state.removeListener(_changed);
    super.dispose();
  }

  void _edit(double lo, double hi) {
    final min = lo.round();
    final max = hi.round();
    state.editManyConfig({
      highlightExportPath('min'): min,
      highlightExportPath('max'): max,
      // 线上协议要求 default 字段；界面不提供默认时长选项，保存时取上限。
      highlightExportPath('default'): max,
    });
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final disabled = highlightIsLegacy(state.config);
    final overrideMin =
        asDouble(getPath(state.config, highlightExportPath('min')));
    final overrideMax =
        asDouble(getPath(state.config, highlightExportPath('max')));
    final overridden = overrideMin != null || overrideMax != null;
    final value = {
      'min': overrideMin ?? asDouble(highlightExportDefaults['min'])!,
      'max': overrideMax ?? asDouble(highlightExportDefaults['max'])!,
    };
    final control = FieldShell(
      def: _exportDef,
      // 与管理版同形态:无覆盖不挂 trailing;有覆盖才露"恢复沿用"。
      trailing: overridden
          ? IconButton(
              icon: Icon(Icons.undo, size: 16, color: t.dim),
              tooltip: '恢复沿用服务器',
              visualDensity: VisualDensity.compact,
              padding: EdgeInsets.zero,
              constraints: const BoxConstraints(),
              onPressed: disabled
                  ? null
                  : () => state.editConfig(highlightExportDomainPath, null),
            )
          : null,
      child: RangeField(
        key: const ValueKey('hl-user-export'),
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
        Text('整数秒：3 ≤ 最小 ≤ 最大 ≤ 60；按内容自动选长，每条仅取单集连续区间',
            style: TextStyle(color: t.dim, fontSize: 12)),
      ]),
    );
  }
}