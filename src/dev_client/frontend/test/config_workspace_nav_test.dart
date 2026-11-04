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
  Future<void> pumpWide(WidgetTester t, {ValueChanged<String>? onNavigate,
      ConfigPage? page}) async {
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
          onNavigate: onNavigate,
        ),
      ),
    ));
    await t.pump();
  }

  testWidgets('宽窗口:页内导航卡列出全部配置页且点击回调 onNavigate', (t) async {
    final navigated = <String>[];
    await pumpWide(t, onNavigate: navigated.add);
    expect(find.byKey(const Key('config-navigation-toggle')), findsOneWidget);
    for (final p in configPages) {
      expect(find.text(p.title), findsWidgets);
    }
    await t.tap(find.text(configPages[1].title).first);
    await t.pump();
    expect(navigated, [configPages[1].navId]);
  });

  testWidgets('隐藏按钮:收起后导航卡消失,再点恢复', (t) async {
    await pumpWide(t);
    final toggle = find.byKey(const Key('config-navigation-toggle'));
    expect(toggle, findsOneWidget);
    expect(find.text(configPages[1].title), findsWidgets);
    await t.tap(toggle);
    await t.pump();
    expect(find.text(configPages[1].title), findsNothing);
    await t.tap(find.byKey(const Key('config-navigation-toggle')));
    await t.pump();
    expect(find.text(configPages[1].title), findsWidgets);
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
    expect(find.text(configPages[1].title), findsNothing);
  });

  testWidgets('每个配置区块卡头带独立图标', (t) async {
    await pumpWide(t);
    final page = configPages.first;
    for (final g in page.groups) {
      expect(find.byIcon(kGroupIcons[g.title]!), findsOneWidget,
          reason: g.title);
    }
  });
}
