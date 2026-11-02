import 'package:flutter/material.dart';

import '../theme.dart';

class ConfigSectionCard extends StatelessWidget {
  final String id;
  final String title;
  final String caption;
  final IconData icon;
  final bool collapsed;
  final VoidCallback onToggle;
  final Widget child;
  final Widget? action;

  const ConfigSectionCard({
    super.key,
    required this.id,
    required this.title,
    required this.caption,
    required this.icon,
    required this.collapsed,
    required this.onToggle,
    required this.child,
    this.action,
  });

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Card(
      key: Key('config-section-$id'),
      clipBehavior: Clip.antiAlias,
      child: Column(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            children: [
              Expanded(
                child: InkWell(
                  key: Key('config-section-toggle-$id'),
                  onTap: onToggle,
                  child: Padding(
                    padding: const EdgeInsets.fromLTRB(20, 16, 12, 16),
                    child: Row(
                      children: [
                        Container(
                          width: 34,
                          height: 34,
                          decoration: BoxDecoration(
                            color: t.primarySoft,
                            borderRadius: BorderRadius.circular(10),
                          ),
                          child: Icon(icon, size: 18, color: t.primaryInk),
                        ),
                        const SizedBox(width: 12),
                        Expanded(
                          child: Column(
                            crossAxisAlignment: CrossAxisAlignment.start,
                            children: [
                              Text(
                                title,
                                style: TextStyle(
                                  fontSize: 15,
                                  fontWeight: FontWeight.w700,
                                  color: t.ink,
                                ),
                              ),
                              if (caption.isNotEmpty) ...[
                                const SizedBox(height: 3),
                                Text(
                                  caption,
                                  style: TextStyle(fontSize: 12, color: t.dim),
                                ),
                              ],
                            ],
                          ),
                        ),
                      ],
                    ),
                  ),
                ),
              ),
              if (action != null)
                Padding(
                  padding: const EdgeInsets.only(right: 8),
                  child: action!,
                ),
              IconButton(
                onPressed: onToggle,
                tooltip: collapsed ? '展开$title' : '折叠$title',
                icon: Icon(
                  collapsed ? Icons.expand_more : Icons.expand_less,
                  color: t.dim,
                ),
              ),
              const SizedBox(width: 10),
            ],
          ),
          // Offstage 保留控制器与编辑状态，只隐藏并禁用命中测试。
          Offstage(
            key: Key('config-section-body-$id'),
            offstage: collapsed,
            child: Column(
              mainAxisSize: MainAxisSize.min,
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Divider(color: t.border, height: 1),
                Padding(
                  padding: const EdgeInsets.all(20),
                  child: child,
                ),
              ],
            ),
          ),
        ],
      ),
    );
  }
}
