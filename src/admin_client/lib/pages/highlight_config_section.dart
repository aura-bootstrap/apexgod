import 'package:flutter/material.dart';

import '../api.dart';
import '../highlight_store.dart';
import '../theme.dart';
import '../widgets/model_center_action.dart';
import '../widgets/param_field.dart';
import 'highlight_export_section.dart';

class HighlightConfigSection extends StatefulWidget {
  final HighlightConfigStore store;
  final bool showProcessing;
  final bool showModels;
  const HighlightConfigSection({
    super.key,
    required this.store,
    this.showProcessing = true,
    this.showModels = false,
  });

  @override
  State<HighlightConfigSection> createState() => _HighlightConfigSectionState();
}

class _HighlightConfigSectionState extends State<HighlightConfigSection> {
  final Map<HighlightProvider, TextEditingController> _secretControllers = {
    for (final provider in HighlightProvider.values)
      provider: TextEditingController(),
  };
  final Map<HighlightProvider, bool> _obscure = {
    for (final provider in HighlightProvider.values) provider: true,
  };
  final Map<String, TextEditingController> _fieldControllers = {};
  late int _secretResetRevision;
  late int _configResetRevision;

  HighlightConfigStore get store => widget.store;

  @override
  void initState() {
    super.initState();
    _secretResetRevision = store.secretResetRevision;
    _configResetRevision = store.configResetRevision;
    final defaults = const HighlightConfig().toJson();
    final current = store.draft.toJson();
    for (final entry in defaults.entries) {
      if (entry.value is num || entry.key == 'base_url' || entry.key == 'model') {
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
      _secretResetRevision = store.secretResetRevision;
      _configResetRevision = store.configResetRevision;
      _syncFieldControllers();
      store.addListener(_onStoreChanged);
      store.ensureLoaded();
    }
  }

  void _onStoreChanged() {
    if (!mounted) return;
    if (_secretResetRevision != store.secretResetRevision) {
      _secretResetRevision = store.secretResetRevision;
      final resetProvider = store.secretResetProvider;
      for (final provider in HighlightProvider.values) {
        if (resetProvider == null || resetProvider == provider) {
          _secretControllers[provider]!.clear();
          _obscure[provider] = true;
        }
      }
    }
    if (_configResetRevision != store.configResetRevision) {
      _configResetRevision = store.configResetRevision;
      _syncFieldControllers();
    }
    setState(() {});
  }

  @override
  void dispose() {
    store.removeListener(_onStoreChanged);
    for (final controller in _secretControllers.values) {
      controller.dispose();
    }
    for (final controller in _fieldControllers.values) {
      controller.dispose();
    }
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final config = store.draft;
    return KeyedSubtree(
      key: ValueKey(store.configResetRevision),
      child: Column(
        key: const Key('highlight-config-section'),
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
        const SizedBox(height: 22),
        Card(
          child: Padding(
            padding: const EdgeInsets.all(20),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Row(
                  children: [
                    Icon(Icons.auto_awesome, color: t.primary),
                    const SizedBox(width: 10),
                    Expanded(
                      child: Text(
                        widget.showModels ? '高光文本评分' : '高光切片（传统轨道）',
                        style: TextStyle(fontSize: 17, fontWeight: FontWeight.w700),
                      ),
                    ),
                    Text(
                      store.version > 0
                          ? '不可变版本 ${store.version}${config.isLegacy ? ' · legacy 只读' : ''}'
                          : '尚未保存 · 原生流式默认配置',
                      key: const Key('highlight-config-version'),
                      style: TextStyle(fontSize: 12, color: t.faint),
                    ),
                  ],
                ),
                const SizedBox(height: 6),
                Text(
                  '流式稳定提交、音频特征、语句候选与云端文本评分按版本保存；历史执行不会被当前指针轮换改变。',
                  style: TextStyle(fontSize: 12.5, color: t.dim),
                ),
                if (store.loading) ...[
                  const SizedBox(height: 18),
                  const LinearProgressIndicator(),
                ],
                if (widget.showProcessing) ...[
                HighlightExportSection(adminState: store.adminState),
                ModelCenterAction(status: store.modelCenterStatus, open: store.openModelCenter),
                const SizedBox(height: 20),
                _groupTitle('分析链与音频特征'),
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
                ],
                const SizedBox(height: 20),
                _groupTitle('质量与选取'),
                _fields([
                  _numberField('高光质量门槛', 'min_highlight_score', config.minHighlightScore),
                  _numberField('完整度门槛', 'min_completeness_score', config.minCompletenessScore),
                  _numberField('每集最少高光数', 'min_highlights_per_episode', config.minHighlightsPerEpisode, integer: true),
                  _numberField('每集最多高光数', 'max_highlights_per_episode', config.maxHighlightsPerEpisode, integer: true),
                  _numberField('每集最多候选数（0=不限）', 'max_candidates_per_episode', config.maxCandidatesPerEpisode, integer: true),
                  _numberField('候选并发（1～4）', 'candidate_workers', config.candidateWorkers, integer: true),
                ]),
                const SizedBox(height: 20),
                _groupTitle('音频候选窗口与安全边界'),
                _fields([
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
                const SizedBox(height: 20),
                _groupTitle('流式 ASR 稳定提交'),
                Padding(
                  padding: const EdgeInsets.only(bottom: 12),
                  child: Text(
                    '仅 audio_text_stream_v1 使用；稳定语句满足连续轮数、时间戳容差与后续音频延迟后才提交。',
                    style: TextStyle(fontSize: 12, color: t.dim),
                  ),
                ),
                _fields([
                  _numberField('流式窗口秒数', 'stream_window_sec', config.streamWindowSec),
                  _numberField('流式步长秒数', 'stream_step_sec', config.streamStepSec),
                  _numberField('连续稳定轮数', 'stream_stable_rounds', config.streamStableRounds, integer: true),
                  _numberField('词时间戳容差秒数', 'stream_timestamp_tolerance_sec', config.streamTimestampToleranceSec),
                  _numberField('稳定提交延迟秒数', 'stream_finalize_delay_sec', config.streamFinalizeDelaySec),
                ]),
                const SizedBox(height: 20),
                _groupTitle('本地音频检测'),
                Padding(
                  padding: const EdgeInsets.only(bottom: 12),
                  child: Text(
                    'VAD、音高与重叠说话阈值仅进入公开流式指标，不包含本机路径、原始音频或秘密。',
                    style: TextStyle(fontSize: 12, color: t.dim),
                  ),
                ),
                _fields([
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
                ],
                if (widget.showModels) ...[
                if (config.isLegacy)
                  Text('历史配置只读；请在高光切片配置中显式新建音频文本版本。',
                    style: TextStyle(color: t.dim)),
                const SizedBox(height: 20),
                _groupTitle('评分模型服务'),
                _fields([
                  SizedBox(
                    width: 260,
                    child: IgnorePointer(
                      ignoring: store.loading || store.saving || config.isLegacy,
                      child: StyledDropdown(
                        key: const Key('highlight-provider'),
                        value: config.provider.name,
                        options: [for (final p in HighlightProvider.values) p.name],
                        decoration: const InputDecoration(labelText: '模型服务'),
                        labelOf: (value) => value == 'volcano'
                            ? 'Volcano（火山方舟）' : 'DeepSeek（纯文本）',
                        onChanged: (provider) {
                          if (provider == null) return;
                          store.edit('provider', provider);
                          if (provider == 'deepseek') {
                            store.edit('vision_enabled', false);
                          }
                        },
                      ),
                    ),
                  ),
                  // 中心入口由集成任务放入此既有区域；历史端点不提供编辑/测试。
                  SizedBox(width: 420, child: SelectableText(
                    '历史服务地址（只读）：${config.baseUrl}',
                    key: const Key('highlight-endpoint-readonly'),
                  )),
                  _textField('模型', 'model', config.model),
                  _numberField('请求超时（秒）', 'timeout_sec', config.timeoutSec, integer: true),
                  SizedBox(
                    width: 380,
                    child: SwitchListTile(
                      key: const Key('highlight-vision-enabled'),
                      title: Text(
                        config.isLegacy
                            ? 'legacy Contact Sheet 云端视觉（只读）'
                            : '云端视觉输入（新配置禁止）',
                      ),
                      subtitle: Text(
                        config.isLegacy
                            ? '仅保留历史版本投影，不允许编辑或迁移'
                            : '音频文本链仅提交音频特征与文本，vision_enabled=false',
                      ),
                      value: config.isLegacy ? config.visionEnabled : false,
                      onChanged: null,
                    ),
                  ),
                ]),
                ],
                if (store.error.isNotEmpty)
                  Padding(
                    padding: const EdgeInsets.only(top: 16),
                    child: Text(
                      store.error,
                      key: const Key('highlight-config-error'),
                      style: TextStyle(color: t.danger, fontSize: 12.5),
                    ),
                  ),
                const SizedBox(height: 18),
                Wrap(
                  spacing: 12,
                  runSpacing: 12,
                  children: [
                    if (config.isLegacy)
                      FilledButton.tonalIcon(
                        key: const Key('highlight-start-audio-text'),
                        onPressed: store.saving || store.loading
                            ? null
                            : store.startAudioTextRevision,
                        icon: const Icon(Icons.edit_note),
                        label: const Text('显式新建音频文本版本'),
                      ),
                    FilledButton.icon(
                      key: const Key('highlight-config-save'),
                      onPressed: store.saving || store.loading || config.isLegacy
                          ? null
                          : store.save,
                      icon: store.saving
                          ? const SizedBox(
                              width: 16,
                              height: 16,
                              child: CircularProgressIndicator(strokeWidth: 2),
                            )
                          : const Icon(Icons.save_outlined),
                      label: Text(store.saving ? '保存中…' : '保存为新版本'),
                    ),
                  ],
                ),
              ],
            ),
          ),
        ),
        if (widget.showModels) ...[
        const SizedBox(height: 22),
        Card(
          child: Padding(
            padding: const EdgeInsets.all(20),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                const Text(
                  '高光专用秘密状态',
                  style: TextStyle(fontSize: 16, fontWeight: FontWeight.w700),
                ),
                const SizedBox(height: 6),
                Text(
                  '与 V3 生成 Provider Key 完全隔离。设置和替换会创建新秘密修订；清除仅影响新执行，历史修订不删除。',
                  style: TextStyle(fontSize: 12.5, color: t.dim),
                ),
                const SizedBox(height: 18),
                Wrap(
                  spacing: 24,
                  runSpacing: 20,
                  children: [
                    for (final provider in HighlightProvider.values)
                      _secretField(provider),
                  ],
                ),
              ],
            ),
          ),
        ),
        ],
        ],
      ),
    );
  }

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

  Widget _groupTitle(String text) => Padding(
        padding: const EdgeInsets.only(bottom: 12),
        child: Text(text, style: const TextStyle(fontSize: 14, fontWeight: FontWeight.w700)),
      );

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

  Widget _textField(String label, String key, String _, {double width = 260}) =>
      SizedBox(
        width: width,
        child: TextFormField(
          key: Key('highlight-field-$key'),
          controller: _fieldControllers[key],
          enabled: !store.readOnly,
          decoration: InputDecoration(labelText: label),
          onChanged: (raw) => store.edit(key, raw),
        ),
      );

  Widget _secretField(HighlightProvider provider) {
    final t = context.tokens;
    final status = store.secrets[provider];
    final saving = store.secretSaving(provider);
    final error = store.secretError(provider);
    final title = provider == HighlightProvider.volcano ? 'Volcano Key' : 'DeepSeek Key';
    return SizedBox(
      width: 360,
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Text(title, style: const TextStyle(fontWeight: FontWeight.w700)),
          const SizedBox(height: 6),
          Text(
            status.isSet ? '已设置 ${status.maskedKey}' : '未设置',
            key: Key('highlight-secret-status-${provider.name}'),
            style: TextStyle(fontSize: 12, color: t.faint),
          ),
          if (status.updatedAt > 0)
            Text(
              '更新时间：${DateTime.fromMillisecondsSinceEpoch(status.updatedAt * 1000).toLocal()}',
              style: TextStyle(fontSize: 11, color: t.faint),
            ),
          const SizedBox(height: 8),
          TextField(
            key: Key('highlight-secret-input-${provider.name}'),
            controller: _secretControllers[provider],
            obscureText: _obscure[provider]!,
            enableSuggestions: false,
            autocorrect: false,
            enabled: !saving,
            decoration: InputDecoration(
              hintText: '********',
              suffixIcon: IconButton(
                key: Key('highlight-secret-visibility-${provider.name}'),
                tooltip: _obscure[provider]! ? '显示输入' : '隐藏输入',
                icon: Icon(_obscure[provider]! ? Icons.visibility_off : Icons.visibility),
                onPressed: () => setState(() {
                  _obscure[provider] = !_obscure[provider]!;
                }),
              ),
            ),
          ),
          const SizedBox(height: 8),
          Row(
            children: [
              FilledButton.tonalIcon(
                key: Key('highlight-secret-save-${provider.name}'),
                onPressed: saving
                    ? null
                    : () => store.saveSecret(
                        provider,
                        _secretControllers[provider]!.text,
                      ),
                icon: const Icon(Icons.key, size: 17),
                label: Text(status.isSet ? '替换' : '设置'),
              ),
              const SizedBox(width: 8),
              TextButton.icon(
                key: Key('highlight-secret-clear-${provider.name}'),
                onPressed: saving || !status.isSet
                    ? null
                    : () => store.clearSecret(provider),
                icon: const Icon(Icons.clear, size: 17),
                label: const Text('清除当前指针'),
              ),
            ],
          ),
          if (error.isNotEmpty)
            Padding(
              padding: const EdgeInsets.only(top: 6),
              child: Text(error, style: TextStyle(fontSize: 12, color: t.danger)),
            ),
        ],
      ),
    );
  }
}
