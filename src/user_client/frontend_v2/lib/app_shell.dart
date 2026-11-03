import 'dart:io';

import 'package:flutter/material.dart';
import 'package:window_manager/window_manager.dart';

import '../app_state.dart';
import '../models.dart';
import '../product_version_switch.dart';
import '../theme.dart';
import '../widgets/license_card.dart';

class NavItem {
  final String id;
  final String label;
  final IconData icon;
  const NavItem(this.id, this.label, this.icon);
}

/// 应用版本号(侧栏与状态栏共用;发版时与 installer/setup.iss 的 MyAppVersion 同步)。
const kAppVersion = '2.14.4';

/// 用户版标识(标题栏徽章/侧栏,与开发版/管理版区分)。
const kAppEdition = '用户版';

/// 工作区:任务/运行。
const navWorkspace = [
  NavItem('tasks', '任务', Icons.task_alt),
  NavItem('run', '运行', Icons.play_circle_outline),
];

/// 配置:其余参数页。只列出界面开启的页(kEnabledConfigNavIds,见 models.dart):
/// 开启=本地管理、合并时本地覆盖服务端下发;关闭=服务端托管,侧栏不可见。
/// navConfig 全量表保留作页元数据(图标/标签),渲染时按启用集过滤。
const navConfig = [
  NavItem('master', '母版', Icons.link),
  NavItem('clip', '裁剪', Icons.content_cut),
  NavItem('dedup', '去重', Icons.tune),
  NavItem('overlay', '蒙版', Icons.palette_outlined),
  NavItem('encoding', '编码', Icons.memory),
];

/// 版本管理入口(非配置页:路由到 VersionsPage,管理本地可见配置的历史版本)。
const navVersions = NavItem('versions', '版本管理', Icons.history);

/// 版本管理入口的环境变量开关:入口默认隐藏,置 1 才显示。
/// 功能(自动保存产生版本、VersionsPage 路由、历史 API)不受开关影响,始终保留。
const kVersionsNavEnv = 'FENGSHEN_VERSIONS_PAGE';

bool versionsNavVisible(Map<String, String> env) => env[kVersionsNavEnv] == '1';

/// 侧栏「配置」区实际可见项:界面开启的配置页(= kEnabledConfigNavIds)+ 版本管理(环境变量开启时)。
List<NavItem> visibleConfigNav(Map<String, String> env) => [
  ...navConfig.where((i) => kEnabledConfigNavIds.contains(i.id)),
  if (versionsNavVisible(env)) navVersions,
];

final navConfigVisible = visibleConfigNav(Platform.environment);

/// 主框架:自定义标题栏 + 左侧导航(品牌头 + 7 项 + 左下角授权卡片)+ 内容区 + 底部状态栏。
class AppShell extends StatelessWidget {
  final AppState state;
  final String currentNav;
  final ValueChanged<String> onNav;
  final Widget child;
  final ThemeMode themeMode;
  final VoidCallback onCycleTheme;
  final Future<void> Function(String version)? onVersionSelected;
  const AppShell({
    super.key,
    required this.state,
    required this.currentNav,
    required this.onNav,
    required this.child,
    required this.themeMode,
    required this.onCycleTheme,
    this.onVersionSelected,
  });

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      body: Column(
        children: [
          _TitleBar(
            state: state,
            themeMode: themeMode,
            onCycleTheme: onCycleTheme,
          ),
          Expanded(
            child: Row(
              children: [
                _Sidebar(state: state, current: currentNav, onNav: onNav),
                Expanded(child: child),
              ],
            ),
          ),
          _StatusBar(
            state: state,
            onVersionTap: () => showDialog<void>(
              context: context,
              barrierDismissible: false,
              builder: (_) => _ProductVersionDialog(
                onSelected: onVersionSelected ?? (_) async {},
              ),
            ),
          ),
        ],
      ),
    );
  }
}

/// 自定义标题栏:融合主题色,品牌 + 授权徽标 + 窗口按钮,可拖拽/双击最大化。
class _TitleBar extends StatelessWidget {
  final AppState state;
  final ThemeMode themeMode;
  final VoidCallback onCycleTheme;
  const _TitleBar({
    required this.state,
    required this.themeMode,
    required this.onCycleTheme,
  });

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final ck = state.cardkey;
    return Container(
      height: 44,
      decoration: BoxDecoration(
        color: t.surface,
        border: Border(bottom: BorderSide(color: t.border)),
      ),
      child: Row(
        children: [
          Expanded(
            child: DragToMoveArea(
              child: Padding(
                padding: const EdgeInsets.symmetric(horizontal: 14),
                child: Row(
                  children: [
                    ClipRRect(
                      borderRadius: BorderRadius.circular(6),
                      child: Image.asset(
                        'assets/logo.png',
                        width: 20,
                        height: 20,
                      ),
                    ),
                    const SizedBox(width: 9),
                    Text(
                      '峰神引擎 · 切片生成器',
                      style: TextStyle(
                        fontSize: 12.5,
                        fontWeight: FontWeight.w600,
                        color: t.ink,
                      ),
                    ),
                    const SizedBox(width: 10),
                    Container(
                      padding: const EdgeInsets.symmetric(
                        horizontal: 8,
                        vertical: 2,
                      ),
                      decoration: BoxDecoration(
                        color: state.cardkeyError.isNotEmpty
                            ? t.dangerSoft
                            : (ck.isActive ? t.successSoft : t.dangerSoft),
                        borderRadius: BorderRadius.circular(99),
                      ),
                      child: Text(
                        state.cardkeyError.isNotEmpty
                            ? '授权状态查询失败'
                            : ck.isActive
                            ? (ck.expiresLabel.isEmpty
                                  ? '已激活'
                                  : '已激活 · ${ck.expiresLabel} 到期')
                            : '未激活',
                        style: TextStyle(
                          fontSize: 10.5,
                          fontWeight: FontWeight.w700,
                          color: state.cardkeyError.isNotEmpty
                              ? t.danger
                              : (ck.isActive ? t.success : t.danger),
                        ),
                      ),
                    ),
                    const SizedBox(width: 8),
                    Container(
                      padding: const EdgeInsets.symmetric(
                        horizontal: 8,
                        vertical: 2,
                      ),
                      decoration: BoxDecoration(
                        color: t.primarySoft,
                        borderRadius: BorderRadius.circular(99),
                      ),
                      child: Text(
                        kAppEdition,
                        style: TextStyle(
                          fontSize: 10.5,
                          fontWeight: FontWeight.w700,
                          color: t.primaryInk,
                        ),
                      ),
                    ),
                  ],
                ),
              ),
            ),
          ),
          _WinBtn(
            icon: Icons.remove,
            tooltip: '最小化',
            onTap: () => windowManager.minimize(),
          ),
          _WinBtn(
            icon: Icons.crop_square,
            onTap: () async {
              if (await windowManager.isMaximized()) {
                windowManager.unmaximize();
              } else {
                windowManager.maximize();
              }
            },
          ),
          _WinBtn(
            icon: Icons.close,
            danger: true,
            onTap: () => windowManager.close(),
          ),
        ],
      ),
    );
  }
}

class _WinBtn extends StatefulWidget {
  final IconData icon;
  final VoidCallback onTap;
  final bool danger;
  final String? tooltip;
  const _WinBtn({
    required this.icon,
    required this.onTap,
    this.danger = false,
    this.tooltip,
  });

  @override
  State<_WinBtn> createState() => _WinBtnState();
}

class _WinBtnState extends State<_WinBtn> {
  bool _hover = false;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final dangerHover = widget.danger && _hover;
    final btn = Container(
      width: 46,
      height: 44,
      color: dangerHover
          ? const Color(0xFFE81123)
          : (_hover ? t.primarySoft : Colors.transparent),
      child: Icon(
        widget.icon,
        size: 16,
        color: dangerHover ? Colors.white : t.dim,
      ),
    );
    return MouseRegion(
      onEnter: (_) => setState(() => _hover = true),
      onExit: (_) => setState(() => _hover = false),
      child: GestureDetector(
        onTap: widget.onTap,
        child: widget.tooltip != null
            ? Tooltip(message: widget.tooltip!, child: btn)
            : btn,
      ),
    );
  }
}

class _Sidebar extends StatelessWidget {
  final AppState state;
  final String current;
  final ValueChanged<String> onNav;
  const _Sidebar({
    required this.state,
    required this.current,
    required this.onNav,
  });

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Container(
      width: 236,
      decoration: BoxDecoration(
        color: t.surface,
        border: Border(right: BorderSide(color: t.border)),
      ),
      padding: const EdgeInsets.fromLTRB(12, 18, 12, 14),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(10, 2, 10, 16),
            child: Row(
              children: [
                ClipRRect(
                  borderRadius: BorderRadius.circular(10),
                  child: Image.asset('assets/logo.png', width: 36, height: 36),
                ),
                const SizedBox(width: 11),
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text(
                        '峰神引擎',
                        overflow: TextOverflow.ellipsis,
                        style: TextStyle(
                          fontSize: 15,
                          fontWeight: FontWeight.w700,
                          color: t.ink,
                        ),
                      ),
                      Text(
                        '切片生成器 $kAppEdition v$kAppVersion',
                        overflow: TextOverflow.ellipsis,
                        style: TextStyle(fontSize: 11, color: t.faint),
                      ),
                    ],
                  ),
                ),
              ],
            ),
          ),
          Expanded(
            child: ListView(
              padding: EdgeInsets.zero,
              children: [
                _SectionLabel('工作区'),
                for (final item in navWorkspace)
                  _NavTile(
                    item: item,
                    on: current == item.id,
                    onTap: () => onNav(item.id),
                  ),
                const SizedBox(height: 10),
                _SectionLabel('配置'),
                for (final item in navConfigVisible)
                  _NavTile(
                    item: item,
                    on: current == item.id,
                    onTap: () => onNav(item.id),
                  ),
              ],
            ),
          ),
          LicenseCard(state: state),
        ],
      ),
    );
  }
}

class _SectionLabel extends StatelessWidget {
  final String text;
  const _SectionLabel(this.text);

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Padding(
      padding: const EdgeInsets.fromLTRB(12, 14, 12, 8),
      child: Row(
        children: [
          Container(
            width: 3,
            height: 13,
            decoration: BoxDecoration(
              color: t.primary,
              borderRadius: BorderRadius.circular(2),
            ),
          ),
          const SizedBox(width: 7),
          Text(
            text,
            style: TextStyle(
              fontSize: 12.5,
              fontWeight: FontWeight.w700,
              letterSpacing: 1.5,
              color: t.ink,
            ),
          ),
          const SizedBox(width: 10),
          Expanded(child: Container(height: 1, color: t.border)),
        ],
      ),
    );
  }
}

class _NavTile extends StatelessWidget {
  final NavItem item;
  final bool on;
  final VoidCallback onTap;
  const _NavTile({required this.item, required this.on, required this.onTap});

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    // 不用 AnimatedContainer:切换时新旧两项同时渐变会双双闪动
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 1),
      child: InkWell(
        borderRadius: BorderRadius.circular(8),
        onTap: onTap,
        child: Container(
          padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 10),
          decoration: BoxDecoration(
            color: on ? t.primarySoft : Colors.transparent,
            borderRadius: BorderRadius.circular(8),
            border: on
                ? Border(left: BorderSide(color: t.primary, width: 3))
                : null,
          ),
          child: Row(
            children: [
              Icon(item.icon, size: 17, color: on ? t.primaryInk : t.faint),
              const SizedBox(width: 11),
              Text(
                item.label,
                style: TextStyle(
                  fontSize: 13.5,
                  fontWeight: on ? FontWeight.w600 : FontWeight.w500,
                  color: on ? t.primaryInk : t.dim,
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }
}

class _ProductVersionDialog extends StatefulWidget {
  final Future<void> Function(String version) onSelected;
  const _ProductVersionDialog({required this.onSelected});

  @override
  State<_ProductVersionDialog> createState() => _ProductVersionDialogState();
}

class _ProductVersionDialogState extends State<_ProductVersionDialog> {
  static const _currentVersion = 'v2';
  String? _error;
  bool _switching = false;

  Future<void> _select(String version) async {
    if (version == _currentVersion || _switching) return;
    setState(() {
      _error = null;
      _switching = true;
    });
    try {
      await widget.onSelected(version);
    } catch (e) {
      if (!mounted) return;
      setState(() {
        _error = e is ProductVersionSwitchException
            ? e.message
            : '切换到 V3 失败，已保留当前 V2';
        _switching = false;
      });
    }
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return AlertDialog(
      key: const Key('config-version-dialog'),
      title: const Text('切换产品版本'),
      content: SizedBox(
        width: 420,
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            Row(
              children: [
                for (final version in const ['v2', 'v3']) ...[
                  if (version == 'v3') const SizedBox(width: 12),
                  Expanded(
                    child: SizedBox(
                      height: 112,
                      child: Material(
                        color: _currentVersion == version
                            ? t.primarySoft
                            : t.surface,
                        shape: RoundedRectangleBorder(
                          borderRadius: BorderRadius.circular(12),
                          side: BorderSide(
                            color: _currentVersion == version
                                ? t.primary
                                : t.border,
                            width: _currentVersion == version ? 1.5 : 1,
                          ),
                        ),
                        child: InkWell(
                          key: Key('config-version-$version'),
                          borderRadius: BorderRadius.circular(12),
                          onTap: () => _select(version),
                          child: Padding(
                            padding: const EdgeInsets.all(16),
                            child: Column(
                              crossAxisAlignment: CrossAxisAlignment.start,
                              children: [
                                Row(
                                  mainAxisAlignment:
                                      MainAxisAlignment.spaceBetween,
                                  children: [
                                    Text(
                                      version.toUpperCase(),
                                      style: TextStyle(
                                        fontSize: 22,
                                        fontWeight: FontWeight.w800,
                                        color: _currentVersion == version
                                            ? t.primaryInk
                                            : t.ink,
                                      ),
                                    ),
                                    Icon(
                                      _currentVersion == version
                                          ? Icons.check_circle
                                          : Icons.circle_outlined,
                                      size: 20,
                                      color: _currentVersion == version
                                          ? t.primary
                                          : t.faint,
                                    ),
                                  ],
                                ),
                                const SizedBox(height: 12),
                                Text(
                                  _currentVersion == version ? '当前使用' : '点击切换',
                                  style: TextStyle(fontSize: 12, color: t.dim),
                                ),
                              ],
                            ),
                          ),
                        ),
                      ),
                    ),
                  ),
                ],
              ],
            ),
            if (_switching) ...[
              const SizedBox(height: 14),
              Text('正在启动 V3…', style: TextStyle(fontSize: 12, color: t.dim)),
            ],
            if (_error != null) ...[
              const SizedBox(height: 14),
              Align(
                alignment: Alignment.centerLeft,
                child: Text(
                  _error!,
                  key: const Key('config-version-dialog-error'),
                  style: TextStyle(fontSize: 12.5, color: t.danger),
                ),
              ),
            ],
          ],
        ),
      ),
      actions: [
        TextButton(
          key: const Key('config-version-dialog-close'),
          onPressed: _switching ? null : () => Navigator.pop(context),
          child: const Text('关闭'),
        ),
      ],
    );
  }
}

class _StatusBar extends StatelessWidget {
  final AppState state;
  final VoidCallback onVersionTap;
  const _StatusBar({required this.state, required this.onVersionTap});

  @override
  Widget build(BuildContext context) {
    final st = state;
    final t = context.tokens;
    return Container(
      height: 34,
      decoration: BoxDecoration(
        color: t.surface,
        border: Border(top: BorderSide(color: t.border)),
      ),
      padding: const EdgeInsets.symmetric(horizontal: 20),
      child: Row(
        children: [
          _Dot(ok: st.engineConnected),
          Text(
            st.engineConnected ? '引擎已连接' : '连接中断,重连中…',
            style: TextStyle(fontSize: 11.5, color: t.dim),
          ),
          const SizedBox(width: 18),
          // ffmpeg 就绪状态机:检查/安装=黄点静默推进;就绪=绿点;
          // 失败=红点可点击重试(重新走 内置→系统→静默安装 流水线)
          _Dot(
            ok: st.ffmpegReady,
            warn:
                st.ffmpegPhase == 'checking' || st.ffmpegPhase == 'downloading',
          ),
          st.ffmpegPhase == 'failed'
              ? InkWell(
                  onTap: () => st.client.ffmpegRecheck().catchError((_) {}),
                  child: Tooltip(
                    message: 'ffmpeg 未就绪,点击重新检查/安装',
                    child: Text(
                      st.ffmpegInfo,
                      style: TextStyle(fontSize: 11.5, color: t.danger),
                    ),
                  ),
                )
              : Text(
                  st.ffmpegInfo,
                  style: TextStyle(fontSize: 11.5, color: t.dim),
                  overflow: TextOverflow.ellipsis,
                ),
          // OpenCL(GPU 色彩流水线)可用性:引擎就绪时一次性真跑探测的结果
          if (st.ffmpegReady) ...[
            const SizedBox(width: 18),
            _Dot(ok: st.ffmpegOpenCL),
            Text(
              st.ffmpegOpenCL ? 'OpenCL 可用' : 'OpenCL 不可用',
              style: TextStyle(fontSize: 11.5, color: t.dim),
            ),
          ],
          // 实时资源占用:三项口径一致,均统计引擎自身 + 直属 ffmpeg/ffprobe
          // 子任务进程(MEM 为工作集之和占总物理内存)。
          if (st.ffmpegReady) ...[
            const SizedBox(width: 8),
            Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                _usageBadge(
                  'CPU ${st.ffmpegCpuUsage.round()}%',
                  st.ffmpegCpuUsage,
                  t,
                ),
                const SizedBox(width: 5),
                _usageBadge(
                  'GPU ${st.ffmpegGpuUsage.round()}%',
                  st.ffmpegGpuUsage,
                  t,
                ),
                const SizedBox(width: 5),
                _usageBadge(
                  'MEM ${st.ffmpegMemUsage.round()}%',
                  st.ffmpegMemUsage,
                  t,
                ),
              ],
            ),
          ],
          if (st.savePhase == SavePhase.saving) ...[
            const SizedBox(width: 18),
            Text('● 自动保存中…', style: TextStyle(fontSize: 11.5, color: t.warn)),
          ] else if (st.savePhase == SavePhase.failed) ...[
            const SizedBox(width: 18),
            Flexible(
              child: Text(
                '● 保存失败:${st.saveError}',
                overflow: TextOverflow.ellipsis,
                style: TextStyle(fontSize: 11.5, color: t.danger),
              ),
            ),
          ] else if (st.savePhase == SavePhase.saved) ...[
            const SizedBox(width: 18),
            Text('● 已自动保存', style: TextStyle(fontSize: 11.5, color: t.success)),
          ],
          const Spacer(),
          if (st.running)
            Text(
              '运行中 · ${st.stage}',
              style: TextStyle(
                fontSize: 11.5,
                color: t.primaryInk,
                fontWeight: FontWeight.w600,
              ),
            ),
          const SizedBox(width: 16),
          Material(
            key: const Key('status-version-capsule'),
            color: t.primarySoft.withValues(alpha: .45),
            shape: const StadiumBorder(),
            clipBehavior: Clip.antiAlias,
            child: InkWell(
              key: const Key('status-version-switch'),
              onTap: onVersionTap,
              customBorder: const StadiumBorder(),
              hoverColor: t.primarySoft.withValues(alpha: .65),
              child: SizedBox(
                height: 26,
                child: Padding(
                  padding: const EdgeInsets.only(left: 8, right: 7),
                  child: Row(
                    mainAxisSize: MainAxisSize.min,
                    children: [
                      Container(
                        key: const Key('status-version-badge'),
                        padding: const EdgeInsets.symmetric(
                          horizontal: 7,
                          vertical: 4,
                        ),
                        decoration: BoxDecoration(
                          color: t.primary,
                          borderRadius: BorderRadius.circular(99),
                        ),
                        child: Text(
                          'V2',
                          style: TextStyle(
                            fontSize: 10,
                            fontFamily: AppConst.fontMono,
                            fontWeight: FontWeight.w800,
                            height: 1,
                            color: t.surface,
                          ),
                        ),
                      ),
                      const SizedBox(width: 7),
                      Text(
                        '产品版本',
                        style: TextStyle(
                          fontSize: 11.5,
                          fontWeight: FontWeight.w500,
                          color: t.primaryInk,
                        ),
                      ),
                      const SizedBox(width: 7),
                      Icon(Icons.repeat, size: 13, color: t.faint),
                    ],
                  ),
                ),
              ),
            ),
          ),
        ],
      ),
    );
  }
}

Color usageBadgeColor(double value) {
  final ratio = value.clamp(0, 100).toDouble() / 100;
  return HSVColor.fromAHSV(1, 240 * (1 - ratio), 0.72, 0.92).toColor();
}

Widget _usageBadge(String label, double value, AppTokens t) {
  final background = usageBadgeColor(value);
  final foreground =
      ThemeData.estimateBrightnessForColor(background) == Brightness.dark
      ? t.surface
      : t.ink;
  final style = TextStyle(
    fontSize: 10,
    fontWeight: FontWeight.w700,
    color: foreground,
    // 等宽数字:同位数的不同数值宽度严格相等,配合下面的占位串彻底消除抖动
    fontFeatures: const [FontFeature.tabularFigures()],
  );
  // 用隐藏的两位数占位串撑出固定宽度:个位→两位数切换时宽度不变,状态栏不抖动。
  // 走真实 Text 渲染管线度量(手工 TextPainter 取不到主题字体,量出的宽度偏窄);
  // Stack 只按最大子级收缩,不像 Container.alignment 那样竖直撑满行高把胶囊拉厚。
  final prefix = label.split(' ').first;
  final probe = '$prefix 99%';
  return Container(
    padding: const EdgeInsets.symmetric(horizontal: 7, vertical: 2),
    decoration: BoxDecoration(
      color: background,
      borderRadius: BorderRadius.circular(99),
      border: Border.all(color: Color.lerp(background, t.ink, 0.18)!),
    ),
    child: Stack(
      alignment: Alignment.center,
      children: [
        ExcludeSemantics(
          child: Opacity(opacity: 0, child: Text(probe, style: style)),
        ),
        Text(label, style: style),
      ],
    ),
  );
}

class _Dot extends StatelessWidget {
  final bool ok;
  final bool warn; // 中间态(检查/安装中):黄点
  const _Dot({required this.ok, this.warn = false});
  @override
  Widget build(BuildContext context) {
    return Container(
      width: 7,
      height: 7,
      margin: const EdgeInsets.only(right: 6),
      decoration: BoxDecoration(
        shape: BoxShape.circle,
        color: ok
            ? context.tokens.success
            : (warn ? context.tokens.warn : context.tokens.danger),
      ),
    );
  }
}
