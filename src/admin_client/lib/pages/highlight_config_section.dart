import 'package:flutter/material.dart';

import '../config_def.dart';
import '../highlight_params.dart';
import '../params_store.dart';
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

/// 流式专属分组只在 audio_text_stream_v1 下出现：批处理链根本不读这些参数，
/// 摆成灰框会让人误以为配置坏了。
bool highlightGroupAvailable(
  Map<String, dynamic> data,
  HighlightConfigGroup group,
) =>
    switch (group) {
      HighlightConfigGroup.stream || HighlightConfigGroup.localAudio =>
        highlightIsStreaming(data),
      _ => true,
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
  final Map<String, TextEditingController> _fieldControllers = {};

  ConfigStore get store => widget.store;

  @override
  void initState() {
    super.initState();
    for (final key in _groupFieldKeys[widget.group] ?? const <String>[]) {
      _fieldControllers[key] = TextEditingController(
        text: _fieldText(highlightAnalysisValue(store.data, key)),
      );
    }
    store.addListener(_onStoreChanged);
    store.ensureLoaded();
  }

  String _fieldText(Object? value) => value == null ? '' : '$value';

  void _syncFieldControllers() {
    for (final entry in _fieldControllers.entries) {
      final text = _fieldText(highlightAnalysisValue(store.data, entry.key));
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
      _syncFieldControllers();
      store.addListener(_onStoreChanged);
      store.ensureLoaded();
    }
  }

  void _onStoreChanged() {
    if (!mounted) return;
    // 远端接管(首载/冲突/保存后回读)才重写控制器，表单编辑期间不回冲光标。
    if (store.lastOrigin == EditOrigin.remote) _syncFieldControllers();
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
    if (!highlightGroupAvailable(store.data, widget.group)) {
      return const SizedBox.shrink();
    }
    return switch (widget.group) {
      HighlightConfigGroup.analysis => _analysisGroup(),
      HighlightConfigGroup.quality => _fields([
          _numberField('高光质量门槛', 'min_highlight_score'),
          _numberField('完整度门槛', 'min_completeness_score'),
          _numberField('每集最少高光数', 'min_highlights_per_episode', integer: true),
          _numberField('每集最多高光数', 'max_highlights_per_episode', integer: true),
          if (highlightIsStreaming(store.data))
            _numberField('每集最多候选数（0=不限）', 'max_candidates_per_episode', integer: true),
          _numberField('候选并发（1～4）', 'candidate_workers', integer: true),
        ]),
      HighlightConfigGroup.window => _fields([
          _numberField('候选最短秒数', 'candidate_min_sec'),
          _numberField('候选目标秒数', 'candidate_target_sec'),
          _numberField('候选最长秒数', 'candidate_max_sec'),
          _numberField('长语音窗口步长', 'long_shot_step_sec'),
          _numberField('候选起点最小间隔', 'min_candidate_start_gap_sec'),
          _numberField('语句停顿阈值', 'statement_pause_sec'),
          _numberField('上下文最大外扩秒数', 'max_context_expansion_sec'),
          _numberField('事件最长秒数', 'max_event_duration_sec'),
          _numberField('最大前余量', 'max_lead_sec'),
          _numberField('最大后余量', 'max_trail_sec'),
          _numberField('平均词置信度下限', 'min_mean_word_probability'),
          _numberField('边界词置信度下限', 'min_boundary_word_probability'),
          _numberField('重复重叠比例', 'duplicate_overlap_ratio'),
        ]),
      HighlightConfigGroup.stream => _fields([
          _numberField('流式窗口秒数', 'stream_window_sec'),
          _numberField('流式步长秒数', 'stream_step_sec'),
          _numberField('连续稳定轮数', 'stream_stable_rounds', integer: true),
          _numberField('词时间戳容差秒数', 'stream_timestamp_tolerance_sec'),
          _numberField('稳定提交延迟秒数', 'stream_finalize_delay_sec'),
        ]),
      HighlightConfigGroup.localAudio => _fields([
          _numberField('VAD 噪声底百分位', 'vad_noise_floor_percentile'),
          _numberField('VAD 进入偏移 dB', 'vad_enter_offset_db'),
          _numberField('VAD 退出偏移 dB', 'vad_exit_offset_db'),
          _numberField('VAD 绝对进入 dBFS', 'vad_absolute_enter_dbfs'),
          _numberField('VAD 绝对退出 dBFS', 'vad_absolute_exit_dbfs'),
          _numberField('VAD 进入连续帧数', 'vad_enter_frames', integer: true),
          _numberField('VAD 退出连续帧数', 'vad_exit_frames', integer: true),
          _numberField('VAD 最短语音秒数', 'vad_min_speech_duration_sec'),
          _numberField('VAD 合并语音间隙秒数', 'vad_merge_speech_gap_sec'),
          _numberField('VAD 停顿阈值秒数', 'vad_pause_threshold_sec'),
          _numberField('音高最低 Hz', 'pitch_min_hz'),
          _numberField('音高最高 Hz', 'pitch_max_hz'),
          _numberField('音高最小 RMS', 'pitch_min_rms'),
          _numberField('音高最小置信度', 'pitch_min_confidence'),
          _numberField('音高最大过零率', 'pitch_max_zero_crossing_rate'),
          _numberField('重叠最少连续帧数', 'overlap_min_consecutive_frames', integer: true),
          _numberField('重叠最小置信度', 'overlap_min_confidence'),
        ]),
    };
  }

  Widget _analysisGroup() {
    final t = context.tokens;
    final data = store.data;
    final legacy = highlightIsLegacy(data);
    final chain = highlightChainOf(data);
    final schema = highlightSchemaOf(data);
    final api = store.state.api;
    return Column(
      key: const Key('highlight-config-section'),
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        ModelCenterAction(
          status: api.modelCenterStatus,
          open: api.openModelCenter,
        ),
        const SizedBox(height: 16),
        // 下拉用 initialValue，远端换链时须重建才能反映新档位。
        KeyedSubtree(
          key: ValueKey('highlight-identity-$chain-$schema-$legacy'),
          child: _fields([
            _analysisChainControl(chain, legacy: legacy),
            _analysisControl(
              label: '音频特征 Schema',
              key: 'audio_feature_schema',
              value: schema,
              allowedValue: highlightAudioFeatureSchemaV1,
              allowedLabel: 'audio_features_v1',
              legacy: legacy,
            ),
          ]),
        ),
        if (!legacy && !highlightIsStreaming(data)) ...[
          const SizedBox(height: 12),
          Text(
            '流式 ASR 稳定提交、本地音频检测与每集最多候选数只在 audio_text_stream_v1 链路下生效，切换到该链路后自动出现。',
            key: const Key('highlight-stream-only-hidden'),
            style: TextStyle(fontSize: 12.5, color: t.dim),
          ),
        ],
        if (legacy) ...[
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

  Widget _analysisChainControl(String chain, {required bool legacy}) {
    const labels = <String, String>{
      highlightAnalysisChainAudioTextStreamV1:
          'audio_text_stream_v1（原生流式 + 即时出片）',
      highlightAnalysisChainAudioTextV1: 'audio_text_v1（整集批处理）',
    };
    if (legacy) {
      return SizedBox(
        width: 360,
        child: TextFormField(
          key: const Key('highlight-analysis_chain'),
          initialValue: chain,
          enabled: false,
          decoration: const InputDecoration(labelText: '分析链'),
        ),
      );
    }
    return SizedBox(
      width: 360,
      child: DropdownButtonFormField<String>(
        key: const Key('highlight-analysis_chain'),
        initialValue: chain,
        isExpanded: true,
        decoration: const InputDecoration(labelText: '分析链'),
        items: [
          for (final entry in labels.entries)
            DropdownMenuItem(value: entry.key, child: Text(entry.value)),
          if (!labels.containsKey(chain))
            DropdownMenuItem(
              value: chain,
              enabled: false,
              child: Text('无效值：$chain'),
            ),
        ],
        onChanged: (selected) {
          if (selected != null && labels.containsKey(selected)) {
            store.editFromForm(highlightChainPath, selected);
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
          if (selected == allowedValue) {
            store.editFromForm(highlightSchemaPath, allowedValue);
          }
        },
      ),
    );
  }

  Widget _fields(List<Widget> fields) => Wrap(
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
        enabled: !highlightIsLegacy(store.data),
        keyboardType: TextInputType.numberWithOptions(decimal: !integer),
        decoration: InputDecoration(labelText: label),
        onChanged: (raw) {
          final parsed = integer ? int.tryParse(raw) : double.tryParse(raw);
          // 解析不了就原样提交，由服务端严格解码拒绝（与其余配置页同一约定）。
          store.editFromForm(highlightAnalysisPath(key), parsed ?? raw);
        },
      ),
    );
  }
}