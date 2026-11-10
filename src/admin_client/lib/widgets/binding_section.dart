import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../model_center_bindings.dart';
import '../model_center_store.dart';
import '../theme.dart';
import 'model_center_display.dart';
import 'param_field.dart';
import 'primary_action_button.dart';
import 'secondary_action_button.dart';

class BindingSection extends StatelessWidget {
  final BindingStore store;
  const BindingSection({super.key, required this.store});

  Widget _choice({required String label, required String? value, required List<String> options,
      required ValueChanged<String> onChanged, bool enabled = true, String Function(String)? labelOf}) {
    // StyledDropdown is pointer-only. A local focus wrapper adds deterministic
    // arrow/Enter selection without changing the shared control or other pages.
    return FocusableActionDetector(
      enabled: enabled && options.isNotEmpty,
      shortcuts: const {
        SingleActivator(LogicalKeyboardKey.arrowDown): _BindingChoiceIntent(1),
        SingleActivator(LogicalKeyboardKey.arrowUp): _BindingChoiceIntent(-1),
        SingleActivator(LogicalKeyboardKey.enter): _BindingChoiceIntent(1),
        SingleActivator(LogicalKeyboardKey.space): _BindingChoiceIntent(1),
      },
      actions: {
        _BindingChoiceIntent: CallbackAction<_BindingChoiceIntent>(onInvoke: (intent) {
          if (!enabled || options.isEmpty) return null;
          final index = options.indexOf(value ?? '');
          onChanged(options[(index + intent.step) % options.length]);
          return null;
        }),
      },
      child: Builder(builder: (context) => Semantics(
        label: '$label；方向键选择', enabled: enabled, focusable: true,
        child: AbsorbPointer(absorbing: !enabled, child: StyledDropdown(
          key: ValueKey('binding-$label-${enabled ? "enabled" : "disabled"}'),
          value: value, options: options, labelOf: (id) {
            final text = labelOf?.call(id) ?? id;
            return text.length > 22 ? '${text.substring(0, 21)}…' : text;
          },
          showValue: value != null,
          decoration: InputDecoration(labelText: label, enabled: enabled,
            helperText: 'Tab 聚焦后用方向键选择',
            focusedBorder: OutlineInputBorder(borderSide: BorderSide(color: context.tokens.primary)),
            enabledBorder: Focus.of(context).hasFocus
                ? OutlineInputBorder(borderSide: BorderSide(color: context.tokens.primary)) : null),
          onChanged: (next) { if (enabled && next != null) onChanged(next); },
        )),
      )),
    );
  }

  Future<void> _remove(BuildContext context) async {
    final confirmed = await showDialog<bool>(context: context, builder: (context) => AlertDialog(
      title: const Text('取消本机绑定？'),
      content: Text('仅取消 ${bindingScenes[store.scene]} 的本机绑定，不删除模型，不修改服务器配置。'),
      actions: [
        TextButton(onPressed: () => Navigator.pop(context, false), child: const Text('返回')),
        TextButton(onPressed: () => Navigator.pop(context, true), child: const Text('确认取消绑定')),
      ],
    ));
    if (confirmed == true && context.mounted) await store.remove();
  }

  @override
  Widget build(BuildContext context) => ListenableBuilder(listenable: store, builder: (context, _) {
    final t = context.tokens;
    final draft = store.draft;
    final components = store.componentOptions;
    final componentKeys = components.map((c) => c.key).toList();
    final componentKey = draft.component?.key;
    final selectedIds = draft.files.map((f) => f.fileId).toSet();
    final missing = draft.files.where((ref) => !store.files.any((f) => f['id'] == ref.fileId && f['model_id'] == ref.modelId)).toList();
    return Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
      Text('仅作用于当前机器的模型中心，不修改服务器云配置或共享导出策略。', style: TextStyle(color: t.dim)),
      const SizedBox(height: 8),
      const Text('文件发现、绑定完整、组件交付、入口测试、真实推理是不同证据；保存绑定不会启动模型。'),
      const SizedBox(height: 16),
      Wrap(spacing: 8, runSpacing: 8, children: [
        SecondaryActionButton(icon: Icons.refresh, label: '刷新本机证据',
          onPressed: store.loading || store.saving ? null : () => unawaited(store.load())),
        if (!store.saving && (store.loading || store.filesLoading))
          SecondaryActionButton(icon: Icons.close, label: '取消读取', onPressed: store.cancelRead),
        SecondaryActionButton(icon: Icons.undo, label: '重置当前草稿',
          onPressed: store.busy ? null : store.resetDraft),
        CenterBadge('绑定版本 ${store.snapshot?.revision ?? "未读取"}'),
      ]),
      if (store.loading || store.filesLoading || store.saving) ...[
        const SizedBox(height: 12), const LinearProgressIndicator(),
        Text(store.saving ? '正在写入本机绑定，请勿重复提交' : '正在读取中心 HTTP 证据'),
      ],
      if (store.error.isNotEmpty) _notice(context, store.error, error: true),
      if (store.filesError.isNotEmpty) _notice(context, store.filesError, error: true),
      if (store.snapshot?.error.isNotEmpty ?? false) _notice(context, '绑定存储不可写：${store.snapshot!.error}', error: true),
      if (store.message.isNotEmpty) _notice(context, store.message),
      const SizedBox(height: 16),
      _choice(label: '本机场景', value: store.scene, options: bindingScenes.keys.toList(),
        enabled: !store.loading && !store.saving,
        labelOf: (id) => bindingScenes[id]!, onChanged: (id) => unawaited(store.selectScene(id))),
      const SizedBox(height: 16),
      if (store.current != null) CenterPanel(title: '当前已保存绑定（不是推理成功）', child: CenterFields({
        'revision': '${store.current!.revision}', 'sha256': store.current!.sha256,
        'inventory_id': store.current!.selection.inventoryId,
        'component': store.current!.selection.component!.toJson(),
        'files': store.current!.selection.files.map((f) => f.toJson()).toList(),
        'device': store.current!.selection.device,
      })) else const Text('当前场景尚未绑定；不会从已发现文件推断默认模型。'),
      const SizedBox(height: 16),
      if (!store.inventoryCurrent) _notice(context, '没有可用的当前盘点或证据已过期。请先在模型中心完成盘点，再刷新；此处不会扫描磁盘。'),
      if (draft.inventoryId.isNotEmpty && draft.inventoryId != store.inventoryId)
        _notice(context, '草稿引用旧盘点 ${draft.inventoryId}，已保留但禁止保存。请明确重置草稿后重新选择。', error: true),
      if (missing.isNotEmpty) _notice(context, '草稿文件引用已不在当前列表：${missing.map((f) => '${f.modelId}/${f.fileId}').join(', ')}。请核对后重置，不会自动替换。', error: true),
      CenterPanel(title: '明确选择模型组成',
        subtitle: '仅选择当前 inventory 的 opaque file ID；组与长路径仅作只读文本。分片、projector、FT 四项及 Seed 套件需完整选择，不跨无关组拼装；中心在保存时复核。',
        child: Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
          SelectableText('当前盘点：${store.inventoryId.isEmpty ? "无" : store.inventoryId}'),
          if (store.scene == 'timbre.separate') const Text('Demucs 与 Demucs FT 二选一；不得混选。'),
          if (store.scene == 'timbre.convert') const Text('Seed-VC、Seed Whisper、CAMPPlus、BigVGAN 为同一功能的必需依赖，不是四项独立推理功能。报告未证明跨模型套件关联，请明确核对。'),
          for (final modelId in bindingModels[store.scene]!) ...[
            const SizedBox(height: 12),
            Text('$modelId${modelId == 'whisper-vad' ? '（可选）' : ''}', style: const TextStyle(fontWeight: FontWeight.w700)),
            for (final model in store.models.where((m) => m['id'] == modelId))
              CenterFields({'groups': model['groups'], 'inference': model['inference']}),
            if (!store.files.any((f) => f['model_id'] == modelId)) const Text('当前盘点无可选文件'),
            for (final file in store.files.where((f) => f['model_id'] == modelId)) Padding(
              padding: const EdgeInsets.symmetric(vertical: 6),
              child: Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
                CheckboxListTile(
                  contentPadding: EdgeInsets.zero, controlAffinity: ListTileControlAffinity.leading,
                  title: Text('文件 ${file['id']}', softWrap: true),
                  subtitle: Text(store.selectable(file) ? '规则识别；不代表内容认证或推理通过' : '证据不足，不可用于绑定'),
                  value: selectedIds.contains(file['id']),
                  onChanged: !store.busy && store.inventoryCurrent && store.selectable(file) &&
                      (draft.inventoryId.isEmpty || draft.inventoryId == store.inventoryId)
                    ? (value) => store.toggleFile(modelId, '${file['id']}', value == true) : null,
                ),
                SelectableText('组：${file['group']}\n路径：${file['path']}', style: TextStyle(fontSize: 12, color: t.dim)),
              ]),
            ),
          ],
        ])),
      const SizedBox(height: 16),
      CenterPanel(title: '实际交付组件与设备',
        subtitle: '版本、manifest SHA-256 与协议来自中心交付报告，不接受手填命令、URL、token 或模型路径。',
        child: Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
          if (components.isEmpty) const Text('缺少适用于当前场景的已交付组件清单，不能保存绑定。'),
          _choice(label: '交付组件', value: componentKeys.contains(componentKey) ? componentKey : null,
            options: componentKeys, enabled: !store.busy,
            labelOf: (key) {
              final c = components.singleWhere((c) => c.key == key);
              return '${c.id} · ${c.version}';
            }, onChanged: (key) => store.selectComponent(components.singleWhere((c) => c.key == key))),
          if (draft.component != null) ...[
            const SizedBox(height: 8), CenterFields(draft.component!.toJson()),
            if (!componentKeys.contains(componentKey)) _notice(context, '草稿组件已不在当前交付信息中，保留引用但禁止保存。', error: true),
          ],
          for (final row in centerRows(store.report['components']).where((r) => r['component_id'] == draft.component?.id))
            CenterFields({'files_state': row['files_state'], 'integrity': row['integrity'],
              'startup_test': row['startup_test'], 'inference': row['inference']}),
          const SizedBox(height: 16),
          _choice(label: '设备策略', value: draft.device.isEmpty ? null : draft.device,
            options: {if (draft.device.isNotEmpty) draft.device, 'cpu', 'auto', 'cuda', 'metal', 'vulkan'}.toList(),
            enabled: !store.busy, onChanged: store.selectDevice),
          const SizedBox(height: 8),
          const Text('设备选项不是硬件可用性证明；组件兼容与运行证据仍以中心实际结果为准。'),
        ])),
      const SizedBox(height: 16),
      Wrap(spacing: 8, runSpacing: 8, children: [
        PrimaryActionButton(icon: Icons.save_outlined, label: '保存本机绑定', busy: store.saving,
          onPressed: store.canSave ? () => unawaited(store.save()) : null),
        SecondaryActionButton(icon: Icons.link_off, label: '取消本机绑定',
          onPressed: store.canDelete ? () => unawaited(_remove(context)) : null),
      ]),
      const SizedBox(height: 8),
      Text(store.needsRefresh ? '请先刷新后明确重试；编辑状态已保留，不会自动重发。'
        : '需明确选择完整模型组成、实际交付组件及设备；取消绑定不删除权重。', style: TextStyle(color: t.dim)),
    ]);
  });

  Widget _notice(BuildContext context, String text, {bool error = false}) => Padding(
    padding: const EdgeInsets.only(top: 12), child: Semantics(liveRegion: true,
      child: Text(text, style: TextStyle(color: error ? context.tokens.danger : context.tokens.dim))));
}

class _BindingChoiceIntent extends Intent {
  final int step;
  const _BindingChoiceIntent(this.step);
}
