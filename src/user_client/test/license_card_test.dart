import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_user_client/modes/traditional/app_state.dart';
import 'package:fengshen_user_client/cardkey.dart';
import 'package:fengshen_user_client/modes/traditional/engine_client.dart';
import 'package:fengshen_user_client/theme.dart';
import 'package:fengshen_user_client/modes/traditional/widgets/license_card.dart';

class _FakeClient extends EngineClient {
  CardkeyStatus activateResponse = CardkeyStatus.inactive;
  CardkeyStatus statusResponse = CardkeyStatus.inactive;
  // 对账响应未显式设置时跟随 statusResponse,老测试无需改。
  CardkeyStatus? reconcileResponse;
  int reconcileCalls = 0;

  @override
  Future<CardkeyStatus> cardkeyActivate(String cardKey) async => activateResponse;

  @override
  Future<CardkeyStatus> cardkeyStatus() async => statusResponse;

  @override
  Future<CardkeyStatus> cardkeyReconcile() async {
    reconcileCalls++;
    return reconcileResponse ?? statusResponse;
  }
}

void main() {
  Future<void> pump(WidgetTester t, AppState st) => t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(
          body: AnimatedBuilder(
              animation: st,
              builder: (context, _) => LicenseCard(state: st)))));

  testWidgets('授权卡:未激活引导 → 已激活三行(授权码/机器码/有效期)', (t) async {
    final st = AppState(_FakeClient());
    await pump(t, st);
    // 未激活:标题与激活态一致,浅底主题色徽章 + 镜像三行 + 激活入口
    expect(find.text('商业授权'), findsOneWidget);
    expect(find.text('未激活'), findsOneWidget);
    final inactiveTitle = t.widget<Text>(find.text('商业授权'));
    expect(inactiveTitle.style?.fontSize, 13);
    expect(inactiveTitle.style?.fontWeight, FontWeight.w700);
    final inactiveBadge = t.widget<Text>(find.text('未激活'));
    expect(inactiveBadge.style?.fontWeight, FontWeight.w600);
    expect(inactiveBadge.style?.color, isNot(Colors.white));
    expect(find.textContaining('待激活', findRichText: true), findsOneWidget);
    expect(find.textContaining('激活后显示', findRichText: true), findsOneWidget);
    expect(find.text('立即激活 ›'), findsOneWidget);

    // 已激活(有到期日):商业授权标题 + 授权码/机器码/有效期三行 + 更换授权码入口
    // 机器码夹具刻意小写:Go 侧已输出大写,但 Dart 层 toUpperCase 是「界面统一
    // 大写」约定的显式守护,只有小写输入才能验证它仍在生效。
    st.cardkey = const CardkeyStatus(
        true, 'AAAA-BBBB-CCCC-DDDD', 'ab12-cd34-ef56-7890', 1756800000, 1893456000, 4);
    await pump(t, st);
    expect(find.text('商业授权'), findsOneWidget);
    expect(find.text('授权码 AAAA-BBBB-CCCC-DDDD'), findsOneWidget);
    expect(find.text('机器码 AB12-CD34-EF56-7890'), findsOneWidget); // 界面统一大写
    expect(find.textContaining('有效期 '), findsOneWidget);
    expect(find.textContaining('到期'), findsOneWidget);
    expect(find.text('更换授权码 ›'), findsOneWidget);

    // 已激活但无到期日(expiresAt=0):占位「有效期 未知」,不拼空日期
    st.cardkey = const CardkeyStatus(
        true, 'AAAA-BBBB-CCCC-DDDD', 'ab12-cd34-ef56-7890', 1756800000, 0, 4);
    await pump(t, st);
    expect(find.text('有效期 未知'), findsOneWidget);
    expect(find.textContaining('到期'), findsNothing);
  });

  testWidgets('授权卡:查询失败显示错误与重试入口', (t) async {
    final c = _FakeClient();
    final st = AppState(c)..cardkeyError = '授权状态查询失败,请重试';
    await pump(t, st);

    expect(find.text('查询失败'), findsOneWidget);
    expect(find.text('授权状态查询失败,请重试'), findsOneWidget);
    expect(find.text('重新查询 ›'), findsOneWidget);
    expect(find.textContaining('待激活', findRichText: true), findsNothing);

    c.statusResponse = const CardkeyStatus(
        true, 'AAAA-****-****-DDDD', 'ab12-cd34-ef56-7890', 0, 0, 4, 'active');
    await t.tap(find.text('重新查询 ›'));
    await t.pumpAndSettle();
    expect(st.cardkeyError, isEmpty);
    expect(find.text('商业授权'), findsOneWidget);
    // 手动重试走对账端点(顺带清掉已被解绑的失效凭据),不是纯本地读
    expect(c.reconcileCalls, 1);
  });

  // 管理端解绑后:对账把本地凭据清掉,卡片从「商业授权/已激活」回落到
  // 「未激活/立即激活 ›」。这是解绑→重绑闭环里用户唯一看得见的入口。
  testWidgets('授权卡:解绑后对账回落未激活并露出激活入口', (t) async {
    final c = _FakeClient();
    final st = AppState(c);
    st.cardkey = const CardkeyStatus(
        true, 'AAAA-****-****-DDDD', 'ab12-cd34-ef56-7890', 1756800000, 1893456000, 4, 'active');
    await pump(t, st);
    expect(find.text('商业授权'), findsOneWidget);
    expect(find.text('更换授权码 ›'), findsOneWidget);

    // 服务端已解绑 → 引擎清凭据回 inactive
    c.reconcileResponse = CardkeyStatus.inactive;
    await st.refreshCardkey(reconcile: true);
    await pump(t, st);
    expect(c.reconcileCalls, 1);
    expect(st.cardkey.isInactive, isTrue);
    expect(st.cardkeyError, isEmpty);
    expect(find.textContaining('待激活', findRichText: true), findsOneWidget);
    expect(find.text('立即激活 ›'), findsOneWidget);
    expect(find.text('商业授权'), findsOneWidget);
  });

  // 离线/限频/服务端故障时引擎照原样回已激活:绝不能把能用的用户踢成未激活。
  testWidgets('授权卡:对账判不出绑定关系时保持已激活', (t) async {
    final c = _FakeClient();
    final st = AppState(c);
    const active = CardkeyStatus(
        true, 'AAAA-****-****-DDDD', 'ab12-cd34-ef56-7890', 1756800000, 1893456000, 4, 'active');
    st.cardkey = active;
    c.reconcileResponse = active;
    await st.refreshCardkey(reconcile: true);
    await pump(t, st);
    expect(st.cardkey.isActive, isTrue);
    expect(st.cardkeyError, isEmpty);
    expect(find.text('商业授权'), findsOneWidget);
    expect(find.text('立即激活 ›'), findsNothing);
  });

  testWidgets('授权卡:inactive 不关激活框且无成功Toast,active 才成功', (t) async {
    final c = _FakeClient();
    final st = AppState(c);
    await pump(t, st);

    await t.tap(find.text('立即激活 ›'));
    await t.pumpAndSettle();
    await t.enterText(find.byType(TextField), 'aaaabbbbccccdddd');
    await t.pumpAndSettle();
    await t.tap(find.text('激活'));
    await t.pumpAndSettle();

    expect(find.text('激活授权码'), findsOneWidget);
    expect(
        find.descendant(
            of: find.byType(AlertDialog),
            matching: find.text('激活未完成,请重试')),
        findsOneWidget);
    expect(find.text('激活成功,核心参数将由服务器按任务下发'), findsNothing);

    c.activateResponse = const CardkeyStatus(
        true, 'AAAA-****-****-DDDD', 'ab12-cd34-ef56-7890', 0, 0, 4, 'active');
    await t.tap(find.text('激活'));
    await t.pumpAndSettle(const Duration(milliseconds: 50));

    expect(find.text('激活授权码'), findsNothing);
    expect(find.text('激活成功,核心参数将由服务器按任务下发'), findsOneWidget);
    expect(st.cardkey.isActive, isTrue);
    await t.pump(const Duration(seconds: 3));
    await t.pumpAndSettle();
  });

  testWidgets('授权卡:激活与未激活外框等高', (t) async {
    final st = AppState(_FakeClient());
    addTearDown(st.dispose);
    Future<Size> measure() async {
      await t.pumpWidget(MaterialApp(
        theme: buildAppTheme(),
        home: Scaffold(
            body: Align(
                alignment: Alignment.topLeft,
                child: SizedBox(width: 236, child: LicenseCard(state: st)))),
      ));
      await t.pumpAndSettle();
      return t.getSize(find.byType(LicenseCard));
    }

    final inactiveSize = await measure();
    st.cardkey = const CardkeyStatus(
        true, 'AAAA-BBBB-CCCC-DDDD', 'ab12-cd34-ef56-7890', 1756800000, 1893456000, 4);
    final activeSize = await measure();
    expect(activeSize, inactiveSize);
  });

  testWidgets('授权卡几何冻结，渐变随六套主题派生', (t) async {
    final st = AppState(_FakeClient());
    addTearDown(st.dispose);
    Size? baseline;
    final palettes = <String>{};
    for (final brightness in Brightness.values) {
      for (final color in ThemeColor.values) {
        await t.pumpWidget(MaterialApp(
          theme: buildAppTheme(color),
          darkTheme: buildAppDarkTheme(color),
          themeMode: brightness == Brightness.dark ? ThemeMode.dark : ThemeMode.light,
          home: Scaffold(
            body: Align(
              alignment: Alignment.topLeft,
              child: SizedBox(width: 236, child: LicenseCard(state: st)),
            ),
          ),
        ));
        await t.pumpAndSettle();

        final finder = find.byType(LicenseCard);
        final size = t.getSize(finder);
        baseline ??= size;
        expect(size, baseline);
        final container = t.widget<Container>(
          find.descendant(of: finder, matching: find.byType(Container)).first,
        );
        expect(container.padding, const EdgeInsets.all(14));
        final decoration = container.decoration! as BoxDecoration;
        expect(decoration.borderRadius, BorderRadius.circular(10));
        expect((decoration.border! as Border).top.width, 1.4);
        final gradient = decoration.gradient! as LinearGradient;
        expect(gradient.begin, Alignment.topLeft);
        expect(gradient.end, Alignment.bottomRight);
        final tokens = Theme.of(t.element(finder)).extension<AppTokens>()!;
        expect(gradient.colors, [
          Color.lerp(tokens.surface, tokens.primarySoft, .60)!,
          Color.lerp(tokens.surface, tokens.accent1Soft, .90)!,
        ]);
        expect(t.widget<Text>(find.textContaining('机器码 ')).style?.color, tokens.dim);
        palettes.add(gradient.colors.join('|'));
        expect(t.takeException(), isNull);
      }
    }
    // 写死颜色同样能满足上面的逐主题断言,这里确保六套主题真的各不相同
    expect(palettes.length, 6);
  });
}
