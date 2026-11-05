import 'package:flutter/material.dart';

import '../theme.dart';

class PageBanner extends StatelessWidget {
  final IconData icon;
  final String breadcrumb;
  final String title;
  final Widget? subtitle;
  final Widget? trailing;

  const PageBanner({
    super.key,
    required this.icon,
    required this.breadcrumb,
    required this.title,
    this.subtitle,
    this.trailing,
  });

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final border = Color.lerp(t.primarySoft, t.primary, 0.10)!;
    final deco = Color.lerp(t.primarySoft, t.primary, 0.30)!;
    return Container(
      clipBehavior: Clip.antiAlias,
      decoration: BoxDecoration(
        gradient: LinearGradient(
          begin: const Alignment(-1.0, -0.35),
          end: const Alignment(1.0, 0.35),
          colors: [
            Color.lerp(t.surface, t.primarySoft, 0.35)!,
            Color.lerp(t.surface, t.primarySoft, 0.68)!,
            t.primarySoft,
          ],
          stops: const [0.0, 0.55, 1.0],
        ),
        border: Border.all(color: border),
        borderRadius: BorderRadius.circular(14),
      ),
      child: Stack(
        children: [
          Positioned(
            right: -30,
            top: -46,
            child: _decoArc(150, deco.withValues(alpha: .55)),
          ),
          Positioned(
            right: 26,
            bottom: -70,
            child: _decoArc(120, deco.withValues(alpha: .40)),
          ),
          Padding(
            padding: const EdgeInsets.fromLTRB(20, 16, 20, 16),
            child: Row(
              crossAxisAlignment: CrossAxisAlignment.center,
              children: [
                Container(
                  width: 46,
                  height: 46,
                  decoration: BoxDecoration(
                    color: t.surface,
                    border: Border.all(color: border),
                    borderRadius: BorderRadius.circular(12),
                  ),
                  child: Icon(icon, size: 23, color: t.primaryAction),
                ),
                const SizedBox(width: 14),
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      if (breadcrumb.isNotEmpty)
                        Row(
                          mainAxisSize: MainAxisSize.min,
                          children: [
                            Text(
                              breadcrumb,
                              style: TextStyle(
                                fontSize: 12,
                                color: t.primaryAction.withValues(alpha: .85),
                              ),
                            ),
                            Icon(
                              Icons.chevron_right,
                              size: 12,
                              color: t.primaryAction.withValues(alpha: .6),
                            ),
                          ],
                        ),
                      Text(
                        title,
                        style: TextStyle(
                          fontSize: 21,
                          fontWeight: FontWeight.w700,
                          color: t.ink,
                        ),
                      ),
                      if (subtitle != null)
                        Padding(
                          padding: const EdgeInsets.only(top: 6),
                          child: subtitle!,
                        ),
                    ],
                  ),
                ),
                ?trailing,
              ],
            ),
          ),
        ],
      ),
    );
  }

  Widget _decoArc(double size, Color color) => Container(
        width: size,
        height: size,
        decoration: BoxDecoration(
          shape: BoxShape.circle,
          border: Border.all(color: color, width: 1.5),
        ),
      );
}
