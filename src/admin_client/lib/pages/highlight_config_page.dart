import 'package:flutter/material.dart';

import '../api.dart';
import '../highlight_export_store.dart';
import '../highlight_store.dart';
import '../params_store.dart';
import '../theme.dart';
import '../widgets/config_workspace.dart';
import 'highlight_config_section.dart';
import 'highlight_export_section.dart';

/// 高光切片独立配置页:子块导航 + 自动保存版本化(与前段切片同路线)。
class HighlightConfigPage extends StatefulWidget {
  final HighlightConfigStore store;
  const HighlightConfigPage({super.key, required this.store});

  @override
  State<HighlightConfigPage> createState() => _HighlightConfigPageState();
}

class _HighlightConfigPageState extends State<HighlightConfigPage> {
  late HighlightExportStore _export;

  HighlightConfigStore get store => widget.store;

  @override
  void initState() {
    super.initState();
    _export = HighlightExportStore(store.adminState);
    _export.ensureLoaded();
    store.ensureLoaded();
  }

  @override
  void didUpdateWidget(HighlightConfigPage oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.store != store) {
      _export.dispose();
      _export = HighlightExportStore(store.adminState);
      _export.ensureLoaded();
      store.ensureLoaded();
    }
  }

  @override
  void dispose() {
    _export.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    return ListenableBuilder(
      listenable: Listenable.merge([store, _export]),
      builder: (context, _) => ConfigWorkspace(
        icon: Icons.auto_awesome,
        title: '高光切片',
        sectionLabel: '用户配置',
        subtitle: '传统轨道不可变配置、音频分析与候选选取策略；修改后自动保存为新版本',
        trailing: _saveState(),
        errorMessage: store.error.isNotEmpty
            ? store.error
            : (_export.missing ? '' : _export.error),
        loading: store.loading && store.version == 0,
        sections: [
          ConfigWorkspaceSection(
            id: 'highlight-export',
            title: '导出时长策略',
            caption: '服务器共享策略 · 只约束最终成片时长上下限，不影响候选窗口',
            icon: Icons.timer_outlined,
            accent: AppAccent.info,
            child: HighlightExportSection(store: _export),
          ),
          ConfigWorkspaceSection(
            id: 'highlight-analysis',
            title: '分析链与音频特征',
            caption: '原生流式 / 整集批处理与音频特征 schema',
            icon: Icons.account_tree_outlined,
            accent: AppAccent.violet,
            child: HighlightConfigSection(
              store: store,
              group: HighlightConfigGroup.analysis,
            ),
          ),
          ConfigWorkspaceSection(
            id: 'highlight-quality',
            title: '质量与选取',
            caption: '评分门槛与每集高光 / 候选数量',
            icon: Icons.tune,
            accent: AppAccent.primary,
            child: HighlightConfigSection(
              store: store,
              group: HighlightConfigGroup.quality,
            ),
          ),
          ConfigWorkspaceSection(
            id: 'highlight-window',
            title: '音频候选窗口与安全边界',
            caption: '候选时长、停顿切分与上下文外扩边界',
            icon: Icons.straighten,
            accent: AppAccent.info,
            child: HighlightConfigSection(
              store: store,
              group: HighlightConfigGroup.window,
            ),
          ),
          ConfigWorkspaceSection(
            id: 'highlight-stream',
            title: '流式 ASR 稳定提交',
            caption: '仅 audio_text_stream_v1 使用；稳定语句满足连续轮数、时间戳容差与后续音频延迟后才提交',
            icon: Icons.stream,
            accent: AppAccent.warning,
            child: HighlightConfigSection(
              store: store,
              group: HighlightConfigGroup.stream,
            ),
          ),
          ConfigWorkspaceSection(
            id: 'highlight-local-audio',
            title: '本地音频检测',
            caption: 'VAD、音高与重叠说话阈值仅进入公开流式指标，不包含本机路径、原始音频或秘密',
            icon: Icons.graphic_eq,
            accent: AppAccent.violet,
            child: HighlightConfigSection(
              store: store,
              group: HighlightConfigGroup.localAudio,
            ),
          ),
        ],
      ),
    );
  }

  Widget _saveState() {
    final t = context.tokens;
    final failed = store.savePhase == SavePhase.failed ||
        _export.savePhase == SavePhase.failed;
    final saving = store.savePhase == SavePhase.saving ||
        _export.savePhase == SavePhase.saving;
    final parts = <String>[
      if (store.version > 0) '配置 v${store.version}',
      if ((_export.current?.version ?? 0) > 0) '策略 v${_export.current!.version}',
    ];
    final text = failed
        ? '● 保存失败'
        : saving
            ? '自动保存…'
            : parts.isEmpty
                ? ''
                : '已自动保存 · ${parts.join(' · ')}';
    final softBorder = Color.lerp(t.primarySoft, t.primary, 0.10)!;
    return Row(
      mainAxisSize: MainAxisSize.min,
      children: [
        if (text.isNotEmpty)
          Container(
            padding: const EdgeInsets.symmetric(horizontal: 11, vertical: 5),
            decoration: BoxDecoration(
              color: failed ? t.dangerSoft : t.surface,
              border: failed ? null : Border.all(color: softBorder),
              borderRadius: BorderRadius.circular(999),
            ),
            child: Text(
              text,
              key: const Key('highlight-save-state'),
              style: TextStyle(
                fontSize: 12,
                fontWeight: FontWeight.w600,
                color: failed ? t.danger : t.dim,
              ),
            ),
          ),
        const SizedBox(width: 8),
        IconButton(
          key: const Key('highlight-history-open'),
          tooltip: '查看历史版本',
          onPressed: _openHistory,
          style: IconButton.styleFrom(
            foregroundColor: t.dim,
            backgroundColor: t.surface,
            side: BorderSide(color: softBorder),
            shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(10)),
          ),
          icon: const Icon(Icons.history, size: 20),
        ),
      ],
    );
  }

  void _openHistory() {
    showDialog<void>(
      context: context,
      builder: (_) => _HighlightHistoryDialog(api: store.adminState.api),
    );
  }
}

/// 只读历史弹窗:高光配置与导出策略的历史版本清单;不回写当前指针。
class _HighlightHistoryDialog extends StatefulWidget {
  final AdminApi api;
  const _HighlightHistoryDialog({required this.api});

  @override
  State<_HighlightHistoryDialog> createState() => _HighlightHistoryDialogState();
}

class _HighlightHistoryDialogState extends State<_HighlightHistoryDialog> {
  List<ParamHistEntry> _config = [];
  List<ParamHistEntry> _export = [];
  bool _loading = true;
  String _error = '';
  String _detail = '';

  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load() async {
    try {
      final results = await Future.wait([
        widget.api.highlightConfigHistory(),
        widget.api.highlightExportPolicyHistory(),
      ]);
      if (!mounted) return;
      setState(() {
        _config = results[0];
        _export = results[1];
        _loading = false;
      });
    } catch (e) {
      if (!mounted) return;
      setState(() {
        _error = '$e';
        _loading = false;
      });
    }
  }

  Future<void> _showConfigDetail(int version) async {
    try {
      final snapshot = await widget.api.highlightConfigHistoryDetail(version);
      if (!mounted) return;
      setState(() => _detail =
          '配置 v${snapshot.version} · 分析链 ${snapshot.config.analysisChain} · '
          '模型 ${snapshot.config.model} · 质量门槛 ${snapshot.config.minHighlightScore}');
    } catch (e) {
      if (!mounted) return;
      setState(() => _detail = '历史详情加载失败：$e');
    }
  }

  Future<void> _showExportDetail(int version) async {
    try {
      final snapshot = await widget.api.highlightExportPolicyHistoryDetail(version);
      if (!mounted) return;
      setState(() => _detail =
          '策略 v${snapshot.version} · 最小 ${snapshot.policy.min} 秒 · 最大 ${snapshot.policy.max} 秒');
    } catch (e) {
      if (!mounted) return;
      setState(() => _detail = '历史详情加载失败：$e');
    }
  }

  String _time(int savedAt) => savedAt > 0
      ? DateTime.fromMillisecondsSinceEpoch(savedAt * 1000).toLocal().toString()
      : '';

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return AlertDialog(
      title: const Text('高光历史版本（只读）'),
      content: SizedBox(
        width: 560,
        child: _loading
            ? const Padding(
                padding: EdgeInsets.all(24),
                child: Center(child: CircularProgressIndicator()),
              )
            : _error.isNotEmpty
                ? Text(_error, style: TextStyle(color: t.danger))
                : SingleChildScrollView(
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      mainAxisSize: MainAxisSize.min,
                      children: [
                        Text('高光配置',
                            style: TextStyle(fontWeight: FontWeight.w700, color: t.ink)),
                        const SizedBox(height: 8),
                        if (_config.isEmpty)
                          Text('无历史版本', style: TextStyle(color: t.dim)),
                        for (final entry in _config)
                          ListTile(
                            key: Key('highlight-history-config-${entry.version}'),
                            dense: true,
                            contentPadding: EdgeInsets.zero,
                            title: Text('版本 ${entry.version} · ${entry.actor}'),
                            subtitle: Text(_time(entry.savedAt),
                                style: TextStyle(fontSize: 11, color: t.faint)),
                            onTap: () => _showConfigDetail(entry.version),
                          ),
                        const SizedBox(height: 16),
                        Text('导出时长策略',
                            style: TextStyle(fontWeight: FontWeight.w700, color: t.ink)),
                        const SizedBox(height: 8),
                        if (_export.isEmpty)
                          Text('无历史版本', style: TextStyle(color: t.dim)),
                        for (final entry in _export)
                          ListTile(
                            key: Key('highlight-history-export-${entry.version}'),
                            dense: true,
                            contentPadding: EdgeInsets.zero,
                            title: Text('版本 ${entry.version} · ${entry.actor}'),
                            subtitle: Text(_time(entry.savedAt),
                                style: TextStyle(fontSize: 11, color: t.faint)),
                            onTap: () => _showExportDetail(entry.version),
                          ),
                        if (_detail.isNotEmpty) ...[
                          const SizedBox(height: 16),
                          SelectableText(_detail,
                              key: const Key('highlight-history-detail'),
                              style: TextStyle(color: t.dim)),
                        ],
                        const SizedBox(height: 8),
                        Text('仅查看，不会回写当前配置或替换编辑草稿。',
                            style: TextStyle(fontSize: 12, color: t.faint)),
                      ],
                    ),
                  ),
      ),
      actions: [
        TextButton(
          key: const Key('highlight-history-close'),
          onPressed: () => Navigator.of(context).pop(),
          child: const Text('关闭'),
        ),
      ],
    );
  }
}