import 'package:flutter/material.dart';

import '../config_def.dart';
import '../highlight_params.dart';
import '../params_store.dart';
import '../theme.dart';
import '../widgets/param_field.dart';

/// 高光配置的子块分组；每个分组独立成卡，由配置页导航索引串联。
enum HighlightConfigGroup { quality, window, stream, localAudio }

const _groupFieldKeys = <HighlightConfigGroup, List<String>>{
  HighlightConfigGroup.quality: [
    'min_highlight_score',
    'min_completeness_score',
    'min_highlights_per_episode',
    'max_highlights_per_episode',
    'max_candidates_per_episode',
    'candidate_workers',
  ],
  HighlightConfigGroup.window: [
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
  ],
  HighlightConfigGroup.stream: [
    'stream_window_sec',
    'stream_step_sec',
    'stream_stable_rounds',
    'stream_timestamp_tolerance_sec',
    'stream_finalize_delay_sec',
  ],
  HighlightConfigGroup.localAudio: [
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
  ],
};

/// 高光数值指标的滑杆定义：sliderMin/Max 是推荐行程，hardMin/Max 放宽到物理极限，
/// 超推荐但仍合法的输入原样上行由服务端裁决（与其余配置页同一约定）。
/// rangeInteger=true 的计数项滑杆按整数步吸附。开发版 highlight_params_section 镜像此表。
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

/// 传统轨道 params 的 highlight 域投影：编辑即写统一 JSON，自动保存与版本由 ConfigStore 承担。
class HighlightConfigSection extends StatefulWidget {
  final ConfigStore store;
  final HighlightConfigGroup group;
  const HighlightConfigSection({
    super.key,
    required this.store,
    required this.group,
  });

  @override
  State<HighlightConfigSection> createState() => _HighlightConfigSectionState();
}

class _HighlightConfigSectionState extends State<HighlightConfigSection> {
  ConfigStore get store => widget.store;

  @override
  void initState() {
    super.initState();
    store.addListener(_onStoreChanged);
    store.ensureLoaded();
  }

  @override
  void didUpdateWidget(HighlightConfigSection oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.store != store) {
      oldWidget.store.removeListener(_onStoreChanged);
      store.addListener(_onStoreChanged);
      store.ensureLoaded();
    }
  }

  void _onStoreChanged() {
    if (!mounted) return;
    // 滑杆控件自持编辑态：远端接管经 didUpdateWidget 回同步，编辑期间不回冲光标。
    setState(() {});
  }

  @override
  void dispose() {
    store.removeListener(_onStoreChanged);
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    return switch (widget.group) {
      HighlightConfigGroup.quality => _qualityGroup(),
      _ => _fields([
          for (final key in _groupFieldKeys[widget.group]!) _numberField(key),
        ]),
    };
  }

  Widget _qualityGroup() {
    final fields = Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        _fields([
          for (final key in _groupFieldKeys[HighlightConfigGroup.quality]!)
            _numberField(key),
        ], key: const Key('highlight-config-section')),
        const SizedBox(height: 16),
        _scoringSelectionToggle(),
      ],
    );
    if (!highlightIsLegacy(store.data)) return fields;
    // legacy 档保存会被服务端拒绝，迁移入口是它唯一的出路，不能随分析链卡一起消失。
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Text(
          '历史 Contact Sheet 配置仅只读展示，不会自动迁移或覆盖保存。',
          key: const Key('highlight-legacy-readonly'),
          style: TextStyle(fontSize: 12.5, color: context.tokens.dim),
        ),
        const SizedBox(height: 12),
        _legacyMigrationButton(),
        const SizedBox(height: 16),
        fields,
      ],
    );
  }

  Widget _legacyMigrationButton() => FilledButton.tonalIcon(
        key: const Key('highlight-start-audio-text'),
        onPressed: store.loading || store.savePhase == SavePhase.saving
            ? null
            : _startAudioTextRevision,
        icon: const Icon(Icons.edit_note),
        label: const Text('显式新建音频文本版本'),
      );

  /// legacy 只读，迁移＝显式把链标识与 schema 写成音频文本档，仍走统一自动保存。
  void _startAudioTextRevision() {
    final data = store.data;
    final model = getPath(data, highlightScoringPath('model'));
    final provider = getPath(data, highlightScoringPath('provider'));
    store.editManyFromForm({
      highlightChainPath: highlightAnalysisChainAudioTextStreamV1,
      highlightSchemaPath: highlightAudioFeatureSchemaV1,
      highlightScoringPath('vision_enabled'): false,
      if (model == 'doubao-vision-pro-32k')
        highlightScoringPath('model'):
            provider == 'volcano' ? 'doubao-pro-32k' : 'deepseek-chat',
    });
  }

  /// 评分选择开关：不在 41 项分析指标默认表内，服务端关闭态直接省略该键，
  /// 因此这里只认显式 true，缺项即关闭。
  Widget _scoringSelectionToggle() {
    const path = 'highlight.analysis.scoring_selection_disabled';
    final enabled = !highlightIsLegacy(store.data);
    final value = getPath(store.data, path) == true;
    return FieldShell(
      def: const FieldDef(
        'scoring_selection_disabled',
        '跳过评分（全部候选出片）',
        FieldKind.bool,
        hint: '开启后每个候选窗口直裁当高光，跳过质量门槛、去重、总目标与每集上限；'
            '成片时长区间同时接管候选窗口上下限。用户版本地开关只能再强制开启，不能撤销此处开启。',
      ),
      child: Row(children: [
        Switch(
          key: const Key('highlight-field-scoring_selection_disabled'),
          value: value,
          onChanged: enabled
              ? (next) => store.editFromForm(path, next)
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
    final disabled = highlightIsLegacy(store.data);
    final value = asDouble(highlightAnalysisValue(store.data, key)) ?? 0;
    final control = FieldShell(
      def: def,
      child: SliderNumberField(
        // 版本键：远端接管(首载/冲突/保存回读)版本号前进时重建控件强制回同步，
        // 本地编辑期间版本不变，控件自持编辑态不回冲光标。
        key: ValueKey('hl-${store.version}-$key'),
        def: def,
        value: value,
        onChanged: (v) => store.editFromForm(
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