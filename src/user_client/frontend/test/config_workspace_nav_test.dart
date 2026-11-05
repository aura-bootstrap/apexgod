import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_user_client/modes/traditional/app_state.dart';
import 'package:fengshen_user_client/modes/traditional/engine_client.dart';
import 'package:fengshen_user_client/modes/traditional/models.dart';
import 'package:fengshen_user_client/modes/traditional/pages/config_page.dart';
import 'package:fengshen_user_client/theme.dart';

class _NoNetworkClient extends EngineClient {
  @override
  Future<void> putConfig(Map<String, dynamic> config) async {}
  @override
  Future<List<String>> fonts() async => [];
}

void main() {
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
}
