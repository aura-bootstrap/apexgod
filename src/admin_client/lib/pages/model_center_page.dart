import 'package:flutter/material.dart';

import '../api.dart';
import '../model_center_store.dart';
import '../responsive.dart';
import '../theme.dart';
import '../widgets/model_center_display.dart';
import '../widgets/model_center_inventory.dart';
import '../widgets/model_center_models.dart';
import '../widgets/page_banner.dart';
import '../widgets/secondary_action_button.dart';

class ModelCenterPage extends StatelessWidget {
  final AdminApi api;
  const ModelCenterPage({super.key, required this.api});

  @override
  Widget build(BuildContext context) => _ModelCenterDashboard(api: api);
}

class _ModelCenterDashboard extends StatefulWidget {
  final AdminApi api;
  const _ModelCenterDashboard({required this.api});
  @override
  State<_ModelCenterDashboard> createState() => _ModelCenterDashboardState();
}

class _ModelCenterDashboardState extends State<_ModelCenterDashboard> {
  late ModelCenterStore _store;

  @override
  void initState() {
    super.initState();
    _store = ModelCenterStore(widget.api)..load();
  }

  @override
  void didUpdateWidget(_ModelCenterDashboard oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.api != widget.api) {
      _store.dispose();
      _store = ModelCenterStore(widget.api)..load();
    }
  }

  @override
  void dispose() {
    _store.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) => AnimatedBuilder(
    animation: _store,
    builder: (context, _) => CenteredContent(child: ListView(
      padding: const EdgeInsets.fromLTRB(24, 20, 24, 24),
      children: [
        PageBanner(
          icon: Icons.storage_outlined,
          breadcrumb: '系统配置', title: '模型中心',
          subtitle: '模型资产、容量、文件证据与二进制交付信息，直接在此查看。',
          trailing: Row(mainAxisSize: MainAxisSize.min, children: [
            SecondaryActionButton(
              key: const Key('model-center-scan'), icon: Icons.manage_search,
              label: _store.scanning ? '扫描中…' : '重新扫描',
              onPressed: (_store.loading || _store.scanning) ? null : _store.scan,
            ),
            const SizedBox(width: 8),
            SecondaryActionButton(
              key: const Key('model-center-refresh'), icon: Icons.refresh,
              label: _store.loading ? '读取中…' : '刷新',
              onPressed: (_store.loading || _store.scanning) ? null : _store.load,
            ),
          ]),
        ),
        const SizedBox(height: 16),
        if (_store.loading || _store.scanning) const Padding(padding: EdgeInsets.only(bottom: 16), child: LinearProgressIndicator(minHeight: 2)),
        if (_store.error.isNotEmpty) ...[
          CenterPanel(title: '模型中心暂不可用', subtitle: _store.dashboard.isEmpty ? '未取得实时信息，不会使用占位数据冒充扫描结果。' : '以下保留上次取得的信息，尚未刷新。',
            child: SelectableText(_store.error, key: const Key('model-center-error'), style: TextStyle(color: context.tokens.danger))),
          const SizedBox(height: 16),
        ],
        if (_store.dashboard.isNotEmpty) ...[
          ModelCenterOverview(store: _store),
          const SizedBox(height: 16),
          ModelCenterModels(store: _store),
          const SizedBox(height: 16),
          ModelCenterEvidence(store: _store),
          const SizedBox(height: 16),
          Text('中心只负责资产盘点，不提供推理；关闭页面或客户端不会停止中心。', style: TextStyle(fontSize: 12, color: context.tokens.dim)),
        ],
      ],
    )),
  );
}
