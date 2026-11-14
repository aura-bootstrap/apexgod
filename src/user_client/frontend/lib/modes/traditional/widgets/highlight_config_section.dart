import 'package:flutter/material.dart';

import '../app_state.dart';
import '../highlight_params.dart';
import '../models.dart';
import '../../../theme.dart';
import 'param_field.dart';

/// 高光配置子块(管理版 HighlightConfigSection 的用户版子集副本):仅暴露用户可
/// 本地覆盖的 quality/window 两组,字段控件/排版与管理版逐字同构(滑杆+数值框);
/// 流式 ASR 与本地音频检测属服务器托管,用户版不呈现。编辑即写 config.json 本地覆盖域。
/// 稀疏覆盖语义保留:数值框留空=沿用服务器,滑杆 resting 在行程左端并淡化;
/// 一旦拖动/输入即产生本地覆盖,右上角"恢复沿用"可清回缺项。
enum HighlightConfigGroup { quality, window }

/// 高光数值指标的滑杆定义:管理版 highlight_config_section.highlightFieldDefs 的
/// 用户版子集,条目逐字一致。sliderMin/Max 是推荐行程,hardMin/Max 放宽到物理极限。
const highlightFieldDefs = <String, FieldDef>{
  'min_highlight_score': FieldDef('min_highlight_score', '高光质量门槛', FieldKind.slider,
      sliderMin: 0, sliderMax: 1, hardMin: 0, hardMax: 1),
  'min_completeness_score': FieldDef('min_completeness_score', '完整度门槛', FieldKind.slider,
      sliderMin: 0, sliderMax: 1, hardMin: 0, hardMax: 1),
  'min_highlights_per_episode': FieldDef('min_highlights_per_episode', '每集最少高光数', FieldKind.slider,
      sliderMin: 0, sliderMax: 10, hardMin: 0, hardMax: 100, rangeInteger: true),
  'max_highlights_per_episode': FieldDef('max_highlights_per_episode', '每集最多高光数', FieldKind.slider,
      sliderMin: 0, sliderMax: 20, hardMin: 0, hardMax: 200, rangeInteger: true),
  'candidate_min_sec': FieldDef('candidate_min_sec', '候选最短秒数', FieldKind.slider,
      sliderMin: 1, sliderMax: 60, hardMin: 0, hardMax: 600, unit: '秒'),
  'candidate_target_sec': FieldDef('candidate_target_sec', '候选目标秒数', FieldKind.slider,
      sliderMin: 1, sliderMax: 60, hardMin: 0, hardMax: 600, unit: '秒'),
  'candidate_max_sec': FieldDef('candidate_max_sec', '候选最长秒数', FieldKind.slider,
      sliderMin: 1, sliderMax: 120, hardMin: 0, hardMax: 1200, unit: '秒'),
};

class HighlightConfigSection extends StatefulWidget {
  final AppState state;
  final HighlightConfigGroup group;
  const HighlightConfigSection({
    super.key,
    required this.state,
    required this.group,
  });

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
    return switch (widget.group) {
      HighlightConfigGroup.quality => _qualityGroup(),
      HighlightConfigGroup.window => _fields([
          _numberField('candidate_min_sec'),
          _numberField('candidate_target_sec'),
          _numberField('candidate_max_sec'),
        ]),
    };
  }

  Widget _qualityGroup() {
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        _fields([
          _numberField('min_highlight_score'),
          _numberField('min_completeness_score'),
          _numberField('min_highlights_per_episode'),
          _numberField('max_highlights_per_episode'),
        ], key: const Key('highlight-config-section')),
        const SizedBox(height: 16),
        _scoringSelectionToggle(),
      ],
    );
  }

  /// 评分选择开关：不在分析指标默认表内，服务端关闭态直接省略该键，
  /// 因此这里只认显式 true，缺项即关闭。用户版本地开启恒胜、关闭不撤销管理版。
  Widget _scoringSelectionToggle() {
    const path = 'highlight.analysis.scoring_selection_disabled';
    final enabled = !highlightIsLegacy(state.config);
    final value = getPath(state.config, path) == true;
    return FieldShell(
      def: const FieldDef(
        'scoring_selection_disabled',
        '跳过评分（全部候选出片）',
        FieldKind.bool,
        hint: '开启后每个候选窗口直裁当高光，跳过质量门槛、去重、总目标与每集上限；'
            '成片时长区间同时接管候选窗口上下限。管理版已开启时本地关闭不生效。',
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
    final override = asDouble(highlightAnalysisValue(state.config, key));
    final inherit = override == null;
    final control = FieldShell(
      def: def,
      trailing: inherit
          ? Text('沿用服务器',
              style: TextStyle(
                  fontSize: 11.5,
                  color: context.tokens.faint,
                  fontFamily: AppConst.fontFamily))
          : IconButton(
              icon: Icon(Icons.undo, size: 16, color: context.tokens.dim),
              tooltip: '恢复沿用服务器',
              visualDensity: VisualDensity.compact,
              padding: EdgeInsets.zero,
              constraints: const BoxConstraints(),
              onPressed: disabled
                  ? null
                  : () => state.editConfig(highlightAnalysisPath(key), null),
            ),
      child: SliderNumberField(
        key: ValueKey('hl-user-$key'),
        def: def,
        value: override ?? def.sliderMin,
        inherit: inherit,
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