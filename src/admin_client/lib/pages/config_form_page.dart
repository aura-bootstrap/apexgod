import 'package:flutter/material.dart';

import '../api.dart';
import '../config_def.dart';
import '../params_store.dart';
import '../responsive.dart';
import '../theme.dart';
import '../widgets/param_field.dart';
import 'v3_provider_fields.dart';

/// 配置区通用配置页(dev ConfigPageView 移植版,config-zone-dual-view T3):
/// 页头(标题/副标题/自动保存状态)+ 表单分组。
/// 无保存/重置按钮——任一改动经 ConfigStore 防抖 1s 自动落盘(FR-5/FR-6)。
class ConfigFormPage extends StatefulWidget {
  final ConfigStore store;
  final ConfigPage page;
  final bool Function(Map<String, dynamic> cfg, String key) disabledRule;
  const ConfigFormPage({
    super.key,
    required this.store,
    required this.page,
    required this.disabledRule,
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
    final t = context.tokens;
    return ListenableBuilder(
      listenable: store,
      builder: (context, _) => CenteredContent(
        child: ListView(
          padding: const EdgeInsets.fromLTRB(28, 24, 28, 24),
          children: [
            Row(crossAxisAlignment: CrossAxisAlignment.start, children: [
              Expanded(
                child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text(p.title,
                          style: TextStyle(
                              fontSize: 21,
                              fontWeight: FontWeight.w700,
                              color: t.ink)),
                      if (p.subtitle.isNotEmpty) ...[
                        const SizedBox(height: 4),
                        Text(p.subtitle,
                            style: TextStyle(fontSize: 12.5, color: t.dim)),
                      ],
                    ]),
              ),
              SaveStateText(store: store),
            ]),
            const SizedBox(height: 18),
            if (store.jsonError.isNotEmpty ||
                store.loadFailed ||
                (store.savePhase == SavePhase.failed &&
                    store.saveError.isNotEmpty))
              Container(
                margin: const EdgeInsets.only(bottom: 12),
                padding:
                    const EdgeInsets.symmetric(horizontal: 12, vertical: 9),
                decoration: BoxDecoration(
                    color: t.dangerSoft, borderRadius: BorderRadius.circular(8)),
                child: Text(
                    store.jsonError.isNotEmpty
                        ? store.jsonError
                        : store.loadFailed
                            ? '参数加载失败,禁止自动保存(防止覆盖线上版本):${store.saveError}'
                            : store.saveError,
                    style: TextStyle(fontSize: 12.5, color: t.danger)),
              ),
            if (store.loading && store.data.isEmpty)
              const Padding(
                  padding: EdgeInsets.all(40),
                  child: Center(child: CircularProgressIndicator()))
            else ...[
              for (final g in p.groups) ...[
                _GroupCard(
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
                const SizedBox(height: 16),
              ],
              if (store.track == ConfigTrack.v3 && p.navId == 'v3:policy')
                V3TemplateSummary(store: store),
            ],
          ],
        ),
      ),
    );
  }
}

/// 自动保存状态文本(页头右侧):saving=『自动保存…』、saved=『已自动保存 · 版本 N』、
/// failed=『● 保存失败』(FR-5 可见性)。
class SaveStateText extends StatelessWidget {
  final ConfigStore store;
  const SaveStateText({super.key, required this.store});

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
    return Padding(
      padding: const EdgeInsets.only(top: 4),
      child: Text(text,
          style: TextStyle(
              fontSize: 12, fontWeight: FontWeight.w600, color: color)),
    );
  }
}

class _GroupCard extends StatelessWidget {
  final FieldGroup group;
  final ConfigStore store;
  final bool Function(Map<String, dynamic> cfg, String key) disabledRule;
  final Widget? secretField;
  const _GroupCard({
    required this.group,
    required this.store,
    required this.disabledRule,
    this.secretField,
  });

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Card(
      child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        Padding(
          padding: const EdgeInsets.fromLTRB(20, 15, 20, 13),
          child: Row(children: [
            Text(group.title,
                style: TextStyle(
                    fontSize: 14, fontWeight: FontWeight.w700, color: t.ink)),
            const SizedBox(width: 10),
            // Flexible + ellipsis:窄窗口下卡头说明文字不再顶出右侧(溢出修复)
            Flexible(
              child: Text(group.caption,
                  style: TextStyle(fontSize: 12, color: t.faint),
                  overflow: TextOverflow.ellipsis),
            ),
          ]),
        ),
        const Divider(indent: 0),
        Padding(
          padding: const EdgeInsets.fromLTRB(20, 18, 20, 20),
          child: LayoutBuilder(builder: (context, c) {
            final cols = secretField == null
                ? Responsive.fieldColumns(c.maxWidth)
                : 1;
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
                        ? IgnorePointer(
                            child: Opacity(opacity: 0.45, child: ctl))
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
          }),
        ),
      ]),
    );
  }
}
