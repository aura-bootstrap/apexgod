import 'dart:io';

import 'package:flutter/foundation.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_user_client/modes/ai/app_state.dart';
import 'package:fengshen_user_client/modes/ai/engine_client.dart';
import 'package:fengshen_user_client/modes/ai/pages/tasks_page.dart';
import 'package:fengshen_user_client/theme.dart';

import 'v3_tasks_page_test.dart' show demoTask;

/// 滚动条常驻回归:桌面端 Material 默认 thumbVisibility=null(闲置自动隐藏),
/// 用户曾报「滚动条失效」。主题级钉 thumbVisibility=true 后,
/// 溢出列表必须始终绘制滑块。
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
      (i) => demoTask(id: 'job-${12 - i}', sequence: 12 - i),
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

    // 静止态仍由主题解析为常驻滑块；列表应保留桌面 Scrollbar 且构建无溢出。
    expect(find.byType(Scrollbar), findsWidgets);
    expect(find.text('捕蟹王 · job-12'), findsOneWidget);
    debugDefaultTargetPlatformOverride = null;
  });
}
