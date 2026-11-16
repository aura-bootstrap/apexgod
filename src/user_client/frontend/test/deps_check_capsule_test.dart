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

Finder _tabText(DepsCenter center, String text) => find.descendant(
      of: find.byKey(Key('deps-tab-${center.name}')),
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
      final pending = visible.length - 1;
      final rects = _rowRects(tester, visible);
      final listTopBefore = tester.getRect(find.byKey(const Key('deps-list'))).top;
      expect(find.byType(CircularProgressIndicator), findsNWidgets(visible.length));
      expect(_rowText('检查中'), findsNWidgets(visible.length));
      fake.result(visible.first, DepsStatus.pass, '已确认通过');
      await tester.pump();
      expect(find.byType(CircularProgressIndicator), findsNWidgets(pending));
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
      expect(_rowText('待检查'), findsNWidgets(pending));
      expect(_rowText('检查已暂停，可重新检查'), findsNWidgets(pending));
      final note = switch (stop) {
        'engineDown' => '引擎未连接 · 检查已中断',
        'error' => '检查失败 · 可重新检查',
        _ => '${total - 1} 项待完成',
      };
      expect(find.text(note), findsOneWidget);
      expect(find.text('$pending 待完成'), findsOneWidget);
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

  testWidgets('打开即自动检查当前模式并预置三中心详单', (tester) async {
    final fake = _FakeDeps();
    await tester.pumpWidget(_harness(WorkMode.ai, fake));
    expect(fake.requested, isEmpty);

    await _openDialog(tester);
    const mode = WorkMode.ai;
    final groups = depsGroupsFor(mode);
    final visible = groups[DepsCenter.resource]!;
    final total = depsIdsFor(mode).length;
    expect(fake.requested, [mode]);
    expect(find.byKey(const Key('deps-check-dialog')), findsOneWidget);
    final header = find.byKey(const Key('deps-check-header'));
    final titleFinder =
        find.descendant(of: header, matching: find.text('依赖检查'));
    expect(titleFinder, findsOneWidget);
    expect(find.text('${mode.label} · 0/$total 通过'), findsOneWidget);
    expect(find.byKey(const Key('deps-list')), findsOneWidget);
    expect(tester.getRect(find.byKey(const Key('deps-notice'))).height, 0);
    expect(find.text('所有检查项已列出，检查过程中清单与布局保持不变'), findsNothing);
    expect(find.text('全部项目同时检查，完成一项更新一项'), findsNothing);
    expect(find.text('$total 项检查并发执行，结果在原位置更新'), findsNothing);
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
      tester.getRect(find.byKey(Key('deps-row-${visible.first}'))).top -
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
    expect(find.text(kDepsCenterLabels[DepsCenter.resource]!), findsNWidgets(2));
    expect(find.text(kDepsCenterLabels[DepsCenter.model]!), findsOneWidget);
    expect(find.text(kDepsCenterLabels[DepsCenter.license]!), findsOneWidget);
    expect(find.text('资源清单 · 媒体工具链 · 蒙版 / 字体'), findsOneWidget);
    expect(
      tester.getSize(find.byKey(const Key('deps-ring-resource'))),
      const Size(88, 88),
    );
    expect(
      tester.widget<Text>(find.byKey(const Key('deps-ring-total-resource'))).data,
      '0/${visible.length}',
    );
    expect(find.byKey(const Key('deps-legend-pass')), findsOneWidget);
    expect(find.byKey(const Key('deps-legend-degraded')), findsOneWidget);
    expect(find.byKey(const Key('deps-legend-waiting')), findsOneWidget);
    expect(find.byKey(const Key('deps-legend-fail')), findsNothing);
    expect(
      find.descendant(
        of: find.byKey(const Key('deps-legend-waiting')),
        matching: find.text('${visible.length}'),
      ),
      findsOneWidget,
    );
    _expectVisibleCenter(tester, mode, DepsCenter.resource);
    for (final id in visible) {
      expect(find.text(depsLabel(id)), findsOneWidget);
      expect(find.text(depsDescription(id)), findsOneWidget);
    }
    expect(_rowText('检查中'), findsNWidgets(visible.length));
    expect(find.text('正在检查，结果将在此处显示…'), findsNWidgets(visible.length));
    expect(find.text('正在检查 $total 项依赖能力…'), findsOneWidget);
    expect(find.byKey(const Key('deps-open-model-center')), findsNothing);
    expect(find.byKey(const Key('deps-manage-license')), findsNothing);
  });

  testWidgets('Tab 切换逐中心展示明细与环计数', (tester) async {
    final fake = _FakeDeps();
    await tester.pumpWidget(_harness(WorkMode.traditional, fake));
    await _openDialog(tester);
    const mode = WorkMode.traditional;
    final groups = depsGroupsFor(mode);
    for (final center in [DepsCenter.model, DepsCenter.license, DepsCenter.resource]) {
      await tester.tap(find.byKey(Key('deps-tab-${center.name}')));
      await tester.pump();
      final ids = groups[center]!;
      _expectVisibleCenter(tester, mode, center);
      _expectTabSelected(tester, center, true);
      expect(
        tester.getSize(find.byKey(Key('deps-ring-${center.name}'))),
        const Size(88, 88),
      );
      expect(
        tester.widget<Text>(find.byKey(Key('deps-ring-total-${center.name}'))).data,
        '0/${ids.length}',
      );
      expect(
        find.descendant(
          of: find.byKey(const Key('deps-legend-waiting')),
          matching: find.text('${ids.length}'),
        ),
        findsOneWidget,
      );
      expect(_rowText('检查中'), findsNWidgets(ids.length));
    }
    fake.result('modelcenter', DepsStatus.pass);
    await tester.pump();
    await tester.tap(find.byKey(const Key('deps-tab-model')));
    await tester.pump();
    final modelIds = groups[DepsCenter.model]!;
    expect(
      tester.widget<Text>(find.byKey(const Key('deps-ring-total-model'))).data,
      '1/${modelIds.length}',
    );
    expect(_tabText(DepsCenter.model, '检查中'), findsOneWidget);
    for (final id in modelIds.where((id) => id != 'modelcenter')) {
      fake.result(id, DepsStatus.pass);
      await tester.pump();
    }
    expect(
      tester.widget<Text>(find.byKey(const Key('deps-ring-total-model'))).data,
      '${modelIds.length}/${modelIds.length}',
    );
    expect(
      _tabText(DepsCenter.model, '${modelIds.length}/${modelIds.length} 通过'),
      findsOneWidget,
    );
    expect(_rowText('通过'), findsNWidgets(modelIds.length));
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

  testWidgets('完成后自动聚焦首个缺失中心', (tester) async {
    final fake = _FakeDeps();
    await tester.pumpWidget(_harness(WorkMode.traditional, fake));
    await _openDialog(tester);
    const mode = WorkMode.traditional;
    for (final id in depsIdsFor(mode)) {
      fake.result(
        id,
        id == 'modelweights' ? DepsStatus.fail : DepsStatus.pass,
        id == 'modelweights' ? '权重盘点为空' : '',
      );
      await tester.pump();
    }
    fake.doneFrame();
    await tester.pump();
    _expectVisibleCenter(tester, mode, DepsCenter.model);
    _expectTabSelected(tester, DepsCenter.model, true);
    _expectTabSelected(tester, DepsCenter.resource, false);
    expect(_rowText('缺失'), findsOneWidget);
    expect(find.text('权重盘点为空'), findsOneWidget);
    expect(find.byKey(const Key('deps-legend-fail')), findsOneWidget);
    expect(_tabText(DepsCenter.model, '1 缺失'), findsOneWidget);
    final resLen = depsGroupsFor(mode)[DepsCenter.resource]!.length;
    expect(_tabText(DepsCenter.resource, '$resLen/$resLen 通过'), findsOneWidget);
  });

  testWidgets('完成后无缺失则聚焦首个降级中心,资源降级留在资源', (tester) async {
    final fake = _FakeDeps();
    await tester.pumpWidget(_harness(WorkMode.traditional, fake));
    await _openDialog(tester);
    const mode = WorkMode.traditional;
    for (final id in depsIdsFor(mode)) {
      fake.result(id, id == 'modelweights' ? DepsStatus.degraded : DepsStatus.pass);
      await tester.pump();
    }
    fake.doneFrame();
    await tester.pump();
    _expectVisibleCenter(tester, mode, DepsCenter.model);
    expect(_rowText('降级可用'), findsOneWidget);
    expect(_tabText(DepsCenter.model, '1 降级'), findsOneWidget);

    await tester.tap(find.byKey(const Key('deps-check-recheck')));
    await tester.pump();
    for (final id in depsIdsFor(mode)) {
      fake.result(id, id == 'opencl' ? DepsStatus.degraded : DepsStatus.pass);
      await tester.pump();
    }
    fake.doneFrame();
    await tester.pump();
    _expectVisibleCenter(tester, mode, DepsCenter.resource);
    expect(_rowText('降级可用'), findsOneWidget);
    expect(_tabText(DepsCenter.resource, '1 降级'), findsOneWidget);
  });

  testWidgets('全部通过时完成后回到资源中心', (tester) async {
    final fake = _FakeDeps();
    await tester.pumpWidget(_harness(WorkMode.traditional, fake));
    await _openDialog(tester);
    const mode = WorkMode.traditional;
    for (final id in depsIdsFor(mode)) {
      fake.result(id, DepsStatus.pass);
      await tester.pump();
    }
    fake.doneFrame();
    await tester.pump();
    _expectVisibleCenter(tester, mode, DepsCenter.resource);
    expect(
      find.text('共 ${depsIdsFor(mode).length} 项依赖能力 · 全部就绪'),
      findsOneWidget,
    );
  });

  testWidgets('手动选择中心后完成帧不再自动切换', (tester) async {
    final fake = _FakeDeps();
    await tester.pumpWidget(_harness(WorkMode.traditional, fake));
    await _openDialog(tester);
    const mode = WorkMode.traditional;
    await tester.tap(find.byKey(const Key('deps-tab-license')));
    await tester.pump();
    for (final id in depsIdsFor(mode)) {
      fake.result(id, id == 'modelweights' ? DepsStatus.fail : DepsStatus.pass);
      await tester.pump();
    }
    fake.doneFrame();
    await tester.pump();
    _expectVisibleCenter(tester, mode, DepsCenter.license);
    _expectTabSelected(tester, DepsCenter.license, true);
    expect(_tabText(DepsCenter.model, '1 缺失'), findsOneWidget);
  });

  testWidgets('逐行独立回流并通过行显示打勾动画', (tester) async {
    final fake = _FakeDeps();
    await tester.pumpWidget(_harness(WorkMode.traditional, fake));
    await _openDialog(tester);
    const mode = WorkMode.traditional;
    final groups = depsGroupsFor(mode);
    final first = groups[DepsCenter.resource]!.first;
    fake.result(first, DepsStatus.pass);
    await tester.pump();
    expect(_rowText('通过'), findsOneWidget);
    expect(
      _rowText('检查中'),
      findsNWidgets(groups[DepsCenter.resource]!.length - 1),
    );
    expect(find.byIcon(Icons.check_circle), findsOneWidget);

    for (final center in [DepsCenter.model, DepsCenter.license, DepsCenter.resource]) {
      await tester.tap(find.byKey(Key('deps-tab-${center.name}')));
      await tester.pump();
      final ids = groups[center]!;
      for (final id in ids) {
        fake.result(id, DepsStatus.pass);
        await tester.pump();
      }
      expect(_rowText('通过'), findsNWidgets(ids.length));
    }
    fake.doneFrame();
    await tester.pump();
    _expectVisibleCenter(tester, mode, DepsCenter.resource);
    expect(
      find.text('共 ${depsIdsFor(mode).length} 项依赖能力 · 全部就绪'),
      findsOneWidget,
    );
  });

  testWidgets('结果、长明细与清单外帧均不改变当前中心布局', (tester) async {
    final fake = _FakeDeps();
    await tester.pumpWidget(_harness(WorkMode.traditional, fake));
    await _openDialog(tester);
    const mode = WorkMode.traditional;
    final ids = depsGroupsFor(mode)[DepsCenter.resource]!;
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

    fake.doneFrame();
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 400));
    _expectLayout(tester, ids, dialog, list, rows);

    await tester.tap(find.byKey(const Key('deps-tab-model')));
    await tester.pump();
    final modelIds = depsGroupsFor(mode)[DepsCenter.model]!;
    final modelDialog = tester.getRect(find.byKey(const Key('deps-check-dialog')));
    final modelList = tester.getRect(find.byKey(const Key('deps-list')));
    final modelRows = _rowRects(tester, modelIds);
    for (final id in modelIds) {
      fake.result(id, DepsStatus.pass, '$id 长明细同样不撑高卡片');
      await tester.pump();
      _expectLayout(tester, modelIds, modelDialog, modelList, modelRows);
    }
    fake.done();
    await tester.pump();
  });

  testWidgets('缺失展示明细，非致命项展示降级可用', (tester) async {
    final fake = _FakeDeps();
    await tester.pumpWidget(_harness(WorkMode.traditional, fake));
    await _openDialog(tester);
    const mode = WorkMode.traditional;
    await _emitAll(tester, fake, mode, status: {
      'mask': DepsStatus.fail,
      'opencl': DepsStatus.degraded,
      'modelcenter': DepsStatus.degraded,
      'modelcomponents': DepsStatus.degraded,
    }, detail: {
      'mask': '缺少 mode1 模板集',
    });

    expect(_rowText('缺失'), findsOneWidget);
    expect(find.text('缺少 mode1 模板集'), findsOneWidget);
    expect(_rowText('降级可用'), findsOneWidget);
    expect(find.byKey(const Key('deps-legend-fail')), findsOneWidget);
    expect(find.text('3 项降级可用 · 不影响开始任务'), findsOneWidget);
    expect(find.byKey(const Key('deps-check-recheck')), findsOneWidget);
    expect(_tabText(DepsCenter.resource, '1 缺失'), findsOneWidget);
    expect(_tabText(DepsCenter.model, '2 降级'), findsOneWidget);
    expect(_tabText(DepsCenter.license, '1/1 通过'), findsOneWidget);
    final total = depsIdsFor(mode).length;
    expect(
      find.text('${mode.label} · ${total - 4}/$total 通过 · 3 降级 · 1 缺失'),
      findsOneWidget,
    );

    await tester.tap(find.byKey(const Key('deps-tab-model')));
    await tester.pump();
    expect(_rowText('降级可用'), findsNWidgets(2));
    expect(
      tester.widget<Text>(find.byKey(const Key('deps-ring-total-model'))).data,
      '1/3',
    );
  });

  testWidgets('重检取消旧订阅、回到资源中心并重新检查同一模式', (tester) async {
    final fake = _FakeDeps();
    await tester.pumpWidget(_harness(WorkMode.traditional, fake));
    await _openDialog(tester);
    const mode = WorkMode.traditional;
    await _emitAll(tester, fake, mode);
    await tester.tap(find.byKey(const Key('deps-tab-license')));
    await tester.pump();

    await tester.tap(find.byKey(const Key('deps-check-recheck')));
    await tester.pump();
    expect(fake.requested, [mode, mode]);
    expect(fake.cancels, greaterThanOrEqualTo(1));
    _expectVisibleCenter(tester, mode, DepsCenter.resource);
    expect(
      find.text('${mode.label} · 0/${depsIdsFor(mode).length} 通过'),
      findsOneWidget,
    );
    final resLen = depsGroupsFor(mode)[DepsCenter.resource]!.length;
    expect(_rowText('检查中'), findsNWidgets(resLen));
    for (final center in DepsCenter.values) {
      expect(_tabText(center, '检查中'), findsOneWidget);
    }
    fake.done();
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 400));
  });

  testWidgets('引擎未连接与传输错误保留当前中心列表和固定布局', (tester) async {
    final fake = _FakeDeps();
    await tester.pumpWidget(_harness(WorkMode.ai, fake));
    await _openDialog(tester);
    const mode = WorkMode.ai;
    final ids = depsGroupsFor(mode)[DepsCenter.resource]!;
    final dialog = tester.getRect(find.byKey(const Key('deps-check-dialog')));
    final list = tester.getRect(find.byKey(const Key('deps-list')));
    final rows = _rowRects(tester, ids);
    _expectLayout(tester, ids, dialog, list, rows);

    fake.engineDown();
    await tester.pump();
    expect(find.byKey(const Key('deps-engine-down')), findsOneWidget);
    expect(find.byKey(const Key('deps-list')), findsOneWidget);
    expect(tester.getRect(find.byKey(const Key('deps-engine-down'))).height, 38);
    expect(_rowText('待检查'), findsNWidgets(ids.length));
    final errorDialog = tester.getRect(find.byKey(const Key('deps-check-dialog')));
    final errorList = tester.getRect(find.byKey(const Key('deps-list')));
    final errorRows = _rowRects(tester, ids);
    _expectLayout(tester, ids, errorDialog, errorList, errorRows);

    await tester.tap(find.byKey(const Key('deps-tab-model')));
    await tester.pump();
    _expectVisibleCenter(tester, mode, DepsCenter.model);
    await tester.tap(find.byKey(const Key('deps-tab-resource')));
    await tester.pump();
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