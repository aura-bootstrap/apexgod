import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:fengshen_user_client/deps_check.dart';
import 'package:fengshen_user_client/theme.dart';
import 'package:fengshen_user_client/widgets/deps_check_capsule.dart';
import 'package:fengshen_user_client/work_mode.dart';

class _FakeDeps {
  StreamController<DepsFrame>? _current;
  final requested = <WorkMode>[];
  int cancels = 0;

  DepsCheckHandler get handler => (mode) {
        late StreamController<DepsFrame> controller;
        controller = StreamController<DepsFrame>(
          sync: true,
          onCancel: () => cancels++,
        );
        _current = controller;
        requested.add(mode);
        return controller.stream;
      };

  void result(String id, DepsStatus status, [String detail = '']) =>
      _current?.add(DepsFrame.result(id, status, detail));
  void engineDown() => _current?.add(const DepsFrame.engineDown());
  void error(String detail) => _current?.add(DepsFrame.error(detail));
  void done() => _current?.close();
}

Widget _harness(WorkMode current, _FakeDeps fake) => MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(
        body: Align(
          alignment: Alignment.bottomRight,
          child: DepsCheckCapsule(currentMode: current, onCheckDeps: fake.handler),
        ),
      ),
    );

Future<void> _openDialog(WidgetTester tester) async {
  await tester.tap(find.byKey(const Key('deps-check-switch')));
  await tester.pump();
}

Future<void> _emitAll(
  WidgetTester tester,
  _FakeDeps fake,
  WorkMode mode, {
  Map<String, DepsStatus> status = const {},
  Map<String, String> detail = const {},
}) async {
  for (final id in depsIdsFor(mode)) {
    fake.result(id, status[id] ?? DepsStatus.pass, detail[id] ?? '');
    await tester.pump();
  }
  fake.done();
  await tester.pumpAndSettle();
}

Finder _rowText(String text) => find.descendant(
      of: find.byKey(const Key('deps-list')),
      matching: find.text(text),
    );

Map<String, Rect> _rowRects(WidgetTester tester, List<String> ids) => {
      for (final id in ids)
        id: tester.getRect(find.byKey(Key('deps-row-$id'))),
    };

void _expectLayout(
  WidgetTester tester,
  List<String> ids,
  Rect dialog,
  Rect list,
  Map<String, Rect> rows,
) {
  expect(tester.getRect(find.byKey(const Key('deps-check-dialog'))), dialog);
  expect(tester.getRect(find.byKey(const Key('deps-list'))), list);
  expect(_rowRects(tester, ids), rows);
  for (final id in ids) {
    expect(find.byKey(Key('deps-row-$id')), findsOneWidget);
  }
}

void main() {
  for (final stop in ['done', 'close', 'engineDown', 'error']) {
    testWidgets('暂停投影 $stop 停止等待动画且重检恢复检查中', (tester) async {
      final fake = _FakeDeps();
      await tester.pumpWidget(_harness(WorkMode.ai, fake));
      await _openDialog(tester);
      final rows = initialDepsRows(WorkMode.ai);
      final pending = rows.length - 1;
      final rects = {
        for (final row in rows)
          row.id: tester.getRect(find.byKey(Key('deps-row-${row.id}'))),
      };
      expect(find.byType(CircularProgressIndicator), findsNWidgets(rows.length));
      expect(_rowText('检查中'), findsNWidgets(rows.length));
      fake.result(rows.first.id, DepsStatus.pass, '已确认通过');
      await tester.pump();
      expect(find.byType(CircularProgressIndicator), findsNWidgets(pending));
      final passedRow = find.byKey(Key('deps-row-${rows.first.id}'));
      final check = tester.widget<ScaleTransition>(
        find.descendant(of: passedRow, matching: find.byType(ScaleTransition)),
      ).scale;
      switch (stop) {
        case 'done':
          fake._current!.add(const DepsFrame.done());
        case 'close':
          fake.done();
        case 'engineDown':
          fake.engineDown();
        case 'error':
          fake.error('检查连接中断');
      }
      await tester.pump();
      expect(find.byType(CircularProgressIndicator), findsNothing);
      expect(_rowText('检查中'), findsNothing);
      expect(_rowText('正在检查，结果将在此处显示…'), findsNothing);
      expect(_rowText('待检查'), findsNWidgets(pending));
      expect(_rowText('检查已暂停，可重新检查'), findsNWidgets(pending));
      expect(find.text('检查已暂停'), findsOneWidget);
      expect(_rowText('通过'), findsOneWidget);
      expect(_rowText('缺失'), findsNothing);
      expect(_rowText('已确认通过'), findsOneWidget);
      expect(find.byKey(const Key('deps-legend-fail')), findsNothing);
      expect(
        find.descendant(
          of: find.byKey(const Key('deps-legend-waiting')),
          matching: find.text('$pending'),
        ),
        findsOneWidget,
      );
      expect(
        tester.widget<ScaleTransition>(
          find.descendant(of: passedRow, matching: find.byType(ScaleTransition)),
        ).scale,
        isA<CurvedAnimation>().having(
          (animation) => animation.parent,
          'controller',
          same((check as CurvedAnimation).parent),
        ),
      );
      for (final row in rows) {
        expect(tester.getRect(find.byKey(Key('deps-row-${row.id}'))), rects[row.id]);
      }
      await tester.pump(const Duration(milliseconds: 400));
      expect(check.value, 1);
      await tester.pump(const Duration(milliseconds: 400));
      expect(tester.binding.hasScheduledFrame, isFalse);
      await tester.tap(find.byKey(const Key('deps-check-recheck')));
      await tester.pump();
      expect(fake.requested, [WorkMode.ai, WorkMode.ai]);
      expect(find.byType(CircularProgressIndicator), findsNWidgets(rows.length));
      expect(_rowText('检查中'), findsNWidgets(rows.length));
      expect(_rowText('正在检查，结果将在此处显示…'), findsNWidgets(rows.length));
      expect(_rowText('待检查'), findsNothing);
      expect(_rowText('已确认通过'), findsNothing);
      await tester.tap(find.byKey(const Key('deps-check-dialog-close')));
      await tester.pumpAndSettle();
      expect(tester.takeException(), isNull);
    });
  }

  testWidgets('打开即自动检查当前模式并预置完整详单', (tester) async {
    final fake = _FakeDeps();
    await tester.pumpWidget(_harness(WorkMode.ai, fake));
    expect(fake.requested, isEmpty);

    await _openDialog(tester);
    final rows = initialDepsRows(WorkMode.ai);
    expect(fake.requested, [WorkMode.ai]);
    expect(find.byKey(const Key('deps-check-dialog')), findsOneWidget);
    expect(find.text('生成模式依赖检查'), findsOneWidget);
    expect(find.byKey(const Key('deps-list')), findsOneWidget);
    expect(tester.getRect(find.byKey(const Key('deps-notice'))).height, 0);
    expect(find.text('所有检查项已列出，检查过程中清单与布局保持不变'), findsNothing);
    expect(find.text('全部项目同时检查，完成一项更新一项'), findsNothing);
    expect(find.text('${rows.length} 项检查并发执行，结果在原位置更新'), findsNothing);
    expect(find.byIcon(Icons.verified_user_outlined), findsNothing);
    expect(tester.widget(find.byKey(const Key('deps-check-recheck'))), isA<FilledButton>());
    final dialogContext = tester.element(find.byKey(const Key('deps-check-dialog')));
    final topBorder = tester.widget<Container>(
        find.byKey(const Key('deps-list-top-border')));
    final topBorderRect =
        tester.getRect(find.byKey(const Key('deps-list-top-border')));
    final listRect = tester.getRect(find.byKey(const Key('deps-list')));
    expect(topBorderRect.height, 1);
    expect(topBorderRect.right, closeTo(listRect.right - 16, 0.01));
    expect(
      tester.getRect(find.byKey(Key('deps-row-${rows.first.id}'))).top -
          topBorderRect.bottom,
      closeTo(12, 0.01),
    );
    expect(topBorder.color, dialogContext.tokens.border);
    final titleStyle = Theme.of(dialogContext).dialogTheme.titleTextStyle ??
        Theme.of(dialogContext).textTheme.headlineSmall;
    final title = tester.widget<Text>(find.text('生成模式依赖检查'));
    expect(title.style?.fontSize, titleStyle?.fontSize);
    expect(title.style?.fontWeight, titleStyle?.fontWeight);
    expect(title.style?.fontFamily, titleStyle?.fontFamily);
    expect(title.style?.fontSize, 24);
    expect(title.style?.fontWeight, FontWeight.w400);
    final headerRect = tester.getRect(find.byKey(const Key('deps-check-header')));
    final titleRect = tester.getRect(find.text('生成模式依赖检查'));
    expect(headerRect.height, 72);
    expect(titleRect.left, closeTo(headerRect.left + 24, 0.01));
    expect(titleRect.top, closeTo(headerRect.top + 24, 0.01));
    final recheck = tester.widget<FilledButton>(find.byKey(const Key('deps-check-recheck')));
    expect(
      find.descendant(
        of: find.byKey(const Key('deps-check-recheck')),
        matching: find.byType(Icon),
      ),
      findsNothing,
    );
    expect(recheck.style?.textStyle?.resolve({}), isNull);
    final buttonTextStyle =
        Theme.of(dialogContext).filledButtonTheme.style?.textStyle?.resolve({});
    expect(buttonTextStyle?.fontSize, 13);
    expect(buttonTextStyle?.fontWeight, FontWeight.w600);
    expect(buttonTextStyle?.fontFamily, AppConst.fontFamily);
    expect(find.text('检查中'), findsNWidgets(rows.length));
    expect(find.byKey(const Key('deps-overview')), findsOneWidget);
    expect(
      tester.getSize(find.byKey(const Key('deps-overview-ring'))),
      const Size(132, 132),
    );
    expect(
      tester.widget<Text>(find.byKey(const Key('deps-overview-total'))).data,
      '${rows.length}',
    );
    expect(find.byKey(const Key('deps-legend-pass')), findsOneWidget);
    expect(find.byKey(const Key('deps-legend-degraded')), findsOneWidget);
    expect(find.byKey(const Key('deps-legend-waiting')), findsOneWidget);
    expect(find.byKey(const Key('deps-legend-fail')), findsNothing);
    for (final row in rows) {
      expect(find.byKey(Key('deps-row-${row.id}')), findsOneWidget);
      expect(find.text(row.label), findsOneWidget);
      expect(find.text(row.description), findsOneWidget);
    }
    expect(find.text('正在检查，结果将在此处显示…'), findsNWidgets(rows.length));
  });

  testWidgets('逐行独立回流并通过行显示打勾动画', (tester) async {
    final fake = _FakeDeps();
    await tester.pumpWidget(_harness(WorkMode.traditional, fake));
    await _openDialog(tester);
    final ids = depsIdsFor(WorkMode.traditional);

    fake.result(ids.first, DepsStatus.pass);
    await tester.pump();
    expect(_rowText('通过'), findsOneWidget);
    expect(_rowText('检查中'), findsNWidgets(ids.length - 1));
    expect(find.byIcon(Icons.check_circle), findsOneWidget);

    await _emitAll(tester, fake, WorkMode.traditional);
    expect(_rowText('通过'), findsNWidgets(ids.length));
  });

  testWidgets('结果、长明细与清单外帧均不改变布局', (tester) async {
    final fake = _FakeDeps();
    await tester.pumpWidget(_harness(WorkMode.traditional, fake));
    await _openDialog(tester);
    final ids = depsIdsFor(WorkMode.traditional);
    final dialog = tester.getRect(find.byKey(const Key('deps-check-dialog')));
    final list = tester.getRect(find.byKey(const Key('deps-list')));
    final rows = _rowRects(tester, ids);

    for (final id in ids) {
      fake.result(id, DepsStatus.pass, '$id 检查通过，详细结果仍保持单行显示，不撑高卡片');
      await tester.pump();
      _expectLayout(tester, ids, dialog, list, rows);
    }
    fake.result('unexpected', DepsStatus.fail, '清单外结果不得追加新行');
    await tester.pump();
    _expectLayout(tester, ids, dialog, list, rows);
    expect(find.text('清单外结果不得追加新行'), findsNothing);

    fake.done();
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 400));
    _expectLayout(tester, ids, dialog, list, rows);
  });

  testWidgets('缺失展示明细，非致命项展示降级可用', (tester) async {
    final fake = _FakeDeps();
    await tester.pumpWidget(_harness(WorkMode.traditional, fake));
    await _openDialog(tester);
    await _emitAll(tester, fake, WorkMode.traditional, status: {
      'mask': DepsStatus.fail,
      'opencl': DepsStatus.degraded,
      'sidemodel': DepsStatus.degraded,
      'voices': DepsStatus.degraded,
    }, detail: {
      'mask': '缺少 mode1 模板集',
    });

    expect(_rowText('缺失'), findsOneWidget);
    expect(find.text('缺少 mode1 模板集'), findsOneWidget);
    expect(_rowText('降级可用'), findsNWidgets(3));
    expect(find.byKey(const Key('deps-legend-fail')), findsOneWidget);
    expect(find.text('3 项降级可用 · 不影响开始任务'), findsOneWidget);
    expect(find.byKey(const Key('deps-check-recheck')), findsOneWidget);
  });

  testWidgets('重检取消旧订阅并重新检查同一切片模式', (tester) async {
    final fake = _FakeDeps();
    await tester.pumpWidget(_harness(WorkMode.traditional, fake));
    await _openDialog(tester);
    await _emitAll(tester, fake, WorkMode.traditional);

    await tester.tap(find.byKey(const Key('deps-check-recheck')));
    await tester.pump();
    expect(fake.requested, [WorkMode.traditional, WorkMode.traditional]);
    expect(fake.cancels, greaterThanOrEqualTo(1));
    expect(find.text('切片模式依赖检查'), findsOneWidget);
    expect(find.text('检查中'), findsNWidgets(depsIdsFor(WorkMode.traditional).length));
    fake.done();
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 400));
  });

  testWidgets('引擎未连接与传输错误保留完整列表和固定布局', (tester) async {
    final fake = _FakeDeps();
    await tester.pumpWidget(_harness(WorkMode.ai, fake));
    await _openDialog(tester);
    final ids = depsIdsFor(WorkMode.ai);
    final dialog = tester.getRect(find.byKey(const Key('deps-check-dialog')));
    final list = tester.getRect(find.byKey(const Key('deps-list')));
    final rows = _rowRects(tester, ids);
    _expectLayout(tester, ids, dialog, list, rows);

    fake.engineDown();
    await tester.pump();
    expect(find.byKey(const Key('deps-engine-down')), findsOneWidget);
    expect(find.byKey(const Key('deps-list')), findsOneWidget);
    expect(tester.getRect(find.byKey(const Key('deps-engine-down'))).height, 38);
    final errorDialog = tester.getRect(find.byKey(const Key('deps-check-dialog')));
    final errorList = tester.getRect(find.byKey(const Key('deps-list')));
    final errorRows = _rowRects(tester, ids);
    _expectLayout(tester, ids, errorDialog, errorList, errorRows);

    await tester.tap(find.byKey(const Key('deps-check-recheck')));
    await tester.pump();
    fake.error('依赖检查失败(HTTP 500)服务端错误');
    await tester.pump();
    expect(find.byKey(const Key('deps-error')), findsOneWidget);
    expect(find.text('依赖检查失败(HTTP 500)服务端错误'), findsOneWidget);
    expect(find.byKey(const Key('deps-check-recheck')), findsOneWidget);
    expect(find.byKey(const Key('deps-list')), findsOneWidget);
    _expectLayout(tester, ids, errorDialog, errorList, errorRows);
  });

  testWidgets('双关闭入口均关闭对话框并取消订阅', (tester) async {
    final fake = _FakeDeps();
    await tester.pumpWidget(_harness(WorkMode.ai, fake));
    await _openDialog(tester);
    final dialog = find.byKey(const Key('deps-check-dialog'));
    final dialogRect = tester.getRect(
      find.descendant(of: dialog, matching: find.byType(Material)).first,
    );
    final x = find.byKey(const Key('deps-check-dialog-x'));
    final xButton = tester.widget<IconButton>(x);
    expect(xButton.color, tester.element(x).tokens.faint);
    expect(xButton.splashRadius, 16);
    final xIcon = tester.widget<Icon>(find.descendant(of: x, matching: find.byType(Icon)));
    expect(xIcon.icon, Icons.close);
    expect(xIcon.size, 19);
    final xRect = tester.getRect(x);
    expect(dialogRect.right - xRect.center.dx, 32);
    expect(xRect.center.dy - dialogRect.top, 32);
    final close = find.byKey(const Key('deps-check-dialog-close'));
    expect(tester.widget(close), isA<TextButton>());
    final closeRect = tester.getRect(close);
    expect(closeRect.center.dx, greaterThan(dialogRect.center.dx));
    expect(closeRect.center.dy, greaterThan(dialogRect.center.dy));
    await tester.tap(close);
    await tester.pumpAndSettle();

    expect(find.byKey(const Key('deps-check-dialog')), findsNothing);
    expect(fake.cancels, greaterThanOrEqualTo(1));
    expect(tester.takeException(), isNull);

    await _openDialog(tester);
    await tester.tap(find.byKey(const Key('deps-check-dialog-x')));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('deps-check-dialog')), findsNothing);
    expect(fake.cancels, greaterThanOrEqualTo(2));
    expect(tester.takeException(), isNull);
  });
}
