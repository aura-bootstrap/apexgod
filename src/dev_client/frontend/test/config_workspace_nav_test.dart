import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_dev_client/modes/traditional/app_state.dart';
import 'package:fengshen_dev_client/modes/traditional/engine_client.dart';
import 'package:fengshen_dev_client/modes/traditional/models.dart';
import 'package:fengshen_dev_client/modes/traditional/pages/config_page.dart';
import 'package:fengshen_dev_client/theme.dart';

class _NoNetworkClient extends EngineClient {
  @override
  Future<int?> putConfig(Map<String, dynamic> config, {int? baseVersion}) async =>
      null;
  @override
  Future<List<String>> fonts() async => [];
}

void main() {
  Future<void> pumpWide(WidgetTester t, {ConfigPage? page}) async {
    t.view.physicalSize = const Size(1400, 900);
    t.view.devicePixelRatio = 1;
    addTearDown(t.view.resetPhysicalSize);
    addTearDown(t.view.resetDevicePixelRatio);
    final state = AppState(_NoNetworkClient());
    addTearDown(state.dispose);
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(
        body: ConfigPageView(
          state: state,
          page: page ?? configPages.first,
        ),
      ),
    ));
    await t.pump();
  }

  testWidgets('宽窗口:导航卡只列当前页分块且点击可定位', (t) async {
    await pumpWide(t);
    final page = configPages.first;
    expect(find.byKey(const Key('config-navigation-toggle')), findsOneWidget);
    expect(find.text('导航'), findsOneWidget);
    for (final group in page.groups) {
      expect(
        find.byKey(ValueKey('config-group-nav-${page.navId}-${group.title}')),
        findsOneWidget,
      );
    }
    expect(find.text(configPages[1].title), findsNothing);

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

  testWidgets('隐藏按钮:收起后导航卡消失,再点恢复', (t) async {
    await pumpWide(t);
    final page = configPages.first;
    final groupNav = find.byKey(
      ValueKey('config-group-nav-${page.navId}-${page.groups[1].title}'),
    );
    final toggle = find.byKey(const Key('config-navigation-toggle'));
    expect(toggle, findsOneWidget);
    expect(groupNav, findsOneWidget);
    await t.tap(toggle);
    await t.pump();
    expect(groupNav, findsNothing);
    await t.tap(find.byKey(const Key('config-navigation-toggle')));
    await t.pump();
    expect(groupNav, findsOneWidget);
  });

  testWidgets('窄窗口:不显示页内导航与隐藏按钮', (t) async {
    t.view.physicalSize = const Size(700, 900);
    t.view.devicePixelRatio = 1;
    addTearDown(t.view.resetPhysicalSize);
    addTearDown(t.view.resetDevicePixelRatio);
    final state = AppState(_NoNetworkClient());
    addTearDown(state.dispose);
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(
        body: ConfigPageView(state: state, page: configPages.first),
      ),
    ));
    await t.pump();
    expect(find.byKey(const Key('config-navigation-toggle')), findsNothing);
    expect(find.text('导航'), findsNothing);
  });

  testWidgets('每个配置区块在导航与卡头各带一个独立图标', (t) async {
    await pumpWide(t);
    final page = configPages.first;
    for (final g in page.groups) {
      expect(find.byIcon(kGroupIcons[g.title]!), findsNWidgets(2),
          reason: g.title);
    }
  });

  testWidgets('导航互斥展开、卡头折叠动画且保留编辑状态', (t) async {
    await pumpWide(t);
    final page = configPages.first;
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
    final editedValue = t.widget<TextField>(input).controller!.text;

    await t.tap(firstNav);
    await t.pumpAndSettle();
    expect(t.widget<AnimatedAlign>(firstBody).heightFactor, 1);
    expect(t.widget<AnimatedAlign>(secondBody).heightFactor, 0);
    expect(t.widget<TextField>(input).controller!.text, editedValue);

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

  testWidgets('剪辑页导航分取段/拼接两簇,簇内分组按序排在簇头之下', (t) async {
    final page = configPages.singleWhere((p) => p.navId == 'clip');
    await pumpWide(t, page: page);
    expect(find.text('剪辑'), findsOneWidget);

    final take = find.byKey(const ValueKey('config-nav-cluster-clip-取段'));
    final join = find.byKey(const ValueKey('config-nav-cluster-clip-拼接'));
    expect(take, findsOneWidget);
    expect(join, findsOneWidget);
    expect(_clusterLabels(), findsNWidgets(2));

    double top(String title) =>
        t.getTopLeft(find.byKey(ValueKey('config-group-nav-clip-$title'))).dy;
    expect(t.getTopLeft(take).dy, lessThan(top('裁剪')));
    expect(top('裁剪'), lessThan(top('镜头吸附')));
    expect(top('镜头吸附'), lessThan(top('帧缺陷避开')));
    expect(top('帧缺陷避开'), lessThan(t.getTopLeft(join).dy));
    expect(t.getTopLeft(join).dy, lessThan(top('片头片尾拼接')));
    expect(top('片头片尾拼接'), lessThan(top('段间转场')));
    expect(t.takeException(), isNull);
  });

  testWidgets('未声明簇的配置页不渲染簇头', (t) async {
    await pumpWide(t);
    expect(configPages.first.groups.every((g) => g.section.isEmpty), isTrue);
    expect(_clusterLabels(), findsNothing);
  });

  testWidgets('单项簇不出簇头,多项簇照常出', (t) async {
    await pumpWide(
      t,
      page: const ConfigPage('mixed', '混排', '单项簇与多项簇混排', [
        FieldGroup('裁剪', '', [], section: '取段'),
        FieldGroup('片头片尾拼接', '', [], section: '拼接'),
        FieldGroup('段间转场', '', [], section: '拼接'),
      ]),
    );
    expect(
        find.byKey(const ValueKey('config-nav-cluster-mixed-取段')), findsNothing);
    expect(
        find.byKey(const ValueKey('config-nav-cluster-mixed-拼接')), findsOneWidget);
    expect(_clusterLabels(), findsOneWidget);
    expect(t.takeException(), isNull);
  });

  testWidgets('导航跳转把目标分组顶到视口顶部,不落在折叠动画中途算出的旧位置', (t) async {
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

  testWidgets('滚到底后点第一项仍能定位:远处分组不得静默失败', (t) async {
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

Finder _clusterLabels() => find.byWidgetPredicate((widget) {
      final key = widget.key;
      return key is ValueKey<String> &&
          key.value.startsWith('config-nav-cluster-');
    });
