import 'dart:async';

import 'package:flutter/material.dart';

import '../../../theme.dart';
import '../../../widgets/config_workspace.dart';
import '../../../widgets/save_state_text.dart';
import '../../../widgets/top_toast.dart';
import '../app_state.dart';
import '../widgets/generation_config_sections.dart';
import '../widgets/generation_config_store.dart';
import '../widgets/template_delivery_section.dart';

/// 生成配置页(形态对齐管理版生成配置):策略四区块导航 + 自动保存,
/// 数据源为本机 generation-config。模板自动下载为开发版独有区块
/// (模板快照仍冻结该开关),显式保存追加模板版本。
class GenerationPage extends StatefulWidget {
  final AppState state;
  const GenerationPage({super.key, required this.state});

  @override
  State<GenerationPage> createState() => _GenerationPageState();
}

class _GenerationPageState extends State<GenerationPage> {
  late final GenerationConfigStore _store;

  @override
  void initState() {
    super.initState();
    _store = GenerationConfigStore(widget.state.client)
      ..onErrorToast = (msg) {
        if (mounted) TopToast.show(context, msg, error: true);
      };
    // 首载先于首次 build 启动:loading 态出 spinner,区块 State 不在构建中途挂载触发 notify。
    unawaited(_store.ensureLoaded());
  }

  @override
  void dispose() {
    _store.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    return ListenableBuilder(
      listenable: _store,
      builder: (context, _) => ConfigWorkspace(
        icon: Icons.tune,
        title: '生成配置',
        sectionLabel: '用户配置',
        subtitle: '生成允许范围自动保存为新版本；模板校验与新建任务立即使用新范围，已创建任务沿用原快照',
        trailing: SaveStateText(phase: _store.savePhase, onBanner: true),
        errorMessage: _store.bannerError,
        loading: _store.loading && !_store.loaded,
        sections: [
          ...buildGenerationSections(_store),
          ConfigWorkspaceSection(
            id: 'generation-delivery',
            title: '模板自动下载',
            caption: '按模板保存并在创建任务时冻结；不改变生成允许范围',
            icon: Icons.download_outlined,
            accent: AppAccent.slot0,
            child: TemplateDeliverySection(state: widget.state),
          ),
        ],
      ),
    );
  }
}