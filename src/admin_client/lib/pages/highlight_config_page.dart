import 'package:flutter/material.dart';

import '../params_store.dart';
import '../theme.dart';
import '../widgets/config_workspace.dart';
import 'config_form_page.dart';
import 'highlight_config_section.dart';
import 'highlight_export_section.dart';

/// 高光切片配置页:子块导航 + 自动保存版本化。数据源就是传统轨道 params 的 highlight 域，
/// 版本与历史由「版本管理」统一承担，本页不再有独立的高光版本中心。
class HighlightConfigPage extends StatelessWidget {
  final ConfigStore store;
  const HighlightConfigPage({super.key, required this.store});

  @override
  Widget build(BuildContext context) {
    return ListenableBuilder(
      listenable: store,
      builder: (context, _) => ConfigWorkspace(
        icon: Icons.auto_awesome,
        title: '高光切片',
        sectionLabel: '用户配置',
        subtitle: '传统轨道不可变配置、音频分析与候选选取策略；修改后自动保存为新版本',
        trailing: SaveStateText(store: store, onBanner: true),
        errorMessage: store.bannerError,
        loading: store.loading && store.data.isEmpty,
        sections: [
          ConfigWorkspaceSection(
            id: 'highlight-export',
            title: '导出时长策略',
            caption: '服务器共享策略 · 只约束最终成片时长上下限，不影响候选窗口',
            icon: Icons.timer_outlined,
            accent: AppAccent.info,
            child: HighlightExportSection(store: store),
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
          if (highlightGroupAvailable(store.data, HighlightConfigGroup.stream))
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
          if (highlightGroupAvailable(
              store.data, HighlightConfigGroup.localAudio))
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
}