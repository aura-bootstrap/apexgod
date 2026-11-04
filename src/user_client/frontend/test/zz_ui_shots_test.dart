import 'dart:io';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_user_client/modes/traditional/app_shell.dart';
import 'package:fengshen_user_client/modes/traditional/app_state.dart';
import 'package:fengshen_user_client/modes/traditional/engine_client.dart';
import 'package:fengshen_user_client/modes/traditional/models.dart';
import 'package:fengshen_user_client/modes/traditional/pages/config_page.dart';
import 'package:fengshen_user_client/modes/traditional/pages/tasks_page.dart';
import 'package:fengshen_user_client/theme.dart';
import 'package:fengshen_user_client/work_mode.dart';

/// 临时验收截图:用户版整壳(标题栏+侧栏+授权卡+状态栏)+ 任务页 / 颜色与文案页。
/// 仅用于 --update-goldens 出图,不参与常规比对。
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
        workMode: WorkMode.traditional,
        onSwitchWorkMode: (_) async => null,
        child: TasksPage(state: state),
      ),
    ));
    await t.pumpAndSettle();
    await expectLater(
      find.byType(AppShell),
      matchesGoldenFile('../ui_shots/shell_tasks.png'),
    );
  });

  testWidgets('整壳-颜色与文案页', (t) async {
    t.view.physicalSize = const Size(1440, 900);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final state = AppState(EngineClient());
    final page = configPages.firstWhere((p) => p.navId == 'overlay');
    await _loadCjkFont();
    await t.pumpWidget(MaterialApp(
      theme: _cjkTheme(),
      home: AppShell(
        state: state,
        currentNav: 'overlay',
        onNav: (_) {},
        themeMode: ThemeMode.light,
        onCycleTheme: () {},
        workMode: WorkMode.traditional,
        onSwitchWorkMode: (_) async => null,
        child: ConfigPageView(state: state, page: page),
      ),
    ));
    await t.pumpAndSettle();
    await expectLater(
      find.byType(AppShell),
      matchesGoldenFile('../ui_shots/shell_texts.png'),
    );
  });
}
