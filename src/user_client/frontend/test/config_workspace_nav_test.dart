import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_user_client/modes/traditional/app_state.dart';
import 'package:fengshen_user_client/modes/traditional/engine_client.dart';
import 'package:fengshen_user_client/modes/traditional/models.dart';
import 'package:fengshen_user_client/modes/traditional/pages/config_page.dart';
import 'package:fengshen_user_client/theme.dart';

class _NoNetworkClient extends EngineClient {
  int highlightReads = 0;
  int highlightWrites = 0;

  @override
  Future<HighlightConfigResponse> highlightConfig() async {
    highlightReads++;
    throw StateError('裁剪页不应读取高光模型配置');
  }

  @override
  Future<HighlightConfigResponse> putHighlightConfig(
    HighlightConfig config, {
    String apiKey = '',
    String localVisionApiKey = '',
  }) async {
    highlightWrites++;
    throw StateError('裁剪页不应保存高光模型配置');
  }

  @override
  Future<void> putConfig(Map<String, dynamic> config) async {}
  @override
  Future<List<String>> fonts() async => [];
}

void main() {
  for (final width in [800.0, 1400.0]) {
    testWidgets('用户版裁剪页不显示或读写高光模型配置（宽度 $width）', (t) async {
      t.view.physicalSize = Size(width, 900);
      t.view.devicePixelRatio = 1;
      addTearDown(t.view.resetPhysicalSize);
      addTearDown(t.view.resetDevicePixelRatio);
      final client = _NoNetworkClient();
      final state = AppState(client);
      addTearDown(state.dispose);
      final page = configPages.firstWhere((p) => p.navId == 'clip');
      await t.pumpWidget(MaterialApp(
        theme: buildAppTheme(),
        home: Scaffold(body: ConfigPageView(state: state, page: page)),
      ));
      await t.pumpAndSettle();

      final body = find.byKey(const ValueKey('config-body-clip'));
      expect(body, findsOneWidget);
      for (final group in page.groups) {
        expect(find.byKey(Key('config-group-toggle-${group.title}')), findsOneWidget);
      }
      final scrollable = find.descendant(
        of: body,
        matching: find.byWidgetPredicate(
          (widget) => widget is Scrollable && widget.axisDirection == AxisDirection.down,
        ),
      ).first;
      final position = t.state<ScrollableState>(scrollable).position;
      position.jumpTo(position.maxScrollExtent);
      await t.pumpAndSettle();
      for (final label in [
        '高光模型',
        '打开模型中心',
        '本地 Whisper 转写',
        'Whisper CLI 路径',
        'Whisper 模型路径',
        'VAD 模型路径（可选）',
      ]) {
        expect(find.text(label), findsNothing);
      }
      expect(client.highlightReads, 0);
      expect(client.highlightWrites, 0);
      expect(t.takeException(), isNull);
    });
  }

  testWidgets('用户版导航卡只列当前页分块且点击可定位', (t) async {
    t.view.physicalSize = const Size(1400, 900);
    t.view.devicePixelRatio = 1;
    addTearDown(t.view.resetPhysicalSize);
    addTearDown(t.view.resetDevicePixelRatio);
    final state = AppState(_NoNetworkClient());
    addTearDown(state.dispose);
    final page = configPages.firstWhere((p) => p.navId == 'clip');
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: ConfigPageView(state: state, page: page)),
    ));
    await t.pump();

    expect(find.text('导航'), findsOneWidget);
    for (final group in page.groups) {
      expect(
        find.byKey(ValueKey('config-group-nav-${page.navId}-${group.title}')),
        findsOneWidget,
      );
    }
    expect(find.text('蒙版'), findsNothing);
    final navCard = find.ancestor(
      of: find.text('导航'),
      matching: find.byType(Card),
    );
    expect(t.getSize(navCard.first).height, lessThan(220));

    await t.tap(find.byKey(
      ValueKey('config-group-nav-${page.navId}-${page.groups[1].title}'),
    ));
    await t.pumpAndSettle();
    expect(t.takeException(), isNull);
  });

  testWidgets('用户版导航卡可隐藏并恢复', (t) async {
    t.view.physicalSize = const Size(1400, 900);
    t.view.devicePixelRatio = 1;
    addTearDown(t.view.resetPhysicalSize);
    addTearDown(t.view.resetDevicePixelRatio);
    final state = AppState(_NoNetworkClient());
    addTearDown(state.dispose);
    final page = configPages.firstWhere((p) => p.navId == 'clip');
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: ConfigPageView(state: state, page: page)),
    ));
    await t.pump();

    final groupNav = find.byKey(
      ValueKey('config-group-nav-${page.navId}-${page.groups[1].title}'),
    );
    await t.tap(find.byKey(const Key('config-navigation-toggle')));
    await t.pump();
    expect(groupNav, findsNothing);
    await t.tap(find.byKey(const Key('config-navigation-toggle')));
    await t.pump();
    expect(groupNav, findsOneWidget);
  });

  testWidgets('用户版导航互斥展开、卡头折叠动画且保留编辑状态', (t) async {
    t.view.physicalSize = const Size(1400, 900);
    t.view.devicePixelRatio = 1;
    addTearDown(t.view.resetPhysicalSize);
    addTearDown(t.view.resetDevicePixelRatio);
    final state = AppState(_NoNetworkClient());
    addTearDown(state.dispose);
    final page = configPages.firstWhere((p) => p.navId == 'clip');
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: ConfigPageView(state: state, page: page)),
    ));
    await t.pump();

    final first = page.groups[0];
    final second = page.groups[1];
    final firstBody = find.byKey(Key('config-group-body-${first.title}'));
    final secondBody = find.byKey(Key('config-group-body-${second.title}'));
    final firstToggle = find.byKey(Key('config-group-toggle-${first.title}'));
    final firstNav = find.byKey(
      ValueKey('config-group-nav-${page.navId}-${first.title}'),
    );
    final secondNav = find.byKey(
      ValueKey('config-group-nav-${page.navId}-${second.title}'),
    );

    final context = t.element(firstNav);
    expect(
      t.widget<Icon>(find.descendant(
        of: firstNav,
        matching: find.byIcon(kGroupIcons[first.title]!),
      )).color,
      context.tokens.accent(AppAccent.primary).ink,
    );
    expect(
      t.widget<Icon>(find.descendant(
        of: secondNav,
        matching: find.byIcon(kGroupIcons[second.title]!),
      )).color,
      context.tokens.accent(AppAccent.info).ink,
    );

    final input = find.descendant(
      of: firstBody,
      matching: find.byType(TextField),
    ).first;
    await t.enterText(input, '12');
    await t.pump();
    final expandedHeight = t.getSize(firstBody).height;
    await t.tap(firstToggle);
    await t.pump();
    await t.pump(const Duration(milliseconds: 120));
    expect(t.getSize(firstBody).height, greaterThan(0));
    expect(t.getSize(firstBody).height, lessThan(expandedHeight));
    expect(t.widget<AnimatedAlign>(firstBody).heightFactor, 0);
    await t.pumpAndSettle();
    expect(t.getSize(firstBody).height, 0);
    expect(t.widget<TextField>(input).controller!.text, '12');

    await t.tap(firstNav);
    await t.pumpAndSettle();
    expect(t.widget<AnimatedAlign>(firstBody).heightFactor, 1);
    expect(t.widget<AnimatedAlign>(secondBody).heightFactor, 0);
    expect(t.widget<TextField>(input).controller!.text, '12');

    await t.tap(secondNav);
    await t.pumpAndSettle();
    expect(t.widget<AnimatedAlign>(firstBody).heightFactor, 0);
    expect(t.widget<AnimatedAlign>(secondBody).heightFactor, 1);

    await t.ensureVisible(firstToggle);
    await t.pumpAndSettle();
    await t.tap(firstToggle);
    await t.pumpAndSettle();
    expect(t.widget<AnimatedAlign>(firstBody).heightFactor, 1);
    expect(t.widget<AnimatedAlign>(secondBody).heightFactor, 0);
    expect(t.takeException(), isNull);
  });

  testWidgets('用户版剪辑页导航分取段/拼接两簇', (t) async {
    t.view.physicalSize = const Size(1400, 900);
    t.view.devicePixelRatio = 1;
    addTearDown(t.view.resetPhysicalSize);
    addTearDown(t.view.resetDevicePixelRatio);
    final state = AppState(_NoNetworkClient());
    addTearDown(state.dispose);
    final page = configPages.firstWhere((p) => p.navId == 'clip');
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: ConfigPageView(state: state, page: page)),
    ));
    await t.pump();

    expect(find.text('剪辑'), findsOneWidget);
    expect(page.groups.map((g) => g.section), ['取段', '拼接']);
    final take = find.byKey(const ValueKey('config-nav-cluster-clip-取段'));
    final join = find.byKey(const ValueKey('config-nav-cluster-clip-拼接'));
    expect(take, findsOneWidget);
    expect(join, findsOneWidget);
    double top(String title) =>
        t.getTopLeft(find.byKey(ValueKey('config-group-nav-clip-$title'))).dy;
    expect(t.getTopLeft(take).dy, lessThan(top('裁剪')));
    expect(top('裁剪'), lessThan(t.getTopLeft(join).dy));
    expect(t.getTopLeft(join).dy, lessThan(top('片头片尾拼接')));
    expect(t.takeException(), isNull);
  });
}
