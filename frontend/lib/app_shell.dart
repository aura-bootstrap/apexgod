import 'package:flutter/material.dart';
import 'package:window_manager/window_manager.dart';

import '../app_state.dart';
import '../theme.dart';
import '../widgets/license_card.dart';

class NavItem {
  final String id;
  final String label;
  final IconData icon;
  const NavItem(this.id, this.label, this.icon);
}

const navItems = [
  NavItem('project', '项目', Icons.folder_outlined),
  NavItem('concat', '拼接与重叠', Icons.link),
  NavItem('clip', '裁剪', Icons.content_cut),
  NavItem('dedup', '去重参数', Icons.tune),
  NavItem('texts', '颜色与文案', Icons.palette_outlined),
  NavItem('encode', '编码与环境', Icons.memory),
  NavItem('run', '运行', Icons.play_circle_outline),
];

/// 主框架:自定义标题栏 + 左侧导航(品牌头 + 7 项 + 左下角授权卡片)+ 内容区 + 底部状态栏。
class AppShell extends StatelessWidget {
  final AppState state;
  final String currentNav;
  final ValueChanged<String> onNav;
  final Widget child;
  final ThemeMode themeMode;
  final VoidCallback onCycleTheme;
  const AppShell({super.key, required this.state, required this.currentNav,
      required this.onNav, required this.child,
      required this.themeMode, required this.onCycleTheme});

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      body: Column(children: [
        _TitleBar(state: state, themeMode: themeMode, onCycleTheme: onCycleTheme),
        Expanded(
          child: Row(children: [
            _Sidebar(state: state, current: currentNav, onNav: onNav),
            Expanded(child: child),
          ]),
        ),
        _StatusBar(state: state),
      ]),
    );
  }
}

/// 自定义标题栏:融合主题色,品牌 + 授权徽标 + 主题切换 + 窗口按钮,可拖拽/双击最大化。
class _TitleBar extends StatelessWidget {
  final AppState state;
  final ThemeMode themeMode;
  final VoidCallback onCycleTheme;
  const _TitleBar({required this.state, required this.themeMode,
      required this.onCycleTheme});

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final lic = state.license;
    final (themeIcon, themeTip) = switch (themeMode) {
      ThemeMode.light => (Icons.light_mode_outlined, '浅色(点击切换)'),
      ThemeMode.dark => (Icons.dark_mode_outlined, '深色(点击切换)'),
      _ => (Icons.brightness_auto_outlined, '跟随系统(点击切换)'),
    };
    return Container(
      height: 44,
      decoration: BoxDecoration(
        color: t.surface,
        border: Border(bottom: BorderSide(color: t.border)),
      ),
      child: Row(children: [
        Expanded(
          child: DragToMoveArea(
            child: Padding(
              padding: const EdgeInsets.symmetric(horizontal: 14),
              child: Row(children: [
                Container(
                  width: 20,
                  height: 20,
                  decoration: BoxDecoration(
                    gradient: LinearGradient(
                      begin: Alignment.topLeft,
                      end: Alignment.bottomRight,
                      colors: [t.brandA, t.brandB],
                    ),
                    borderRadius: BorderRadius.circular(6),
                  ),
                  alignment: Alignment.center,
                  child: const Text('峰',
                      style: TextStyle(
                          color: Colors.white,
                          fontSize: 12,
                          fontWeight: FontWeight.w700)),
                ),
                const SizedBox(width: 9),
                Text('峰神引擎 · 切片生成器',
                    style: TextStyle(
                        fontSize: 12.5,
                        fontWeight: FontWeight.w600,
                        color: t.ink)),
                const SizedBox(width: 10),
                Container(
                  padding:
                      const EdgeInsets.symmetric(horizontal: 8, vertical: 2),
                  decoration: BoxDecoration(
                    color: lic.plan == 'trial' ? t.primarySoft : t.successSoft,
                    borderRadius: BorderRadius.circular(99),
                  ),
                  child: Text(
                    lic.plan == 'trial' ? '试用版' : '商业授权 · ${lic.planLabel}',
                    style: TextStyle(
                        fontSize: 10.5,
                        fontWeight: FontWeight.w700,
                        color: lic.plan == 'trial' ? t.primaryInk : t.success),
                  ),
                ),
              ]),
            ),
          ),
        ),
        _WinBtn(icon: themeIcon, tooltip: themeTip, onTap: onCycleTheme),
        _WinBtn(icon: Icons.remove, tooltip: '最小化',
            onTap: () => windowManager.minimize()),
        _WinBtn(
            icon: Icons.crop_square,
            onTap: () async {
              if (await windowManager.isMaximized()) {
                windowManager.unmaximize();
              } else {
                windowManager.maximize();
              }
            }),
        _WinBtn(
            icon: Icons.close, danger: true, onTap: () => windowManager.close()),
      ]),
    );
  }
}

class _WinBtn extends StatefulWidget {
  final IconData icon;
  final VoidCallback onTap;
  final bool danger;
  final String? tooltip;
  const _WinBtn({required this.icon, required this.onTap, this.danger = false,
      this.tooltip});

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
      child: Icon(widget.icon,
          size: 16,
          color: dangerHover ? Colors.white : t.dim),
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
  const _Sidebar({required this.state, required this.current, required this.onNav});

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
      child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        // 品牌头
        Padding(
          padding: const EdgeInsets.fromLTRB(10, 2, 10, 16),
          child: Row(children: [
            Container(
              width: 36,
              height: 36,
              decoration: BoxDecoration(
                gradient: LinearGradient(
                  begin: Alignment.topLeft,
                  end: Alignment.bottomRight,
                  colors: [t.brandA, t.brandB],
                ),
                borderRadius: BorderRadius.circular(10),
                boxShadow: [
                  BoxShadow(
                      color: t.brandA.withValues(alpha: .3),
                      blurRadius: 10,
                      offset: const Offset(0, 4)),
                ],
              ),
              alignment: Alignment.center,
              child: const Text('峰',
                  style: TextStyle(
                      color: Colors.white,
                      fontSize: 19,
                      fontWeight: FontWeight.w700)),
            ),
            const SizedBox(width: 11),
            Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
              Text('峰神引擎',
                  style: TextStyle(
                      fontSize: 15, fontWeight: FontWeight.w700, color: t.ink)),
              Text('切片生成器 v2.1.0',
                  style: TextStyle(fontSize: 11, color: t.faint)),
            ]),
          ]),
        ),
        const Divider(),
        Padding(
          padding: const EdgeInsets.fromLTRB(12, 12, 12, 6),
          child: Text('工作区',
              style: TextStyle(
                  fontSize: 11,
                  fontWeight: FontWeight.w600,
                  letterSpacing: 1.2,
                  color: t.faint)),
        ),
        for (final item in navItems)
          _NavTile(item: item, on: current == item.id, onTap: () => onNav(item.id)),
        const Spacer(),
        LicenseCard(state: state),
      ]),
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
            // 选中态加左侧主色指示条,对比度不再弱
            border: on
                ? Border(left: BorderSide(color: t.primary, width: 3))
                : null,
          ),
          child: Row(children: [
            Icon(item.icon,
                size: 17,
                color: on ? t.primaryInk : t.faint),
            const SizedBox(width: 11),
            Text(item.label,
                style: TextStyle(
                  fontSize: 13.5,
                  fontWeight: on ? FontWeight.w600 : FontWeight.w500,
                  color: on ? t.primaryInk : t.dim,
                )),
          ]),
        ),
      ),
    );
  }
}

class _StatusBar extends StatelessWidget {
  final AppState state;
  const _StatusBar({required this.state});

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
      child: Row(children: [
        _Dot(ok: st.engineConnected),
        Text(st.engineConnected ? '引擎已连接' : '连接中断,重连中…',
            style: TextStyle(fontSize: 11.5, color: t.dim)),
        const SizedBox(width: 18),
        _Dot(ok: st.ffmpegReady),
        Text(st.ffmpegInfo,
            style: TextStyle(fontSize: 11.5, color: t.dim),
            overflow: TextOverflow.ellipsis),
        if (st.dirty) ...[
          const SizedBox(width: 18),
          Text('● 配置已修改(未保存)',
              style: TextStyle(fontSize: 11.5, color: t.warn)),
        ],
        const Spacer(),
        if (st.running)
          Text('运行中 · ${st.stage}',
              style: TextStyle(
                  fontSize: 11.5,
                  color: t.primaryInk,
                  fontWeight: FontWeight.w600)),
        const SizedBox(width: 16),
        Text('v2.1.0',
            style: TextStyle(fontSize: 11.5, color: t.faint)),
      ]),
    );
  }
}

class _Dot extends StatelessWidget {
  final bool ok;
  const _Dot({required this.ok});
  @override
  Widget build(BuildContext context) {
    return Container(
      width: 7,
      height: 7,
      margin: const EdgeInsets.only(right: 6),
      decoration: BoxDecoration(
        shape: BoxShape.circle,
        color: ok ? context.tokens.success : context.tokens.danger,
      ),
    );
  }
}
