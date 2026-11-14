import 'package:flutter/material.dart';

import '../../../responsive.dart';
import '../../../widgets/page_banner.dart';
import '../app_state.dart';
import '../widgets/highlight_config_card.dart';

/// 高光配置页:配置 IO 与管理版同构(整包保存/乐观锁/冲突接管),
/// 运行所需全部高光参数本机可调,不连服务器。
class HighlightConfigPage extends StatelessWidget {
  final AppState state;
  const HighlightConfigPage({super.key, required this.state});

  @override
  Widget build(BuildContext context) {
    return CenteredContent(
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          const Padding(
            padding: EdgeInsets.fromLTRB(24, 20, 24, 0),
            child: PageBanner(
              icon: Icons.highlight,
              breadcrumb: '配置',
              title: '高光',
              subtitle: '高光分析与成片时长参数(本机可调,随任务快照固化)',
            ),
          ),
          Expanded(
            child: SingleChildScrollView(
              padding: const EdgeInsets.fromLTRB(24, 14, 24, 24),
              child: HighlightConfigCard(client: state.client),
            ),
          ),
        ],
      ),
    );
  }
}