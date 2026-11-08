import 'package:flutter/material.dart';

import '../model_center_store.dart';
import '../theme.dart';
import 'model_center_display.dart';
import 'secondary_action_button.dart';

class ModelCenterModels extends StatefulWidget {
  final ModelCenterStore store;
  const ModelCenterModels({super.key, required this.store});
  @override
  State<ModelCenterModels> createState() => _ModelCenterModelsState();
}

class _ModelCenterModelsState extends State<ModelCenterModels> {
  String _query = '';
  @override
  Widget build(BuildContext context) {
    final store = widget.store;
    final query = _query.trim().toLowerCase();
    final models = store.models.where((model) => [model['name'], model['family'], model['category'], model['runtime'], model['purpose']]
        .join(' ').toLowerCase().contains(query)).toList();
    final model = store.selected;
    final list = CenterPanel(title: '模型资产目录', subtitle: '${models.length} / ${store.models.length} 项 · 选择模型查看全部证据', child: Column(
      crossAxisAlignment: CrossAxisAlignment.stretch, children: [
        TextField(key: const Key('model-center-search'), decoration: const InputDecoration(
          prefixIcon: Icon(Icons.search, size: 18), hintText: '搜索模型、用途或运行环境'),
          onChanged: (value) => setState(() => _query = value)),
        const SizedBox(height: 12),
        if (models.isEmpty) const Padding(padding: EdgeInsets.all(12), child: Text('没有匹配的模型')),
        for (final item in models) Padding(padding: const EdgeInsets.only(bottom: 8), child: Material(
          color: item['id'] == store.selectedId ? context.tokens.primarySoft : context.tokens.surface,
          borderRadius: BorderRadius.circular(10),
          child: InkWell(
            key: ValueKey('center-model-${item['id']}'), borderRadius: BorderRadius.circular(10),
            onTap: () => store.selectModel('${item['id']}'),
            child: Padding(padding: const EdgeInsets.all(12), child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
              Text('${item['name']}', style: const TextStyle(fontSize: 13, fontWeight: FontWeight.w600)),
              const SizedBox(height: 6),
              Text('${item['category']} · ${centerLabel(item['discovery_status'] ?? 'not_scanned')} · 存在：${item['exists'] == true ? '是' : item['exists'] == false ? '否' : '未知'}', style: TextStyle(fontSize: 11, color: context.tokens.dim)),
              const SizedBox(height: 4), Text(centerMetric(item['size']), style: TextStyle(fontSize: 11, color: context.tokens.dim)),
            ])),
          ),
        )),
      ],
    ));
    final detail = CenterPanel(title: model['name'] as String? ?? '模型详情',
      subtitle: '路径登记仅属于中心，不写回消费者；摘要一致不等于官方认证或推理可用。',
      child: model.isEmpty ? const Text('选择一个模型查看详情') : Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
        Wrap(spacing: 6, runSpacing: 6, children: [
          for (final key in ['discovery_status', 'identity_status', 'composition_status', 'dependency_status', 'verification_status', 'inference'])
            CenterBadge('${centerLabel(key)}：${centerLabel(model[key] ?? (key == 'inference' ? 'not_tested' : 'not_checked'))}'),
        ]),
        const SizedBox(height: 14),
        CenterFields(model),
        const Divider(height: 28),
        const Text('当前中心路径登记', style: TextStyle(fontSize: 14, fontWeight: FontWeight.w600)),
        const SizedBox(height: 8),
        if (centerMap(store.registry['registrations'])[store.selectedId] == null)
          const Text('未登记，使用中心默认受限发现规则。', style: TextStyle(fontSize: 12))
        else CenterFields(centerMap(centerMap(store.registry['registrations'])[store.selectedId])),
        const Divider(height: 28),
        Text('组成文件与 SHA-256 · 第 ${store.pageIndex + 1} 页', style: const TextStyle(fontSize: 14, fontWeight: FontWeight.w600)),
        const SizedBox(height: 8),
        const Text('每页最多 200 条。仅展示已有文件和校验证据，不自动计算摘要或修改文件。', style: TextStyle(fontSize: 12)),
        const SizedBox(height: 12),
        if (store.filesLoading) const LinearProgressIndicator(minHeight: 2),
        if (store.filesError.isNotEmpty) ...[
          SelectableText(store.filesError, style: TextStyle(color: context.tokens.danger)),
          SecondaryActionButton(key: const Key('center-files-retry'), icon: Icons.refresh, label: '重试读取文件', onPressed: store.loadFiles),
        ],
        if (!store.filesLoading && store.filesError.isEmpty && store.files.isEmpty)
          Text(store.inventory.isEmpty ? '尚未扫描，未取得文件信息。' : '本页没有文件；未发现不等于容量已验证为零。'),
        for (final file in store.files) ExpansionTile(
          key: ValueKey('center-file-${file['id']}'), tilePadding: EdgeInsets.zero,
          title: Text('${file['path']}', style: const TextStyle(fontSize: 12)),
          subtitle: Text('${centerBytes(file['bytes'])} · ${centerLabel(centerMap(file['hash'])['status'] ?? 'not_checked')}', style: const TextStyle(fontSize: 11)),
          children: [CenterFields(file)],
        ),
        const SizedBox(height: 12),
        Wrap(spacing: 8, children: [
          SecondaryActionButton(key: const Key('center-files-previous'), icon: Icons.chevron_left, label: '上一页',
            onPressed: store.filesLoading || store.pageIndex == 0 ? null : () => store.changePage(false)),
          SecondaryActionButton(key: const Key('center-files-next'), icon: Icons.chevron_right, label: '下一页',
            onPressed: store.filesLoading || store.nextCursor.isEmpty ? null : () => store.changePage(true)),
        ]),
      ]));
    return LayoutBuilder(builder: (context, constraints) => constraints.maxWidth >= 900
      ? Row(crossAxisAlignment: CrossAxisAlignment.start, children: [SizedBox(width: 280, child: list), const SizedBox(width: 16), Expanded(child: detail)])
      : Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [list, const SizedBox(height: 16), detail]));
  }
}
