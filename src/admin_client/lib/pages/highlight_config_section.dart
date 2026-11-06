import 'package:flutter/material.dart';

import '../api.dart';
import '../highlight_store.dart';
import '../theme.dart';

/// 嵌入既有 V2 参数工作区的高光配置，不创建应用侧栏入口。
class HighlightConfigSection extends StatefulWidget {
  final HighlightConfigStore store;
  const HighlightConfigSection({super.key, required this.store});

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
  late int _secretResetRevision;

  HighlightConfigStore get store => widget.store;

  @override
  void initState() {
    super.initState();
    _secretResetRevision = store.secretResetRevision;
    store.addListener(_onStoreChanged);
    store.ensureLoaded();
  }

  @override
  void didUpdateWidget(HighlightConfigSection oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.store != store) {
      oldWidget.store.removeListener(_onStoreChanged);
      _secretResetRevision = store.secretResetRevision;
      store.addListener(_onStoreChanged);
      store.ensureLoaded();
    }
  }

  void _onStoreChanged() {
    if (!mounted) return;
    if (_secretResetRevision != store.secretResetRevision) {
      _secretResetRevision = store.secretResetRevision;
      for (final controller in _secretControllers.values) {
        controller.clear();
      }
    }
    setState(() {});
  }

  @override
  void dispose() {
    store.removeListener(_onStoreChanged);
    for (final controller in _secretControllers.values) {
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
                    const Expanded(
                      child: Text(
                        '高光切片（传统轨道）',
                        style: TextStyle(fontSize: 17, fontWeight: FontWeight.w700),
                      ),
                    ),
                    Text(
                      store.version > 0 ? '不可变版本 ${store.version}' : '尚未保存 · 默认配置',
                      key: const Key('highlight-config-version'),
                      style: TextStyle(fontSize: 12, color: t.faint),
                    ),
                  ],
                ),
                const SizedBox(height: 6),
                Text(
                  '质量、候选、限额和评分配置按版本保存；历史执行不会被当前指针轮换改变。',
                  style: TextStyle(fontSize: 12.5, color: t.dim),
                ),
                if (store.loading) ...[
                  const SizedBox(height: 18),
                  const LinearProgressIndicator(),
                ],
                const SizedBox(height: 20),
                _groupTitle('质量与选取'),
                _fields([
                  _numberField('高光质量门槛', 'min_highlight_score', config.minHighlightScore),
                  _numberField('完整度门槛', 'min_completeness_score', config.minCompletenessScore),
                  _numberField('每集最多高光数', 'max_highlights_per_episode', config.maxHighlightsPerEpisode, integer: true),
                  _numberField('候选并发（1～4）', 'candidate_workers', config.candidateWorkers, integer: true),
                ]),
                const SizedBox(height: 20),
                _groupTitle('候选窗口与边界'),
                _fields([
                  _numberField('候选最短秒数', 'candidate_min_sec', config.candidateMinSec),
                  _numberField('候选目标秒数', 'candidate_target_sec', config.candidateTargetSec),
                  _numberField('候选最长秒数', 'candidate_max_sec', config.candidateMaxSec),
                  _numberField('长镜头补点间隔', 'long_shot_step_sec', config.longShotStepSec),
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
                _groupTitle('评分 Provider 与视觉'),
                _fields([
                  SizedBox(
                    width: 260,
                    child: DropdownButtonFormField<HighlightProvider>(
                      key: const Key('highlight-provider'),
                      initialValue: config.provider,
                      isExpanded: true,
                      decoration: const InputDecoration(labelText: 'Provider'),
                      items: const [
                        DropdownMenuItem(
                          value: HighlightProvider.volcano,
                          child: Text('Volcano（火山方舟）'),
                        ),
                        DropdownMenuItem(
                          value: HighlightProvider.deepseek,
                          child: Text('DeepSeek（纯文本）'),
                        ),
                      ],
                      onChanged: (provider) {
                        if (provider == null) return;
                        store.edit('provider', provider.name);
                        if (provider == HighlightProvider.deepseek) {
                          store.edit('vision_enabled', false);
                        }
                      },
                    ),
                  ),
                  _textField('Base URL', 'base_url', config.baseUrl, width: 420),
                  _textField('模型', 'model', config.model),
                  _numberField('请求超时（秒）', 'timeout_sec', config.timeoutSec, integer: true),
                  SizedBox(
                    width: 380,
                    child: SwitchListTile(
                      key: const Key('highlight-vision-enabled'),
                      title: const Text('启用 Contact Sheet 视觉输入'),
                      subtitle: Text(
                        config.provider == HighlightProvider.deepseek
                            ? 'DeepSeek 纯文本模型已禁用视觉'
                            : '视觉失败时仍按纯文本评分',
                      ),
                      value: config.visionEnabled,
                      onChanged: config.provider == HighlightProvider.deepseek
                          ? null
                          : (value) => store.edit('vision_enabled', value),
                    ),
                  ),
                ]),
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
                Align(
                  alignment: Alignment.centerLeft,
                  child: FilledButton.icon(
                    key: const Key('highlight-config-save'),
                    onPressed: store.saving || store.loading ? null : store.save,
                    icon: store.saving
                        ? const SizedBox(
                            width: 16,
                            height: 16,
                            child: CircularProgressIndicator(strokeWidth: 2),
                          )
                        : const Icon(Icons.save_outlined),
                    label: Text(store.saving ? '保存中…' : '保存为新版本'),
                  ),
                ),
              ],
            ),
          ),
        ),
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
    num value, {
    bool integer = false,
  }) =>
      SizedBox(
        width: 260,
        child: TextFormField(
          key: Key('highlight-field-$key'),
          initialValue: integer ? '${value.toInt()}' : '$value',
          keyboardType: TextInputType.numberWithOptions(decimal: !integer),
          decoration: InputDecoration(labelText: label),
          onChanged: (raw) {
            final parsed = integer ? int.tryParse(raw) : double.tryParse(raw);
            if (parsed != null) store.edit(key, parsed);
          },
        ),
      );

  Widget _textField(String label, String key, String value, {double width = 260}) =>
      SizedBox(
        width: width,
        child: TextFormField(
          key: Key('highlight-field-$key'),
          initialValue: value,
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
