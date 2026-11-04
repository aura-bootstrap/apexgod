import 'dart:io';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_user_client/modes/ai/app_shell.dart';
import 'package:fengshen_user_client/modes/ai/app_state.dart';
import 'package:fengshen_user_client/modes/ai/engine_client.dart';
import 'package:fengshen_user_client/modes/ai/pages/run_page.dart';
import 'package:fengshen_user_client/modes/ai/pages/tasks_page.dart';
import 'package:fengshen_user_client/theme.dart';
import 'package:fengshen_user_client/work_mode.dart';

/// 用户版整壳(标题栏+侧栏+授权卡+状态栏)+ 任务页 / 运行页 smoke 回归。
Future<void> _loadCjkFont() async {
  const candidates = [
    'C:/Windows/Fonts/simhei.ttf',
    'C:/Windows/Fonts/simkai.ttf',
    'C:/Windows/Fonts/simsun.ttc',
  ];
  for (final p in candidates) {
    final f = File(p);
    if (!f.existsSync()) continue;
    final bytes = f.readAsBytesSync();
    final loader = FontLoader('CJK')
      ..addFont(Future.value(ByteData.view(bytes.buffer)));
    try {
      await loader.load();
      return;
    } catch (_) {
      continue;
    }
  }
}

ThemeData _cjkTheme() {
  final t = buildAppTheme();
  return t.copyWith(
    textTheme: t.textTheme.apply(fontFamily: 'CJK'),
    primaryTextTheme: t.primaryTextTheme.apply(fontFamily: 'CJK'),
  );
}

void main() {
  testWidgets('整壳-任务页', (t) async {
    t.view.physicalSize = const Size(1440, 900);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final state = AppState(EngineClient());
    await _loadCjkFont();
    await t.pumpWidget(MaterialApp(
      theme: _cjkTheme(),
      home: AppShell(
        state: state,
        currentNav: 'tasks',
        onNav: (_) {},
        themeMode: ThemeMode.light,
        onCycleTheme: () {},
        workMode: WorkMode.ai,
        onSwitchWorkMode: (_) async => null,
        child: TasksPage(state: state),
      ),
    ));
    await t.pumpAndSettle();
    expect(t.takeException(), isNull);
    expect(
        find.descendant(
            of: find.byType(TasksPage), matching: find.text('任务')),
        findsOneWidget);
    expect(find.text('还没有任务'), findsOneWidget);
    expect(find.text('创建任务'), findsOneWidget);
    expect(find.text('配置'), findsNothing);
    expect(find.text('裁剪'), findsNothing);
    expect(find.text('蒙版'), findsNothing);
    expect(find.text('版本管理'), findsNothing);
  });

  testWidgets('整壳-运行页', (t) async {
    t.view.physicalSize = const Size(1440, 900);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final state = AppState(EngineClient());
    await _loadCjkFont();
    await t.pumpWidget(MaterialApp(
      theme: _cjkTheme(),
      home: AppShell(
        state: state,
        currentNav: 'run',
        onNav: (_) {},
        themeMode: ThemeMode.light,
        onCycleTheme: () {},
        workMode: WorkMode.ai,
        onSwitchWorkMode: (_) async => null,
        child: RunPage(state: state),
      ),
    ));
    await t.pumpAndSettle();
    expect(t.takeException(), isNull);
    expect(find.byType(AppShell), findsOneWidget);
    expect(find.byType(RunPage), findsOneWidget);
  });
}
