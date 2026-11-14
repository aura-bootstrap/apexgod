import 'package:flutter/material.dart';

import '../../../theme.dart';
import '../models.dart';

/// 高光参数六区块，字段集与门控语义镜像管理版 highlight_config_section /
/// highlight_export_section；编辑经 onChanged 写回卡片配置，保存仍由卡片承担。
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

const _fieldLabels = <String, String>{
  'min_highlight_score': '高光质量门槛',
  'min_completeness_score': '完整度门槛',
  'min_highlights_per_episode': '每集最少高光数',
  'max_highlights_per_episode': '每集最多高光数',
  'max_candidates_per_episode': '每集最多候选数（0=不限）',
  'candidate_workers': '候选并发（1～4）',
  'candidate_min_sec': '候选最短秒数',
  'candidate_target_sec': '候选目标秒数',
  'candidate_max_sec': '候选最长秒数',
  'long_shot_step_sec': '长语音窗口步长',
  'min_candidate_start_gap_sec': '候选起点最小间隔',
  'statement_pause_sec': '语句停顿阈值',
  'max_context_expansion_sec': '上下文最大外扩秒数',
  'max_event_duration_sec': '事件最长秒数',
  'max_lead_sec': '最大前余量',
  'max_trail_sec': '最大后余量',
  'min_mean_word_probability': '平均词置信度下限',
  'min_boundary_word_probability': '边界词置信度下限',
  'duplicate_overlap_ratio': '重复重叠比例',
  'stream_window_sec': '流式窗口秒数',
  'stream_step_sec': '流式步长秒数',
  'stream_stable_rounds': '连续稳定轮数',
  'stream_timestamp_tolerance_sec': '词时间戳容差秒数',
  'stream_finalize_delay_sec': '稳定提交延迟秒数',
  'vad_noise_floor_percentile': 'VAD 噪声底百分位',
  'vad_enter_offset_db': 'VAD 进入偏移 dB',
  'vad_exit_offset_db': 'VAD 退出偏移 dB',
  'vad_absolute_enter_dbfs': 'VAD 绝对进入 dBFS',
  'vad_absolute_exit_dbfs': 'VAD 绝对退出 dBFS',
  'vad_enter_frames': 'VAD 进入连续帧数',
  'vad_exit_frames': 'VAD 退出连续帧数',
  'vad_min_speech_duration_sec': 'VAD 最短语音秒数',
  'vad_merge_speech_gap_sec': 'VAD 合并语音间隙秒数',
  'vad_pause_threshold_sec': 'VAD 停顿阈值秒数',
  'pitch_min_hz': '音高最低 Hz',
  'pitch_max_hz': '音高最高 Hz',
  'pitch_min_rms': '音高最小 RMS',
  'pitch_min_confidence': '音高最小置信度',
  'pitch_max_zero_crossing_rate': '音高最大过零率',
  'overlap_min_consecutive_frames': '重叠最少连续帧数',
  'overlap_min_confidence': '重叠最小置信度',
};

const _integerKeys = <String>{
  'min_highlights_per_episode',
  'max_highlights_per_episode',
  'max_candidates_per_episode',
  'candidate_workers',
  'stream_stable_rounds',
  'vad_enter_frames',
  'vad_exit_frames',
  'overlap_min_consecutive_frames',
};

class _HighlightParamsSectionState extends State<HighlightParamsSection> {
  final Map<String, TextEditingController> _controllers = {};

  /// 本区块最近一次提交值；外部回读（首载/保存后）才重同步控制器，
  /// 表单编辑期间不回冲光标（与管理版 remote-origin 纪律一致）。
  final Map<String, Object?> _selfWritten = {};

  List<String> get _analysisKeys =>
      [..._qualityKeys, ..._windowKeys, ..._streamKeys, ..._localAudioKeys];

  @override
  void initState() {
    super.initState();
    for (final key in _analysisKeys) {
      _controllers[key] =
          TextEditingController(text: _fieldText(_analysisValue(key)));
    }
    for (final key in ['min', 'max']) {
      _controllers['export:$key'] =
          TextEditingController(text: _fieldText(_exportValue(key)));
    }
  }

  @override
  void didUpdateWidget(HighlightParamsSection oldWidget) {
    super.didUpdateWidget(oldWidget);
    _syncControllers();
  }

  @override
  void dispose() {
    for (final controller in _controllers.values) {
      controller.dispose();
    }
    super.dispose();
  }

  String _fieldText(Object? value) => value == null ? '' : '$value';

  Object? _analysisValue(String key) =>
      widget.config.analysis[key] ?? highlightAnalysisDefaults[key];

  Object? _exportValue(String key) {
    final duration = widget.config.export['export_duration_seconds'];
    if (duration is Map && duration.containsKey(key)) return duration[key];
    return highlightExportDefaults[key];
  }

  void _syncControllers() {
    for (final key in _analysisKeys) {
      final raw = widget.config.analysis[key];
      if (_selfWritten.containsKey(key) && _selfWritten[key] == raw) continue;
      _selfWritten.remove(key);
      _resync(key, _fieldText(raw ?? highlightAnalysisDefaults[key]));
    }
    for (final key in ['min', 'max']) {
      final raw = (_exportValue(key));
      if (_selfWritten.containsKey('export:$key') &&
          _selfWritten['export:$key'] == raw) {
        continue;
      }
      _selfWritten.remove('export:$key');
      _resync('export:$key', _fieldText(raw));
    }
  }

  void _resync(String controllerKey, String text) {
    final controller = _controllers[controllerKey]!;
    if (controller.text == text) return;
    controller.value = TextEditingValue(
      text: text,
      selection: TextSelection.collapsed(offset: text.length),
    );
  }

  void _editAnalysis(String key, String raw) {
    final integer = _integerKeys.contains(key);
    final parsed = integer ? int.tryParse(raw) : double.tryParse(raw);
    // 解析不了就原样提交，由服务端严格解码拒绝（与管理版同一约定）。
    final value = parsed ?? raw;
    _selfWritten[key] = value;
    final analysis = Map<String, dynamic>.from(widget.config.analysis)
      ..[key] = value;
    widget.onChanged(widget.config.copyWith(analysis: analysis));
  }

  void _editScoringSelection(bool value) {
    final analysis = Map<String, dynamic>.from(widget.config.analysis)
      ..['scoring_selection_disabled'] = value;
    widget.onChanged(widget.config.copyWith(analysis: analysis));
  }

  void _editExport(String field, String raw) {
    final text = {
      for (final key in ['min', 'max'])
        key: key == field ? raw : _controllers['export:$key']!.text,
    };
    final min = int.tryParse(text['min']!);
    final max = int.tryParse(text['max']!);
    final minValue = min ?? text['min']!;
    final maxValue = max ?? text['max']!;
    _selfWritten['export:min'] = minValue;
    _selfWritten['export:max'] = maxValue;
    widget.onChanged(widget.config.copyWith(export: {
      'export_duration_seconds': {
        'min': minValue,
        'max': maxValue,
        // 线上协议要求 default 字段；界面不提供默认时长选项，保存时取上限。
        'default': maxValue,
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

  Widget _numberField(String key) => SizedBox(
        width: 260,
        child: TextFormField(
          key: Key('highlight-field-$key'),
          controller: _controllers[key],
          enabled: !widget.config.isLegacy && !widget.busy,
          keyboardType:
              TextInputType.numberWithOptions(decimal: !_integerKeys.contains(key)),
          decoration: InputDecoration(labelText: _fieldLabels[key]),
          onChanged: (raw) => _editAnalysis(key, raw),
        ),
      );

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
          '开启后每个候选窗口直裁当高光，跳过质量门槛、去重、总目标与每集上限。',
          style: TextStyle(fontSize: 12, color: t.faint),
        ),
      ]),
    );
  }

  Widget _exportGroup({required bool legacy}) {
    final t = context.tokens;
    return Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
      Wrap(spacing: 20, runSpacing: 16, children: [
        for (final entry in {
          'min': '最小成片时长（秒）',
          'max': '最大成片时长（秒）',
        }.entries)
          SizedBox(
            width: 240,
            child: TextFormField(
              key: Key('highlight-export-${entry.key}'),
              controller: _controllers['export:${entry.key}'],
              enabled: !legacy && !widget.busy,
              keyboardType: TextInputType.number,
              decoration: InputDecoration(labelText: entry.value),
              onChanged: (raw) => _editExport(entry.key, raw),
            ),
          ),
      ]),
      const SizedBox(height: 8),
      Text(
        '整数秒：3 ≤ 最小 ≤ 最大 ≤ 60；按内容自动选长，每条仅取单集连续区间',
        style: TextStyle(color: t.dim, fontSize: 12),
      ),
    ]);
  }
}