import 'package:flutter/material.dart';

import '../api.dart';
import '../highlight_store.dart';
import '../theme.dart';
import '../widgets/model_center_action.dart';

/// 高光配置的子块分组；每个分组独立成卡，由配置页导航索引串联。
enum HighlightConfigGroup { analysis, quality, window, stream, localAudio }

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

class HighlightConfigSection extends StatefulWidget {
  final HighlightConfigStore store;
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
  final Map<String, TextEditingController> _fieldControllers = {};
  late int _configResetRevision;

  HighlightConfigStore get store => widget.store;

  @override
  void initState() {
    super.initState();
    _configResetRevision = store.configResetRevision;
    final defaults = const HighlightConfig().toJson();
    final current = store.draft.toJson();
    final groupKeys = _groupFieldKeys[widget.group] ?? const <String>[];
    for (final entry in defaults.entries) {
      if (!groupKeys.contains(entry.key)) continue;
      if (entry.value is num) {
        _fieldControllers[entry.key] = TextEditingController(
          text: _fieldText(current[entry.key] ?? entry.value),
        );
      }
    }
    store.addListener(_onStoreChanged);
    store.ensureLoaded();
  }

  String _fieldText(Object? value) => value == null ? '' : '$value';

  void _syncFieldControllers() {
    final defaults = const HighlightConfig().toJson();
    final json = store.draft.toJson();
    for (final entry in _fieldControllers.entries) {
      final text = _fieldText(json[entry.key] ?? defaults[entry.key]);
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
    if (oldWidget.store != store) {
      oldWidget.store.removeListener(_onStoreChanged);
      _configResetRevision = store.configResetRevision;
      _syncFieldControllers();
      store.addListener(_onStoreChanged);
      store.ensureLoaded();
    }
  }

  void _onStoreChanged() {
    if (!mounted) return;
    if (_configResetRevision != store.configResetRevision) {
      _configResetRevision = store.configResetRevision;
      _syncFieldControllers();
    }
    setState(() {});
  }

  @override
  void dispose() {
    store.removeListener(_onStoreChanged);
    for (final controller in _fieldControllers.values) {
      controller.dispose();
    }
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final config = store.draft;
    return KeyedSubtree(
      key: ValueKey(store.configResetRevision),
      child: switch (widget.group) {
        HighlightConfigGroup.analysis => _analysisGroup(config),
        HighlightConfigGroup.quality => _fields([
            _numberField('高光质量门槛', 'min_highlight_score', config.minHighlightScore),
            _numberField('完整度门槛', 'min_completeness_score', config.minCompletenessScore),
            _numberField('每集最少高光数', 'min_highlights_per_episode', config.minHighlightsPerEpisode, integer: true),
            _numberField('每集最多高光数', 'max_highlights_per_episode', config.maxHighlightsPerEpisode, integer: true),
            _numberField('每集最多候选数（0=不限）', 'max_candidates_per_episode', config.maxCandidatesPerEpisode, integer: true),
            _numberField('候选并发（1～4）', 'candidate_workers', config.candidateWorkers, integer: true),
          ]),
        HighlightConfigGroup.window => _fields([
            _numberField('候选最短秒数', 'candidate_min_sec', config.candidateMinSec),
            _numberField('候选目标秒数', 'candidate_target_sec', config.candidateTargetSec),
            _numberField('候选最长秒数', 'candidate_max_sec', config.candidateMaxSec),
            _numberField('长语音窗口步长', 'long_shot_step_sec', config.longShotStepSec),
            _numberField('候选起点最小间隔', 'min_candidate_start_gap_sec', config.minCandidateStartGapSec),
            _numberField('语句停顿阈值', 'statement_pause_sec', config.statementPauseSec),
            _numberField('上下文最大外扩秒数', 'max_context_expansion_sec', config.maxContextExpansionSec),
            _numberField('事件最长秒数', 'max_event_duration_sec', config.maxEventDurationSec),
            _numberField('最大前余量', 'max_lead_sec', config.maxLeadSec),
            _numberField('最大后余量', 'max_trail_sec', config.maxTrailSec),
            _numberField('平均词置信度下限', 'min_mean_word_probability', config.minMeanWordProbability),
            _numberField('边界词置信度下限', 'min_boundary_word_probability', config.minBoundaryWordProbability),
            _numberField('重复重叠比例', 'duplicate_overlap_ratio', config.duplicateOverlapRatio),
          ]),
        HighlightConfigGroup.stream => _fields([
            _numberField('流式窗口秒数', 'stream_window_sec', config.streamWindowSec),
            _numberField('流式步长秒数', 'stream_step_sec', config.streamStepSec),
            _numberField('连续稳定轮数', 'stream_stable_rounds', config.streamStableRounds, integer: true),
            _numberField('词时间戳容差秒数', 'stream_timestamp_tolerance_sec', config.streamTimestampToleranceSec),
            _numberField('稳定提交延迟秒数', 'stream_finalize_delay_sec', config.streamFinalizeDelaySec),
          ]),
        HighlightConfigGroup.localAudio => _fields([
            _numberField('VAD 噪声底百分位', 'vad_noise_floor_percentile', config.vadNoiseFloorPercentile),
            _numberField('VAD 进入偏移 dB', 'vad_enter_offset_db', config.vadEnterOffsetDb),
            _numberField('VAD 退出偏移 dB', 'vad_exit_offset_db', config.vadExitOffsetDb),
            _numberField('VAD 绝对进入 dBFS', 'vad_absolute_enter_dbfs', config.vadAbsoluteEnterDbfs),
            _numberField('VAD 绝对退出 dBFS', 'vad_absolute_exit_dbfs', config.vadAbsoluteExitDbfs),
            _numberField('VAD 进入连续帧数', 'vad_enter_frames', config.vadEnterFrames, integer: true),
            _numberField('VAD 退出连续帧数', 'vad_exit_frames', config.vadExitFrames, integer: true),
            _numberField('VAD 最短语音秒数', 'vad_min_speech_duration_sec', config.vadMinSpeechDurationSec),
            _numberField('VAD 合并语音间隙秒数', 'vad_merge_speech_gap_sec', config.vadMergeSpeechGapSec),
            _numberField('VAD 停顿阈值秒数', 'vad_pause_threshold_sec', config.vadPauseThresholdSec),
            _numberField('音高最低 Hz', 'pitch_min_hz', config.pitchMinHz),
            _numberField('音高最高 Hz', 'pitch_max_hz', config.pitchMaxHz),
            _numberField('音高最小 RMS', 'pitch_min_rms', config.pitchMinRms),
            _numberField('音高最小置信度', 'pitch_min_confidence', config.pitchMinConfidence),
            _numberField('音高最大过零率', 'pitch_max_zero_crossing_rate', config.pitchMaxZeroCrossingRate),
            _numberField('重叠最少连续帧数', 'overlap_min_consecutive_frames', config.overlapMinConsecutiveFrames, integer: true),
            _numberField('重叠最小置信度', 'overlap_min_confidence', config.overlapMinConfidence),
          ]),
      },
    );
  }

  Widget _analysisGroup(HighlightConfig config) {
    final t = context.tokens;
    return Column(
      key: const Key('highlight-config-section'),
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        ModelCenterAction(status: store.modelCenterStatus, open: store.openModelCenter),
        const SizedBox(height: 16),
        _fields([
          _analysisChainControl(config),
          _analysisControl(
            label: '音频特征 Schema',
            key: 'audio_feature_schema',
            value: config.audioFeatureSchema,
            allowedValue: highlightAudioFeatureSchemaV1,
            allowedLabel: 'audio_features_v1',
            legacy: config.isLegacy,
          ),
        ]),
        if (config.isLegacy) ...[
          const SizedBox(height: 12),
          Text(
            '历史 Contact Sheet 配置仅只读展示，不会自动迁移或覆盖保存。',
            key: const Key('highlight-legacy-readonly'),
            style: TextStyle(fontSize: 12.5, color: t.dim),
          ),
          const SizedBox(height: 12),
          _legacyMigrationButton(),
        ],
      ],
    );
  }

  Widget _legacyMigrationButton() => FilledButton.tonalIcon(
        key: const Key('highlight-start-audio-text'),
        onPressed: store.saving || store.loading
            ? null
            : store.startAudioTextRevision,
        icon: const Icon(Icons.edit_note),
        label: const Text('显式新建音频文本版本'),
      );

  Widget _analysisChainControl(HighlightConfig config) {
    const labels = <String, String>{
      highlightAnalysisChainAudioTextStreamV1:
          'audio_text_stream_v1（原生流式 + 即时出片）',
      highlightAnalysisChainAudioTextV1: 'audio_text_v1（整集批处理）',
    };
    if (config.isLegacy) {
      return SizedBox(
        width: 360,
        child: TextFormField(
          key: const Key('highlight-analysis_chain'),
          initialValue: config.analysisChain,
          enabled: false,
          decoration: const InputDecoration(labelText: '分析链'),
        ),
      );
    }
    return SizedBox(
      width: 360,
      child: DropdownButtonFormField<String>(
        key: const Key('highlight-analysis_chain'),
        initialValue: config.analysisChain,
        isExpanded: true,
        decoration: const InputDecoration(labelText: '分析链'),
        items: [
          for (final entry in labels.entries)
            DropdownMenuItem(value: entry.key, child: Text(entry.value)),
          if (!labels.containsKey(config.analysisChain))
            DropdownMenuItem(
              value: config.analysisChain,
              enabled: false,
              child: Text('无效值：${config.analysisChain}'),
            ),
        ],
        onChanged: (selected) {
          if (selected != null && labels.containsKey(selected)) {
            store.edit('analysis_chain', selected);
          }
        },
      ),
    );
  }

  Widget _analysisControl({
    required String label,
    required String key,
    required String value,
    required String allowedValue,
    required String allowedLabel,
    required bool legacy,
  }) {
    if (legacy) {
      return SizedBox(
        width: 360,
        child: TextFormField(
          key: Key('highlight-$key'),
          initialValue: value.isEmpty ? 'legacy（无音频特征 schema）' : value,
          enabled: false,
          decoration: InputDecoration(labelText: label),
        ),
      );
    }
    return SizedBox(
      width: 360,
      child: DropdownButtonFormField<String>(
        key: Key('highlight-$key'),
        initialValue: value,
        isExpanded: true,
        decoration: InputDecoration(labelText: label),
        items: [
          DropdownMenuItem(
            value: allowedValue,
            child: Text(allowedLabel),
          ),
          if (value != allowedValue)
            DropdownMenuItem(
              value: value,
              enabled: false,
              child: Text('无效值：$value'),
            ),
        ],
        onChanged: (selected) {
          if (selected == allowedValue) store.edit(key, allowedValue);
        },
      ),
    );
  }

  Widget _fields(List<Widget> fields) => Wrap(
        spacing: 20,
        runSpacing: 16,
        children: fields,
      );

  Widget _numberField(
    String label,
    String key,
    num _, {
    bool integer = false,
  }) {
    final streamOnly = highlightExtendedConfigKeys.contains(key);
    return SizedBox(
      width: 260,
      child: TextFormField(
        key: Key('highlight-field-$key'),
        controller: _fieldControllers[key],
        enabled: !store.readOnly && (!streamOnly || store.draft.isStreaming),
        keyboardType: TextInputType.numberWithOptions(decimal: !integer),
        decoration: InputDecoration(labelText: label),
        onChanged: (raw) {
          final parsed = integer ? int.tryParse(raw) : double.tryParse(raw);
          store.edit(key, parsed ?? (integer ? -1 : double.nan));
        },
      ),
    );
  }
}
