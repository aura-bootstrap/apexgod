import 'package:flutter/material.dart';

import '../highlight_store.dart';
import '../theme.dart';
import '../widgets/config_workspace.dart';
import 'highlight_config_section.dart';

/// 高光切片独立配置页:传统轨道不可变配置、音频分析与候选选取策略。
class HighlightConfigPage extends StatelessWidget {
  final HighlightConfigStore store;
  const HighlightConfigPage({super.key, required this.store});

  @override
  Widget build(BuildContext context) {
    return ConfigWorkspace(
      icon: Icons.auto_awesome,
      title: '高光切片',
      sectionLabel: '用户配置',
      subtitle: '传统轨道不可变配置、音频分析与候选选取策略',
      sections: [
        ConfigWorkspaceSection(
          id: 'traditional-highlight',
          title: '高光切片',
          caption: '传统轨道不可变配置、音频分析与候选选取策略',
          icon: Icons.auto_awesome,
          accent: AppAccent.violet,
          child: HighlightConfigSection(store: store),
        ),
      ],
    );
  }
}