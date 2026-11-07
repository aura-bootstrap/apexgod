import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:fengshen_admin_client/deps_check.dart';
import 'package:fengshen_admin_client/theme.dart';
import 'package:fengshen_admin_client/widgets/deps_check_capsule.dart';
import 'package:fengshen_admin_client/work_mode.dart';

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

Finder _rowText(String text) => find.descendant(
      of: find.byKey(const Key('deps-list')),
      matching: find.text(text),
    );

void main() {
  test('SSE 单项结果与完成帧逐帧解析', () async {
    final frames = await parseSseChunks(Stream.fromIterable(const [
      'event: dep-result\ndata: {"id":"engine","status":"pass",',
      '"detail":"引擎可用"}\n\nevent: done\ndata: {}\n\n',
    ])).map(depsFrameFromSse).toList();

    expect(frames, hasLength(2));
    expect(frames.singleWhere((frame) => frame?.kind == DepsFrameKind.result)?.id,
        'engine');
    expect(frames.last?.kind, DepsFrameKind.done);
  });

  testWidgets('打开即检查当前模式并显示引擎详单', (tester) async {
    final fake = _FakeDeps();
    await tester.pumpWidget(_harness(WorkMode.ai, fake));
    await _openDialog(tester);

    expect(fake.requested, [WorkMode.ai]);
    expect(find.text('生成模式依赖检查'), findsOneWidget);
    expect(find.text('引擎连接与本地控制服务'), findsOneWidget);
    expect(find.text('管理端与本地引擎的控制通道'), findsOneWidget);
    expect(tester.getRect(find.byKey(const Key('deps-notice'))).height, 0);
    expect(find.text('所有检查项已列出，检查过程中清单与布局保持不变'), findsNothing);
    expect(find.text('全部项目同时检查，完成一项更新一项'), findsNothing);
    expect(find.text('${initialDepsRows(WorkMode.ai).length} 项检查并发执行，结果在原位置更新'), findsNothing);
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
      tester.getRect(find.byKey(const Key('deps-row-engine'))).top -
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
    expect(find.text('检查中'), findsOneWidget);
    expect(find.byKey(const Key('deps-overview')), findsOneWidget);
    expect(
      tester.getSize(find.byKey(const Key('deps-overview-ring'))),
      const Size(132, 132),
    );
    expect(
      tester.widget<Text>(find.byKey(const Key('deps-overview-total'))).data,
      '${initialDepsRows(WorkMode.ai).length}',
    );
    expect(find.byKey(const Key('deps-legend-pass')), findsOneWidget);
    expect(find.byKey(const Key('deps-legend-degraded')), findsOneWidget);
    expect(find.byKey(const Key('deps-legend-waiting')), findsOneWidget);
    expect(find.byKey(const Key('deps-legend-fail')), findsNothing);

    fake.result('engine', DepsStatus.pass, '引擎可用');
    await tester.pump();
    expect(_rowText('通过'), findsOneWidget);
    expect(find.text('引擎可用'), findsOneWidget);
    fake.done();
    await tester.pumpAndSettle();
    expect(find.text('共 1 项依赖能力 · 全部就绪'), findsOneWidget);
  });

  testWidgets('重检取消旧订阅并保留当前工作模式', (tester) async {
    final fake = _FakeDeps();
    await tester.pumpWidget(_harness(WorkMode.traditional, fake));
    await _openDialog(tester);
    await tester.tap(find.byKey(const Key('deps-check-recheck')));
    await tester.pump();

    expect(fake.requested, [WorkMode.traditional, WorkMode.traditional]);
    expect(fake.cancels, greaterThanOrEqualTo(1));
    expect(find.text('切片模式依赖检查'), findsOneWidget);
    expect(find.text('检查中'), findsOneWidget);
    fake.result('engine', DepsStatus.pass, '引擎可用');
    fake.done();
    await tester.pumpAndSettle();
  });

  testWidgets('结果、清单外帧与错误均保留单行和固定布局', (tester) async {
    final fake = _FakeDeps();
    await tester.pumpWidget(_harness(WorkMode.ai, fake));
    await _openDialog(tester);
    final row = find.byKey(const Key('deps-row-engine'));
    final dialog = tester.getRect(find.byKey(const Key('deps-check-dialog')));
    final list = tester.getRect(find.byKey(const Key('deps-list')));
    final rowRect = tester.getRect(row);

    fake.result('engine', DepsStatus.pass, '引擎可用，长详情不会撑高卡片或改变列表');
    await tester.pump();
    expect(tester.getRect(find.byKey(const Key('deps-check-dialog'))), dialog);
    expect(tester.getRect(find.byKey(const Key('deps-list'))), list);
    expect(tester.getRect(row), rowRect);
    fake.result('unexpected', DepsStatus.fail, '不得追加');
    await tester.pump();
    expect(find.byKey(const Key('deps-row-unexpected')), findsNothing);
    expect(tester.getRect(row), rowRect);

    fake.engineDown();
    await tester.pump();
    expect(find.byKey(const Key('deps-engine-down')), findsOneWidget);
    expect(find.byKey(const Key('deps-list')), findsOneWidget);
    expect(tester.getRect(find.byKey(const Key('deps-engine-down'))).height, 38);
    final errorDialog = tester.getRect(find.byKey(const Key('deps-check-dialog')));
    final errorList = tester.getRect(find.byKey(const Key('deps-list')));
    final errorRowRect = tester.getRect(row);
    await tester.tap(find.byKey(const Key('deps-check-recheck')));
    await tester.pump();
    fake.error('依赖检查失败(HTTP 500)');
    await tester.pump();
    expect(find.byKey(const Key('deps-error')), findsOneWidget);
    expect(find.byKey(const Key('deps-list')), findsOneWidget);
    expect(tester.getRect(find.byKey(const Key('deps-check-dialog'))), errorDialog);
    expect(tester.getRect(find.byKey(const Key('deps-list'))), errorList);
    expect(tester.getRect(row), errorRowRect);
  });

  testWidgets('关闭对话框取消订阅', (tester) async {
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
