import 'dart:async';

import 'package:flutter/material.dart';

import '../../../theme.dart';
import '../../../widgets/config_workspace.dart';
import '../../../widgets/model_center_action.dart';
import '../../../widgets/save_state_text.dart';
import '../../../widgets/top_toast.dart';
import '../app_state.dart';
import '../widgets/highlight_config_section.dart';
import '../widgets/highlight_config_store.dart';
import '../widgets/highlight_export_section.dart';

/// 高光配置页:与管理版同构的 ConfigWorkspace 六区块 + 自动保存;
/// 数据源是本机引擎(无乐观锁),模型推理入口保留为模型中心动作。
class HighlightConfigPage extends StatefulWidget {
  final AppState state;
  const HighlightConfigPage({super.key, required this.state});

  @override
  State<HighlightConfigPage> createState() => _HighlightConfigPageState();
}

class _HighlightConfigPageState extends State<HighlightConfigPage> {
  late final HighlightConfigStore store;

  @override
  void initState() {
    super.initState();
    store = HighlightConfigStore(widget.state.client)
      ..onErrorToast = (msg) {
        if (mounted) TopToast.show(context, msg, error: true);
      };
    // 首载先于首次 build 启动:loading 态出 spinner,区块 State 不在构建中途挂载触发 notify。
    unawaited(store.ensureLoaded());
  }

  @override
  void dispose() {
    store.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final client = widget.state.client;
    return ListenableBuilder(
      listenable: store,
      builder: (context, _) => ConfigWorkspace(
        icon: Icons.auto_awesome,
        title: '高光',
        sectionLabel: '用户配置',
        subtitle: '音频分析与候选选取策略；修改后自动保存为新版本',
        trailing: SaveStateText(phase: store.savePhase, onBanner: true),
        errorMessage: store.bannerError,
        loading: store.loading && !store.loaded,
        sections: [
          ConfigWorkspaceSection(
            id: 'highlight-export',
            title: '导出时长策略',
            caption: '成片时长区间同时决定候选窗口上下限',
            icon: Icons.timer_outlined,
            accent: AppAccent.slot0,
            child: HighlightExportSection(store: store),
          ),
          ConfigWorkspaceSection(
            id: 'highlight-quality',
            title: '质量与选取',
            caption: '评分门槛与每集高光 / 候选数量',
            icon: Icons.tune,
            accent: AppAccent.slot1,
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                ModelCenterAction(
                  status: client.modelCenterStatus,
                  open: client.openModelCenter,
                ),
                const SizedBox(height: 16),
                HighlightConfigSection(
                  store: store,
                  group: HighlightConfigGroup.quality,
                ),
              ],
            ),
          ),
          ConfigWorkspaceSection(
            id: 'highlight-media',
            title: '媒体与字幕',
            caption: '字幕生成与场景切换检测',
            icon: Icons.subtitles_outlined,
            accent: AppAccent.slot2,
            child: HighlightConfigSection(
              store: store,
              group: HighlightConfigGroup.media,
            ),
          ),
          ConfigWorkspaceSection(
            id: 'highlight-window',
            title: '音频候选窗口与安全边界',
            caption: '停顿切分、上下文外扩与安全边界；候选窗口上下限由导出区间推算',
            icon: Icons.straighten,
            accent: AppAccent.slot2,
            child: HighlightConfigSection(
              store: store,
              group: HighlightConfigGroup.window,
            ),
          ),
          ConfigWorkspaceSection(
            id: 'highlight-stream',
            title: '流式 ASR 稳定提交',
            caption: '稳定语句满足连续轮数、时间戳容差与后续音频延迟后才提交',
            icon: Icons.stream,
            accent: AppAccent.slot0,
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
            accent: AppAccent.slot1,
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