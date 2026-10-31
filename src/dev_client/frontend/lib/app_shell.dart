import 'package:flutter/material.dart';
import 'package:window_manager/window_manager.dart';

import 'app_state.dart';
import 'theme.dart';
import 'widgets/license_card.dart';

class NavItem {
  final String id;
  final String label;
  final IconData icon;
  const NavItem(this.id, this.label, this.icon);
}

const kAppVersion = '3.3.0';
const v3NavItems = [
  NavItem('tasks', '任务', Icons.task_alt),
  NavItem('run', '运行与交付', Icons.play_circle_outline),
  NavItem('templates', '模板管理', Icons.article_outlined),
  NavItem('generation', '生成配置', Icons.tune),
  NavItem('versions', '版本管理', Icons.history),
];

class AppShell extends StatelessWidget {
  final AppState state;
  final String currentNav;
  final ValueChanged<String> onNav;
  final Widget child;

  const AppShell({
    super.key,
    required this.state,
    required this.currentNav,
    required this.onNav,
    required this.child,
  });

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Scaffold(
      body: Column(children: [
        const _V3TitleBar(),
        Expanded(
          child: LayoutBuilder(builder: (context, constraints) {
            final compact = constraints.maxWidth < 720;
            return Row(children: [
              _Sidebar(state: state, current: currentNav, onNav: onNav, compact: compact),
              Expanded(child: child),
            ]);
          }),
        ),
        Container(
          height: 30,
          padding: const EdgeInsets.symmetric(horizontal: 12),
          decoration: BoxDecoration(
            color: t.surface,
            border: Border(top: BorderSide(color: t.border)),
          ),
          child: Row(children: [
            Icon(Icons.offline_bolt, size: 14, color: t.success),
            const SizedBox(width: 6),
            Text('模板编辑、版本管理与草稿创建离线 · 运行时提交单任务不可变快照',
                style: TextStyle(fontSize: 10.5, color: t.dim)),
            const Spacer(),
            Text(
              '专用开发授权免点数 · 保留活动配额、限流与审计',
              style: TextStyle(fontSize: 10.5, color: t.success),
            ),
            const SizedBox(width: 12),
            Text('v$kAppVersion', style: TextStyle(fontSize: 10.5, color: t.faint)),
          ]),
        ),
      ]),
    );
  }
}

class _V3TitleBar extends StatelessWidget {
  const _V3TitleBar();

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Container(
      height: 44,
      color: t.surface,
      child: Row(children: [
        Expanded(
          child: DragToMoveArea(
            child: Padding(
              padding: const EdgeInsets.symmetric(horizontal: 14),
              child: Row(children: [
                ClipRRect(
                  borderRadius: BorderRadius.circular(6),
                  child: Image.asset('assets/logo.png', width: 20, height: 20),
                ),
                const SizedBox(width: 9),
                Flexible(
                  child: Text('峰神引擎 · 切片生成器',
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(fontSize: 12.5, fontWeight: FontWeight.w700, color: t.ink)),
                ),
                const SizedBox(width: 8),
                Container(
                  padding: const EdgeInsets.symmetric(horizontal: 7, vertical: 2),
                  decoration: BoxDecoration(color: t.primarySoft, borderRadius: BorderRadius.circular(20)),
                  child: Text('开发版', style: TextStyle(fontSize: 10, color: t.primaryInk)),
                ),
              ]),
            ),
          ),
        ),
        _WindowButton(icon: Icons.remove, onTap: () => windowManager.minimize()),
        _WindowButton(
          icon: Icons.crop_square,
          onTap: () async {
            if (await windowManager.isMaximized()) {
              await windowManager.unmaximize();
            } else {
              await windowManager.maximize();
            }
          },
        ),
        _WindowButton(icon: Icons.close, danger: true, onTap: () => windowManager.close()),
      ]),
    );
  }
}

class _WindowButton extends StatelessWidget {
  final IconData icon;
  final VoidCallback onTap;
  final bool danger;
  const _WindowButton({required this.icon, required this.onTap, this.danger = false});

  @override
  Widget build(BuildContext context) {
    return SizedBox(
      width: 42,
      height: 44,
      child: IconButton(
        tooltip: danger ? '关闭' : null,
        onPressed: onTap,
        icon: Icon(icon, size: 16, color: danger ? context.tokens.danger : context.tokens.dim),
      ),
    );
  }
}

class _Sidebar extends StatelessWidget {
  final AppState state;
  final String current;
  final ValueChanged<String> onNav;
  final bool compact;
  const _Sidebar({required this.state, required this.current, required this.onNav, required this.compact});

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Container(
      width: compact ? 64 : 196,
      padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 14),
      decoration: BoxDecoration(color: t.surface, border: Border(right: BorderSide(color: t.border))),
      child: Column(children: [
        Expanded(
          child: ListView(children: [
            for (final item in v3NavItems)
              Padding(
                padding: const EdgeInsets.only(bottom: 6),
                child: Material(
                  color: current == item.id ? t.primarySoft : Colors.transparent,
                  borderRadius: BorderRadius.circular(8),
                  child: InkWell(
                    key: Key('nav_${item.id}'),
                    borderRadius: BorderRadius.circular(8),
                    onTap: () => onNav(item.id),
                    child: SizedBox(
                      height: 42,
                      child: Row(
                        mainAxisAlignment: compact ? MainAxisAlignment.center : MainAxisAlignment.start,
                        children: [
                          SizedBox(
                            width: compact ? 48 : 40,
                            child: Icon(item.icon, size: 19,
                                color: current == item.id ? t.primaryInk : t.dim),
                          ),
                          if (!compact)
                            Text(item.label,
                                style: TextStyle(fontSize: 12.5,
                                    fontWeight: current == item.id ? FontWeight.w700 : FontWeight.w500,
                                    color: current == item.id ? t.primaryInk : t.dim)),
                        ],
                      ),
                    ),
                  ),
                ),
              ),
          ]),
        ),
        if (!compact) ...[
          const SizedBox(height: 12),
          LicenseCard(state: state),
        ],
      ]),
    );
  }
}
