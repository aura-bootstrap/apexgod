import 'package:flutter/material.dart';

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

/// 主框架:左侧导航(品牌头 + 7 项 + 左下角授权卡片)+ 内容区 + 底部状态栏。
class AppShell extends StatelessWidget {
  final AppState state;
  final String currentNav;
  final ValueChanged<String> onNav;
  final Widget child;
  const AppShell({super.key, required this.state, required this.currentNav,
      required this.onNav, required this.child});

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      body: Column(children: [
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

class _Sidebar extends StatelessWidget {
  final AppState state;
  final String current;
  final ValueChanged<String> onNav;
  const _Sidebar({required this.state, required this.current, required this.onNav});

  @override
  Widget build(BuildContext context) {
    return Container(
      width: 236,
      decoration: const BoxDecoration(
        color: AppTokens.surface,
        border: Border(right: BorderSide(color: AppTokens.border)),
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
                gradient: const LinearGradient(
                  begin: Alignment.topLeft,
                  end: Alignment.bottomRight,
                  colors: [AppTokens.brandGreen, AppTokens.brandGreenDeep],
                ),
                borderRadius: BorderRadius.circular(10),
                boxShadow: [
                  BoxShadow(
                      color: AppTokens.brandGreen.withValues(alpha: .3),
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
            const Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
              Text('峰神引擎',
                  style: TextStyle(fontSize: 15, fontWeight: FontWeight.w700)),
              Text('切片生成器 v2.1.0',
                  style: TextStyle(fontSize: 11, color: AppTokens.faint)),
            ]),
          ]),
        ),
        const Divider(),
        const Padding(
          padding: EdgeInsets.fromLTRB(12, 12, 12, 6),
          child: Text('工作区',
              style: TextStyle(
                  fontSize: 11,
                  fontWeight: FontWeight.w600,
                  letterSpacing: 1.2,
                  color: AppTokens.faint)),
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
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 1),
      child: InkWell(
        borderRadius: BorderRadius.circular(8),
        onTap: onTap,
        child: AnimatedContainer(
          duration: const Duration(milliseconds: 150),
          padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 10),
          decoration: BoxDecoration(
            color: on ? AppTokens.primarySoft : Colors.transparent,
            borderRadius: BorderRadius.circular(8),
          ),
          child: Row(children: [
            Icon(item.icon,
                size: 17,
                color: on ? AppTokens.primaryInk : AppTokens.faint),
            const SizedBox(width: 11),
            Text(item.label,
                style: TextStyle(
                  fontSize: 13.5,
                  fontWeight: on ? FontWeight.w600 : FontWeight.w500,
                  color: on ? AppTokens.primaryInk : AppTokens.dim,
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
    return Container(
      height: 34,
      decoration: const BoxDecoration(
        color: AppTokens.surface,
        border: Border(top: BorderSide(color: AppTokens.border)),
      ),
      padding: const EdgeInsets.symmetric(horizontal: 20),
      child: Row(children: [
        _Dot(ok: st.engineConnected),
        Text(st.engineConnected ? '引擎已连接' : '连接中断,重连中…',
            style: const TextStyle(fontSize: 11.5, color: AppTokens.dim)),
        const SizedBox(width: 18),
        _Dot(ok: st.ffmpegReady),
        Text(st.ffmpegInfo,
            style: const TextStyle(fontSize: 11.5, color: AppTokens.dim),
            overflow: TextOverflow.ellipsis),
        if (st.dirty) ...[
          const SizedBox(width: 18),
          const Text('● 配置已修改(未保存)',
              style: TextStyle(fontSize: 11.5, color: AppTokens.warn)),
        ],
        const Spacer(),
        if (st.running)
          Text('运行中 · ${st.stage}',
              style: const TextStyle(
                  fontSize: 11.5,
                  color: AppTokens.primaryInk,
                  fontWeight: FontWeight.w600)),
        const SizedBox(width: 16),
        const Text('v2.1.0',
            style: TextStyle(fontSize: 11.5, color: AppTokens.faint)),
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
        color: ok ? AppTokens.success : AppTokens.danger,
      ),
    );
  }
}
