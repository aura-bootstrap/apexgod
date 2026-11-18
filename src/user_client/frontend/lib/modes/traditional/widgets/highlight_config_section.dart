import 'package:flutter/material.dart';

import '../app_state.dart';
import '../highlight_params.dart';
import '../models.dart';
import '../../../theme.dart';
import 'param_field.dart';

/// 高光配置子块(管理版 HighlightConfigSection 的用户版子集副本):仅暴露用户可
/// 本地覆盖的 quality 组,字段控件/排版与管理版逐字同构(滑杆+数值框);
/// 候选窗口上下限由成片时长区间推算,用户版不呈现;流式 ASR 与本地音频检测属
/// 服务器托管,用户版不呈现。编辑即写 config.json 本地覆盖域。
/// 稀疏覆盖语义保留:缺项=沿用服务器,界面以服务端最新下发回显(本地不存初始值);
/// 一旦拖动/输入即产生本地覆盖并恒胜服务器下发,不提供清回缺项的入口。

/// 高光数值指标的滑杆定义:管理版 highlight_config_section.highlightFieldDefs 的
/// 用户版子集,条目逐字一致。sliderMin/Max 是推荐行程,hardMin/Max 放宽到物理极限。
/// 质量/完整度门槛不下放用户版:恒用服务器(管理版)值,本地不可覆盖。
const highlightFieldDefs = <String, FieldDef>{
  'min_highlights_per_episode': FieldDef('min_highlights_per_episode', '每集最少高光数', FieldKind.slider,
      sliderMin: 0, sliderMax: 10, hardMin: 0, hardMax: 100, rangeInteger: true),
  'max_highlights_per_episode': FieldDef('max_highlights_per_episode', '每集最多高光数', FieldKind.slider,
      sliderMin: 0, sliderMax: 20, hardMin: 0, hardMax: 200, rangeInteger: true),
};

class HighlightConfigSection extends StatefulWidget {
  final AppState state;
  const HighlightConfigSection({super.key, required this.state});

  @override
  State<HighlightConfigSection> createState() => _HighlightConfigSectionState();
}

class _HighlightConfigSectionState extends State<HighlightConfigSection> {
  AppState get state => widget.state;

  @override
  void initState() {
    super.initState();
    state.addListener(_onStoreChanged);
  }

  @override
  void didUpdateWidget(HighlightConfigSection oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.state != state) {
      oldWidget.state.removeListener(_onStoreChanged);
      state.addListener(_onStoreChanged);
    }
  }

  void _onStoreChanged() {
    if (!mounted) return;
    setState(() {});
  }

  @override
  void dispose() {
    state.removeListener(_onStoreChanged);
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    return _qualityGroup();
  }

  Widget _qualityGroup() {
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        _scoringSelectionToggle(),
        const SizedBox(height: 16),
        _fields([
          _numberField('min_highlights_per_episode'),
          _numberField('max_highlights_per_episode'),
        ], key: const Key('highlight-config-section')),
      ],
    );
  }

  /// 评分选择开关：本地显式覆盖恒胜；缺项回落服务端最新下发视图。
  Widget _scoringSelectionToggle() {
    const path = 'highlight.analysis.scoring_selection_disabled';
    final enabled = !highlightIsLegacy(state.config);
    final value = (getPath(state.config, path) ??
            state.highlightServer?.analysis['scoring_selection_disabled']) ==
        true;
    return FieldShell(
      def: const FieldDef(
        'scoring_selection_disabled',
        '快速模式',
        FieldKind.bool,
        caption: '开启快速模式，产出更快；关闭快速模式，质量更高。',
      ),
      child: Row(children: [
        Switch(
          key: const Key('highlight-field-scoring_selection_disabled'),
          value: value,
          onChanged: enabled
              ? (next) => state.editConfig(path, next)
              : null,
        ),
        const SizedBox(width: 4),
        Text(value ? '已开启' : '已关闭',
            style: TextStyle(
                fontSize: 12.5,
                fontWeight: FontWeight.w600,
                color: context.tokens.dim)),
      ]),
    );
  }

  Widget _fields(List<Widget> fields, {Key? key}) => Wrap(
        key: key,
        spacing: 20,
        runSpacing: 16,
        children: fields,
      );

  Widget _numberField(String key) {
    final def = highlightFieldDefs[key]!;
    final disabled = highlightIsLegacy(state.config);
    final value = asDouble(highlightAnalysisOverride(state.config, key) ??
            state.highlightServer?.analysis[key]) ??
        def.sliderMin;
    final control = FieldShell(
      def: def,
      child: SliderNumberField(
        key: ValueKey('hl-user-$key'),
        def: def,
        value: value,
        onChanged: (v) => state.editConfig(
          highlightAnalysisPath(key),
          def.rangeInteger ? v.round() : v,
        ),
      ),
    );
    return SizedBox(
      key: Key('highlight-field-$key'),
      width: 340,
      child: IgnorePointer(
        ignoring: disabled,
        child: Opacity(opacity: disabled ? 0.45 : 1, child: control),
      ),
    );
  }
}