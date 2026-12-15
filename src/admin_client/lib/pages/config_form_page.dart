import 'package:flutter/material.dart';

import '../config_def.dart';
import '../params_store.dart';
import '../responsive.dart';
import '../theme.dart';
import '../widgets/config_workspace.dart';
import '../widgets/param_field.dart';

const Map<String, IconData> configGroupIcons = {
  '拼接': Icons.call_merge,
  '重叠检测': Icons.layers,
  '裁剪': Icons.content_cut,
  '片头片尾拼接': Icons.movie_creation,
  '段间转场': Icons.gradient,
  '镜头吸附': Icons.center_focus_strong,
  '帧缺陷避开': Icons.visibility_off,
  '几何变换': Icons.transform,
  '时域处理': Icons.timeline,
  '色彩微调': Icons.colorize,
  '噪点扰动': Icons.grain,
  '分层柔光': Icons.flare,
  '音频微调': Icons.equalizer,
  '音色处理': Icons.graphic_eq,
  'DSP 着色': Icons.surround_sound,
  '音源分离': Icons.call_split,
  'AI 音色转换': Icons.record_voice_over,
  '编码扰动': Icons.shuffle,
  '曲线与自然饱和度': Icons.show_chart,
  '色彩平衡': Icons.balance,
  '容器时长改写': Icons.hourglass_empty,
  '容器元数据': Icons.info_outline,
  '显示矩阵': Icons.grid_on,
  '局部扰动': Icons.blur_on,
  '画面结构': Icons.grid_view,
  '模板融合': Icons.auto_awesome,
  '上色带': Icons.vertical_align_top,
  '下色带': Icons.vertical_align_bottom,
  '标题': Icons.title,
  '滚动字幕': Icons.subtitles,
  '处理模式': Icons.subtitles_outlined,
  '检测与修复': Icons.auto_fix_high,
  '台词文本': Icons.translate,
  '字幕样式': Icons.font_download_outlined,
  '字幕输出': Icons.output,
  '自动编码': Icons.autorenew,
  '编码器': Icons.memory,
  'GPU 色彩流水线': Icons.bolt,
  '产出规格': Icons.straighten,
  '自动并发': Icons.account_tree_outlined,
  '任务调度': Icons.schedule,
  'FFmpeg 线程': Icons.dns,
  '编码': Icons.memory,
};

AppAccent configGroupAccent(int index) =>
    AppAccent.values[index % AppAccent.values.length];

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
    return ListenableBuilder(
      listenable: store,
      builder: (context, _) => ConfigWorkspace(
        icon: switch (p.navId) {
          'master' => Icons.link,
          'dedup' => Icons.tune,
          'overlay' => Icons.palette_outlined,
          'subtitle' => Icons.subtitles_outlined,
          'encoding' => Icons.memory,
          'spec' => Icons.straighten,
          'concurrency' => Icons.account_tree_outlined,
          _ => Icons.tune,
        },
        title: p.title,
        sectionLabel: '用户配置',
        subtitle: p.subtitle,
        trailing: SaveStateText(store: store, onBanner: true),
        loading: store.loading && store.data.isEmpty,
        errorMessage: store.bannerError,
        sections: [
          for (final (index, g) in p.groups.indexed)
            ConfigWorkspaceSection(
              id: '${p.navId}-$index',
              title: g.title,
              caption: g.caption,
              icon: configGroupIcons[g.title] ?? Icons.tune,
              accent: configGroupAccent(index),
              navSection: g.section,
              child: _GroupFields(
                group: g,
                store: store,
                disabledRule: widget.disabledRule,
              ),
            ),
        ],
      ),
    );
  }
}

/// 自动保存状态文本(页头右侧):saving=『自动保存…』、failed=『● 保存失败』(FR-5 可见性);
/// saved 不播报(自动保存是默认行为),当前版本徽标见版本管理页。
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
      SavePhase.failed => ('● 保存失败', t.danger),
      SavePhase.saved || SavePhase.idle => ('', t.faint),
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
  const _GroupFields({
    required this.group,
    required this.store,
    required this.disabledRule,
  });

  @override
  Widget build(BuildContext context) {
    return LayoutBuilder(builder: (context, c) {
      final cols = Responsive.fieldColumns(c.maxWidth);
      final gap = 36.0;
      final w = (c.maxWidth - gap * (cols - 1)) / cols;
      final controls = [
        for (final def in group.fields)
          Builder(builder: (context) {
            final disabled = disabledRule(store.data, def.key);
            final ctl = buildFieldControl(
              def: def,
              value: def.key == 'subtitle.style.auto_fit_font_size'
                  ? subtitleAutoFitEffective(store.data)
                  : getPath(store.data, def.key),
              onChanged: (key, value) {
                if (key == 'subtitle.style.auto_fit_font_size') {
                  final size =
                      getPath(store.data, 'subtitle.style.font_size');
                  store.editManyFromForm({
                    key: value,
                    'subtitle.style.font_size': value == true
                        ? 0
                        : (size is! num || size <= 0 ? 48 : size),
                  });
                  return;
                }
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
        children: controls,
      );
    });
  }
}
