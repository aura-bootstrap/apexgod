import 'package:flutter/material.dart';

import '../app_state.dart';
import '../../../theme.dart';
import 'activate_dialog.dart';
import '../../../widgets/top_toast.dart';

/// 侧边栏左下角授权卡片(授权码版):
/// 未激活=「立即激活」引导;已激活=授权码/机器码/有效期三行。
class LicenseCard extends StatelessWidget {
  final AppState state;
  const LicenseCard({super.key, required this.state});

  Future<void> _activate(BuildContext context) async {
    final ok = await showActivateDialog(context, state);
    if (ok == true && state.cardkey.isActive && context.mounted) {
      TopToast.show(context, '激活成功,核心参数将由服务器按任务下发');
    }
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final ck = state.cardkey;
    final hasError = state.cardkeyError.isNotEmpty;
    final isDark = Theme.of(context).brightness == Brightness.dark;
    return Container(
      padding: const EdgeInsets.all(14),
      decoration: BoxDecoration(
        gradient: LinearGradient(
          begin: Alignment.topLeft,
          end: Alignment.bottomRight,
          colors: isDark
              ? [
                  Color.lerp(t.primarySoft, t.surface, .18)!,
                  Color.lerp(t.primarySoft, t.bg, .22)!,
                ]
              : [
                  Color.lerp(t.primarySoft, t.surface, .38)!,
                  Color.lerp(t.primarySoft, t.bg, .08)!,
                ],
        ),
        border: Border.all(color: t.primary.withValues(alpha: .55), width: 1.4),
        borderRadius: BorderRadius.circular(10),
      ),
      child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        Row(children: [
          Text(hasError ? '授权状态' : (ck.isActive ? '商业授权' : '未激活'),
              style: TextStyle(
                  fontSize: 12, fontWeight: FontWeight.w700, color: t.ink)),
          const Spacer(),
          Container(
            padding: const EdgeInsets.symmetric(horizontal: 7, vertical: 2),
            decoration: BoxDecoration(
              color: hasError ? t.danger : (ck.isActive ? t.success : t.faint),
              borderRadius: BorderRadius.circular(99),
            ),
            child: Text(hasError ? '查询失败' : (ck.isActive ? '已激活' : '未激活'),
                style: const TextStyle(
                    fontSize: 10,
                    fontWeight: FontWeight.w700,
                    color: Colors.white)),
          ),
        ]),
        const SizedBox(height: 4),
        if (hasError) ...[
          Text(state.cardkeyError,
              style: TextStyle(fontSize: 11, color: t.danger),
              maxLines: 2,
              overflow: TextOverflow.ellipsis),
          const SizedBox(height: 9),
          InkWell(
            // 手动重试走对账:顺带把已被解绑的失效凭据清掉,回落未激活可直接重激活
            onTap: () => state.refreshCardkey(reconcile: true),
            child: Text(
              '重新查询 ›',
              style: TextStyle(
                  fontSize: 10.5,
                  color: t.primaryInk,
                  fontWeight: FontWeight.w600),
            ),
          ),
        ] else ...[
          if (ck.isActive) ...[
            Text('授权码 ${ck.cardKey}',
                style: TextStyle(fontSize: 11, color: t.dim),
                maxLines: 1,
                overflow: TextOverflow.ellipsis),
            const SizedBox(height: 2),
            // 机器码为前 16 位分组明文 XXXX-XXXX-XXXX-XXXX(不打码,引擎出口已大写,
            // toUpperCase 幂等)。19 字符 @11px ≈ 125px < 208px 内容宽,单行放得下。
            Text('机器码 ${ck.machineHash.toUpperCase()}',
                style: TextStyle(fontSize: 11, color: t.dim),
                maxLines: 1,
                overflow: TextOverflow.ellipsis),
            const SizedBox(height: 2),
            Text(
                ck.expiresLabel.isEmpty
                    ? '有效期 未知'
                    : '有效期 ${ck.expiresLabel} 到期',
                style: TextStyle(fontSize: 11, color: t.dim),
                maxLines: 1,
                overflow: TextOverflow.ellipsis),
          ] else
            Text('激活授权码后才能创建与运行任务',
                style: TextStyle(fontSize: 11, color: t.dim)),
          const SizedBox(height: 9),
          InkWell(
            onTap: () => _activate(context),
            child: Text(
              ck.isActive ? '更换授权码 ›' : '立即激活 ›',
              style: TextStyle(
                  fontSize: 10.5,
                  color: t.primaryInk,
                  fontWeight: FontWeight.w600),
            ),
          ),
        ],
      ]),
    );
  }
}
