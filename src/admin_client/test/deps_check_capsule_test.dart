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
  void doneFrame() => _current?.add(const DepsFrame.done());
  void done() => _current?.close();
}

Widget _harness(
  WorkMode current,
  _FakeDeps fake, {
  Future<void> Function()? onOpenModelCenter,
  VoidCallback? onManageLicense,
}) =>
    MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(
        body: Align(
          alignment: Alignment.bottomRight,
          child: DepsCheckCapsule(
            currentMode: current,
            onCheckDeps: fake.handler,
            onOpenModelCenter: onOpenModelCenter,
            onManageLicense: onManageLicense,
          ),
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

Finder _tabText(DepsCenter center, String text) => find.descendant(
      of: find.byKey(Key('deps-tab-${center.name}')),
      matching: find.text(text),
    );

const _expectedDepsIds = [
  'engine',
  'modelcenter',
  'modelcomponents',
  'modelweights',
  'session',
];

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

void _expectVisibleCenter(
  WidgetTester tester,
  WorkMode mode,
  DepsCenter center,
) {
  final groups = depsGroupsFor(mode);
  for (final id in groups[center]!) {
    expect(find.byKey(Key('deps-row-$id')), findsOneWidget);
  }
  for (final entry in groups.entries) {
    if (entry.key == center) continue;
    for (final id in entry.value) {
      expect(find.byKey(Key('deps-row-$id')), findsNothing);
    }
  }
  for (final other in DepsCenter.values) {
    expect(
      find.byKey(Key('deps-ring-${other.name}')),
      other == center ? findsOneWidget : findsNothing,
    );
  }
}

void _expectTabSelected(WidgetTester tester, DepsCenter center, bool selected) {
  final t = tester.element(find.byKey(const Key('deps-check-dialog'))).tokens;
  final color = switch (center) {
    DepsCenter.resource => t.info,
    DepsCenter.model => t.violet,
    DepsCenter.license => t.primary,
  };
  final soft = switch (center) {
    DepsCenter.resource => t.infoSoft,
    DepsCenter.model => t.violetSoft,
    DepsCenter.license => t.primarySoft,
  };
  final material =
      tester.widget<Material>(find.byKey(Key('deps-tab-${center.name}')));
  expect(material.color, selected ? soft.withValues(alpha: .55) : t.surface);
  final shape = material.shape as RoundedRectangleBorder;
  expect(shape.side.color, selected ? color.withValues(alpha: .60) : t.border);
}

void main() {
  for (final stop in ['done', 'close', 'engineDown', 'error']) {
    testWidgets('暂停投影 $stop 停止等待动画且重检恢复检查中', (tester) async {
      final fake = _FakeDeps();
      await tester.pumpWidget(_harness(WorkMode.ai, fake));
      await _openDialog(tester);
      final visible = depsGroupsFor(WorkMode.ai)[DepsCenter.resource]!;
      final total = depsIdsFor(WorkMode.ai).length;
      final rects = _rowRects(tester, visible);
      final listTopBefore = tester.getRect(find.byKey(const Key('deps-list'))).top;
      expect(find.byType(CircularProgressIndicator), findsNWidgets(visible.length));
      expect(_rowText('检查中'), findsNWidgets(visible.length));
      fake.result(visible.first, DepsStatus.pass, '已确认通过');
      await tester.pump();
      expect(find.byType(CircularProgressIndicator), findsNothing);
      final passedRow = find.byKey(Key('deps-row-${visible.first}'));
      final check = tester.widget<ScaleTransition>(
        find.descendant(of: passedRow, matching: find.byType(ScaleTransition)),
      ).scale;
      switch (stop) {
        case 'done':
          fake.doneFrame();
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
      expect(_rowText('待检查'), findsNothing);
      final note = switch (stop) {
        'engineDown' => '引擎未连接 · 检查已中断',
        'error' => '检查失败 · 可重新检查',
        _ => '${total - 1} 项待完成',
      };
      expect(find.text(note), findsOneWidget);
      expect(find.text('全部就绪'), findsOneWidget);
      expect(_rowText('通过'), findsOneWidget);
      expect(_rowText('缺失'), findsNothing);
      expect(_rowText('已确认通过'), findsOneWidget);
      expect(find.byKey(const Key('deps-legend-fail')), findsNothing);
      expect(
        find.descendant(
          of: find.byKey(const Key('deps-legend-pass')),
          matching: find.text('1'),
        ),
        findsOneWidget,
      );
      expect(
        find.descendant(
          of: find.byKey(const Key('deps-legend-waiting')),
          matching: find.text('0'),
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
      // engineDown/error 提示条使弹窗长高并整体居中上移,行相对列表不得回流。
      final listShift =
          tester.getRect(find.byKey(const Key('deps-list'))).top - listTopBefore;
      for (final id in visible) {
        expect(
          tester.getRect(find.byKey(Key('deps-row-$id'))),
          rects[id]!.shift(Offset(0, listShift)),
        );
      }
      await tester.pump(const Duration(milliseconds: 400));
      expect(check.value, 1);
      await tester.pump(const Duration(milliseconds: 400));
      expect(tester.binding.hasScheduledFrame, isFalse);
      await tester.tap(find.byKey(const Key('deps-check-recheck')));
      await tester.pump();
      expect(fake.requested, [WorkMode.ai, WorkMode.ai]);
      expect(find.byType(CircularProgressIndicator), findsNWidgets(visible.length));
      expect(_rowText('检查中'), findsNWidgets(visible.length));
      expect(_rowText('正在检查，结果将在此处显示…'), findsNWidgets(visible.length));
      expect(_rowText('待检查'), findsNothing);
      expect(_rowText('已确认通过'), findsNothing);
      await tester.tap(find.byKey(const Key('deps-check-dialog-close')));
      await tester.pumpAndSettle();
      expect(tester.takeException(), isNull);
    });
  }

  test('两种工作模式均预列五项固定依赖并全部等待结果', () {
    for (final mode in WorkMode.values) {
      final rows = initialDepsRows(mode);
      expect(rows, hasLength(5));
      expect(rows.map((row) => row.id), _expectedDepsIds);
      expect(rows.map((row) => row.label), [
        '引擎连接与本地控制服务',
        '模型管理中心',
        '模型交付组件',
        '模型权重与组成',
        '管理会话',
      ]);
      expect(rows.map((row) => row.status),
          List.filled(5, DepsStatus.checking));
      expect(rows.map((row) => row.detail), ['', '', '', '', '']);
    }
  });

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

  testWidgets('打开即并发检查五项依赖，三中心 Tab 与逐中心环', (tester) async {
    final fake = _FakeDeps();
    await tester.pumpWidget(_harness(WorkMode.ai, fake));
    await _openDialog(tester);
    const mode = WorkMode.ai;
    final total = depsIdsFor(mode).length;

    expect(fake.requested, [mode]);
    final header = find.byKey(const Key('deps-check-header'));
    final titleFinder =
        find.descendant(of: header, matching: find.text('依赖检查'));
    expect(titleFinder, findsOneWidget);
    expect(find.text('${mode.label} · 0/$total 通过'), findsOneWidget);
    expect(find.text('引擎连接与本地控制服务'), findsOneWidget);
    expect(find.text('管理端与本地引擎的控制通道'), findsOneWidget);
    expect(tester.getRect(find.byKey(const Key('deps-notice'))).height, 0);
    expect(find.text('所有检查项已列出，检查过程中清单与布局保持不变'), findsNothing);
    expect(find.text('全部项目同时检查，完成一项更新一项'), findsNothing);
    expect(find.byIcon(Icons.verified_user_outlined), findsNothing);
    expect(tester.widget(find.byKey(const Key('deps-check-recheck'))), isA<FilledButton>());
    final dialogContext = tester.element(find.byKey(const Key('deps-check-dialog')));
    final t = dialogContext.tokens;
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
    expect(topBorder.color, t.border);
    final titleStyle = Theme.of(dialogContext).dialogTheme.titleTextStyle ??
        Theme.of(dialogContext).textTheme.headlineSmall;
    final title = tester.widget<Text>(titleFinder);
    expect(title.style?.fontSize, titleStyle?.fontSize);
    expect(title.style?.fontWeight, titleStyle?.fontWeight);
    expect(title.style?.fontFamily, titleStyle?.fontFamily);
    expect(title.style?.fontSize, 24);
    expect(title.style?.fontWeight, FontWeight.w400);
    final headerRect = tester.getRect(header);
    final titleRect = tester.getRect(titleFinder);
    expect(headerRect.height, 72);
    expect(titleRect.left, closeTo(headerRect.left + 24, 0.01));
    expect(titleRect.top, greaterThanOrEqualTo(headerRect.top + 8));
    expect(titleRect.bottom, lessThan(headerRect.bottom));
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
    expect(find.byKey(const Key('deps-center-tabs')), findsOneWidget);
    for (final center in DepsCenter.values) {
      expect(find.byKey(Key('deps-tab-${center.name}')), findsOneWidget);
      _expectTabSelected(tester, center, center == DepsCenter.resource);
      expect(_tabText(center, '检查中'), findsOneWidget);
    }
    expect(
      tester.getSize(find.byKey(const Key('deps-ring-resource'))),
      const Size(88, 88),
    );
    expect(
      tester.widget<Text>(find.byKey(const Key('deps-ring-total-resource'))).data,
      '0/1',
    );
    expect(find.byKey(const Key('deps-legend-pass')), findsOneWidget);
    expect(find.byKey(const Key('deps-legend-degraded')), findsOneWidget);
    expect(find.byKey(const Key('deps-legend-waiting')), findsOneWidget);
    expect(find.byKey(const Key('deps-legend-fail')), findsNothing);
    _expectVisibleCenter(tester, mode, DepsCenter.resource);
    expect(_rowText('检查中'), findsOneWidget);
    expect(find.text('正在检查，结果将在此处显示…'), findsOneWidget);
    expect(find.text('正在检查 $total 项依赖能力…'), findsOneWidget);

    final engineRect = tester.getRect(find.byKey(const Key('deps-row-engine')));
    fake.result('engine', DepsStatus.pass, '引擎可用');
    await tester.pump();
    expect(tester.getRect(find.byKey(const Key('deps-row-engine'))), engineRect);
    expect(_rowText('通过'), findsOneWidget);
    expect(
      tester.widget<Text>(find.byKey(const Key('deps-ring-total-resource'))).data,
      '1/1',
    );

    await tester.tap(find.byKey(const Key('deps-tab-model')));
    await tester.pump();
    _expectVisibleCenter(tester, mode, DepsCenter.model);
    final modelIds = depsGroupsFor(mode)[DepsCenter.model]!;
    final modelDialog = tester.getRect(find.byKey(const Key('deps-check-dialog')));
    final modelList = tester.getRect(find.byKey(const Key('deps-list')));
    final modelRects = _rowRects(tester, modelIds);
    expect(
      tester.widget<Text>(find.byKey(const Key('deps-ring-total-model'))).data,
      '0/${modelIds.length}',
    );
    // 故意乱序返回，结果必须更新对应固定行，不能按返回顺序重排。
    for (final entry in {
      'modelweights': '模型权重盘点完成',
      'modelcenter': '模型中心可用',
      'modelcomponents': '模型组件检查通过',
    }.entries) {
      fake.result(entry.key, DepsStatus.pass, entry.value);
      await tester.pump();
      _expectLayout(tester, modelIds, modelDialog, modelList, modelRects);
      expect(
        find.descendant(
          of: find.byKey(Key('deps-row-${entry.key}')),
          matching: find.text(entry.value),
        ),
        findsOneWidget,
      );
    }
    expect(
      tester.widget<Text>(find.byKey(const Key('deps-ring-total-model'))).data,
      '${modelIds.length}/${modelIds.length}',
    );
    expect(
      _tabText(DepsCenter.model, '${modelIds.length}/${modelIds.length} 通过'),
      findsOneWidget,
    );

    await tester.tap(find.byKey(const Key('deps-tab-license')));
    await tester.pump();
    _expectVisibleCenter(tester, mode, DepsCenter.license);
    expect(
      tester.widget<Text>(find.byKey(const Key('deps-ring-total-license'))).data,
      '0/1',
    );
    fake.result('session', DepsStatus.pass, '会话有效');
    await tester.pump();
    expect(
      tester.widget<Text>(find.byKey(const Key('deps-ring-total-license'))).data,
      '1/1',
    );
    await tester.tap(find.byKey(const Key('deps-tab-resource')));
    await tester.pump();
    fake.doneFrame();
    fake.done();
    await tester.pumpAndSettle();
    _expectVisibleCenter(tester, mode, DepsCenter.resource);
    expect(find.text('共 $total 项依赖能力 · 全部就绪'), findsOneWidget);
  });

  testWidgets('三中心切换外框尺寸恒定,中部列表可上下滚动', (tester) async {
    final fake = _FakeDeps();
    await tester.pumpWidget(_harness(WorkMode.traditional, fake));
    await _openDialog(tester);
    const mode = WorkMode.traditional;
    final dialogFinder = find.byKey(const Key('deps-check-dialog'));
    final boxFinder =
        find.descendant(of: dialogFinder, matching: find.byType(Material)).first;
    final stable = tester.getRect(boxFinder);
    expect(stable.width, 672);
    expect(stable.height, lessThanOrEqualTo(600 - 48));
    expect(stable.height, greaterThan(400));
    for (final center in DepsCenter.values) {
      await tester.tap(find.byKey(Key('deps-tab-${center.name}')));
      await tester.pump();
      expect(tester.getRect(boxFinder), stable);
    }
    final groups = depsGroupsFor(mode);
    final scrollCenter = DepsCenter.values.reduce(
      (a, b) => groups[a]!.length >= groups[b]!.length ? a : b,
    );
    await tester.tap(find.byKey(Key('deps-tab-${scrollCenter.name}')));
    await tester.pump();
    final ids = groups[scrollCenter]!;
    final headerBefore =
        tester.getRect(find.byKey(const Key('deps-check-header')));
    final footerBefore =
        tester.getRect(find.byKey(const Key('deps-check-footer-note')));
    final firstBefore = tester.getRect(find.byKey(Key('deps-row-${ids.first}')));
    await tester.drag(find.byKey(const Key('deps-list')), const Offset(0, -150));
    await tester.pump();
    expect(
      tester.getRect(find.byKey(Key('deps-row-${ids.first}'))).top,
      lessThan(firstBefore.top),
    );
    expect(tester.getRect(boxFinder), stable);
    expect(
      tester.getRect(find.byKey(const Key('deps-check-header'))),
      headerBefore,
    );
    expect(
      tester.getRect(find.byKey(const Key('deps-check-footer-note'))),
      footerBefore,
    );
    fake.done();
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 400));
  });

  testWidgets('重检取消旧订阅并保留当前工作模式', (tester) async {
    final fake = _FakeDeps();
    await tester.pumpWidget(_harness(WorkMode.traditional, fake));
    await _openDialog(tester);
    const mode = WorkMode.traditional;
    final total = depsIdsFor(mode).length;
    expect(_rowText('检查中'), findsOneWidget);
    fake.result('modelcenter', DepsStatus.pass, '旧检查结果');
    await tester.pump();
    _expectVisibleCenter(tester, mode, DepsCenter.resource);
    await tester.tap(find.byKey(const Key('deps-check-recheck')));
    await tester.pump();

    expect(fake.requested, [mode, mode]);
    expect(fake.cancels, greaterThanOrEqualTo(1));
    expect(find.text('${mode.label} · 0/$total 通过'), findsOneWidget);
    expect(_rowText('检查中'), findsOneWidget);
    expect(find.text('正在检查 $total 项依赖能力…'), findsOneWidget);
    expect(find.text('旧检查结果'), findsNothing);
    for (final id in _expectedDepsIds) {
      fake.result(id, DepsStatus.pass);
    }
    fake.done();
    await tester.pumpAndSettle();
    expect(find.text('共 $total 项依赖能力 · 全部就绪'), findsOneWidget);
  });

  for (final closeStream in [false, true]) {
    testWidgets(
        '${closeStream ? '流关闭' : 'done 帧'}不把未返回的依赖伪造成通过', (tester) async {
      final fake = _FakeDeps();
      await tester.pumpWidget(_harness(WorkMode.ai, fake));
      await _openDialog(tester);
      const mode = WorkMode.ai;
      final total = depsIdsFor(mode).length;
      fake.result('engine', DepsStatus.pass, '引擎可用');
      await tester.pump();
      if (closeStream) {
        fake.done();
      } else {
        fake.doneFrame();
      }
      await tester.pump();
      expect(_rowText('通过'), findsOneWidget);
      expect(_rowText('待检查'), findsNothing);
      expect(find.text('${total - 1} 项待完成'), findsOneWidget);
      expect(find.text('全部就绪'), findsOneWidget);
      expect(_tabText(DepsCenter.model, '检查中'), findsOneWidget);
      expect(_tabText(DepsCenter.license, '检查中'), findsOneWidget);
      expect(find.text('共 $total 项依赖能力 · 全部就绪'), findsNothing);
      await tester.tap(find.byKey(const Key('deps-check-dialog-close')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('deps-check-dialog')), findsNothing);
      expect(tester.takeException(), isNull);
    });
  }

  testWidgets('完成后自动聚焦首个降级中心(admin 无缺失级)', (tester) async {
    final fake = _FakeDeps();
    await tester.pumpWidget(_harness(WorkMode.ai, fake));
    await _openDialog(tester);
    const mode = WorkMode.ai;
    for (final id in _expectedDepsIds) {
      fake.result(
        id,
        id == 'session' ? DepsStatus.degraded : DepsStatus.pass,
        id == 'session' ? '登录已过期' : '',
      );
      await tester.pump();
    }
    fake.doneFrame();
    await tester.pump();
    _expectVisibleCenter(tester, mode, DepsCenter.license);
    _expectTabSelected(tester, DepsCenter.license, true);
    expect(_rowText('降级可用'), findsOneWidget);
    expect(find.text('登录已过期'), findsOneWidget);
    expect(_tabText(DepsCenter.license, '1 降级'), findsOneWidget);
    expect(find.byKey(const Key('deps-legend-fail')), findsNothing);

    await tester.tap(find.byKey(const Key('deps-check-recheck')));
    await tester.pump();
    for (final id in _expectedDepsIds) {
      fake.result(id, id == 'modelweights' ? DepsStatus.degraded : DepsStatus.pass);
      await tester.pump();
    }
    fake.doneFrame();
    await tester.pump();
    _expectVisibleCenter(tester, mode, DepsCenter.model);
    expect(_rowText('降级可用'), findsOneWidget);
    expect(_tabText(DepsCenter.model, '1 降级'), findsOneWidget);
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

  testWidgets('中心动作按钮按注入回调显示并触发', (tester) async {
    final fake = _FakeDeps();
    var opens = 0;
    var manages = 0;
    await tester.pumpWidget(_harness(
      WorkMode.ai,
      fake,
      onOpenModelCenter: () async {
        opens++;
      },
      onManageLicense: () {
        manages++;
      },
    ));
    await _openDialog(tester);
    expect(find.byKey(const Key('deps-open-model-center')), findsNothing);
    expect(find.byKey(const Key('deps-manage-license')), findsNothing);

    await tester.tap(find.byKey(const Key('deps-tab-model')));
    await tester.pump();
    final open = find.byKey(const Key('deps-open-model-center'));
    expect(open, findsOneWidget);
    expect(
      find.descendant(of: open, matching: find.text('打开模型中心 ↗')),
      findsOneWidget,
    );
    expect(find.byKey(const Key('deps-manage-license')), findsNothing);
    await tester.tap(open);
    await tester.pump();
    expect(opens, 1);

    await tester.tap(find.byKey(const Key('deps-tab-license')));
    await tester.pump();
    final manage = find.byKey(const Key('deps-manage-license'));
    expect(manage, findsOneWidget);
    expect(
      find.descendant(of: manage, matching: find.text('管理授权')),
      findsOneWidget,
    );
    expect(find.byKey(const Key('deps-open-model-center')), findsNothing);
    await tester.tap(manage);
    await tester.pump();
    expect(manages, 1);

    await tester.tap(find.byKey(const Key('deps-tab-resource')));
    await tester.pump();
    expect(find.byKey(const Key('deps-open-model-center')), findsNothing);
    expect(find.byKey(const Key('deps-manage-license')), findsNothing);
  });

  testWidgets('未注入回调时任何中心都不显示动作按钮', (tester) async {
    final fake = _FakeDeps();
    await tester.pumpWidget(_harness(WorkMode.ai, fake));
    await _openDialog(tester);
    for (final center in DepsCenter.values) {
      await tester.tap(find.byKey(Key('deps-tab-${center.name}')));
      await tester.pump();
      expect(find.byKey(const Key('deps-open-model-center')), findsNothing);
      expect(find.byKey(const Key('deps-manage-license')), findsNothing);
    }
  });
}