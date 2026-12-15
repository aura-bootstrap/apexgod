import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_dev_client/modes/traditional/app_shell.dart';
import 'package:fengshen_dev_client/modes/traditional/app_state.dart';
import 'package:fengshen_dev_client/modes/traditional/engine_client.dart';
import 'package:fengshen_dev_client/modes/traditional/models.dart';
import 'package:fengshen_dev_client/modes/traditional/pages/config_page.dart';
import 'package:fengshen_dev_client/theme.dart';
import 'package:fengshen_dev_client/work_mode.dart';

class _NoNetworkClient extends EngineClient {
  @override
  Future<int?> putConfig(Map<String, dynamic> config, {int? baseVersion}) async =>
      null;
  @override
  Future<List<String>> fonts() async => [];
}

String _id(ConfigPage page, int index) => '${page.navId}-$index';
Finder _nav(String id) => find.byKey(Key('config-section-nav-$id'));
Finder _card(String id) => find.byKey(Key('config-section-$id'));
Finder _body(String id) => find.byKey(Key('config-section-body-$id'));
Finder _toggle(String id) => find.byKey(Key('config-section-toggle-$id'));

Rect _viewportOf(WidgetTester t, String id) => t.getRect(find.ancestor(
      of: _card(id),
      matching: find.byType(SingleChildScrollView),
    ));

ScrollPosition _positionOf(WidgetTester t, String id) {
  final scrollable = find.descendant(
    of: find.ancestor(of: _card(id), matching: find.byType(SingleChildScrollView)),
    matching: find.byWidgetPredicate(
      (widget) => widget is Scrollable && widget.axisDirection == AxisDirection.down,
    ),
  );
  return t.state<ScrollableState>(scrollable.first).position;
}

void main() {
  test('配置导航仅含当前原始 id,不再提供旧剪辑重定向', () {
    final ids = navConfig.map((item) => item.id).toList();
    expect(ids, [
      'master', 'highlight', 'subtitle', 'dedup', 'overlay', 'encoding', 'spec', 'concurrency', 'versions',
    ]);
    expect(ids, isNot(contains('clip')));
    expect(ids, isNot(contains('v2:clip')));
    expect(ids, contains('master'));
    expect(ids, isNot(contains('v2:master')));
    expect(ids, contains('subtitle'), reason: '字幕使用独立配置页与侧栏入口');
  });

  testWidgets('外壳按原始 id 导航,未知 nav 回落任务标题', (t) async {
    t.view.physicalSize = const Size(700, 900);
    t.view.devicePixelRatio = 1;
    addTearDown(t.view.resetPhysicalSize);
    addTearDown(t.view.resetDevicePixelRatio);
    final state = AppState(_NoNetworkClient());
    addTearDown(state.dispose);
    String? selected;

    Widget shell(String currentNav) => MaterialApp(
          theme: buildAppTheme(),
          home: AppShell(
            state: state,
            currentNav: currentNav,
            onNav: (id) => selected = id,
            workMode: WorkMode.traditional,
            onSwitchWorkMode: (_) async => null,
            child: const SizedBox.expand(),
          ),
        );

    await t.pumpWidget(shell('master'));
    await t.pump();
    final masterBar = t.widget<AppBar>(find.byType(AppBar));
    expect((masterBar.title as Text).data, '前段');

    await t.tap(find.byIcon(Icons.menu));
    await t.pumpAndSettle();
    await t.tap(find.descendant(
      of: find.byType(Drawer),
      matching: find.text('去重'),
    ));
    await t.pumpAndSettle();
    expect(selected, 'dedup');

    await t.pumpWidget(shell('unknown-nav'));
    await t.pump();
    final fallbackBar = t.widget<AppBar>(find.byType(AppBar));
    expect((fallbackBar.title as Text).data, '任务');
    expect(t.takeException(), isNull);
  });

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

  testWidgets('独立字幕页与用户版同为九叶四分组，侧栏提供 subtitle 顶级入口', (t) async {
    final page = configPages.singleWhere((p) => p.navId == 'subtitle');
    await pumpWide(t, page: page);
    for (final title in const ['处理模式', '检测与修复', '台词文本', '字幕样式']) {
      expect(find.text(title), findsWidgets);
    }
    expect(find.text('字幕输出'), findsNothing);
    expect(page.groups.expand((group) => group.fields).map((field) => field.key), [
      'subtitle.processing.mode',
      'subtitle.detection.inpaint_mode',
      'subtitle.detection.ocr_model',
      'subtitle.text.conversion',
      'subtitle.text.rewrite',
      'subtitle.style.override_font',
      'subtitle.style.font_file',
      'subtitle.style.auto_fit_font_size',
      'subtitle.style.font_size',
    ]);
    for (final (index, _) in page.groups.indexed) {
      expect(_nav(_id(page, index)), findsOneWidget);
    }
    expect(navConfig.map((item) => item.id), contains('subtitle'));
    expect(find.text('subtitle.processing.mode'), findsNothing, reason: 'UI 标签不得平铺 JSON 键');
    expect(t.takeException(), isNull);
  });

  testWidgets('宽窗口:导航卡只列当前页分块且点击可定位', (t) async {
    await pumpWide(t);
    final page = configPages.first;
    expect(find.byKey(const Key('config-navigation-toggle')), findsOneWidget);
    expect(find.text('导航'), findsOneWidget);
    for (final (i, _) in page.groups.indexed) {
      expect(_nav(_id(page, i)), findsOneWidget);
    }
    expect(find.text(configPages[1].title), findsNothing);

    final navCard = find.ancestor(
      of: find.text('导航'),
      matching: find.byType(Card),
    );
    expect(t.getSize(navCard.first).height, lessThan(420));

    await t.tap(_nav(_id(page, 1)));
    await t.pumpAndSettle();
    expect(t.takeException(), isNull);
  });

  testWidgets('隐藏按钮:收起后导航卡消失,再点恢复', (t) async {
    await pumpWide(t);
    final page = configPages.first;
    final groupNav = _nav(_id(page, 1));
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

  testWidgets('窄窗口:导航改紧凑平铺,隐藏按钮仍在且可收起', (t) async {
    t.view.physicalSize = const Size(700, 900);
    t.view.devicePixelRatio = 1;
    addTearDown(t.view.resetPhysicalSize);
    addTearDown(t.view.resetDevicePixelRatio);
    final state = AppState(_NoNetworkClient());
    addTearDown(state.dispose);
    final page = configPages.first;
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: ConfigPageView(state: state, page: page)),
    ));
    await t.pump();
    expect(find.text('导航'), findsOneWidget);
    expect(_nav(_id(page, 0)), findsOneWidget);
    final toggle = find.byKey(const Key('config-navigation-toggle'));
    expect(toggle, findsOneWidget);
    await t.tap(toggle);
    await t.pump();
    expect(_nav(_id(page, 0)), findsNothing);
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
    final firstId = _id(page, 0);
    final secondId = _id(page, 1);
    final firstBody = _body(firstId);
    final secondBody = _body(secondId);
    final firstToggle = _toggle(firstId);
    final firstNav = _nav(firstId);
    final secondNav = _nav(secondId);

    final context = t.element(firstNav);
    expect(
      t.widget<Icon>(find.descendant(
        of: firstNav,
        matching: find.byIcon(kGroupIcons[page.groups[0].title]!),
      )).color,
      context.tokens.accent(AppAccent.slot0).ink,
    );
    expect(
      t.widget<Icon>(find.descendant(
        of: secondNav,
        matching: find.byIcon(kGroupIcons[page.groups[1].title]!),
      )).color,
      context.tokens.accent(AppAccent.slot1).ink,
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

  testWidgets('前段页导航不渲染取段/拼接分栏,七组按迁移顺序排布', (t) async {
    final page = configPages.singleWhere((p) => p.navId == 'master');
    await pumpWide(t, page: page);
    expect(find.text('前段'), findsOneWidget);
    expect(page.groups, hasLength(7));

    expect(find.byKey(const ValueKey('config-nav-cluster-取段')), findsNothing);
    expect(find.byKey(const ValueKey('config-nav-cluster-拼接')), findsNothing);
    expect(_clusterLabels(), findsNothing);

    double top(String title) {
      final i = page.groups.indexWhere((g) => g.title == title);
      return t.getTopLeft(_nav(_id(page, i))).dy;
    }

    expect(top('拼接'), lessThan(top('重叠检测')));
    expect(top('重叠检测'), lessThan(top('裁剪')));
    expect(top('裁剪'), lessThan(top('镜头吸附')));
    expect(top('镜头吸附'), lessThan(top('帧缺陷避开')));
    expect(top('帧缺陷避开'), lessThan(top('片头片尾拼接')));
    expect(top('片头片尾拼接'), lessThan(top('段间转场')));
    expect(t.takeException(), isNull);
  });

  testWidgets('未声明分栏的配置页不渲染分栏头', (t) async {
    final page = configPages.singleWhere((p) => p.navId == 'dedup');
    await pumpWide(t, page: page);
    expect(page.groups.every((g) => g.section.isEmpty), isTrue);
    expect(_clusterLabels(), findsNothing);
  });

  testWidgets('声明取段/拼接分栏也只渲染功能入口', (t) async {
    await pumpWide(
      t,
      page: const ConfigPage('mixed', '混排', '带分栏声明的混排', [
        FieldGroup('裁剪', '', [], section: '取段'),
        FieldGroup('片头片尾拼接', '', [], section: '拼接'),
        FieldGroup('段间转场', '', [], section: '拼接'),
      ]),
    );
    expect(find.byKey(const ValueKey('config-nav-cluster-取段')), findsNothing);
    expect(find.byKey(const ValueKey('config-nav-cluster-拼接')), findsNothing);
    expect(_clusterLabels(), findsNothing);
    expect(_nav('mixed-0'), findsOneWidget);
    expect(_nav('mixed-1'), findsOneWidget);
    expect(_nav('mixed-2'), findsOneWidget);
    expect(t.takeException(), isNull);
  });

  testWidgets('导航跳转把目标分组顶到视口顶部,不落在折叠动画中途算出的旧位置', (t) async {
    final page = _tallPage();
    await _pumpPage(t, page);
    final id = _id(page, 4);
    await t.tap(_nav(id));
    await t.pumpAndSettle();
    expect(_card(id).top(t), closeTo(_viewportOf(t, id).top, 40));
    expect(t.takeException(), isNull);
  });

  testWidgets('滚到底后点第一项仍能定位:远处分组不得静默失败', (t) async {
    final page = _tallPage();
    await _pumpPage(t, page);
    final lastId = _id(page, page.groups.length - 1);
    final position = _positionOf(t, lastId);
    position.jumpTo(position.maxScrollExtent);
    await t.pumpAndSettle();

    final firstId = _id(page, 0);
    await t.tap(_nav(firstId));
    await t.pumpAndSettle();
    expect(_card(firstId).top(t), closeTo(_viewportOf(t, firstId).top, 40));
    expect(t.takeException(), isNull);
  });
}

extension on Finder {
  double top(WidgetTester t) => t.getRect(this).top;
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

Finder _clusterLabels() => find.byWidgetPredicate((widget) {
      final key = widget.key;
      return key is ValueKey<String> &&
          key.value.startsWith('config-nav-cluster-');
    });