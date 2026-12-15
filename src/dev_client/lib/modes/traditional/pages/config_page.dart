import 'package:flutter/material.dart';
import 'package:file_selector/file_selector.dart';

import '../app_state.dart';
import '../models.dart';
import '../../../responsive.dart';
import '../../../theme.dart';
import '../../../widgets/config_workspace.dart';
import '../../../widgets/save_state_text.dart';
import '../widgets/param_field.dart';

/// 配置区块图标:按分组标题映射(用户版/开发版/管理版逐字一致)。
const Map<String, IconData> kGroupIcons = {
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
  '自动编码': Icons.autorenew,
  '编码器': Icons.memory,
  'GPU 色彩流水线': Icons.bolt,
  '产出规格': Icons.straighten,
  '处理模式': Icons.subtitles_outlined,
  '检测与修复': Icons.healing_outlined,
  '台词文本': Icons.translate,
  '字幕样式': Icons.font_download_outlined,
  '字幕输出': Icons.fact_check_outlined,
  '自动并发': Icons.account_tree_outlined,
  '任务调度': Icons.schedule,
  'FFmpeg 线程': Icons.dns,
  '编码': Icons.memory,
};

/// 通用配置工作区(管理版 ConfigFormPage 同构):页头(标题/副标题/自动保存状态)
/// + ConfigWorkspace 页内导航 + 分组卡片。无保存/重置按钮——任一改动经
/// AppState 防抖 1s 自动落盘(FR-6/FR-8,自动保存态见页头与底部状态栏)。
class ConfigPageView extends StatelessWidget {
  final AppState state;
  final ConfigPage page;
  const ConfigPageView({
    super.key,
    required this.state,
    required this.page,
  });

  @override
  Widget build(BuildContext context) {
    final p = page;
    return ListenableBuilder(
      listenable: state,
      builder: (context, _) => ConfigWorkspace(
        icon: switch (p.navId) {
          'master' => Icons.link,
          'dedup' => Icons.tune,
          'overlay' => Icons.palette_outlined,
          'encoding' => Icons.memory,
          'spec' => Icons.straighten,
          'subtitle' => Icons.subtitles_outlined,
          'concurrency' => Icons.account_tree_outlined,
          _ => Icons.tune,
        },
        title: p.title,
        sectionLabel: '用户配置',
        subtitle: p.subtitle,
        trailing: SaveStateText(phase: state.savePhase, onBanner: true),
        errorMessage: state.loadFailed || state.savePhase == SavePhase.failed
            ? state.saveError
            : '',
        sections: [
          for (final (index, g) in p.groups.indexed)
            ConfigWorkspaceSection(
              id: '${p.navId}-$index',
              title: g.title,
              caption: g.caption,
              icon: kGroupIcons[g.title] ?? Icons.tune,
              accent: AppAccent.values[index % AppAccent.values.length],
              navSection: g.section,
              child: _GroupFields(group: g, state: state),
            ),
        ],
      ),
    );
  }
}

class _GroupFields extends StatelessWidget {
  final FieldGroup group;
  final AppState state;
  const _GroupFields({required this.group, required this.state});

  Future<void> _browse(BuildContext context, FieldDef def) async {
    try {
      final String? path;
      if (def.key == 'master.bookends.intro_path' ||
          def.key == 'master.bookends.outro_path') {
        final file = await openFile(acceptedTypeGroups: const [
          XTypeGroup(label: '视频', extensions: ['mp4', 'mov', 'mkv', 'avi', 'm4v', 'webm', 'ts', 'm2ts']),
        ]);
        path = file?.path;
      } else {
        path = await getDirectoryPath(confirmButtonText: '选择模板文件夹');
      }
      if (!context.mounted || path == null) return;
      state.editConfig(def.key, path);
    } catch (error) {
      if (!context.mounted) return;
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(content: Text('无法打开选择窗口：$error')),
      );
    }
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return LayoutBuilder(builder: (context, c) {
      final cols = Responsive.fieldColumns(c.maxWidth);
      final gap = 36.0;
      final w = (c.maxWidth - gap * (cols - 1)) / cols;
      return Wrap(
        spacing: gap,
        runSpacing: 20,
        children: [
          for (final def in group.fields)
            Builder(builder: (context) {
              final disabled = fieldDisabled(state.config, def.key);
              final ctl = buildFieldControl(
                def: def,
                fontsLoader: state.loadFonts,
                onBrowse: () => _browse(context, def),
                value: def.key == 'subtitle.style.auto_fit_font_size'
                    ? subtitleAutoFitEffective(state.config)
                    : getPath(state.config, def.key) ??
                        (def.key.startsWith('subtitle.')
                            ? getPath(const {'subtitle': subtitleDefaults}, def.key)
                            : null),
                onChanged: (key, value) {
                  if (key == 'subtitle.style.auto_fit_font_size') {
                    state.editConfig(key, value);
                    // 开启=交回引擎自动适配(font_size=0);关闭=给出手动起点,避免开关与行为不一致。
                    final size = getPath(state.config, 'subtitle.style.font_size');
                    if (value == true) {
                      state.editConfig('subtitle.style.font_size', 0);
                    } else if (size is! num || size <= 0) {
                      state.editConfig('subtitle.style.font_size', 48);
                    }
                    return;
                  }
                  if (def.kind == FieldKind.range && value is Map) {
                    final lo = asDouble(value['min']);
                    final hi = asDouble(value['max']);
                    if (lo == null || hi == null) return;
                    state.editConfig(key, {
                      'min': def.rangeInteger ? lo.round() : lo,
                      'max': def.rangeInteger ? hi.round() : hi,
                    });
                  } else {
                    state.editConfig(key, value);
                  }
                },
              );
              final pathPrompt = switch (def.key) {
                'master.bookends.intro_path' => '请选择片头视频，开始生成前需补齐。',
                'master.bookends.outro_path' => '请选择片尾视频，开始生成前需补齐。',
                _ => null,
              };
              final needsPath = !disabled && pathPrompt != null &&
                  (getPath(state.config, def.key)?.toString().trim().isEmpty ?? true);
              return SizedBox(
                width: w,
                child: disabled
                    ? IgnorePointer(child: Opacity(opacity: 0.45, child: ctl))
                    : Column(
                        crossAxisAlignment: CrossAxisAlignment.start,
                        children: [
                          ctl,
                          if (needsPath) ...[
                            const SizedBox(height: 6),
                            Text(pathPrompt,
                                style: TextStyle(fontSize: 12, color: t.accent2)),
                          ],
                        ],
                      ),
              );
            }),
        ],
      );
    });
  }
}