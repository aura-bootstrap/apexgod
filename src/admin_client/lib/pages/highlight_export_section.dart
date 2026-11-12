import 'package:flutter/material.dart';

import '../api.dart';
import '../highlight_export_store.dart';
import '../state.dart';
import '../theme.dart';
import '../widgets/primary_action_button.dart';
import '../widgets/secondary_action_button.dart';

class HighlightExportSection extends StatefulWidget {
  const HighlightExportSection({super.key, this.store, this.adminState})
      : assert(store != null || adminState != null);
  final HighlightExportStore? store;
  final AdminState? adminState;

  @override
  State<HighlightExportSection> createState() => _HighlightExportSectionState();
}

class _HighlightExportSectionState extends State<HighlightExportSection> {
  late HighlightExportStore store;
  final _controllers = <String, TextEditingController>{
    for (final key in ['min', 'default', 'max']) key: TextEditingController(),
  };

  @override
  void initState() {
    super.initState();
    _attach();
  }

  void _attach() {
    store = widget.store ?? HighlightExportStore(widget.adminState!);
    store.addListener(_changed);
    store.ensureLoaded();
    _sync();
  }

  void _detach(HighlightExportSection source) {
    store.removeListener(_changed);
    if (source.store == null) store.dispose();
  }

  @override
  void didUpdateWidget(HighlightExportSection oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.store != widget.store || oldWidget.adminState != widget.adminState) {
      _detach(oldWidget);
      _attach();
    }
  }

  void _sync() {
    for (final entry in _controllers.entries) {
      final text = store.draft[entry.key] ?? '';
      if (entry.value.text != text) {
        entry.value.value = TextEditingValue(text: text,
            selection: TextSelection.collapsed(offset: text.length));
      }
    }
  }

  void _changed() {
    if (!mounted) return;
    _sync();
    setState(() {});
  }

  @override
  void dispose() {
    _detach(widget);
    for (final controller in _controllers.values) { controller.dispose(); }
    super.dispose();
  }

  Widget _metadata(HighlightExportPolicySnapshot snapshot) => SelectableText(
    'SHA256：${snapshot.sha256}\n保存时间：${DateTime.fromMillisecondsSinceEpoch(snapshot.savedAt * 1000).toLocal()}\n操作人：${snapshot.actor}',
    style: TextStyle(fontSize: 12, color: context.tokens.dim),
  );

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final current = store.current;
    final historic = store.selectedHistory;
    return Padding(
      key: const Key('highlight-export-section'),
      padding: const EdgeInsets.symmetric(vertical: 20),
      child: Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
        const Text('高光最终导出时长策略', style: TextStyle(fontSize: 16, fontWeight: FontWeight.w700)),
        const SizedBox(height: 8),
        Text('服务器共享策略，独立保存；不修改音频候选窗口或文案/视频生成时长。',
            style: TextStyle(fontSize: 12.5, color: t.dim)),
        const SizedBox(height: 12),
        Text(current == null ? (store.draft.isEmpty ? '尚未发布有效策略' : '未发布草稿 · 保存后才可用')
            : '当前版本 ${current.version}', style: TextStyle(color: t.ink, fontWeight: FontWeight.w600)),
        if (current != null) _metadata(current),
        if (store.loading) const LinearProgressIndicator(),
        if (store.draft.isNotEmpty) ...[
          const SizedBox(height: 16),
          Wrap(spacing: 20, runSpacing: 16, children: [
            for (final entry in {'min': '最小成片时长（秒）', 'default': '默认成片时长（秒）', 'max': '最大成片时长（秒）'}.entries)
              SizedBox(width: 240, child: TextFormField(
                key: Key('highlight-export-${entry.key}'),
                controller: _controllers[entry.key],
                enabled: !store.busy,
                keyboardType: TextInputType.number,
                textInputAction: entry.key == 'max' ? TextInputAction.done : TextInputAction.next,
                decoration: InputDecoration(labelText: entry.value),
                onChanged: (raw) => store.edit(entry.key, raw),
              )),
          ]),
          const SizedBox(height: 8),
          Text('整数秒：3 ≤ 最小 ≤ 默认 ≤ 最大 ≤ 60；按内容自动选长，每条仅取单集连续区间', style: TextStyle(color: t.dim, fontSize: 12)),
        ],
        if (store.error.isNotEmpty) Padding(padding: const EdgeInsets.only(top: 12),
          child: Semantics(liveRegion: true, child: Text(store.error,
              key: const Key('highlight-export-error'), style: TextStyle(color: t.danger)))),
        if (store.feedback.isNotEmpty) Padding(padding: const EdgeInsets.only(top: 12),
          child: Semantics(liveRegion: true, child: Text(store.feedback,
              key: const Key('highlight-export-feedback'), style: TextStyle(color: t.success)))),
        const SizedBox(height: 16),
        Wrap(spacing: 12, runSpacing: 12, children: [
          if (store.missing && store.draft.isEmpty)
            PrimaryActionButton(key: const Key('highlight-export-create'), icon: Icons.add,
              label: '新建策略', onPressed: store.busy ? null : store.createDraft),
          if (store.draft.isNotEmpty)
            PrimaryActionButton(key: const Key('highlight-export-save'), icon: Icons.save_outlined,
              label: '保存导出策略', busy: store.saving,
              onPressed: store.busy || store.conflict ? null : store.save),
          SecondaryActionButton(key: const Key('highlight-export-refresh'), icon: Icons.refresh,
            label: '刷新当前版本', onPressed: store.busy ? null : store.refresh),
          SecondaryActionButton(key: const Key('highlight-export-history'), icon: Icons.history,
            label: '查看历史', onPressed: store.busy || store.historyLoading ? null : store.loadHistory),
        ]),
        if (store.historyLoading || store.detailLoading) const LinearProgressIndicator(),
        if (store.historyError.isNotEmpty) Semantics(liveRegion: true,
          child: Text(store.historyError, style: TextStyle(color: t.danger))),
        if (store.history.isNotEmpty) ...[
          const SizedBox(height: 12),
          Wrap(spacing: 12, runSpacing: 12, children: [
            for (final entry in store.history)
              SecondaryActionButton(key: Key('highlight-export-history-${entry.version}'),
                icon: Icons.visibility_outlined, label: '版本 ${entry.version} · ${entry.actor}',
                onPressed: () => store.viewHistory(entry.version)),
          ]),
        ],
        if (historic != null) ...[
          const SizedBox(height: 16),
          Text('历史版本 ${historic.version}（只读）', style: TextStyle(color: t.ink, fontWeight: FontWeight.w600)),
          SelectableText('最小 ${historic.policy.min} 秒 · 默认 ${historic.policy.defaultSeconds} 秒 · 最大 ${historic.policy.max} 秒',
              style: TextStyle(color: t.dim)),
          _metadata(historic),
          Text('仅查看，不会回写当前策略或替换编辑草稿。', style: TextStyle(color: t.dim, fontSize: 12)),
        ],
      ]),
    );
  }
}
