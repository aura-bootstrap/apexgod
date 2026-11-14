import 'package:flutter/material.dart';

import '../app_state.dart';
import '../highlight_params.dart';
import '../models.dart';
import '../../../theme.dart';
import 'param_field.dart';

/// 高光配置子块(管理版 HighlightConfigSection 的用户版子集副本):仅暴露用户可
/// 本地覆盖的 quality/window 两组,字段控件/排版与管理版逐字同构;流式 ASR 与
/// 本地音频检测属服务器托管,用户版不呈现。编辑即写 config.json 本地覆盖域。
enum HighlightConfigGroup { quality, window }

const _groupFieldKeys = <HighlightConfigGroup, List<String>>{
  HighlightConfigGroup.quality: [
    'min_highlight_score',
    'min_completeness_score',
    'min_highlights_per_episode',
    'max_highlights_per_episode',
  ],
  HighlightConfigGroup.window: [
    'candidate_min_sec',
    'candidate_target_sec',
    'candidate_max_sec',
  ],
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
  final Map<String, TextEditingController> _fieldControllers = {};

  AppState get state => widget.state;

  @override
  void initState() {
    super.initState();
    for (final key in _groupFieldKeys[widget.group] ?? const <String>[]) {
      _fieldControllers[key] = TextEditingController(
        text: _fieldText(highlightAnalysisValue(state.config, key)),
      );
    }
    state.addListener(_onStoreChanged);
  }

  String _fieldText(Object? value) => value == null ? '' : '$value';

  void _syncFieldControllers() {
    for (final entry in _fieldControllers.entries) {
      final text = _fieldText(highlightAnalysisValue(state.config, entry.key));
      if (entry.value.text == text) continue;
      entry.value.value = TextEditingValue(
        text: text,
        selection: TextSelection.collapsed(offset: text.length),
      );
    }
  }

  @override
  void didUpdateWidget(HighlightConfigSection oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.state != state) {
      oldWidget.state.removeListener(_onStoreChanged);
      _syncFieldControllers();
      state.addListener(_onStoreChanged);
    }
  }

  void _onStoreChanged() {
    if (!mounted) return;
    // 远端接管(首载/冲突/保存后回读)才重写控制器，表单编辑期间不回冲光标。
    if (state.lastOrigin == EditOrigin.remote) _syncFieldControllers();
    setState(() {});
  }

  @override
  void dispose() {
    state.removeListener(_onStoreChanged);
    for (final controller in _fieldControllers.values) {
      controller.dispose();
    }
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    return switch (widget.group) {
      HighlightConfigGroup.quality => _qualityGroup(),
      HighlightConfigGroup.window => _fields([
          _numberField('候选最短秒数', 'candidate_min_sec'),
          _numberField('候选目标秒数', 'candidate_target_sec'),
          _numberField('候选最长秒数', 'candidate_max_sec'),
        ]),
    };
  }

  Widget _qualityGroup() {
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        _fields([
          _numberField('高光质量门槛', 'min_highlight_score'),
          _numberField('完整度门槛', 'min_completeness_score'),
          _numberField('每集最少高光数', 'min_highlights_per_episode', integer: true),
          _numberField('每集最多高光数', 'max_highlights_per_episode', integer: true),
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
        hint: '开启后每个候选窗口直裁当高光，跳过质量门槛、去重、总目标与每集上限。'
            '管理版已开启时本地关闭不生效。',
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

  Widget _numberField(String label, String key, {bool integer = false}) {
    return SizedBox(
      width: 260,
      child: TextFormField(
        key: Key('highlight-field-$key'),
        controller: _fieldControllers[key],
        enabled: !highlightIsLegacy(state.config),
        keyboardType: TextInputType.numberWithOptions(decimal: !integer),
        decoration: InputDecoration(labelText: label),
        onChanged: (raw) {
          final parsed = integer ? int.tryParse(raw) : double.tryParse(raw);
          // 解析不了就原样提交，由服务端严格解码拒绝（与其余配置页同一约定）。
          state.editConfig(highlightAnalysisPath(key), parsed ?? raw);
        },
      ),
    );
  }
}