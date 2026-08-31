import 'package:flutter/material.dart';

import '../app_state.dart';
import '../theme.dart';

/// 侧边栏左下角授权卡片(需求 7:桩阶段只展示,激活交互留 TODO)。
class LicenseCard extends StatelessWidget {
  final AppState state;
  const LicenseCard({super.key, required this.state});

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final lic = state.license;
    final isTrial = lic.plan == 'trial';
    final ratio =
        lic.seats > 0 ? (lic.used / lic.seats).clamp(0.0, 1.0) : 0.0;
    final isDark = Theme.of(context).brightness == Brightness.dark;
    return Container(
      padding: const EdgeInsets.all(14),
      decoration: BoxDecoration(
        gradient: LinearGradient(
          begin: Alignment.topLeft,
          end: Alignment.bottomRight,
          colors: isDark
              ? const [Color(0xFF1A2438), Color(0xFF14291F)]
              : const [Color(0xFFF2F5FF), Color(0xFFEAF7F0)],
        ),
        border: Border.all(color: t.primary.withValues(alpha: .55), width: 1.4),
        borderRadius: BorderRadius.circular(10),
      ),
      child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        Row(children: [
          Text(lic.planLabel,
              style: TextStyle(
                  fontSize: 12, fontWeight: FontWeight.w700, color: t.ink)),
          const Spacer(),
          if (isTrial)
            Container(
              padding: const EdgeInsets.symmetric(horizontal: 7, vertical: 2),
              decoration: BoxDecoration(
                color: t.warn, // 实心跳色,不再隐身
                borderRadius: BorderRadius.circular(99),
              ),
              child: const Text('未激活',
                  style: TextStyle(
                      fontSize: 10,
                      fontWeight: FontWeight.w700,
                      color: Colors.white)),
            ),
        ]),
        const SizedBox(height: 4),
        Text(
          isTrial ? '授权席位待激活' : '已激活 ${lic.used} / ${lic.seats} 台设备',
          style: TextStyle(fontSize: 11, color: t.dim),
        ),
        const SizedBox(height: 9),
        ClipRRect(
          borderRadius: BorderRadius.circular(99),
          child: LinearProgressIndicator(
            value: ratio,
            minHeight: 4,
            valueColor: AlwaysStoppedAnimation(t.primary),
          ),
        ),
        const SizedBox(height: 7),
        InkWell(
          onTap: () {
            // TODO(授权实现方): 打开激活对话框(输入激活码 / 导入离线激活文件)
            ScaffoldMessenger.of(context).showSnackBar(
              const SnackBar(content: Text('授权激活功能即将上线')),
            );
          },
          child: Text(
            isTrial ? '立即激活 ›' : '许可证 ${lic.expires} 到期 · 管理 ›',
            style: TextStyle(
                fontSize: 10.5,
                color: t.primaryInk,
                fontWeight: FontWeight.w600),
          ),
        ),
      ]),
    );
  }
}
