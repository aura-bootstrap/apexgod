import 'package:flutter/material.dart';

import '../api.dart';
import '../config_def.dart';
import '../config_def_v3.dart';
import '../highlight_store.dart';
import '../params_store.dart';
import '../model_center_store.dart';
import '../widgets/binding_section.dart';
import '../theme.dart';
import '../widgets/config_workspace.dart';
import '../widgets/param_field.dart';
import 'config_form_page.dart';
import 'highlight_config_section.dart';
import 'v3_provider_fields.dart';

class ModelsPage extends StatefulWidget {
  final ConfigStore systemStore;
  final HighlightConfigStore highlightStore;
  const ModelsPage({
    super.key,
    required this.systemStore,
    required this.highlightStore,
  });

  @override
  State<ModelsPage> createState() => _ModelsPageState();
}

class _ModelsPageState extends State<ModelsPage> {
  late BindingStore _bindings;

  void _bindLocalCenter() {
    _bindings = BindingStore(widget.highlightStore.adminState.api);
    _bindings.load();
  }

  @override
  void initState() {
    super.initState();
    widget.systemStore.ensureLoaded();
    widget.highlightStore.ensureLoaded();
    _bindLocalCenter();
  }

  @override
  void dispose() {
    _bindings.dispose();
    super.dispose();
  }

  @override
  void didUpdateWidget(ModelsPage oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.systemStore != widget.systemStore) {
      widget.systemStore.ensureLoaded();
    }
    if (oldWidget.highlightStore != widget.highlightStore) {
      widget.highlightStore.ensureLoaded();
    }
    if (oldWidget.highlightStore.adminState.api != widget.highlightStore.adminState.api ||
        _bindings.api != widget.highlightStore.adminState.api) {
      _bindings.dispose();
      _bindLocalCenter();
    }
  }

  Widget _generationModel(int index, Provider provider, String label) {
    final store = widget.systemStore;
    final field = configPagesV3.single.groups[index].fields.single;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Text(label, style: TextStyle(color: context.tokens.dim)),
        const SizedBox(height: 16),
        IgnorePointer(
          ignoring: store.loading || store.loadFailed,
          child: buildFieldControl(
            def: field,
            value: getPath(store.data, field.key),
            onChanged: store.editFromForm,
          ),
        ),
        const SizedBox(height: 20),
        ProviderSecretField(
          key: ValueKey('scene-secret-${provider.name}'),
          store: store,
          provider: provider,
          title: provider == Provider.deepseek ? 'DeepSeek Key' : 'MiniMax H3 Key',
        ),
      ],
    );
  }

  @override
  Widget build(BuildContext context) {
    final store = widget.systemStore;
    return ListenableBuilder(
      listenable: store,
      builder: (context, _) => ConfigWorkspace(
        icon: Icons.smart_toy_outlined,
        title: '模型路由',
        sectionLabel: '系统配置',
        subtitle: '按使用场景配置模型；服务地址不在此版本开放编辑，密钥通过独立通道保存。',
        trailing: SaveStateText(store: store, onBanner: true),
        errorMessage: store.loadFailed || store.savePhase == SavePhase.failed
            ? store.saveError : '',
        sections: [
          ConfigWorkspaceSection(
            id: 'models-text-generation',
            title: '生成文案',
            caption: '生成模式 · 文本整理与提示词优化',
            icon: Icons.text_fields_outlined,
            accent: AppAccent.info,
            child: _generationModel(0, Provider.deepseek,
                '当前生成协议支持 DeepSeek 固定模型，修改后自动保存。'),
          ),
          ConfigWorkspaceSection(
            id: 'models-video-generation',
            title: '视频生成',
            caption: '生成模式 · 按模板与参考图生成视频',
            icon: Icons.videocam_outlined,
            accent: AppAccent.violet,
            child: _generationModel(1, Provider.minimax,
                '当前生成协议支持 MiniMax H3，修改后自动保存。'),
          ),
          ConfigWorkspaceSection(
            id: 'models-local-bindings',
            title: '本机场景绑定',
            caption: '当前机器 · 中心盘点与交付组件；不修改云配置',
            icon: Icons.link_outlined,
            accent: AppAccent.info,
            child: BindingSection(store: _bindings),
          ),
          ConfigWorkspaceSection(
            id: 'models-highlight-scoring',
            title: '高光文本评分',
            caption: '切片模式 · 评分模型与高光专用密钥；显式保存为新版本',
            icon: Icons.auto_awesome,
            accent: AppAccent.warning,
            child: HighlightConfigSection(
              store: widget.highlightStore,
              showProcessing: false,
              showModels: true,
            ),
          ),
        ],
      ),
    );
  }
}
