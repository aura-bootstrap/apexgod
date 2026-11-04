import 'dart:io';

import 'package:flutter/foundation.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_user_client/modes/traditional/app_state.dart';
import 'package:fengshen_user_client/modes/traditional/engine_client.dart';
import 'package:fengshen_user_client/modes/traditional/pages/tasks_page.dart';
import 'package:fengshen_user_client/theme.dart';

import 'tasks_page_test.dart' show demoTask;

/// 滚动条常驻回归:桌面端 Material 默认 thumbVisibility=null(闲置自动隐藏),
/// 用户曾报「滚动条失效」。主题级钉 thumbVisibility=true 后,
/// 溢出列表必须始终绘制滑块。金图同时是验收截图。
Future<void> _loadCjkFont() async {
  const candidates = [
    'C:/Windows/Fonts/simhei.ttf',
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
  testWidgets('任务页:溢出列表滚动条常驻可见(主题 thumbVisibility 生效)', (t) async {
    // 测试环境默认平台是 android(桌面端才自动包 Scrollbar),钉 windows 复现真实行为;
    // 不变量校验先于 addTearDown 执行,须在测试体末尾手动还原
    debugDefaultTargetPlatformOverride = TargetPlatform.windows;
    addTearDown(() => debugDefaultTargetPlatformOverride = null);
    t.view.physicalSize = const Size(1440, 900);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final state = AppState(EngineClient());
    state.taskList = List.generate(
      12,
      (i) => demoTask(id: 12 - i, status: i == 0 ? 'running' : 'done', done: 5),
    );
    await _loadCjkFont();
    await t.pumpWidget(MaterialApp(
      theme: _cjkTheme(),
      home: Scaffold(body: TasksPage(state: state)),
    ));
    await t.pumpAndSettle();
    expect(t.takeException(), isNull);

    // 桌面端自动包出的 Scrollbar:thumbVisibility 本身为 null(跟随主题),
    // 主题解析结果必须为 true = 常驻。
    final sbElement = t.element(find.byType(Scrollbar).first);
    final resolved =
        ScrollbarTheme.of(sbElement).thumbVisibility?.resolve(const {});
    expect(resolved, isTrue,
        reason: 'scrollbarTheme.thumbVisibility 必须钉 true,否则桌面端闲置自动隐藏');

    // 无悬停无滚动动作的静止态下,滑块也必须已绘制(金图右缘可见灰色拇指)。
    await expectLater(
      find.byType(TasksPage),
      matchesGoldenFile('goldens/scrollbar_tasks_persistent.png'),
    );
    debugDefaultTargetPlatformOverride = null;
  });
}
