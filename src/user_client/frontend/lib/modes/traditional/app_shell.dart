import 'dart:io';

import 'package:flutter/material.dart';
import 'package:window_manager/window_manager.dart';

import 'app_state.dart';
import 'models.dart';
import '../../deps_check.dart';
import '../../model_center.dart';
import '../../theme.dart';
import '../../widgets/deps_check_capsule.dart';
import '../../widgets/theme_color_capsule.dart';
import '../../widgets/themed_logo.dart';
import '../../widgets/top_toast.dart';
import '../../widgets/work_mode_capsule.dart';
import '../../work_mode.dart';
import 'widgets/activate_dialog.dart';
import 'widgets/license_card.dart';

class NavItem {
  final String id;
  final String label;
  final IconData icon;
  const NavItem(this.id, this.label, this.icon);
}

/// 应用版本号(侧栏与状态栏共用;发版时与 installer/setup.iss 的 MyAppVersion 同步)。
const kAppVersion = '3.13.0';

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
  NavItem('master', '前段切片', Icons.link),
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
  final ThemeColor themeColor;
  final ValueChanged<ThemeColor>? onThemeColorChanged;
  final WorkMode workMode;
  final WorkModeSwitchHandler onSwitchWorkMode;
  final DepsCheckHandler? onCheckDeps;
  const AppShell({
    super.key,
    required this.state,
    required this.currentNav,
    required this.onNav,
    required this.child,
    this.themeColor = ThemeColor.green,
    this.onThemeColorChanged,
    required this.workMode,
    required this.onSwitchWorkMode,
    this.onCheckDeps,
  });

  @override
  Widget build(BuildContext context) {
    final wide = MediaQuery.of(context).size.width >= 900;
    final items = [...navWorkspace, ...navConfigVisible];
    final currentItem = items.firstWhere(
      (item) => item.id == currentNav,
      orElse: () => items.first,
    );
    final content = wide
        ? Row(
            children: [
              _Sidebar(state: state, current: currentNav, onNav: onNav),
              Expanded(child: child),
            ],
          )
        : Scaffold(
            appBar: AppBar(
              title: Text(
                currentItem.label,
                style: const TextStyle(fontSize: 15, fontWeight: FontWeight.w700),
              ),
            ),
            drawer: Drawer(
              width: 236,
              child: SafeArea(
                child: Builder(
                  builder: (drawerContext) => _Sidebar(
                    state: state,
                    current: currentNav,
                    onNav: (id) {
                      onNav(id);
                      Navigator.pop(drawerContext);
                    },
                  ),
                ),
              ),
            ),
            body: child,
          );
    return Scaffold(
      body: Column(
        children: [
          _TitleBar(
            state: state,
          ),
          Expanded(child: content),
          _StatusBar(
            state: state,
            workMode: workMode,
            onSwitchWorkMode: onSwitchWorkMode,
            onCheckDeps: onCheckDeps,
            themeColor: themeColor,
            onThemeColorChanged: onThemeColorChanged,
          ),
        ],
      ),
    );
  }
}

/// 自定义标题栏:融合主题色,品牌 + 授权徽标 + 窗口按钮,可拖拽/双击最大化。
class _TitleBar extends StatelessWidget {
  final AppState state;
  const _TitleBar({
    required this.state,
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
                      child: const ThemedLogo(size: 20),
                    ),
                    const SizedBox(width: 9),
                    Text(
                      '峰神引擎-挂载生成器',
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
                        '$kAppEdition v$kAppVersion',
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
                  child: const ThemedLogo(size: 36),
                ),
                const SizedBox(width: 11),
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text(
                        '挂载生成器',
                        overflow: TextOverflow.ellipsis,
                        style: TextStyle(
                          fontSize: 20,
                          fontWeight: FontWeight.w700,
                          letterSpacing: 0.2,
                          color: t.ink,
                        ),
                      ),
                      Text(
                        '$kAppEdition v$kAppVersion',
                        overflow: TextOverflow.ellipsis,
                        style: TextStyle(
                          fontSize: 13,
                          fontWeight: FontWeight.w400,
                          letterSpacing: 0.2,
                          color: t.dim,
                        ),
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

class _StatusBar extends StatelessWidget {
  final AppState state;
  final WorkMode workMode;
  final WorkModeSwitchHandler onSwitchWorkMode;
  final DepsCheckHandler? onCheckDeps;
  final ThemeColor themeColor;
  final ValueChanged<ThemeColor>? onThemeColorChanged;
  const _StatusBar({
    required this.state,
    required this.workMode,
    required this.onSwitchWorkMode,
    this.onCheckDeps,
    this.themeColor = ThemeColor.green,
    this.onThemeColorChanged,
  });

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
      padding: const EdgeInsets.only(left: 8, right: 20),
      child: Row(
        children: [
          // 整机实时资源占用:CPU 为系统总利用率,GPU 为最忙引擎占用,MEM 为物理内存已用占比。
          if (st.ffmpegReady) ...[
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
          ThemeColorCapsule(
            currentColor: themeColor,
            onColorChanged: onThemeColorChanged ?? (_) {},
          ),
          if (onCheckDeps != null) ...[
            const SizedBox(width: 8),
            DepsCheckCapsule(
              currentMode: workMode,
              onCheckDeps: onCheckDeps!,
              onOpenModelCenter: () async {
                try {
                  await openModelCenterViaEngine(st.client.openModelCenter);
                } catch (e) {
                  if (context.mounted) {
                    TopToast.show(context, '打开模型中心失败：$e', error: true);
                  }
                }
              },
              onManageLicense: () async {
                final ok = await showActivateDialog(context, st);
                if (ok == true && st.cardkey.isActive && context.mounted) {
                  TopToast.show(context, '激活成功,核心参数将由服务器按任务下发');
                }
              },
            ),
          ],
          const SizedBox(width: 8),
          WorkModeCapsule(
            currentMode: workMode,
            onSwitch: onSwitchWorkMode,
          ),
        ],
      ),
    );
  }
}

Color usageBadgeColor(double value) {
  final v = value.clamp(0, 100).toDouble();
  const pos = [0.0, 30, 60, 80, 92, 100];
  const col = [
    Color(0xFF2DD4BF),
    Color(0xFF34D399),
    Color(0xFFFBBF24),
    Color(0xFFFB923C),
    Color(0xFFEF4444),
    Color(0xFFDC2626),
  ];
  if (v <= pos.first) return col.first;
  for (var i = 0; i < pos.length - 1; i++) {
    if (v <= pos[i + 1]) {
      return Color.lerp(col[i], col[i + 1], (v - pos[i]) / (pos[i + 1] - pos[i]))!;
    }
  }
  return col.last;
}

/// 水银温度计监控(设计方案9):球泡+汞柱,柱长=百分比;
/// 固定热力 ramp(与主题无关):青绿→绿→琥珀→橙→红,>=85% 柱末端冒泡。
class _UsageBadge extends StatefulWidget {
  final String label;
  final double value;
  final AppTokens t;
  const _UsageBadge(this.label, this.value, this.t);

  @override
  State<_UsageBadge> createState() => _UsageBadgeState();
}

class _UsageBadgeState extends State<_UsageBadge>
    with SingleTickerProviderStateMixin {
  late final AnimationController _bubble;

  @override
  void initState() {
    super.initState();
    _bubble = AnimationController(
      vsync: this,
      duration: const Duration(milliseconds: 800),
    );
    if (widget.value >= 85) _bubble.repeat();
  }

  @override
  void didUpdateWidget(_UsageBadge oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (widget.value >= 85 && !_bubble.isAnimating) {
      _bubble.repeat();
    } else if (widget.value < 85 && _bubble.isAnimating) {
      _bubble.stop();
    }
  }

  @override
  void dispose() {
    _bubble.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final t = widget.t;
    final prefix = widget.label.split(' ').first;
    final percent = widget.label.substring(prefix.length + 1);
    // 等宽数字+隐藏两位数占位串:个位→两位数切换宽度不变,状态栏不抖动。
    final labelStyle = TextStyle(
      fontSize: 10,
      fontWeight: FontWeight.w700,
      color: t.ink,
      fontFeatures: const [FontFeature.tabularFigures()],
    );
    final valueStyle = labelStyle.copyWith(fontWeight: FontWeight.w800);
    return TweenAnimationBuilder<double>(
      tween: Tween(end: widget.value.clamp(0, 100).toDouble()),
      duration: const Duration(milliseconds: 900),
      curve: Curves.easeOut,
      builder: (context, v, _) {
        final load = usageBadgeColor(v);
        final valueInk = Color.lerp(load, t.ink, 0.28)!;
        return Row(
          key: ValueKey('usage-$prefix'),
          mainAxisSize: MainAxisSize.min,
          children: [
            Container(
              key: ValueKey('usage-bulb-$prefix'),
              width: 12,
              height: 12,
              decoration: BoxDecoration(
                color: load,
                shape: BoxShape.circle,
                boxShadow: [
                  BoxShadow(
                    color: load.withValues(alpha: .25),
                    spreadRadius: 2,
                  ),
                ],
              ),
            ),
            const SizedBox(width: 6),
            SizedBox(
              width: 64,
              height: 8,
              child: Stack(
                children: [
                  Container(
                    decoration: BoxDecoration(
                      color: t.ink.withValues(alpha: .10),
                      borderRadius: BorderRadius.circular(99),
                    ),
                  ),
                  Container(
                    key: ValueKey('usage-mercury-$prefix'),
                    width: 64 * v / 100,
                    decoration: BoxDecoration(
                      gradient: LinearGradient(
                        colors: [Color.lerp(load, Colors.white, 0.3)!, load],
                      ),
                      borderRadius: BorderRadius.circular(99),
                    ),
                  ),
                  if (widget.value >= 85)
                    Positioned(
                      right: 2,
                      bottom: 2,
                      child: AnimatedBuilder(
                        animation: _bubble,
                        builder: (context, _) => Transform.translate(
                          offset: Offset(0, -6 * _bubble.value),
                          child: Opacity(
                            opacity: 0.9 * (1 - _bubble.value),
                            child: Container(
                              key: ValueKey('usage-bubble-$prefix'),
                              width: 3,
                              height: 3,
                              decoration: const BoxDecoration(
                                color: Colors.white,
                                shape: BoxShape.circle,
                              ),
                            ),
                          ),
                        ),
                      ),
                    ),
                ],
              ),
            ),
            const SizedBox(width: 6),
            Stack(
              children: [
                ExcludeSemantics(
                  child: Opacity(
                    opacity: 0,
                    child: Text.rich(
                      TextSpan(children: [
                        TextSpan(text: '$prefix ', style: labelStyle),
                        TextSpan(text: '99%', style: valueStyle),
                      ]),
                    ),
                  ),
                ),
                Text.rich(
                  TextSpan(children: [
                    TextSpan(text: '$prefix ', style: labelStyle),
                    TextSpan(
                      text: percent,
                      style: valueStyle.copyWith(color: valueInk),
                    ),
                  ]),
                ),
              ],
            ),
          ],
        );
      },
    );
  }
}

Widget _usageBadge(String label, double value, AppTokens t) =>
    _UsageBadge(label, value, t);
