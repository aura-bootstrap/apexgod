import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_user_client/modes/traditional/app_shell.dart';
import 'package:fengshen_user_client/modes/traditional/app_state.dart';
import 'package:fengshen_user_client/modes/traditional/engine_client.dart';
import 'package:fengshen_user_client/theme.dart';
import 'package:fengshen_user_client/work_mode.dart';

void main() {
  Future<void> pumpShell(WidgetTester t, ThemeData theme) async {
    final state = AppState(EngineClient())
      ..ffmpegReady = true
      ..ffmpegPhase = 'ready'
      ..ffmpegInfo = 'ffmpeg 就绪(内置)'
      ..ffmpegCpuUsage = 25
      ..ffmpegGpuUsage = 62
      ..ffmpegMemUsage = 92;
    addTearDown(state.dispose);
    await t.pumpWidget(MaterialApp(
      theme: theme,
      home: AppShell(
        state: state,
        currentNav: 'tasks',
        onNav: (_) {},
        workMode: WorkMode.traditional,
        onSwitchWorkMode: (_) async => null,
        child: const SizedBox(),
      ),
    ));
    await t.pump();
    await t.pump(const Duration(milliseconds: 300));
  }

  final strip = find
      .ancestor(
        of: find.byKey(const ValueKey('usage-CPU')),
        matching: find.byType(Row),
      )
      .first;

  testWidgets('水银温度计监控浅色紫', (t) async {
    t.view.physicalSize = const Size(1440, 900);
    t.view.devicePixelRatio = 1;
    addTearDown(t.view.resetPhysicalSize);
    await pumpShell(t, buildAppTheme());
    await expectLater(
        strip, matchesGoldenFile('goldens/usage_monitor_light.png'));
  });

  testWidgets('水银温度计监控深色紫', (t) async {
    t.view.physicalSize = const Size(1440, 900);
    t.view.devicePixelRatio = 1;
    addTearDown(t.view.resetPhysicalSize);
    await pumpShell(t, buildAppDarkTheme());
    await expectLater(
        strip, matchesGoldenFile('goldens/usage_monitor_dark.png'));
  });

  testWidgets('水银温度计监控浅色绿', (t) async {
    t.view.physicalSize = const Size(1440, 900);
    t.view.devicePixelRatio = 1;
    addTearDown(t.view.resetPhysicalSize);
    await pumpShell(t, buildAppTheme(ThemeColor.green));
    await expectLater(
        strip, matchesGoldenFile('goldens/usage_monitor_green.png'));
  });

  testWidgets('水银温度计监控浅色蓝', (t) async {
    t.view.physicalSize = const Size(1440, 900);
    t.view.devicePixelRatio = 1;
    addTearDown(t.view.resetPhysicalSize);
    await pumpShell(t, buildAppTheme(ThemeColor.blue));
    await expectLater(
        strip, matchesGoldenFile('goldens/usage_monitor_blue.png'));
  });
}