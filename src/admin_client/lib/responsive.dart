import 'package:flutter/widgets.dart';

/// 响应式断点(dev_client 同款的独立副本,config-zone-dual-view T1)。
abstract final class Responsive {
  /// 内容区始终使用可用宽度，由页面保留统一的 28 内边距。
  static double contentMaxWidth(double width) => width;

  /// 参数卡字段网格:≥900 双列,否则单列。
  static int fieldColumns(double width) => width >= 900 ? 2 : 1;
}

/// 内容宽度容器:窗口与全屏共用同一套页面边距。
class CenteredContent extends StatelessWidget {
  final Widget child;
  const CenteredContent({super.key, required this.child});

  @override
  Widget build(BuildContext context) {
    return LayoutBuilder(builder: (context, c) {
      final max = Responsive.contentMaxWidth(c.maxWidth);
      return Align(
        alignment: Alignment.topCenter,
        child: ConstrainedBox(
          constraints: BoxConstraints(maxWidth: max),
          child: child,
        ),
      );
    });
  }
}
