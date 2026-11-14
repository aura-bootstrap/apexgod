import 'package:flutter/material.dart';

import '../../../theme.dart';
import '../../traditional/models.dart' show FieldDef, FieldKind, asDouble;
import '../../traditional/widgets/param_field.dart';
import '../models.dart';

/// 高光参数六区块，字段集与门控语义镜像管理版 highlight_config_section /
/// highlight_export_section；数值项统一用滑杆控件，编辑经 onChanged 写回卡片配置，
/// 保存仍由卡片承担。
class HighlightParamsSection extends StatefulWidget {
  final HighlightConfig config;
  final ValueChanged<HighlightConfig> onChanged;
  final bool busy;

  const HighlightParamsSection({
    super.key,
    required this.config,
    required this.onChanged,
    this.busy = false,
  });

  @override
  State<HighlightParamsSection> createState() => _HighlightParamsSectionState();
}

const _qualityKeys = <String>[
  'min_highlight_score',
  'min_completeness_score',
  'min_highlights_per_episode',
  'max_highlights_per_episode',
  'max_candidates_per_episode',
  'candidate_workers',
];

const _windowKeys = <String>[
  'candidate_min_sec',
  'candidate_target_sec',
  'candidate_max_sec',
  'long_shot_step_sec',
  'min_candidate_start_gap_sec',
  'statement_pause_sec',
  'max_context_expansion_sec',
  'max_event_duration_sec',
  'max_lead_sec',
  'max_trail_sec',
  'min_mean_word_probability',
  'min_boundary_word_probability',
  'duplicate_overlap_ratio',
];

const _streamKeys = <String>[
  'stream_window_sec',
  'stream_step_sec',
  'stream_stable_rounds',
  'stream_timestamp_tolerance_sec',
  'stream_finalize_delay_sec',
];

const _localAudioKeys = <String>[
  'vad_noise_floor_percentile',
  'vad_enter_offset_db',
  'vad_exit_offset_db',
  'vad_absolute_enter_dbfs',
  'vad_absolute_exit_dbfs',
  'vad_enter_frames',
  'vad_exit_frames',
  'vad_min_speech_duration_sec',
  'vad_merge_speech_gap_sec',
  'vad_pause_threshold_sec',
  'pitch_min_hz',
  'pitch_max_hz',
  'pitch_min_rms',
  'pitch_min_confidence',
  'pitch_max_zero_crossing_rate',
  'overlap_min_consecutive_frames',
  'overlap_min_confidence',
];

/// 高光数值指标的滑杆定义：与管理版 highlight_config_section.highlightFieldDefs 逐字一致。
/// sliderMin/Max 是推荐行程，hardMin/Max 放宽到物理极限，超推荐但仍合法的输入原样上行由服务端裁决。
const highlightFieldDefs = <String, FieldDef>{
  'min_highlight_score': FieldDef('min_highlight_score', '高光质量门槛', FieldKind.slider,
      sliderMin: 0, sliderMax: 1, hardMin: 0, hardMax: 1),
  'min_completeness_score': FieldDef('min_completeness_score', '完整度门槛', FieldKind.slider,
      sliderMin: 0, sliderMax: 1, hardMin: 0, hardMax: 1),
  'min_highlights_per_episode': FieldDef('min_highlights_per_episode', '每集最少高光数', FieldKind.slider,
      sliderMin: 0, sliderMax: 10, hardMin: 0, hardMax: 100, rangeInteger: true),
  'max_highlights_per_episode': FieldDef('max_highlights_per_episode', '每集最多高光数', FieldKind.slider,
      sliderMin: 0, sliderMax: 20, hardMin: 0, hardMax: 200, rangeInteger: true),
  'max_candidates_per_episode': FieldDef('max_candidates_per_episode', '每集最多候选数', FieldKind.slider,
      sliderMin: 0, sliderMax: 50, hardMin: 0, hardMax: 1000, rangeInteger: true, hint: '0=不限'),
  'candidate_workers': FieldDef('candidate_workers', '候选并发', FieldKind.slider,
      sliderMin: 1, sliderMax: 4, hardMin: 1, hardMax: 4, rangeInteger: true),
  'candidate_min_sec': FieldDef('candidate_min_sec', '候选最短秒数', FieldKind.slider,
      sliderMin: 1, sliderMax: 60, hardMin: 0, hardMax: 600, unit: '秒'),
  'candidate_target_sec': FieldDef('candidate_target_sec', '候选目标秒数', FieldKind.slider,
      sliderMin: 1, sliderMax: 60, hardMin: 0, hardMax: 600, unit: '秒'),
  'candidate_max_sec': FieldDef('candidate_max_sec', '候选最长秒数', FieldKind.slider,
      sliderMin: 1, sliderMax: 120, hardMin: 0, hardMax: 1200, unit: '秒'),
  'long_shot_step_sec': FieldDef('long_shot_step_sec', '长语音窗口步长', FieldKind.slider,
      sliderMin: 1, sliderMax: 60, hardMin: 0, hardMax: 600, unit: '秒'),
  'min_candidate_start_gap_sec': FieldDef('min_candidate_start_gap_sec', '候选起点最小间隔', FieldKind.slider,
      sliderMin: 0, sliderMax: 60, hardMin: 0, hardMax: 600, unit: '秒'),
  'statement_pause_sec': FieldDef('statement_pause_sec', '语句停顿阈值', FieldKind.slider,
      sliderMin: 0, sliderMax: 3, hardMin: 0, hardMax: 30, unit: '秒'),
  'max_context_expansion_sec': FieldDef('max_context_expansion_sec', '上下文最大外扩秒数', FieldKind.slider,
      sliderMin: 0, sliderMax: 60, hardMin: 0, hardMax: 600, unit: '秒'),
  'max_event_duration_sec': FieldDef('max_event_duration_sec', '事件最长秒数', FieldKind.slider,
      sliderMin: 0, sliderMax: 300, hardMin: 0, hardMax: 3600, unit: '秒'),
  'max_lead_sec': FieldDef('max_lead_sec', '最大前余量', FieldKind.slider,
      sliderMin: 0, sliderMax: 2, hardMin: 0, hardMax: 30, unit: '秒'),
  'max_trail_sec': FieldDef('max_trail_sec', '最大后余量', FieldKind.slider,
      sliderMin: 0, sliderMax: 2, hardMin: 0, hardMax: 30, unit: '秒'),
  'min_mean_word_probability': FieldDef('min_mean_word_probability', '平均词置信度下限', FieldKind.slider,
      sliderMin: 0, sliderMax: 1, hardMin: 0, hardMax: 1),
  'min_boundary_word_probability': FieldDef('min_boundary_word_probability', '边界词置信度下限', FieldKind.slider,
      sliderMin: 0, sliderMax: 1, hardMin: 0, hardMax: 1),
  'duplicate_overlap_ratio': FieldDef('duplicate_overlap_ratio', '重复重叠比例', FieldKind.slider,
      sliderMin: 0, sliderMax: 1, hardMin: 0, hardMax: 1),
  'stream_window_sec': FieldDef('stream_window_sec', '流式窗口秒数', FieldKind.slider,
      sliderMin: 5, sliderMax: 120, hardMin: 0, hardMax: 3600, unit: '秒'),
  'stream_step_sec': FieldDef('stream_step_sec', '流式步长秒数', FieldKind.slider,
      sliderMin: 1, sliderMax: 30, hardMin: 0, hardMax: 300, unit: '秒'),
  'stream_stable_rounds': FieldDef('stream_stable_rounds', '连续稳定轮数', FieldKind.slider,
      sliderMin: 1, sliderMax: 10, hardMin: 0, hardMax: 100, rangeInteger: true),
  'stream_timestamp_tolerance_sec': FieldDef('stream_timestamp_tolerance_sec', '词时间戳容差秒数', FieldKind.slider,
      sliderMin: 0, sliderMax: 2, hardMin: 0, hardMax: 30, unit: '秒'),
  'stream_finalize_delay_sec': FieldDef('stream_finalize_delay_sec', '稳定提交延迟秒数', FieldKind.slider,
      sliderMin: 0, sliderMax: 30, hardMin: 0, hardMax: 300, unit: '秒'),
  'vad_noise_floor_percentile': FieldDef('vad_noise_floor_percentile', 'VAD 噪声底百分位', FieldKind.slider,
      sliderMin: 0, sliderMax: 100, hardMin: 0, hardMax: 100, unit: '%'),
  'vad_enter_offset_db': FieldDef('vad_enter_offset_db', 'VAD 进入偏移', FieldKind.slider,
      sliderMin: 0, sliderMax: 30, hardMin: -60, hardMax: 60, unit: 'dB'),
  'vad_exit_offset_db': FieldDef('vad_exit_offset_db', 'VAD 退出偏移', FieldKind.slider,
      sliderMin: 0, sliderMax: 30, hardMin: -60, hardMax: 60, unit: 'dB'),
  'vad_absolute_enter_dbfs': FieldDef('vad_absolute_enter_dbfs', 'VAD 绝对进入', FieldKind.slider,
      sliderMin: -80, sliderMax: -20, hardMin: -120, hardMax: 0, unit: 'dBFS'),
  'vad_absolute_exit_dbfs': FieldDef('vad_absolute_exit_dbfs', 'VAD 绝对退出', FieldKind.slider,
      sliderMin: -80, sliderMax: -20, hardMin: -120, hardMax: 0, unit: 'dBFS'),
  'vad_enter_frames': FieldDef('vad_enter_frames', 'VAD 进入连续帧数', FieldKind.slider,
      sliderMin: 1, sliderMax: 10, hardMin: 0, hardMax: 120, unit: '帧', rangeInteger: true),
  'vad_exit_frames': FieldDef('vad_exit_frames', 'VAD 退出连续帧数', FieldKind.slider,
      sliderMin: 1, sliderMax: 10, hardMin: 0, hardMax: 120, unit: '帧', rangeInteger: true),
  'vad_min_speech_duration_sec': FieldDef('vad_min_speech_duration_sec', 'VAD 最短语音秒数', FieldKind.slider,
      sliderMin: 0, sliderMax: 1, hardMin: 0, hardMax: 30, unit: '秒'),
  'vad_merge_speech_gap_sec': FieldDef('vad_merge_speech_gap_sec', 'VAD 合并语音间隙秒数', FieldKind.slider,
      sliderMin: 0, sliderMax: 2, hardMin: 0, hardMax: 30, unit: '秒'),
  'vad_pause_threshold_sec': FieldDef('vad_pause_threshold_sec', 'VAD 停顿阈值秒数', FieldKind.slider,
      sliderMin: 0, sliderMax: 3, hardMin: 0, hardMax: 30, unit: '秒'),
  'pitch_min_hz': FieldDef('pitch_min_hz', '音高最低', FieldKind.slider,
      sliderMin: 50, sliderMax: 200, hardMin: 20, hardMax: 1000, unit: 'Hz'),
  'pitch_max_hz': FieldDef('pitch_max_hz', '音高最高', FieldKind.slider,
      sliderMin: 200, sliderMax: 600, hardMin: 100, hardMax: 4000, unit: 'Hz'),
  'pitch_min_rms': FieldDef('pitch_min_rms', '音高最小 RMS', FieldKind.slider,
      sliderMin: 0, sliderMax: 0.05, hardMin: 0, hardMax: 1),
  'pitch_min_confidence': FieldDef('pitch_min_confidence', '音高最小置信度', FieldKind.slider,
      sliderMin: 0, sliderMax: 1, hardMin: 0, hardMax: 1),
  'pitch_max_zero_crossing_rate': FieldDef('pitch_max_zero_crossing_rate', '音高最大过零率', FieldKind.slider,
      sliderMin: 0, sliderMax: 1, hardMin: 0, hardMax: 1),
  'overlap_min_consecutive_frames': FieldDef('overlap_min_consecutive_frames', '重叠最少连续帧数', FieldKind.slider,
      sliderMin: 1, sliderMax: 10, hardMin: 0, hardMax: 120, unit: '帧', rangeInteger: true),
  'overlap_min_confidence': FieldDef('overlap_min_confidence', '重叠最小置信度', FieldKind.slider,
      sliderMin: 0, sliderMax: 1, hardMin: 0, hardMax: 1),
};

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

class _HighlightParamsSectionState extends State<HighlightParamsSection> {
  Object? _analysisValue(String key) =>
      widget.config.analysis[key] ?? highlightAnalysisDefaults[key];

  Object? _exportValue(String key) {
    final duration = widget.config.export['export_duration_seconds'];
    if (duration is Map && duration.containsKey(key)) return duration[key];
    return highlightExportDefaults[key];
  }

  void _editAnalysis(String key, double v) {
    final def = highlightFieldDefs[key]!;
    final value = def.rangeInteger ? v.round() : v;
    final analysis = Map<String, dynamic>.from(widget.config.analysis)
      ..[key] = value;
    widget.onChanged(widget.config.copyWith(analysis: analysis));
  }

  void _editScoringSelection(bool value) {
    final analysis = Map<String, dynamic>.from(widget.config.analysis)
      ..['scoring_selection_disabled'] = value;
    widget.onChanged(widget.config.copyWith(analysis: analysis));
  }

  void _editExport(double lo, double hi) {
    final min = lo.round();
    final max = hi.round();
    widget.onChanged(widget.config.copyWith(export: {
      'export_duration_seconds': {
        'min': min,
        'max': max,
        // 线上协议要求 default 字段；界面不提供默认时长选项，保存时取上限。
        'default': max,
      },
    }));
  }

  @override
  Widget build(BuildContext context) {
    final config = widget.config;
    final legacy = config.isLegacy;
    return Column(
      key: const Key('highlight-params-section'),
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        if (legacy)
          Padding(
            padding: const EdgeInsets.only(top: 8),
            child: Text(
              '历史 Contact Sheet 配置仅只读展示，不会自动迁移或覆盖保存。',
              key: const Key('highlight-legacy-readonly'),
              style: TextStyle(fontSize: 12, color: context.tokens.dim),
            ),
          ),
        _groupHeader('高光质量门槛'),
        _fields([for (final key in _qualityKeys) _numberField(key)]),
        _scoringSelectionToggle(legacy: legacy),
        _groupHeader('候选窗口'),
        _fields([for (final key in _windowKeys) _numberField(key)]),
        _groupHeader('流式 ASR'),
        _fields([for (final key in _streamKeys) _numberField(key)]),
        _groupHeader('本地音频分析'),
        _fields([for (final key in _localAudioKeys) _numberField(key)]),
        _groupHeader('成片时长'),
        _exportGroup(legacy: legacy),
      ],
    );
  }

  Widget _groupHeader(String title) => Padding(
        padding: const EdgeInsets.only(top: 14, bottom: 8),
        child: Text(
          title,
          style: TextStyle(
            fontSize: 13,
            fontWeight: FontWeight.w600,
            color: context.tokens.ink,
          ),
        ),
      );

  Widget _fields(List<Widget> fields) => Wrap(
        spacing: 20,
        runSpacing: 16,
        children: fields,
      );

  Widget _numberField(String key) {
    final def = highlightFieldDefs[key]!;
    final disabled = widget.config.isLegacy || widget.busy;
    final value = asDouble(_analysisValue(key)) ?? 0;
    final control = FieldShell(
      def: def,
      child: SliderNumberField(
        // 版本键：外部回读(版本号前进)时重建控件强制回同步，本地编辑期间保留光标。
        key: ValueKey('hl-${widget.config.version}-$key'),
        def: def,
        value: value,
        onChanged: (v) => _editAnalysis(key, v),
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

  /// 与管理版同一开关：不在 41 项分析指标默认表内，关闭态由后端 omitempty 省略。
  Widget _scoringSelectionToggle({required bool legacy}) {
    final t = context.tokens;
    final value =
        widget.config.analysis['scoring_selection_disabled'] == true;
    return Padding(
      padding: const EdgeInsets.only(top: 12),
      child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        Text('跳过评分（全部候选出片）',
            style: TextStyle(
                fontSize: 13, fontWeight: FontWeight.w600, color: t.ink)),
        const SizedBox(height: 9),
        Row(children: [
          Switch(
            key: const Key('highlight-field-scoring_selection_disabled'),
            value: value,
            onChanged:
                !legacy && !widget.busy ? _editScoringSelection : null,
          ),
          const SizedBox(width: 4),
          Text(value ? '已开启' : '已关闭',
              style: TextStyle(
                  fontSize: 12.5,
                  fontWeight: FontWeight.w600,
                  color: t.dim)),
        ]),
        const SizedBox(height: 6),
        Text(
          '开启后每个候选窗口直裁当高光，跳过质量门槛、去重、总目标与每集上限；成片时长区间同时接管候选窗口上下限。',
          style: TextStyle(fontSize: 12, color: t.faint),
        ),
      ]),
    );
  }

  Widget _exportGroup({required bool legacy}) {
    final t = context.tokens;
    final disabled = legacy || widget.busy;
    final value = {'min': _exportValue('min'), 'max': _exportValue('max')};
    final control = FieldShell(
      def: _exportDef,
      child: RangeField(
        key: ValueKey('hl-export-${widget.config.version}'),
        def: _exportDef,
        value: value,
        onChanged: _editExport,
      ),
    );
    return Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
      IgnorePointer(
        ignoring: disabled,
        child: Opacity(opacity: disabled ? 0.45 : 1, child: control),
      ),
      const SizedBox(height: 8),
      Text(
        '整数秒：3 ≤ 最小 ≤ 最大 ≤ 60；按内容自动选长，每条仅取单集连续区间',
        style: TextStyle(color: t.dim, fontSize: 12),
      ),
    ]);
  }
}