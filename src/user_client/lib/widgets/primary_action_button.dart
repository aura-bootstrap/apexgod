import 'package:flutter/material.dart';

import '../theme.dart';

/// 页头主操作按钮:三端统一 132×40、圆角/字重随主题,图标固定 17。
class PrimaryActionButton extends StatelessWidget {
  final IconData icon;
  final String label;
  final VoidCallback? onPressed;
  final bool danger;
  final bool busy;

  const PrimaryActionButton({
    super.key,
    required this.icon,
    required this.label,
    required this.onPressed,
    this.danger = false,
    this.busy = false,
  });

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return SizedBox(
      width: 132,
      height: 40,
      child: FilledButton.icon(
        onPressed: busy ? null : onPressed,
        icon: busy
            ? const SizedBox(
                width: 17,
                height: 17,
                child: CircularProgressIndicator(strokeWidth: 2),
              )
            : Icon(icon, size: 17),
        label: Text(label, maxLines: 1, overflow: TextOverflow.ellipsis),
        style: FilledButton.styleFrom(
          backgroundColor: danger ? t.danger : null,
          foregroundColor: danger ? Colors.white : null,
          padding: EdgeInsets.zero,
        ),
      ),
    );
  }
}
