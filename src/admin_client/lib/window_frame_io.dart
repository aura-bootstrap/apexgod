import 'dart:io';

import 'package:flutter/material.dart';
import 'package:window_manager/window_manager.dart';

import 'theme.dart';
import 'widgets/themed_logo.dart';

Future<void> initAdminWindow({required String title}) async {
  if (!Platform.isWindows) return;
  await windowManager.ensureInitialized();
  await windowManager.setTitle(title);
  await windowManager.waitUntilReadyToShow(
    const WindowOptions(
      size: Size(1180, 760),
      minimumSize: Size(900, 600),
      titleBarStyle: TitleBarStyle.hidden,
      windowButtonVisibility: false,
    ),
    () async {
      await windowManager.show();
      await windowManager.focus();
    },
  );
}

class AdminWindowFrame extends StatelessWidget {
  final Widget child;
  final String versionLabel;

  const AdminWindowFrame({
    super.key,
    required this.child,
    required this.versionLabel,
  });

  @override
  Widget build(BuildContext context) {
    if (!Platform.isWindows) return child;
    return Column(
      children: [
        _TitleBar(versionLabel: versionLabel),
        Expanded(child: child),
      ],
    );
  }
}

class _TitleBar extends StatelessWidget {
  final String versionLabel;

  const _TitleBar({required this.versionLabel});

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Material(
      color: t.surface,
      child: Container(
        height: 44,
        decoration: BoxDecoration(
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
                          color: t.primarySoft,
                          borderRadius: BorderRadius.circular(99),
                        ),
                        child: Text(
                          versionLabel,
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
            _WindowButton(
              icon: Icons.remove,
              tooltip: '最小化',
              onTap: windowManager.minimize,
            ),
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
            _WindowButton(
              icon: Icons.close,
              danger: true,
              onTap: windowManager.close,
            ),
          ],
        ),
      ),
    );
  }
}

class _WindowButton extends StatefulWidget {
  final IconData icon;
  final VoidCallback onTap;
  final bool danger;
  final String? tooltip;

  const _WindowButton({
    required this.icon,
    required this.onTap,
    this.danger = false,
    this.tooltip,
  });

  @override
  State<_WindowButton> createState() => _WindowButtonState();
}

class _WindowButtonState extends State<_WindowButton> {
  bool _hover = false;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final dangerHover = widget.danger && _hover;
    final button = Container(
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
        child: widget.tooltip == null
            ? button
            : Tooltip(message: widget.tooltip!, child: button),
      ),
    );
  }
}
