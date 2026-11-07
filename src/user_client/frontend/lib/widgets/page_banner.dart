import 'package:flutter/material.dart';

import '../theme.dart';

/// 方案 C 页头:品牌浅色渐变横幅 + 装饰圆弧 + 白面磁贴图标 + 面包屑/标题/副标题 + 右侧 trailing。
/// 浅色底/描边/装饰色一律 Color.lerp 自本客户端主题 token,自动跟随各端主色调。
///
/// 三端页头尺寸必须完全一致:副标题固定单行([subtitle] 超出省略),
/// 每页都必须给副标题文案(缺文案就补一句);复杂单行副标题用 [subtitleWidget],
/// 且由调用方自行保证不换行。
class PageBanner extends StatelessWidget {
  final IconData icon;
  final String breadcrumb;
  final String title;
  final String? subtitle;
  final Widget? subtitleWidget;
  final Widget? trailing;
  const PageBanner({
    super.key,
    required this.icon,
    this.breadcrumb = '',
    required this.title,
    this.subtitle,
    this.subtitleWidget,
    this.trailing,
  }) : assert(subtitle == null || subtitleWidget == null);

  /// 横幅/白面磁贴/幽灵按钮描边:比浅色底深一档。
  static Color softBorder(AppTokens t) =>
      Color.lerp(t.primarySoft, t.primary, 0.10)!;

  /// 装饰圆弧色:浅色底与主色之间。
  static Color softDeco(AppTokens t) =>
      Color.lerp(t.primarySoft, t.primary, 0.30)!;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final border = softBorder(t);
    final deco = softDeco(t);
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
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: TextStyle(
                          fontSize: 21,
                          fontWeight: FontWeight.w700,
                          color: t.ink,
                        ),
                      ),
                      if (subtitle != null || subtitleWidget != null)
                        Padding(
                          padding: const EdgeInsets.only(top: 6),
                          child: subtitleWidget ??
                              Text(
                                subtitle!,
                                maxLines: 1,
                                overflow: TextOverflow.ellipsis,
                                style: TextStyle(fontSize: 12, color: t.dim),
                              ),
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

  /// 装饰圆弧:仅描边的半透明圆,压低存在感。
  Widget _decoArc(double size, Color color) => Container(
        width: size,
        height: size,
        decoration: BoxDecoration(
          shape: BoxShape.circle,
          border: Border.all(color: color, width: 1.5),
        ),
      );
}
