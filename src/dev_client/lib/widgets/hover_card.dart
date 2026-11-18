import 'package:flutter/material.dart';

import '../theme.dart';

/// 任务卡容器(设计方案1):1px 细边框 + 双层轻阴影,悬停微升;选中描主色边。
class HoverCard extends StatefulWidget {
  final bool selected;
  final Widget child;
  const HoverCard({super.key, required this.selected, required this.child});

  @override
  State<HoverCard> createState() => _HoverCardState();
}

class _HoverCardState extends State<HoverCard> {
  bool _hovered = false;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final dark = Theme.of(context).brightness == Brightness.dark;
    final shadow = dark ? const Color(0x66000000) : const Color(0x12161C28);
    final border = widget.selected
        ? t.primary
        : _hovered
            ? Color.lerp(t.border, t.ink, 0.14)!
            : t.border;
    return MouseRegion(
      onEnter: (_) => setState(() => _hovered = true),
      onExit: (_) => setState(() => _hovered = false),
      child: AnimatedContainer(
        duration: const Duration(milliseconds: 150),
        curve: Curves.easeOut,
        decoration: BoxDecoration(
          borderRadius: BorderRadius.circular(AppConst.radiusCard),
          boxShadow: [
            BoxShadow(
                color: shadow,
                blurRadius: _hovered ? 4 : 2,
                offset: Offset(0, _hovered ? 2 : 1)),
            BoxShadow(
                color: shadow,
                blurRadius: _hovered ? 24 : 16,
                offset: Offset(0, _hovered ? 10 : 6)),
          ],
        ),
        child: Card(
          elevation: 0,
          shape: RoundedRectangleBorder(
            borderRadius: BorderRadius.circular(AppConst.radiusCard),
            side: BorderSide(color: border, width: widget.selected ? 1.5 : 1),
          ),
          child: widget.child,
        ),
      ),
    );
  }
}