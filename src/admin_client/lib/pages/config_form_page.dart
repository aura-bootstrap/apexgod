import 'package:flutter/material.dart';

import '../config_def.dart';
import '../params_store.dart';
import '../responsive.dart';
import '../state.dart';
import '../theme.dart';
import '../widgets/param_field.dart';

/// 配置区通用表单页(dev ConfigPageView 移植版,config-zone-dual-view T3):
/// 页头(标题/副标题/自动保存状态)+ 分组卡片 + 响应式字段网格。
/// 无保存/重置按钮——任一改动经 ParamsStore 防抖 1s 自动落盘(FR-5/FR-6)。
class ConfigFormPage extends StatefulWidget {
  final AdminState state;
  final ConfigPage page;
  const ConfigFormPage({super.key, required this.state, required this.page});

  @override
  State<ConfigFormPage> createState() => _ConfigFormPageState();
}

class _ConfigFormPageState extends State<ConfigFormPage> {
  ParamsStore get store => widget.state.params;

  @override
  void initState() {
    super.initState();
    // ignore: discarded_futures
    store.ensureLoaded();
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
                      const SizedBox(height: 4),
                      Text(p.subtitle,
                          style: TextStyle(fontSize: 12.5, color: t.dim)),
                    ]),
              ),
              SaveStateText(store: store),
            ]),
            const SizedBox(height: 18),
            if (store.loadFailed ||
                (store.savePhase == SavePhase.failed &&
                    store.saveError.isNotEmpty))
              Container(
                margin: const EdgeInsets.only(bottom: 12),
                padding:
                    const EdgeInsets.symmetric(horizontal: 12, vertical: 9),
                decoration: BoxDecoration(
                    color: t.dangerSoft, borderRadius: BorderRadius.circular(8)),
                child: Text(
                    store.loadFailed
                        ? '参数加载失败,禁止自动保存(防止覆盖线上版本):${store.saveError}'
                        : store.saveError,
                    style: TextStyle(fontSize: 12.5, color: t.danger)),
              ),
            if (store.loading && store.data.isEmpty)
              const Padding(
                  padding: EdgeInsets.all(40),
                  child: Center(child: CircularProgressIndicator()))
            else
              for (final g in p.groups) ...[
                _GroupCard(group: g, store: store),
                const SizedBox(height: 16),
              ],
          ],
        ),
      ),
    );
  }
}

/// 自动保存状态文本(页头右侧):saving=『自动保存…』、saved=『已自动保存 · 版本 N』、
/// failed=『● 保存失败』。表单页与 JSON 页共用(FR-5 可见性)。
class SaveStateText extends StatelessWidget {
  final ParamsStore store;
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
  final ParamsStore store;
  const _GroupCard({required this.group, required this.store});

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
            final cols = Responsive.fieldColumns(c.maxWidth);
            final gap = 36.0;
            final w = (c.maxWidth - gap * (cols - 1)) / cols;
            return Wrap(
              spacing: gap,
              runSpacing: 20,
              children: [
                for (final def in group.fields)
                  Builder(builder: (context) {
                    final bandOff = (group.title == '颜色库' ||
                            group.title == '文案库') &&
                        getPath(store.data, 'params.band_enable') == false;
                    final concOff = (group.title == '任务调度' ||
                            group.title == 'FFmpeg 线程') &&
                        getPath(store.data, 'concurrency.auto_concurrency') ==
                            true;
                    final encOff = group.title == '编码器' &&
                        getPath(store.data, 'encode.auto_encode') == true;
                    final disabled = bandOff || concOff || encOff;
                    final ctl = buildFieldControl(
                      def: def,
                      value: def.rangeMaxKey == null
                          ? getPath(store.data, def.key)
                          : {
                              'min': getPath(store.data, def.key),
                              'max': getPath(store.data, def.rangeMaxKey!),
                            },
                      onChanged: (key, value) {
                        if (def.rangeMaxKey != null && value is Map) {
                          final lo = asDouble(value['min']);
                          final hi = asDouble(value['max']);
                          if (lo == null || hi == null) return;
                          store.editManyFromForm({
                            def.key: def.rangeInteger ? lo.round() : lo,
                            def.rangeMaxKey!:
                                def.rangeInteger ? hi.round() : hi,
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
              ],
            );
          }),
        ),
      ]),
    );
  }
}
