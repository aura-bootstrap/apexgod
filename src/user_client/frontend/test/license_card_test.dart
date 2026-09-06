import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_user_client/app_state.dart';
import 'package:fengshen_user_client/cardkey.dart';
import 'package:fengshen_user_client/engine_client.dart';
import 'package:fengshen_user_client/theme.dart';
import 'package:fengshen_user_client/widgets/license_card.dart';

class _FakeClient extends EngineClient {}

void main() {
  Future<void> pump(WidgetTester t, AppState st) => t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: LicenseCard(state: st))));

  testWidgets('授权卡:未激活引导 → 已激活三行(授权码/机器码/有效期)', (t) async {
    final st = AppState(_FakeClient());
    await pump(t, st);
    // 未激活:引导文案 + 激活入口,无三行
    expect(find.text('未激活'), findsWidgets); // 标题 + 徽标
    expect(find.text('激活授权码后才能创建与运行任务'), findsOneWidget);
    expect(find.text('立即激活 ›'), findsOneWidget);
    expect(find.textContaining('授权码 '), findsNothing);

    // 已激活(有到期日):商业授权标题 + 授权码/机器码/有效期三行 + 更换授权码入口
    st.cardkey = const CardkeyStatus(
        true, 'AAAA-BBBB-CCCC-DDDD', 'ab12…cd34', 1756800000, 1893456000, 4);
    await pump(t, st);
    expect(find.text('商业授权'), findsOneWidget);
    expect(find.text('授权码 AAAA-BBBB-CCCC-DDDD'), findsOneWidget);
    expect(find.text('机器码 AB12…CD34'), findsOneWidget); // 界面统一大写
    expect(find.textContaining('有效期 '), findsOneWidget);
    expect(find.textContaining('到期'), findsOneWidget);
    expect(find.text('更换授权码 ›'), findsOneWidget);

    // 已激活但无到期日(expiresAt=0):占位「有效期 未知」,不拼空日期
    st.cardkey = const CardkeyStatus(
        true, 'AAAA-BBBB-CCCC-DDDD', 'ab12…cd34', 1756800000, 0, 4);
    await pump(t, st);
    expect(find.text('有效期 未知'), findsOneWidget);
    expect(find.textContaining('到期'), findsNothing);
  });
}
