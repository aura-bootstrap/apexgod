import 'package:flutter/material.dart';
import 'package:window_manager/window_manager.dart';

import 'theme.dart';
import 'widgets/themed_logo.dart';

/// 应用显示名与版本(标题栏/侧栏徽标)。
const kAppDisplayName = '峰神构建管理器';
const kAppVersion = '0.1.0';

class NavItem {
  final String id;
  final String label;
  final IconData icon;
  const NavItem(this.id, this.label, this.icon);
}

/// 七个管理入口(需求 1.2)。具体页面在后续任务接入。
const kNavItems = [
  NavItem('overview', '总览', Icons.dashboard_outlined),
  NavItem('server', '服务器', Icons.dns_outlined),
  NavItem('clients', '客户端', Icons.desktop_windows_outlined),
  NavItem('model', '模型中心', Icons.memory),
  NavItem('assets', '资源安装', Icons.inventory_2_outlined),
  NavItem('release', '正式发布', Icons.rocket_launch_outlined),
  NavItem('history', '任务记录', Icons.history),
];

/// 主框架:自定义标题栏 + 左侧导航(窄屏 Drawer) + 内容区。
/// 免登录:启动即此壳,无授权/卡密分支(需求 1.1)。
class AppShell extends StatelessWidget {
  final String currentNav;
  final ValueChanged<String> onNav;
  final Widget child;
  const AppShell({
    super.key,
    required this.currentNav,
    required this.onNav,
    required this.child,
  });

  @override
  Widget build(BuildContext context) {
    final wide = MediaQuery.of(context).size.width >= 900;
    final current = kNavItems.firstWhere(
      (item) => item.id == currentNav,
      orElse: () => kNavItems.first,
    );
    final content = wide
        ? Row(
            children: [
              _Sidebar(current: currentNav, onNav: onNav),
              Expanded(child: child),
            ],
          )
        : Scaffold(
            appBar: AppBar(
              title: Text(
                current.label,
                style: const TextStyle(fontSize: 15, fontWeight: FontWeight.w700),
              ),
            ),
            drawer: Drawer(
              width: 236,
              child: SafeArea(
                child: Builder(
                  builder: (drawerContext) => _Sidebar(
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
          const _TitleBar(),
          Expanded(child: content),
        ],
      ),
    );
  }
}

/// 自定义标题栏:品牌 + 版本徽标 + 窗口按钮,可拖拽/双击最大化。
class _TitleBar extends StatelessWidget {
  const _TitleBar();

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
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
                      kAppDisplayName,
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
                        color: t.primarySoft,
                        borderRadius: BorderRadius.circular(99),
                      ),
                      child: Text(
                        'v$kAppVersion',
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
            tooltip: '最大化/还原',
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
            tooltip: '关闭',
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
    final bg = _hover
        ? (widget.danger ? t.dangerSoft : t.primarySoft)
        : Colors.transparent;
    final fg = _hover && widget.danger ? t.danger : t.dim;
    final button = MouseRegion(
      onEnter: (_) => setState(() => _hover = true),
      onExit: (_) => setState(() => _hover = false),
      child: GestureDetector(
        onTap: widget.onTap,
        child: Container(
          width: 46,
          height: 44,
          color: bg,
          alignment: Alignment.center,
          child: Icon(widget.icon, size: 16, color: fg),
        ),
      ),
    );
    return widget.tooltip == null
        ? button
        : Tooltip(message: widget.tooltip!, child: button);
  }
}

class _Sidebar extends StatelessWidget {
  final String current;
  final ValueChanged<String> onNav;
  const _Sidebar({required this.current, required this.onNav});

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Container(
      width: 236,
      decoration: BoxDecoration(
        color: t.surface,
        border: Border(right: BorderSide(color: t.border)),
      ),
      child: ListView(
        padding: const EdgeInsets.symmetric(vertical: 10, horizontal: 10),
        children: [
          for (final item in kNavItems)
            _NavTile(
              item: item,
              selected: item.id == current,
              onTap: () => onNav(item.id),
            ),
        ],
      ),
    );
  }
}

class _NavTile extends StatelessWidget {
  final NavItem item;
  final bool selected;
  final VoidCallback onTap;
  const _NavTile({
    required this.item,
    required this.selected,
    required this.onTap,
  });

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Padding(
      padding: const EdgeInsets.only(bottom: 4),
      child: Material(
        color: selected ? t.primarySoft : Colors.transparent,
        borderRadius: BorderRadius.circular(AppConst.radiusCtrl),
        child: InkWell(
          borderRadius: BorderRadius.circular(AppConst.radiusCtrl),
          onTap: onTap,
          child: Padding(
            padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 10),
            child: Row(
              children: [
                Icon(
                  item.icon,
                  size: 18,
                  color: selected ? t.primaryInk : t.dim,
                ),
                const SizedBox(width: 10),
                Expanded(
                  child: Text(
                    item.label,
                    style: TextStyle(
                      fontSize: 13,
                      fontWeight: selected ? FontWeight.w700 : FontWeight.w500,
                      color: selected ? t.primaryInk : t.ink,
                    ),
                  ),
                ),
              ],
            ),
          ),
        ),
      ),
    );
  }
}