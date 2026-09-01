import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_ui/app_state.dart';
import 'package:fengshen_ui/engine_client.dart';
import 'package:fengshen_ui/models.dart';
import 'package:fengshen_ui/pages/batch_page.dart';
import 'package:fengshen_ui/theme.dart';
import 'package:fengshen_ui/widgets/batch_start_dialog.dart';

BatchInfo demoBatch({int id = 1, String status = 'done', int done = 5, int target = 30}) =>
    BatchInfo(id, '捕蟹王', r'W:\src\切片', status, target, done, 1,
        1756700000, 0, 0, r'W:\ws\batches\1');

void main() {
  test('BatchInfo JSON 解析与派生字段', () {
    final b = BatchInfo.fromJson({
      'id': 3, 'project_name': '捕蟹王', 'out_dir': r'W:\o',
      'status': 'running', 'target': 30, 'done': 12, 'failed': 1,
      'created_at': 1756700000, 'workdir': r'W:\ws\batches\3',
    });
    expect(b.id, 3);
    expect(b.progress, closeTo(0.4, 0.001));
    expect(b.statusLabel, '运行中');
    expect(BatchInfo.fromJson(const {}).progress, 0);
  });

  for (final (tap, want) in [('新建批次', 'new'), ('续跑批次', 'resume')]) {
    testWidgets('开始对话框:点「$tap」返回 $want', (t) async {
      String? result;
      await t.pumpWidget(MaterialApp(
        theme: buildAppTheme(),
        home: Builder(
          builder: (c) => FilledButton(
            onPressed: () async {
              result = await showBatchStartDialog(
                  c, AppState(EngineClient()), demoBatch());
            },
            child: const Text('go'),
          ),
        ),
      ));
      await t.tap(find.byType(FilledButton));
      await t.pumpAndSettle();
      expect(find.text('新建批次'), findsOneWidget);
      expect(find.textContaining('续跑批次'), findsOneWidget);
      await t.tap(find.textContaining(tap));
      await t.pumpAndSettle();
      expect(result, want);
    });
  }

  testWidgets('开始对话框:取消返回 null', (t) async {
    String? result = 'x';
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Builder(
        builder: (c) => FilledButton(
          onPressed: () async {
            result = await showBatchStartDialog(
                c, AppState(EngineClient()), demoBatch());
          },
          child: const Text('go'),
        ),
      ),
    ));
    await t.tap(find.byType(FilledButton));
    await t.pumpAndSettle();
    await t.tap(find.text('取消'));
    await t.pumpAndSettle();
    expect(result, isNull);
  });

  testWidgets('批次页渲染三种状态且窄窗不溢出', (t) async {
    t.view.physicalSize = const Size(731, 860);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final state = AppState(EngineClient());
    state.batches = [
      demoBatch(id: 3, status: 'running', done: 2),
      demoBatch(id: 2, status: 'done', done: 30),
      demoBatch(id: 1, status: 'failed', done: 8),
    ];
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: BatchPage(state: state)),
    ));
    await t.pumpAndSettle();
    expect(t.takeException(), isNull);
    expect(find.text('运行中'), findsOneWidget);
    expect(find.text('已完成'), findsOneWidget);
    expect(find.text('失败'), findsOneWidget);
    expect(find.text('批次查询'), findsOneWidget);
  });

  testWidgets('批次页清理需二次确认(取消则不删)', (t) async {
    t.view.physicalSize = const Size(1280, 860);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final state = AppState(EngineClient());
    state.batches = [demoBatch(id: 1)];
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: BatchPage(state: state)),
    ));
    await t.pumpAndSettle();
    await t.tap(find.text('清理'));
    await t.pumpAndSettle();
    expect(find.text('删除批次 #1「捕蟹王」及其工作区?此操作不可恢复。'),
        findsOneWidget);
    await t.tap(find.text('取消'));
    await t.pumpAndSettle();
    expect(state.batches.length, 1); // 未删除
  });
}
