import 'package:flutter/material.dart';
import 'package:file_selector/file_selector.dart';

import '../app_shell.dart';
import '../app_state.dart';
import '../models.dart';
import '../../../responsive.dart';
import '../../../theme.dart';
import '../../../widgets/page_banner.dart';
import '../widgets/highlight_config_section.dart';
import '../widgets/highlight_export_section.dart';
import '../widgets/param_field.dart';

/// 配置区块图标:按分组标题映射(用户版/开发版逐字一致)。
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
  '自动并发': Icons.account_tree_outlined,
  '任务调度': Icons.schedule,
  'FFmpeg 线程': Icons.dns,
  '编码': Icons.memory,
  '导出时长策略': Icons.timer_outlined,
  '质量与选取': Icons.tune,
};

/// 通用配置工作区:页头(标题/副标题/导航开关)+ 页内导航卡 + 分组卡片。
/// 导航设计参照管理版 ConfigWorkspace:宽窗口显示可隐藏的页内导航,
/// 每个配置区块卡头带独立图标。无保存/重置按钮——任一改动经 AppState
/// 防抖 1s 自动落盘(自动保存态见底部状态栏)。
/// 「项目」相关字段(素材目录/剧集/输出命名)不在此——由任务向导按任务录入。
class ConfigPageView extends StatefulWidget {
  final AppState state;
  final ConfigPage page;
  const ConfigPageView({
    super.key,
    required this.state,
    required this.page,
  });

  @override
  State<ConfigPageView> createState() => _ConfigPageViewState();
}

class _ConfigPageViewState extends State<ConfigPageView> {
  final Map<String, GlobalKey> _groupKeys = {};
  final Set<String> _collapsed = {};
  bool _navVisible = true;
  String _activeGroup = '';
  // 导航跳转瞬时折叠:折叠动画与滚动动画并行时 ensureVisible 按中途布局算落点,动画结束后目标已偏离视口顶部。
  bool _snapCollapse = false;

  @override
  void initState() {
    super.initState();
    _syncGroups();
  }

  @override
  void didUpdateWidget(ConfigPageView oldWidget) {
    super.didUpdateWidget(oldWidget);
    _syncGroups();
  }

  void _syncGroups() {
    for (final group in widget.page.groups) {
      _groupKeys.putIfAbsent(group.title, GlobalKey.new);
    }
    final titles = widget.page.groups.map((group) => group.title).toSet();
    _groupKeys.removeWhere((title, _) => !titles.contains(title));
    _collapsed.removeWhere((title) => !titles.contains(title));
    if (!titles.contains(_activeGroup)) {
      _activeGroup = titles.isEmpty ? '' : titles.first;
    }
  }

  void _toggle(String title) {
    setState(() {
      _activeGroup = title;
      if (!_collapsed.contains(title)) {
        _collapsed.add(title);
        return;
      }
      _collapsed.remove(title);
      for (final group in widget.page.groups) {
        if (group.title != title) _collapsed.add(group.title);
      }
    });
  }

  void _go(String title) {
    setState(() {
      _snapCollapse = true;
      _activeGroup = title;
      _collapsed.remove(title);
      for (final group in widget.page.groups) {
        if (group.title != title) _collapsed.add(group.title);
      }
    });
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (!mounted) return;
      setState(() => _snapCollapse = false);
      final target = _groupKeys[title]?.currentContext;
      if (target == null) return;
      Scrollable.ensureVisible(
        target,
        duration: const Duration(milliseconds: 260),
        curve: Curves.easeOutCubic,
        alignment: 0.02,
      );
    });
  }

  IconData _navIcon(String navId) {
    for (final item in navConfig) {
      if (item.id == navId) return item.icon;
    }
    return Icons.settings;
  }

  AppAccent _groupAccent(String title) {
    // 高光分区沿用管理版配色(导出=info/质量=primary),其余按序轮转。
    const highlightAccents = <String, AppAccent>{
      '导出时长策略': AppAccent.info,
      '质量与选取': AppAccent.primary,
    };
    if (highlightAccents.containsKey(title)) return highlightAccents[title]!;
    final index = widget.page.groups.indexWhere((group) => group.title == title);
    return AppAccent.values[index % AppAccent.values.length];
  }

  /// 高光分区注入管理版同款分区组件(用户版子集);其余分组走 FieldDef 渲染。
  Widget? _highlightBody(String title, AppState st) {
    return switch (title) {
      '导出时长策略' => HighlightExportSection(state: st),
      '质量与选取' => HighlightConfigSection(state: st),
      _ => null,
    };
  }

  List<Widget> _navEntries(ConfigPage page) {
    final out = <Widget>[];
    var cluster = '';
    for (var i = 0; i < page.groups.length; i++) {
      final g = page.groups[i];
      if (g.section.isNotEmpty && g.section != cluster) {
        cluster = g.section;
        // 簇内只有一项时簇头凭空多一层层级,退化为与未分簇页相同的平铺形态。
        var size = 0;
        while (i + size < page.groups.length &&
            page.groups[i + size].section == cluster) {
          size++;
        }
        if (size > 1) {
          out.add(_NavClusterLabel(
            key: ValueKey('config-nav-cluster-${page.navId}-$cluster'),
            label: cluster,
            first: out.isEmpty,
          ));
        }
      }
      out.add(_NavTile(
        key: ValueKey('config-group-nav-${page.navId}-${g.title}'),
        label: g.title,
        icon: kGroupIcons[g.title] ?? _navIcon(page.navId),
        active: g.title == _activeGroup,
        accent: _groupAccent(g.title),
        onTap: () => _go(g.title),
      ));
    }
    return out;
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final active = widget.page;
    // 服务器托管配置页只读；本地开放裁剪、首尾拼接、蒙版与高光配置。
    if (active.serverManaged) return _ServerManagedPage(page: active);
    final wide = MediaQuery.sizeOf(context).width >= 900;
    final showNav = _navVisible && wide;
    final st = widget.state;
    return CenteredContent(
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(24, 20, 24, 0),
            child: PageBanner(
              icon: _navIcon(active.navId),
              breadcrumb: '配置',
              title: active.title,
              subtitle: active.subtitle,
              trailing: wide
                  ? IconButton(
                      key: const Key('config-navigation-toggle'),
                      tooltip: _navVisible ? '隐藏导航' : '显示导航',
                      onPressed: () =>
                          setState(() => _navVisible = !_navVisible),
                      style: IconButton.styleFrom(
                        foregroundColor: t.dim,
                        backgroundColor: t.surface,
                        side: BorderSide(color: PageBanner.softBorder(t)),
                        shape: RoundedRectangleBorder(
                          borderRadius: BorderRadius.circular(10),
                        ),
                      ),
                      icon: Icon(_navVisible ? Icons.menu_open : Icons.menu,
                          size: 20),
                    )
                  : null,
            ),
          ),
          Expanded(
            child: Row(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                if (showNav)
                  SizedBox(
                    width: 208,
                    child: SingleChildScrollView(
                      padding: const EdgeInsets.fromLTRB(24, 14, 12, 24),
                      child: Card(
                        child: Padding(
                          padding: const EdgeInsets.all(12),
                          child: Column(
                            crossAxisAlignment: CrossAxisAlignment.start,
                            children: [
                              Padding(
                                padding:
                                    const EdgeInsets.fromLTRB(4, 2, 4, 10),
                                child: Text(
                                  '导航',
                                  style: TextStyle(
                                    fontSize: 12.5,
                                    fontWeight: FontWeight.w700,
                                    color: t.faint,
                                  ),
                                ),
                              ),
                              ..._navEntries(active),
                            ],
                          ),
                        ),
                      ),
                    ),
                  ),
                Expanded(
                  // 正文非懒布局:懒布局下远处分组没有 element,导航定位会静默失败。
                  child: SingleChildScrollView(
                    key: ValueKey('config-body-${active.navId}'),
                    padding: showNav
                        ? const EdgeInsets.fromLTRB(4, 14, 24, 24)
                        : const EdgeInsets.fromLTRB(24, 14, 24, 24),
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.stretch,
                      children: [
                        if (active.navId == 'encoding') ...[
                          _FFmpegStatus(state: st),
                          const SizedBox(height: 16),
                        ],
                        for (final g in active.groups) ...[
                          _GroupCard(
                            key: _groupKeys[g.title],
                            group: g,
                            state: st,
                            icon: kGroupIcons[g.title] ?? _navIcon(active.navId),
                            accent: _groupAccent(g.title),
                            collapsed: _collapsed.contains(g.title),
                            collapseDuration: _snapCollapse
                                ? Duration.zero
                                : const Duration(milliseconds: 240),
                            onToggle: () => _toggle(g.title),
                            body: _highlightBody(g.title, st),
                          ),
                          const SizedBox(height: 16),
                        ],
                      ],
                    ),
                  ),
                ),
              ],
            ),
          ),
        ],
      ),
    );
  }
}

/// 导航簇头:把同一页内的分组按语义分簇(如前段的取段/拼接)。
class _NavClusterLabel extends StatelessWidget {
  final String label;
  final bool first;
  const _NavClusterLabel({
    super.key,
    required this.label,
    required this.first,
  });

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Padding(
      padding: EdgeInsets.fromLTRB(4, first ? 0 : 12, 4, 6),
      child: Row(children: [
        Container(
          width: 3,
          height: 10,
          decoration: BoxDecoration(
            color: t.primary.withValues(alpha: .55),
            borderRadius: BorderRadius.circular(2),
          ),
        ),
        const SizedBox(width: 6),
        Text(label,
            style: TextStyle(
              fontSize: 11,
              fontWeight: FontWeight.w700,
              letterSpacing: 1,
              color: t.faint,
            )),
        const SizedBox(width: 8),
        Expanded(child: Container(height: 1, color: t.border)),
      ]),
    );
  }
}

class _NavTile extends StatelessWidget {
  final String label;
  final IconData icon;
  final bool active;
  final AppAccent accent;
  final VoidCallback onTap;
  const _NavTile({
    super.key,
    required this.label,
    required this.icon,
    required this.active,
    required this.accent,
    required this.onTap,
  });

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final accentColors = t.accent(accent);
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 1),
      child: InkWell(
        borderRadius: BorderRadius.circular(10),
        onTap: onTap,
        child: Container(
          padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 9),
          decoration: BoxDecoration(
            color: active ? accentColors.soft : Colors.transparent,
            borderRadius: BorderRadius.circular(10),
          ),
          child: Row(children: [
            Icon(icon, size: 16, color: accentColors.ink),
            const SizedBox(width: 8),
            Expanded(
              child: Text(label,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(
                      fontSize: 12.5,
                      fontWeight: active ? FontWeight.w700 : FontWeight.w500,
                      color: active ? accentColors.ink : t.dim)),
            ),
          ]),
        ),
      ),
    );
  }
}

class _GroupCard extends StatelessWidget {
  final FieldGroup group;
  final AppState state;
  final IconData icon;
  final AppAccent accent;
  final bool collapsed;
  final Duration collapseDuration;
  final VoidCallback onToggle;
  final Widget? body;
  const _GroupCard({
    super.key,
    required this.group,
    required this.state,
    required this.icon,
    required this.accent,
    required this.collapsed,
    required this.collapseDuration,
    required this.onToggle,
    this.body,
  });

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
    final accentColors = t.accent(accent);
    return Card(
      clipBehavior: Clip.antiAlias,
      child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        InkWell(
          key: Key('config-group-toggle-${group.title}'),
          onTap: onToggle,
          child: Row(children: [
            Expanded(
              child: Padding(
                padding: const EdgeInsets.fromLTRB(18, 14, 12, 12),
                child: Row(children: [
                  Container(
                    width: 34,
                    height: 34,
                    decoration: BoxDecoration(
                      color: accentColors.soft,
                      borderRadius: BorderRadius.circular(9),
                    ),
                    child: Icon(icon, size: 17, color: accentColors.ink),
                  ),
                  const SizedBox(width: 12),
                  Text(group.title,
                      style: TextStyle(
                          fontSize: 14,
                          fontWeight: FontWeight.w700,
                          color: t.ink)),
                  const SizedBox(width: 10),
                  Flexible(
                    child: Text(group.caption,
                        style: TextStyle(fontSize: 12, color: t.faint),
                        overflow: TextOverflow.ellipsis),
                  ),
                ]),
              ),
            ),
            SizedBox(
              width: 48,
              height: 48,
              child: Tooltip(
                message: collapsed ? '展开${group.title}' : '折叠${group.title}',
                child: Icon(
                  collapsed ? Icons.expand_more : Icons.expand_less,
                  color: t.dim,
                ),
              ),
            ),
            const SizedBox(width: 10),
          ]),
        ),
        ClipRect(
          child: AnimatedAlign(
            key: Key('config-group-body-${group.title}'),
            duration: collapseDuration,
            curve: Curves.easeInOutCubic,
            alignment: Alignment.topCenter,
            heightFactor: collapsed ? 0 : 1,
            child: IgnorePointer(
              ignoring: collapsed,
              child: ExcludeFocus(
                excluding: collapsed,
                child: ExcludeSemantics(
                  excluding: collapsed,
                  child: Column(
                    mainAxisSize: MainAxisSize.min,
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
        const Divider(indent: 0),
        // 托管组只读:纯徽章列出字段名,不渲染编辑控件(与 _ServerManagedPage 同视觉)
        if (group.serverManaged)
          Padding(
            padding: const EdgeInsets.fromLTRB(20, 14, 20, 18),
            child: Wrap(spacing: 8, runSpacing: 8, children: [
              for (final f in group.fields)
                Container(
                  padding:
                      const EdgeInsets.symmetric(horizontal: 10, vertical: 5),
                  decoration: BoxDecoration(
                    color: t.bg,
                    border: Border.all(color: t.border),
                    borderRadius: BorderRadius.circular(99),
                  ),
                  child: Text(f.label,
                      style: TextStyle(fontSize: 11.5, color: t.dim)),
                ),
            ]),
          )
        else
        Padding(
          padding: const EdgeInsets.fromLTRB(20, 18, 20, 20),
          child: body ?? LayoutBuilder(builder: (context, c) {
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
                      onBrowse: () => _browse(context, def),
                      value: getPath(state.config, def.key),
                      onChanged: (key, value) {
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
                      fontsLoader: state.loadFonts,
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
                          ? IgnorePointer(
                              child: Opacity(opacity: 0.45, child: ctl))
                          : Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
                              ctl,
                              if (needsPath) ...[
                                const SizedBox(height: 6),
                                Text(pathPrompt, style: TextStyle(fontSize: 12, color: t.warn)),
                              ],
                            ]),
                    );
                  }),
              ],
            );
          }),
        ),
                    ],
                  ),
                ),
              ),
            ),
          ),
        ),
      ]),
    );
  }
}

/// 服务器托管配置页:只读说明,不渲染编辑控件、不提供保存。
/// 说明卡列出本页包含的托管项,避免用户误以为配置丢失。
class _ServerManagedPage extends StatelessWidget {
  final ConfigPage page;
  const _ServerManagedPage({required this.page});

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    var icon = Icons.settings;
    for (final item in navConfig) {
      if (item.id == page.navId) {
        icon = item.icon;
        break;
      }
    }
    return CenteredContent(
      child: ListView(
        padding: const EdgeInsets.fromLTRB(24, 20, 24, 24),
        children: [
          PageBanner(
            icon: icon,
            breadcrumb: '配置',
            title: page.title,
            subtitle: page.subtitle,
          ),
          const SizedBox(height: 14),
          Card(
            child: Padding(
              padding: const EdgeInsets.all(20),
              child: Column(crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Row(children: [
                      Icon(Icons.lock_outline, size: 16, color: t.primary),
                      const SizedBox(width: 8),
                      Expanded(
                        child: Text('核心参数为只读,无需手动调整',
                            style: TextStyle(
                                fontSize: 13.5,
                                fontWeight: FontWeight.w700,
                                color: t.ink)),
                      ),
                    ]),
                    const SizedBox(height: 10),
                    Text('这组参数(秘方)不保存在本机:运行任务时自动加载到内存,'
                        '运行结束即清除。本机配置文件不保存这些值,'
                        '也无需手动调整。',
                        style:
                            TextStyle(fontSize: 12.5, color: t.dim, height: 1.6)),
                  ]),
            ),
          ),
          const SizedBox(height: 16),
          for (final g in page.groups) ...[
            Card(
              child: Padding(
                padding: const EdgeInsets.fromLTRB(20, 15, 20, 16),
                child: Column(crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Row(children: [
                        Text(g.title,
                            style: TextStyle(
                                fontSize: 14,
                                fontWeight: FontWeight.w700,
                                color: t.ink)),
                        const SizedBox(width: 10),
                        Flexible(
                          child: Text(g.caption,
                              style:
                                  TextStyle(fontSize: 12, color: t.faint),
                              overflow: TextOverflow.ellipsis),
                        ),
                      ]),
                      const SizedBox(height: 10),
                      // 只读:纯文本列出托管字段名,无编辑控件
                      Wrap(spacing: 8, runSpacing: 8, children: [
                        for (final f in g.fields)
                          Container(
                            padding: const EdgeInsets.symmetric(
                                horizontal: 10, vertical: 5),
                            decoration: BoxDecoration(
                              color: t.bg,
                              border: Border.all(color: t.border),
                              borderRadius: BorderRadius.circular(99),
                            ),
                            child: Text(f.label,
                                style: TextStyle(
                                    fontSize: 11.5, color: t.dim)),
                          ),
                      ]),
                    ]),
              ),
            ),
            const SizedBox(height: 16),
          ],
        ],
      ),
    );
  }
}

/// 编码页扩展:ffmpeg 内置状态徽标(ffmpeg 随安装包内置,无下载入口)。
class _FFmpegStatus extends StatelessWidget {
  final AppState state;
  const _FFmpegStatus({required this.state});

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final ok = state.ffmpegReady;
    return Card(
      child: Padding(
        padding: const EdgeInsets.all(16),
        child: Row(children: [
          Container(
            padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 5),
            decoration: BoxDecoration(
              color: ok ? t.successSoft : t.dangerSoft,
              borderRadius: BorderRadius.circular(99),
            ),
            child: Row(mainAxisSize: MainAxisSize.min, children: [
              Icon(ok ? Icons.check_circle : Icons.error_outline,
                  size: 13, color: ok ? t.success : t.danger),
              const SizedBox(width: 5),
              Text(ok ? 'ffmpeg 内置就绪' : 'ffmpeg 未就绪',
                  style: TextStyle(
                      fontSize: 11.5,
                      fontWeight: FontWeight.w700,
                      color: ok ? t.success : t.danger)),
            ]),
          ),
          const SizedBox(width: 10),
          Expanded(
            child: Text(
                ok ? state.ffmpegInfo : '${state.ffmpegInfo}(请重新安装或检查 bin 目录)',
                style: TextStyle(fontSize: 11.5, color: t.faint),
                overflow: TextOverflow.ellipsis),
          ),
        ]),
      ),
    );
  }
}
