import 'package:flutter/material.dart';

import '../api.dart';
import '../config_def.dart';
import '../highlight_store.dart';
import '../params_store.dart';
import '../responsive.dart';
import '../theme.dart';
import '../widgets/config_workspace.dart';
import '../widgets/param_field.dart';
import 'highlight_config_section.dart';
import 'v3_provider_fields.dart';

/// 配置区通用配置页(dev ConfigPageView 移植版,config-zone-dual-view T3):
/// 页头(标题/副标题/自动保存状态)+ 表单分组。
/// 无保存/重置按钮——任一改动经 ConfigStore 防抖 1s 自动落盘(FR-5/FR-6)。
class ConfigFormPage extends StatefulWidget {
  final ConfigStore store;
  final ConfigPage page;
  final bool Function(Map<String, dynamic> cfg, String key) disabledRule;
  final HighlightConfigStore? highlightStore;
  const ConfigFormPage({
    super.key,
    required this.store,
    required this.page,
    required this.disabledRule,
    this.highlightStore,
  });

  @override
  State<ConfigFormPage> createState() => _ConfigFormPageState();
}

class _ConfigFormPageState extends State<ConfigFormPage> {
  ConfigStore get store => widget.store;

  @override
  void initState() {
    super.initState();
    // ignore: discarded_futures
    store.ensureLoaded();
  }

  @override
  void didUpdateWidget(ConfigFormPage oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.store != widget.store) {
      // ignore: discarded_futures
      store.ensureLoaded();
    }
  }

  @override
  Widget build(BuildContext context) {
    final p = widget.page;
    return ListenableBuilder(
      listenable: store,
      builder: (context, _) => ConfigWorkspace(
        icon: switch (p.navId) {
          'v3:models' => Icons.smart_toy_outlined,
          'master' => Icons.link,
          'clip' => Icons.content_cut,
          'dedup' => Icons.tune,
          'overlay' => Icons.palette_outlined,
          'encoding' => Icons.memory,
          'spec' => Icons.straighten,
          'concurrency' => Icons.account_tree_outlined,
          _ => Icons.tune,
        },
        title: p.title,
        sectionLabel: p.navId == 'v3:models' ? '系统配置' : '用户配置',
        subtitle: p.subtitle,
        trailing: SaveStateText(store: store, onBanner: true),
        loading: store.loading && store.data.isEmpty,
        errorMessage: store.jsonError.isNotEmpty
            ? store.jsonError
            : store.loadFailed
                ? '参数加载失败,禁止自动保存(防止覆盖线上版本):${store.saveError}'
                : store.savePhase == SavePhase.failed
                    ? store.saveError
                    : '',
        sections: [
          for (final (index, g) in p.groups.indexed)
            ConfigWorkspaceSection(
              id: '${p.navId}-$index',
              title: g.title,
              caption: g.caption,
              icon: switch (g.title) {
                '文本模型' => Icons.text_fields_outlined,
                '视频模型' => Icons.videocam_outlined,
                _ => Icons.tune,
              },
              accent: switch (g.title) {
                '文本模型' => AppAccent.info,
                '视频模型' => AppAccent.violet,
                _ => AppAccent.primary,
              },
              child: _GroupFields(
                group: g,
                store: store,
                disabledRule: widget.disabledRule,
                secretField: switch ((p.navId, g.title)) {
                  ('v3:models', '文本模型') => ProviderSecretField(
                    store: store,
                    provider: Provider.deepseek,
                    title: 'DeepSeek Key',
                  ),
                  ('v3:models', '视频模型') => ProviderSecretField(
                    store: store,
                    provider: Provider.minimax,
                    title: 'MiniMax H3 Key',
                  ),
                  _ => null,
                },
              ),
            ),
          if (widget.highlightStore != null)
            ConfigWorkspaceSection(
              id: 'traditional-highlight',
              title: '高光切片',
              caption: '传统轨道不可变配置、评分视觉与专用秘密状态',
              icon: Icons.auto_awesome,
              accent: AppAccent.violet,
              child: HighlightConfigSection(store: widget.highlightStore!),
            ),
        ],
      ),
    );
  }
}

/// 自动保存状态文本(页头右侧):saving=『自动保存…』、saved=『已自动保存 · 版本 N』、
/// failed=『● 保存失败』(FR-5 可见性)。
class SaveStateText extends StatelessWidget {
  final ConfigStore store;
  final bool onBanner;
  const SaveStateText({
    super.key,
    required this.store,
    this.onBanner = false,
  });

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final (text, color) = switch (store.savePhase) {
      SavePhase.saving => ('自动保存…', t.dim),
      SavePhase.saved => ('已自动保存${store.version > 0 ? ' · 版本 ${store.version}' : ''}', t.faint),
      SavePhase.failed => ('● 保存失败', t.danger),
      SavePhase.idle => ('', t.faint),
    };
    if (text.isEmpty) return const SizedBox.shrink();
    final failed = store.savePhase == SavePhase.failed;
    final label = Text(
      text,
      style: TextStyle(
        fontSize: 12,
        fontWeight: FontWeight.w600,
        color: onBanner ? (failed ? t.danger : t.dim) : color,
      ),
    );
    if (!onBanner) {
      return Padding(padding: const EdgeInsets.only(top: 4), child: label);
    }
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 11, vertical: 5),
      decoration: BoxDecoration(
        color: failed ? t.dangerSoft : t.surface,
        border: failed
            ? null
            : Border.all(color: Color.lerp(t.primarySoft, t.primary, 0.10)!),
        borderRadius: BorderRadius.circular(999),
      ),
      child: label,
    );
  }
}

class _GroupFields extends StatelessWidget {
  final FieldGroup group;
  final ConfigStore store;
  final bool Function(Map<String, dynamic> cfg, String key) disabledRule;
  final Widget? secretField;
  const _GroupFields({
    required this.group,
    required this.store,
    required this.disabledRule,
    this.secretField,
  });

  @override
  Widget build(BuildContext context) {
    return LayoutBuilder(builder: (context, c) {
      final cols = secretField == null ? Responsive.fieldColumns(c.maxWidth) : 1;
      final gap = 36.0;
      final w = (c.maxWidth - gap * (cols - 1)) / cols;
      final controls = [
        for (final def in group.fields)
          Builder(builder: (context) {
            final disabled = disabledRule(store.data, def.key);
            final ctl = buildFieldControl(
              def: def,
              value: getPath(store.data, def.key),
              onChanged: (key, value) {
                if (def.kind == FieldKind.range && value is Map) {
                  final lo = asDouble(value['min']);
                  final hi = asDouble(value['max']);
                  if (lo == null || hi == null) return;
                  store.editFromForm(key, {
                    'min': def.rangeInteger ? lo.round() : lo,
                    'max': def.rangeInteger ? hi.round() : hi,
                  });
                } else {
                  store.editFromForm(key, value);
                }
              },
            );
            return SizedBox(
              width: w,
              child: disabled
                  ? IgnorePointer(child: Opacity(opacity: 0.45, child: ctl))
                  : ctl,
            );
          }),
      ];
      return Wrap(
        spacing: gap,
        runSpacing: 20,
        children: [
          if (secretField == null)
            ...controls
          else ...[
            controls.first,
            SizedBox(width: w, child: secretField!),
            ...controls.skip(1),
          ],
        ],
      );
    });
  }
}
