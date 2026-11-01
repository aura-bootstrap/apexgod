import 'package:flutter/material.dart';
import 'package:window_manager/window_manager.dart';

import 'app_state.dart';
import 'theme.dart';

class NavItem {
  final String id;
  final String label;
  final IconData icon;
  const NavItem(this.id, this.label, this.icon);
}

const kAppVersion = '3.3.0';
const navWorkspace = [
  NavItem('tasks', '任务', Icons.task_alt),
  NavItem('run', '运行', Icons.play_circle_outline),
];
const navUserConfig = [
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
              _Sidebar(current: currentNav, onNav: onNav, compact: compact),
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
            _StatusItem(label: '引擎', ok: state.engineConnected),
            const SizedBox(width: 14),
            _StatusItem(
              label: 'FFmpeg',
              ok: state.ffmpegReady,
              warn: !state.toolsStatusChecked || state.ffmpegChecking,
            ),
            const SizedBox(width: 14),
            _StatusItem(
              label: 'OpenCL',
              ok: state.ffmpegOpenCLChecked && state.ffmpegOpenCL,
              warn: !state.ffmpegOpenCLChecked && (state.ffmpegChecking || state.ffmpegReady),
            ),
            const SizedBox(width: 14),
            _StatusItem(
              label: 'OpenCV',
              ok: state.generationConnected && state.faceDetectionAvailable,
              warn: !state.generationStatusChecked,
            ),
            if (state.ffmpegReady) ...[
              const SizedBox(width: 12),
              _usageBadge('CPU ${state.ffmpegCpuUsage.round()}%', state.ffmpegCpuUsage, t),
              const SizedBox(width: 5),
              _usageBadge('GPU ${state.ffmpegGpuUsage.round()}%', state.ffmpegGpuUsage, t),
              const SizedBox(width: 5),
              _usageBadge('MEM ${state.ffmpegMemUsage.round()}%', state.ffmpegMemUsage, t),
            ],
            const Spacer(),
            Text(
              '无需激活 · 在线生成保留活动配额、限流与审计',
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

Color usageBadgeColor(double value) {
  final ratio = value.clamp(0, 100).toDouble() / 100;
  return HSVColor.fromAHSV(1, 240 * (1 - ratio), 0.72, 0.92).toColor();
}

Widget _usageBadge(String label, double value, AppTokens t) {
  final background = usageBadgeColor(value);
  final foreground = ThemeData.estimateBrightnessForColor(background) == Brightness.dark ? t.surface : t.ink;
  final style = TextStyle(
    fontSize: 10,
    fontWeight: FontWeight.w700,
    color: foreground,
    fontFeatures: const [FontFeature.tabularFigures()],
  );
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

class _StatusItem extends StatelessWidget {
  final String label;
  final bool ok;
  final bool warn;

  const _StatusItem({required this.label, required this.ok, this.warn = false});

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Row(mainAxisSize: MainAxisSize.min, children: [
      Icon(Icons.circle, size: 7, color: ok ? t.success : warn ? t.warn : t.danger),
      const SizedBox(width: 6),
      Text(label, style: TextStyle(fontSize: 10.5, color: t.dim)),
    ]);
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
  final String current;
  final ValueChanged<String> onNav;
  final bool compact;
  const _Sidebar({required this.current, required this.onNav, required this.compact});

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Container(
      width: compact ? 64 : 196,
      padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 14),
      decoration: BoxDecoration(color: t.surface, border: Border(right: BorderSide(color: t.border))),
      child: Column(children: [
        Padding(
          padding: EdgeInsets.fromLTRB(compact ? 0 : 4, 2, compact ? 0 : 4, 16),
          child: Row(children: [
            ClipRRect(
              borderRadius: BorderRadius.circular(10),
              child: Image.asset(
                'assets/logo.png',
                key: const Key('sidebar-brand-logo'),
                width: 36,
                height: 36,
              ),
            ),
            if (!compact) ...[
              const SizedBox(width: 11),
              Expanded(
                child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
                  Text(
                    '峰神引擎',
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(fontSize: 15, fontWeight: FontWeight.w700, color: t.ink),
                  ),
                  Text(
                    '切片生成器 开发版 v$kAppVersion',
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(fontSize: 10.5, color: t.faint),
                  ),
                ]),
              ),
            ],
          ]),
        ),
        Expanded(
          child: ListView(children: [
            if (!compact) const _SectionLabel('工作区', key: Key('nav-group-workspace')),
            for (final item in navWorkspace)
              _NavTile(
                item: item,
                on: current == item.id,
                compact: compact,
                onTap: () => onNav(item.id),
              ),
            if (!compact) const _SectionLabel('用户配置', key: Key('nav-group-user-config')),
            for (final item in navUserConfig)
              _NavTile(
                item: item,
                on: current == item.id,
                compact: compact,
                onTap: () => onNav(item.id),
              ),
          ]),
        ),
      ]),
    );
  }
}

class _SectionLabel extends StatelessWidget {
  final String text;
  const _SectionLabel(this.text, {super.key});

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Padding(
      padding: const EdgeInsets.fromLTRB(12, 14, 12, 8),
      child: Row(children: [
        Container(
          width: 3,
          height: 13,
          decoration: BoxDecoration(color: t.primary, borderRadius: BorderRadius.circular(2)),
        ),
        const SizedBox(width: 7),
        Text(
          text,
          style: TextStyle(fontSize: 12.5, fontWeight: FontWeight.w700, letterSpacing: 1.5, color: t.ink),
        ),
        const SizedBox(width: 10),
        Expanded(child: Container(height: 1, color: t.border)),
      ]),
    );
  }
}

class _NavTile extends StatelessWidget {
  final NavItem item;
  final bool on;
  final bool compact;
  final VoidCallback onTap;
  const _NavTile({required this.item, required this.on, required this.compact, required this.onTap});

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Padding(
      padding: const EdgeInsets.only(bottom: 6),
      child: Material(
        color: on ? t.primarySoft : Colors.transparent,
        borderRadius: BorderRadius.circular(8),
        child: InkWell(
          key: Key('nav_${item.id}'),
          borderRadius: BorderRadius.circular(8),
          onTap: onTap,
          child: SizedBox(
            height: 42,
            child: Row(
              mainAxisAlignment: compact ? MainAxisAlignment.center : MainAxisAlignment.start,
              children: [
                SizedBox(
                  width: compact ? 48 : 40,
                  child: Icon(item.icon, size: 19, color: on ? t.primaryInk : t.dim),
                ),
                if (!compact)
                  Text(
                    item.label,
                    style: TextStyle(
                      fontSize: 12.5,
                      fontWeight: on ? FontWeight.w700 : FontWeight.w500,
                      color: on ? t.primaryInk : t.dim,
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
