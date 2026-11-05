import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_dev_client/modes/traditional/app_state.dart';
import 'package:fengshen_dev_client/modes/traditional/engine_client.dart';
import 'package:fengshen_dev_client/modes/traditional/models.dart';
import 'package:fengshen_dev_client/modes/traditional/pages/config_page.dart';
import 'package:fengshen_dev_client/theme.dart';

class _NoNetworkClient extends EngineClient {
  @override
  Future<void> putConfig(Map<String, dynamic> config) async {}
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
}
