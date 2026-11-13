import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_dev_client/deps_check.dart';
import 'package:fengshen_dev_client/modes/ai/app_shell.dart' as ai;
import 'package:fengshen_dev_client/modes/ai/app_state.dart' as ai_state;
import 'package:fengshen_dev_client/modes/ai/engine_client.dart' as ai_engine;
import 'package:fengshen_dev_client/modes/traditional/app_shell.dart'
    as traditional;
import 'package:fengshen_dev_client/modes/traditional/app_state.dart'
    as traditional_state;
import 'package:fengshen_dev_client/modes/traditional/engine_client.dart'
    as traditional_engine;
import 'package:fengshen_dev_client/theme.dart';
import 'package:fengshen_dev_client/work_mode.dart';

Future<void> exerciseResponsiveShell(
  WidgetTester tester,
  Widget Function(ValueChanged<String> onNav) buildShell,
) async {
  tester.view.devicePixelRatio = 1;
  tester.view.physicalSize = const Size(899, 700);
  addTearDown(tester.view.resetDevicePixelRatio);
  addTearDown(tester.view.resetPhysicalSize);

  String? selected;
  await tester.pumpWidget(MaterialApp(
    theme: buildAppTheme(),
    home: buildShell((id) => selected = id),
  ));
  await tester.pumpAndSettle();
  expect(find.byType(AppBar), findsOneWidget);
  expect(find.text('峰神引擎-挂载生成器'), findsOneWidget);
  expect(find.text('开发版 v${traditional.kAppVersion}'), findsOneWidget);
  expect(find.byKey(const Key('theme-color-capsule')), findsOneWidget);
  expect(find.byKey(const Key('work-mode-capsule')), findsOneWidget);
  expect(find.byKey(const Key('deps-check-capsule')), findsOneWidget);
  expect(
    tester.getTopRight(find.byKey(const Key('theme-color-capsule'))).dx,
    lessThan(tester.getTopLeft(find.byKey(const Key('deps-check-capsule'))).dx),
  );
  expect(
    tester.getTopRight(find.byKey(const Key('deps-check-capsule'))).dx,
    lessThan(tester.getTopLeft(find.byKey(const Key('work-mode-capsule'))).dx),
  );
  expect(find.text('运行'), findsNothing);
  expect(tester.takeException(), isNull);

  await tester.tap(find.byIcon(Icons.menu));
  await tester.pumpAndSettle();
  expect(find.byType(Drawer), findsOneWidget);
  expect(tester.getSize(find.byType(Drawer)).width, 236);
  final drawer = find.byType(Drawer);
  final brandTitle = tester.widget<Text>(find.descendant(
    of: drawer,
    matching: find.text('挂载生成器'),
  ));
  expect(brandTitle.style?.fontSize, 20);
  expect(brandTitle.style?.fontWeight, FontWeight.w700);
  expect(brandTitle.style?.letterSpacing, 0.2);
  final brandMeta = tester.widget<Text>(find.descendant(
    of: drawer,
    matching: find.text('开发版 v${traditional.kAppVersion}'),
  ));
  expect(brandMeta.style?.fontSize, 13);
  expect(brandMeta.style?.fontWeight, FontWeight.w400);
  expect(brandMeta.style?.letterSpacing, 0.2);
  expect(find.text('运行'), findsOneWidget);

  await tester.tap(find.text('运行'));
  await tester.pumpAndSettle();
  expect(selected, 'run');
  expect(find.text('运行'), findsNothing);
  expect(tester.takeException(), isNull);

  tester.view.physicalSize = const Size(900, 700);
  await tester.pumpAndSettle();
  expect(find.byType(AppBar), findsNothing);
  expect(find.byType(Drawer), findsNothing);
  expect(find.text('运行'), findsOneWidget);
  expect(tester.takeException(), isNull);

  tester.view.physicalSize = const Size(1440, 900);
  await tester.pumpAndSettle();
  expect(find.byType(AppBar), findsNothing);
  expect(find.text('运行'), findsOneWidget);
  expect(tester.takeException(), isNull);

  tester.view.physicalSize = const Size(899, 700);
  await tester.pumpAndSettle();
  expect(find.byType(AppBar), findsOneWidget);
  expect(find.text('运行'), findsNothing);
  expect(tester.takeException(), isNull);
}

void main() {
  testWidgets('传统模式:900 断点、Drawer 导航与跨断点实时切换', (tester) async {
    final state = traditional_state.AppState(traditional_engine.EngineClient());
    addTearDown(state.dispose);
    await exerciseResponsiveShell(
      tester,
      (onNav) => traditional.AppShell(
        state: state,
        currentNav: 'tasks',
        onNav: onNav,
        workMode: WorkMode.traditional,
        onSwitchWorkMode: (_) async => null,
        onCheckDeps: (_) => Stream<DepsFrame>.empty(),
        child: const SizedBox.expand(),
      ),
    );
  });

  testWidgets('AI 模式:900 断点、Drawer 导航与跨断点实时切换', (tester) async {
    final state = ai_state.AppState(
      ai_engine.EngineClient(),
      enablePolling: false,
    );
    addTearDown(state.dispose);
    await exerciseResponsiveShell(
      tester,
      (onNav) => ai.AppShell(
        state: state,
        currentNav: 'tasks',
        onNav: onNav,
        workMode: WorkMode.ai,
        onSwitchWorkMode: (_) async => null,
        onCheckDeps: (_) => Stream<DepsFrame>.empty(),
        child: const SizedBox.expand(),
      ),
    );
  });
}
