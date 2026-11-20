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
      final page = configPages.firstWhere((p) => p.navId == 'master');
      await t.pumpWidget(MaterialApp(
        theme: buildAppTheme(),
        home: Scaffold(body: ConfigPageView(state: state, page: page)),
      ));
      await t.pumpAndSettle();

      final body = find.byKey(const ValueKey('config-body-master'));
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

  testWidgets('前段组级托管不被页级提前返回阻断,六叶仍可编辑', (t) async {
    t.view.physicalSize = const Size(1400, 900);
    t.view.devicePixelRatio = 1;
    addTearDown(t.view.resetPhysicalSize);
    addTearDown(t.view.resetDevicePixelRatio);
    final state = AppState(_NoNetworkClient());
    addTearDown(state.dispose);
    final page = configPages.singleWhere((p) => p.navId == 'master');
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: ConfigPageView(state: state, page: page)),
    ));
    await t.pumpAndSettle();

    expect(page.serverManaged, isFalse);
    expect(find.textContaining('核心参数为只读'), findsNothing);
    final assembly = find.byKey(const Key('config-group-body-拼接'));
    final overlap = find.byKey(const Key('config-group-body-重叠检测'));
    final cropping = find.byKey(const Key('config-group-body-裁剪'));
    final bookends = find.byKey(const Key('config-group-body-片头片尾拼接'));
    for (final managed in [assembly, overlap]) {
      expect(find.descendant(of: managed, matching: find.byType(TextField)),
          findsNothing);
      expect(find.descendant(of: managed, matching: find.byType(Switch)),
          findsNothing);
    }
    expect(find.descendant(of: cropping, matching: find.byType(Switch)),
        findsOneWidget);
    expect(find.descendant(of: cropping, matching: find.byType(RangeSlider)),
        findsOneWidget);
    expect(find.descendant(of: bookends, matching: find.byType(Switch)),
        findsNWidgets(2));
    expect(find.text('拼接目标长度(秒)'), findsOneWidget);
    expect(find.text('检测窗口(秒)'), findsOneWidget);
    expect(t.takeException(), isNull);
  });

  testWidgets('用户版导航卡只列可编辑分块且点击可定位', (t) async {
    t.view.physicalSize = const Size(1400, 900);
    t.view.devicePixelRatio = 1;
    addTearDown(t.view.resetPhysicalSize);
    addTearDown(t.view.resetDevicePixelRatio);
    final state = AppState(_NoNetworkClient());
    addTearDown(state.dispose);
    final page = configPages.firstWhere((p) => p.navId == 'master');
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: ConfigPageView(state: state, page: page)),
    ));
    await t.pump();

    expect(find.text('导航'), findsOneWidget);
    final visibleGroups = page.groups
        .where((group) => group.title != '拼接' && group.title != '重叠检测')
        .toList();
    for (final group in visibleGroups) {
      expect(
        find.byKey(ValueKey('config-group-nav-${page.navId}-${group.title}')),
        findsOneWidget,
      );
    }
    for (final title in ['拼接', '重叠检测']) {
      expect(
        find.byKey(ValueKey('config-group-nav-${page.navId}-$title')),
        findsNothing,
      );
    }
    expect(find.text('蒙版'), findsNothing);
    final navCard = find.ancestor(
      of: find.text('导航'),
      matching: find.byType(Card),
    );
    expect(t.getSize(navCard.first).height, lessThan(220));

    await t.tap(find.byKey(
      ValueKey('config-group-nav-${page.navId}-${visibleGroups[1].title}'),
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
    final page = configPages.firstWhere((p) => p.navId == 'master');
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: ConfigPageView(state: state, page: page)),
    ));
    await t.pump();

    final groupNav = find.byKey(
      const ValueKey('config-group-nav-master-裁剪'),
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
    final page = configPages.firstWhere((p) => p.navId == 'master');
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: ConfigPageView(state: state, page: page)),
    ));
    await t.pump();

    final first = page.groups[2];
    final second = page.groups[3];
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
      context.tokens.accent(AppAccent.warning).ink,
    );
    expect(
      t.widget<Icon>(find.descendant(
        of: secondNav,
        matching: find.byIcon(kGroupIcons[second.title]!),
      )).color,
      context.tokens.accent(AppAccent.violet).ink,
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

  testWidgets('用户版前段导航不渲染取段/拼接分栏', (t) async {
    t.view.physicalSize = const Size(1400, 900);
    t.view.devicePixelRatio = 1;
    addTearDown(t.view.resetPhysicalSize);
    addTearDown(t.view.resetDevicePixelRatio);
    final state = AppState(_NoNetworkClient());
    addTearDown(state.dispose);
    final page = configPages.firstWhere((p) => p.navId == 'master');
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: ConfigPageView(state: state, page: page)),
    ));
    await t.pump();

    expect(find.text('前段'), findsOneWidget);
    expect(find.text('剪辑'), findsNothing);
    // 声明层保留分栏语义,渲染层始终平铺。
    expect(page.groups.map((g) => g.section), ['', '', '取段', '拼接']);
    expect(
        find.byKey(const ValueKey('config-nav-cluster-master-取段')), findsNothing);
    expect(
        find.byKey(const ValueKey('config-nav-cluster-master-拼接')), findsNothing);
    double top(String title) =>
        t.getTopLeft(find.byKey(ValueKey('config-group-nav-master-$title'))).dy;
    expect(top('裁剪'), lessThan(top('片头片尾拼接')));
    expect(t.takeException(), isNull);
  });

  testWidgets('用户版导航跳转把目标分组顶到视口顶部,不落在折叠动画中途算出的旧位置', (t) async {
    final page = _tallPage();
    await _pumpPage(t, page);
    final target = page.groups[4].title;
    await t.tap(find.byKey(ValueKey('config-group-nav-${page.navId}-$target')));
    await t.pumpAndSettle();
    expect(
      _cardTop(t, target),
      closeTo(_viewportTop(t, page.navId, target), 40),
    );
    expect(t.takeException(), isNull);
  });

  testWidgets('用户版滚到底后点第一项仍能定位:远处分组不得静默失败', (t) async {
    final page = _tallPage();
    await _pumpPage(t, page);
    final scrollable = find
        .descendant(
          of: _body(page.navId),
          matching: find.byWidgetPredicate(
            (widget) =>
                widget is Scrollable && widget.axisDirection == AxisDirection.down,
          ),
        )
        .first;
    final position = t.state<ScrollableState>(scrollable).position;
    position.jumpTo(position.maxScrollExtent);
    await t.pumpAndSettle();

    final first = page.groups.first.title;
    await t.tap(find.byKey(ValueKey('config-group-nav-${page.navId}-$first')));
    await t.pumpAndSettle();
    expect(_cardTop(t, first), closeTo(_viewportTop(t, page.navId, first), 40));
    expect(t.takeException(), isNull);
  });
}

/// 12 组 × 18 字段:保证目标上下都有足够内容,落点不受「滚到底即到底」夹取影响。
ConfigPage _tallPage() => ConfigPage('navtest', '落点回归', '', [
      for (var g = 0; g < 12; g++)
        FieldGroup('区块 $g', '', [
          for (var f = 0; f < 18; f++)
            FieldDef('navtest.g$g.f$f', '字段 $f', FieldKind.integer),
        ]),
    ]);

Future<void> _pumpPage(WidgetTester t, ConfigPage page) async {
  t.view.physicalSize = const Size(1400, 900);
  t.view.devicePixelRatio = 1;
  addTearDown(t.view.resetPhysicalSize);
  addTearDown(t.view.resetDevicePixelRatio);
  final state = AppState(_NoNetworkClient());
  addTearDown(state.dispose);
  await t.pumpWidget(MaterialApp(
    theme: buildAppTheme(),
    home: Scaffold(body: ConfigPageView(state: state, page: page)),
  ));
  await t.pumpAndSettle();
}

Finder _body(String navId) => find.byKey(ValueKey('config-body-$navId'));

double _cardTop(WidgetTester t, String title) =>
    t.getRect(find.byKey(Key('config-group-toggle-$title'))).top;

double _viewportTop(WidgetTester t, String navId, String title) => t
    .getRect(find.ancestor(
      of: find.byKey(Key('config-group-toggle-$title')),
      matching: _body(navId),
    ))
    .top;
