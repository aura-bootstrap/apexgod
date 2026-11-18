import 'package:flutter/material.dart';

import '../theme.dart';

/// 页头/筛选行次级操作按钮:三端统一 40 高、幽灵底无边框、悬停才出现浅底。
class SecondaryActionButton extends StatelessWidget {
  final IconData icon;
  final String label;
  final VoidCallback? onPressed;

  const SecondaryActionButton({
    super.key,
    required this.icon,
    required this.label,
    required this.onPressed,
  });

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final enabled = onPressed != null;
    final hoverBg = Color.lerp(t.surface, t.primary, 0.06)!;
    final pressBg = Color.lerp(t.surface, t.primary, 0.10)!;
    final disabledBg = Color.lerp(t.surface, t.border, 0.30)!;
    final iconColor =
        enabled ? t.faint : Color.lerp(t.surface, t.faint, 0.55)!;
    return SizedBox(
      height: 40,
      child: TextButton(
        onPressed: onPressed,
        style: ButtonStyle(
          padding: const WidgetStatePropertyAll(
            EdgeInsets.symmetric(horizontal: 14),
          ),
          minimumSize: const WidgetStatePropertyAll(Size(0, 40)),
          tapTargetSize: MaterialTapTargetSize.shrinkWrap,
          overlayColor: const WidgetStatePropertyAll(Colors.transparent),
          backgroundColor: WidgetStateProperty.resolveWith((states) {
            if (!enabled) return disabledBg;
            if (states.contains(WidgetState.pressed)) return pressBg;
            if (states.contains(WidgetState.hovered)) return hoverBg;
            return Colors.transparent;
          }),
          foregroundColor: WidgetStateProperty.resolveWith((states) {
            if (!enabled) return Color.lerp(t.surface, t.faint, 0.55);
            if (states.contains(WidgetState.pressed) ||
                states.contains(WidgetState.hovered)) {
              return Color.lerp(t.dim, t.ink, 0.45);
            }
            return t.dim;
          }),
          shape: WidgetStatePropertyAll(
            RoundedRectangleBorder(
              borderRadius: BorderRadius.circular(AppConst.radiusCtrl),
            ),
          ),
          textStyle: const WidgetStatePropertyAll(
            TextStyle(
              fontSize: 13,
              fontWeight: FontWeight.w600,
              fontFamily: AppConst.fontFamily,
            ),
          ),
        ),
        child: Row(
          mainAxisSize: MainAxisSize.min,
          children: [
            Icon(icon, size: 16, color: iconColor),
            const SizedBox(width: 7),
            Text(label, maxLines: 1, overflow: TextOverflow.ellipsis),
          ],
        ),
      ),
    );
  }
}
