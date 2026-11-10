import 'package:flutter/material.dart';

import '../model_center_store.dart';
import '../theme.dart';
import 'model_center_display.dart';
import 'secondary_action_button.dart';

class ModelCenterOverview extends StatelessWidget {
  final ModelCenterStore store;
  const ModelCenterOverview({super.key, required this.store});

  @override
  Widget build(BuildContext context) {
    final inventory = store.inventory;
    final state = store.state;
    final metrics = <(String, String, IconData)>[
      ('模型目录', '${store.models.length} 项', Icons.view_in_ar_outlined),
      ('权重逻辑大小', centerMetric(inventory['weight_size']), Icons.storage_outlined),
      ('资产范围大小', centerMetric(inventory['asset_size']), Icons.folder_outlined),
      ('运行环境大小', centerMetric(inventory['runtime_size']), Icons.memory_outlined),
    ];
    return Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
      LayoutBuilder(builder: (context, constraints) {
        final columns = constraints.maxWidth >= 850 ? 4 : constraints.maxWidth >= 460 ? 2 : 1;
        return Wrap(spacing: 12, runSpacing: 12, children: metrics.map((metric) => SizedBox(
          width: (constraints.maxWidth - 12 * (columns - 1)) / columns,
          child: Card(margin: EdgeInsets.zero, child: Padding(padding: const EdgeInsets.all(16), child: Column(
            crossAxisAlignment: CrossAxisAlignment.start, children: [
              Icon(metric.$3, size: 20, color: context.tokens.primaryAction),
              const SizedBox(height: 14), Text(metric.$1, style: TextStyle(fontSize: 12, color: context.tokens.dim)),
              const SizedBox(height: 7), Text(metric.$2, style: const TextStyle(fontSize: 19, fontWeight: FontWeight.w700)),
            ],
          ))),
        )).toList());
      }),
      const SizedBox(height: 16),
      CenterPanel(title: '盘点概览', subtitle: '逻辑大小分栏统计，不叠加权重、资产与运行环境；文件发现不等于推理通过。',
        trailing: SecondaryActionButton(
          key: const Key('model-center-scan'), icon: Icons.manage_search,
          label: store.scanning ? '扫描中…' : '重新扫描',
          onPressed: (store.loading || store.scanning) ? null : store.scan,
        ), child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch, children: [
          Wrap(spacing: 8, runSpacing: 8, children: [
            CenterBadge(inventory.isEmpty ? '尚未扫描' : inventory['complete'] == true ? '完整盘点' : '部分盘点'),
            if ((!store.historical && store.dashboard['stale'] == true) || inventory['stale'] == true || inventory.isNotEmpty && inventory['registry_revision'] != store.registry['revision']) const CenterBadge('盘点已过期'),
            if (store.historical) const CenterBadge('历史完整盘点'),
            const CenterBadge('推理未验证'),
          ]),
          const SizedBox(height: 12),
          CenterFields({
            'project_root': state['project_root'], 'registry_revision': store.registry['revision'],
            'rules_version': inventory['rules_version'],
            if (!store.historical) '模型中心汇总报告': {
              '存在': centerMap(store.dashboard['summary'])['present'],
              '未发现': centerMap(store.dashboard['summary'])['missing'],
              '未知': centerMap(store.dashboard['summary'])['unknown'],
              '报告时间': store.dashboard['observed_at'],
            },
            '中心连接与能力': {
              'schema': store.dashboard['schema'], 'instance_id': store.dashboard['instance_id'],
              'build': store.dashboard['build'], 'capabilities': state['capabilities'],
              'registry': store.registry,
            },
            'current_inventory': inventory['id'], 'started_at': inventory['started_at'], 'finished_at': inventory['finished_at'],
            'last_complete_inventory': centerMap(store.dashboard['last_complete_inventory'])['id'],
          }),
          Wrap(spacing: 8, children: [
            if (centerMap(store.dashboard['last_complete_inventory']).isNotEmpty)
              SecondaryActionButton(icon: Icons.history, label: '上次完整盘点', onPressed: () => store.viewInventory(true)),
            if (centerMap(store.dashboard['inventory']).isNotEmpty)
              SecondaryActionButton(icon: Icons.inventory_2_outlined, label: '当前盘点', onPressed: () => store.viewInventory(false)),
          ]),
          if (store.operation.isNotEmpty) CenterFields({
            'active_operation': state['active_operation'], 'last_attempt': state['last_attempt'],
          }),
          if (state['storage_error'] != null && state['storage_error'] != '')
            SelectableText('登记存储诊断：${state['storage_error']}', style: TextStyle(color: context.tokens.warn)),
        ],
      )),
    ]);
  }
}

class ModelCenterEvidence extends StatelessWidget {
  final ModelCenterStore store;
  const ModelCenterEvidence({super.key, required this.store});

  @override
  Widget build(BuildContext context) => Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
    CenterPanel(title: '发现范围与运行环境', subtitle: '只显示中心已取得的证据，不执行解释器、推理或自动扫描。', child: store.inventory.isEmpty
      ? const Text('尚无盘点结果。容量、文件和运行环境均未测量，不按零处理。')
      : CenterFields({
          'seed_suite_size': store.inventory['seed_suite_size'], 'scopes': store.inventory['scopes'],
          'runtime_environments': store.inventory['runtime_environments'], 'diagnostics': store.inventory['diagnostics'],
        })),
    const SizedBox(height: 16),
    CenterPanel(title: '二进制组件与交付清单', subtitle: '交付声明、文件完整性、入口测试与推理证据分别显示。', child: Column(
      crossAxisAlignment: CrossAxisAlignment.stretch, children: [
        if (store.components.isEmpty) const Text('尚未取得组件交付信息，不代表已交付或验证通过。'),
        for (final component in store.components) ExpansionTile(
          key: ValueKey('component-${component['component_id']}-${component['version']}'),
          tilePadding: EdgeInsets.zero,
          title: Text('${component['component_id']}', style: const TextStyle(fontSize: 14, fontWeight: FontWeight.w600)),
          subtitle: Text('${component['version'] ?? '未交付'} · ${centerLabel(component['packaging'])}', style: const TextStyle(fontSize: 12)),
          children: [CenterFields(component)],
        ),
      ],
    )),
  ]);
}
