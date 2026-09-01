import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_ui/app_state.dart';
import 'package:fengshen_ui/engine_client.dart';
import 'package:fengshen_ui/pages/run_page.dart';
import 'package:fengshen_ui/theme.dart';

import 'tasks_page_test.dart' show demoTask;

void main() {
  AppState makeState() => AppState(EngineClient());

  Future<void> pump(WidgetTester t, AppState state) async {
    t.view.physicalSize = const Size(1280, 860);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: RunPage(state: state)),
    ));
    await t.pumpAndSettle();
  }

  testWidgets('运行页头部:运行中指明任务名并带队列数,停止键可用', (t) async {
    final state = makeState();
    state.taskList = [
      demoTask(id: 1, status: 'running'),
      demoTask(id: 2, status: 'queued'),
      demoTask(id: 3, status: 'queued'),
    ];
    // queuedCount 由 taskList 派生:两个 queued → 2
    state.running = true;
    state.runningTaskId = 1;
    state.selectedTaskId = 1;
    state.ffmpegReady = true;
    await pump(t, state);
    expect(t.takeException(), isNull);
    expect(find.text('正在运行:#1「捕蟹王」 · 目标 30 版本 · 队列中还有 2 个任务'),
        findsOneWidget);
    // 队列非空时停止键文案为「停止全部」(OutlinedButton),可用;
    // 开始生成键禁用(运行中)
    final stop = t.widget<OutlinedButton>(find.ancestor(
        of: find.text('停止全部'),
        matching: find.byWidgetPredicate((w) => w is OutlinedButton)));
    expect(stop.onPressed, isNotNull);
    final start = t.widget<FilledButton>(find.ancestor(
        of: find.text('运行中'),
        matching: find.byWidgetPredicate((w) => w is FilledButton)));
    expect(start.onPressed, isNull);
  });

  testWidgets('运行页头部:空闲时显示已选任务,无队列后缀', (t) async {
    final state = makeState();
    state.taskList = [demoTask(id: 5)];
    state.selectedTaskId = 5;
    state.ffmpegReady = true;
    await pump(t, state);
    expect(find.text('已选任务 #5「捕蟹王」 · 目标 30 版本 · 断点续跑已开启'),
        findsOneWidget);
    expect(find.textContaining('队列中'), findsNothing);
  });

  testWidgets('运行页头部:未选任务时引导去任务页', (t) async {
    final state = makeState();
    await pump(t, state);
    expect(find.text('尚未选择任务——到「任务」页创建或点击一个任务'), findsOneWidget);
  });
}
