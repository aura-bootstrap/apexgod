import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:fengshen_admin_client/deps_check.dart';
import 'package:fengshen_admin_client/theme.dart';
import 'package:fengshen_admin_client/widgets/deps_check_capsule.dart';
import 'package:fengshen_admin_client/work_mode.dart';

const _expectedDepsIds = [
  'engine',
  'modelcenter',
  'modelcomponents',
  'modelweights',
  'session',
];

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

/// 方案 C 弹窗宽 830、传统模式高约 672,默认 800×600 测试视口放不下。
Future<void> _boot(
  WidgetTester tester,
  WorkMode mode,
  _FakeDeps fake, {
  Future<void> Function()? onOpenModelCenter,
  VoidCallback? onManageLicense,
  Size size = const Size(1280, 900),
}) async {
  tester.view.physicalSize = size;
  tester.view.devicePixelRatio = 1.0;
  addTearDown(tester.view.resetPhysicalSize);
  addTearDown(tester.view.resetDevicePixelRatio);
  await tester.pumpWidget(_harness(
    mode,
    fake,
    onOpenModelCenter: onOpenModelCenter,
    onManageLicense: onManageLicense,
  ));
}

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

Finder _allRows() => find.byWidgetPredicate((widget) {
      final key = widget.key;
      return key is ValueKey<String> && key.value.startsWith('deps-row-');
    });

Finder _rowText(String text) =>
    find.descendant(of: _allRows(), matching: find.text(text));

/// Dialog 自身的 RenderBox 铺满整屏,可见弹窗尺寸须取其 Material 面。
Rect _dialogRect(WidgetTester tester) => tester.getRect(
      find
          .descendant(
            of: find.byKey(const Key('deps-check-dialog')),
            matching: find.byType(Material),
          )
          .first,
    );

Rect _detailDialogRect(WidgetTester tester) => tester.getRect(
      find
          .descendant(
            of: find.byKey(const Key('deps-resource-detail-dialog')),
            matching: find.byType(Material),
          )
          .first,
    );

Finder _card(DepsCenter center) => find.byKey(Key('deps-card-${center.name}'));

Finder _cardBox(DepsCenter center) =>
    find.ancestor(of: _card(center), matching: find.byType(AnimatedContainer)).first;

Finder _cardText(DepsCenter center, String text) =>
    find.descendant(of: _card(center), matching: find.text(text));

Finder _detailText(String text) => find.descendant(
      of: find.byKey(const Key('deps-resource-detail-dialog')),
      matching: find.text(text),
    );

String _stateText(WidgetTester tester, DepsCenter center) =>
    tester.widget<Text>(find.byKey(Key('deps-state-${center.name}'))).data!;

String _noteText(WidgetTester tester, DepsCenter center) =>
    tester.widget<Text>(find.byKey(Key('deps-card-note-${center.name}'))).data!;

String _ringText(WidgetTester tester, DepsCenter center) =>
    tester.widget<Text>(find.byKey(Key('deps-ring-total-${center.name}'))).data!;

int _maxRows(WorkMode mode) => depsGroupsFor(mode)
    .values
    .map((ids) => ids.length)
    .reduce((a, b) => a > b ? a : b);

/// 卡片外框高 = 头 62 + 环 78 + 清单区(1 + 52×最长清单) + 动作条 49 + 上下边框 2。
double _cardHeight(WorkMode mode) => 62 + 78 + 1 + _maxRows(mode) * 52 + 49 + 2;

double _dialogHeight(WorkMode mode) => 72 + 32 + _cardHeight(mode) + 64;

Map<String, Rect> _rowRects(WidgetTester tester, WorkMode mode) => {
      for (final id in depsIdsFor(mode))
        id: tester.getRect(find.byKey(Key('deps-row-$id'))),
    };

void _expectLayout(
  WidgetTester tester,
  WorkMode mode,
  Rect dialog,
  Rect list,
  Map<String, Rect> rows,
) {
  expect(_dialogRect(tester), dialog);
  expect(tester.getRect(find.byKey(const Key('deps-list'))), list);
  expect(_rowRects(tester, mode), rows);
}

void _expectThreeCards(WidgetTester tester, WorkMode mode) {
  final boxes = {
    for (final center in DepsCenter.values)
      center: tester.getRect(_cardBox(center)),
  };
  final list = tester.getRect(find.byKey(const Key('deps-list')));
  final anchor = boxes[DepsCenter.resource]!;
  for (final center in DepsCenter.values) {
    expect(boxes[center]!.width, closeTo(anchor.width, 0.01));
    expect(boxes[center]!.height, closeTo(anchor.height, 0.01));
    expect(boxes[center]!.top, closeTo(anchor.top, 0.01));
    expect(find.byKey(Key('deps-card-${center.name}')), findsOneWidget);
    expect(find.byKey(Key('deps-ring-${center.name}')), findsOneWidget);
  }
  expect(anchor.left, closeTo(list.left + 16, 0.01));
  expect(boxes[DepsCenter.license]!.right, closeTo(list.right - 16, 0.01));
  expect(
    boxes[DepsCenter.model]!.left - boxes[DepsCenter.resource]!.right,
    closeTo(14, 0.01),
  );
  expect(
    boxes[DepsCenter.license]!.left - boxes[DepsCenter.model]!.right,
    closeTo(14, 0.01),
  );
  for (final entry in depsGroupsFor(mode).entries) {
    for (final id in entry.value) {
      expect(find.byKey(Key('deps-row-$id')), findsOneWidget);
      expect(
        find.descendant(
          of: _card(entry.key),
          matching: find.byKey(Key('deps-row-$id')),
        ),
        findsOneWidget,
      );
    }
  }
  expect(find.byKey(const Key('deps-center-tabs')), findsNothing);
  expect(find.byKey(const Key('deps-list-top-border')), findsNothing);
  for (final center in DepsCenter.values) {
    expect(find.byKey(Key('deps-tab-${center.name}')), findsNothing);
  }
  for (final legend in ['pass', 'degraded', 'waiting', 'fail']) {
    expect(find.byKey(Key('deps-legend-$legend')), findsNothing);
  }
}

void _expectCardBorder(WidgetTester tester, DepsCenter center, Color color) {
  final box = tester.widget<AnimatedContainer>(_cardBox(center));
  final decoration = box.decoration! as BoxDecoration;
  expect(decoration.border!.top.color, color);
}

void main() {
  for (final stop in ['done', 'close', 'engineDown', 'error']) {
    testWidgets('暂停投影 $stop 停止等待动画且重检恢复检查中', (tester) async {
      final fake = _FakeDeps();
      await _boot(tester, WorkMode.ai, fake);
      await _openDialog(tester);
      const mode = WorkMode.ai;
      final total = depsIdsFor(mode).length;
      final passedId = depsGroupsFor(mode)[DepsCenter.resource]!.first;
      final pending = total - 1;
      final rects = _rowRects(tester, mode);
      final listTopBefore =
          tester.getRect(find.byKey(const Key('deps-list'))).top;
      expect(find.byType(CircularProgressIndicator), findsNWidgets(total));
      expect(_rowText('检查中'), findsNWidgets(total));
      fake.result(passedId, DepsStatus.pass, '已确认通过');
      await tester.pump();
      expect(find.byType(CircularProgressIndicator), findsNWidgets(pending));
      final passedRow = find.byKey(Key('deps-row-$passedId'));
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
        _ => '$pending 项待完成',
      };
      expect(find.text(note), findsOneWidget);
      expect(_rowText('通过'), findsOneWidget);
      expect(_rowText('缺失'), findsNothing);
      expect(_rowText('已确认通过'), findsOneWidget);
      expect(find.text('${mode.label} · 1/$total 通过'), findsOneWidget);
      for (final center in DepsCenter.values) {
        final waiting = depsGroupsFor(mode)[center]!
            .where((id) => id != passedId)
            .length;
        expect(
          _stateText(tester, center),
          waiting > 0
              ? '$waiting 待完成'
              : center == DepsCenter.license
                  ? '授权有效'
                  : '全部通过',
        );
      }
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
      for (final id in depsIdsFor(mode)) {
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
      expect(find.byType(CircularProgressIndicator), findsNWidgets(total));
      expect(_rowText('检查中'), findsNWidgets(total));
      expect(_rowText('正在检查，结果将在此处显示…'), findsNWidgets(total));
      expect(_rowText('待检查'), findsNothing);
      expect(_rowText('已确认通过'), findsNothing);
      await tester.tap(find.byKey(const Key('deps-check-dialog-close')));
      await tester.pumpAndSettle();
      expect(tester.takeException(), isNull);
    });
  }

  testWidgets('打开即并发检查全部依赖，三卡横排等高且预列全部详单', (tester) async {
    final fake = _FakeDeps();
    await _boot(tester, WorkMode.ai, fake);
    expect(fake.requested, isEmpty);

    await _openDialog(tester);
    const mode = WorkMode.ai;
    final groups = depsGroupsFor(mode);
    final total = depsIdsFor(mode).length;
    expect(fake.requested, [mode]);
    final dialog = find.byKey(const Key('deps-check-dialog'));
    final dialogRect = _dialogRect(tester);
    expect(dialogRect.width, 830);
    expect(dialogRect.height, closeTo(_dialogHeight(mode), 0.01));
    expect(find.byKey(const Key('deps-cards')), findsOneWidget);
    expect(
      tester.widget(find.byKey(const Key('deps-cards'))),
      isA<Row>(),
    );
    _expectThreeCards(tester, mode);
    for (final center in DepsCenter.values) {
      expect(
        tester.getRect(_cardBox(center)).height,
        closeTo(_cardHeight(mode), 0.01),
      );
      expect(
        tester.getSize(find.byKey(Key('deps-ring-${center.name}'))),
        const Size(64, 64),
      );
      expect(_ringText(tester, center), '0/${groups[center]!.length}');
      expect(_stateText(tester, center), '检查中');
      expect(_noteText(tester, center), '等待检查结果');
      expect(_cardText(center, kDepsCenterLabels[center]!), findsOneWidget);
    }

    final header = find.byKey(const Key('deps-check-header'));
    final titleFinder =
        find.descendant(of: header, matching: find.text('依赖检查'));
    expect(titleFinder, findsOneWidget);
    expect(find.text('${mode.label} · 0/$total 通过'), findsOneWidget);
    expect(tester.getRect(find.byKey(const Key('deps-notice'))).height, 0);
    expect(find.text('所有检查项已列出，检查过程中清单与布局保持不变'), findsNothing);
    expect(find.byIcon(Icons.verified_user_outlined), findsNothing);
    final dialogContext = tester.element(dialog);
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
    final recheck =
        tester.widget<FilledButton>(find.byKey(const Key('deps-check-recheck')));
    expect(recheck.style?.textStyle?.resolve({}), isNull);
    final buttonTextStyle =
        Theme.of(dialogContext).filledButtonTheme.style?.textStyle?.resolve({});
    expect(buttonTextStyle?.fontSize, 13);
    expect(buttonTextStyle?.fontWeight, FontWeight.w600);
    expect(buttonTextStyle?.fontFamily, AppConst.fontFamily);

    for (final id in depsIdsFor(mode)) {
      final row = tester.getRect(find.byKey(Key('deps-row-$id')));
      expect(row.height, 52);
      expect(find.text(depsLabel(id)), findsOneWidget);
    }
    expect(_rowText('检查中'), findsNWidgets(total));
    expect(_rowText('正在检查，结果将在此处显示…'), findsNWidgets(total));
    expect(find.byType(CircularProgressIndicator), findsNWidgets(total));
    expect(find.text('正在检查 $total 项依赖能力…'), findsOneWidget);
    expect(find.byKey(const Key('deps-resource-detail')), findsOneWidget);
    expect(find.byKey(const Key('deps-open-model-center')), findsNothing);
    expect(find.byKey(const Key('deps-manage-license')), findsNothing);
    expect(find.byKey(const Key('deps-resource-detail-dialog')), findsNothing);
  });

  testWidgets('窄屏退化为纵向堆叠且卡片内部结构不变', (tester) async {
    final fake = _FakeDeps();
    await _boot(tester, WorkMode.ai, fake, size: const Size(620, 900));
    await _openDialog(tester);
    const mode = WorkMode.ai;
    final dialogRect = _dialogRect(tester);
    expect(dialogRect.width, 572);
    expect(tester.widget(find.byKey(const Key('deps-cards'))), isA<Column>());
    final boxes = [
      for (final center in DepsCenter.values) tester.getRect(_cardBox(center)),
    ];
    for (var i = 0; i < boxes.length; i++) {
      expect(boxes[i].width, closeTo(540, 0.01));
      expect(boxes[i].height, closeTo(_cardHeight(mode), 0.01));
      expect(boxes[i].left, closeTo(dialogRect.left + 16, 0.01));
      if (i > 0) {
        expect(boxes[i].top - boxes[i - 1].bottom, closeTo(14, 0.01));
      }
    }
    for (final center in DepsCenter.values) {
      expect(
        tester.getSize(find.byKey(Key('deps-ring-${center.name}'))),
        const Size(64, 64),
      );
      expect(_stateText(tester, center), '检查中');
      for (final id in depsGroupsFor(mode)[center]!) {
        expect(
          tester.getRect(find.byKey(Key('deps-row-$id'))).height,
          52,
        );
      }
    }
    expect(_rowText('检查中'), findsNWidgets(depsIdsFor(mode).length));
    expect(find.byKey(const Key('deps-resource-detail')), findsOneWidget);
  });

  testWidgets('逐行独立回流并通过行显示打勾动画', (tester) async {
    final fake = _FakeDeps();
    await _boot(tester, WorkMode.traditional, fake);
    await _openDialog(tester);
    const mode = WorkMode.traditional;
    final groups = depsGroupsFor(mode);
    final total = depsIdsFor(mode).length;
    final first = groups[DepsCenter.resource]!.first;
    final dialog = _dialogRect(tester);
    final list = tester.getRect(find.byKey(const Key('deps-list')));
    final rects = _rowRects(tester, mode);

    fake.result(first, DepsStatus.pass);
    await tester.pump();
    expect(_rowText('通过'), findsOneWidget);
    expect(_rowText('检查中'), findsNWidgets(total - 1));
    expect(find.byIcon(Icons.check_circle), findsOneWidget);
    _expectLayout(tester, mode, dialog, list, rects);
    expect(_ringText(tester, DepsCenter.resource), '1/${groups[DepsCenter.resource]!.length}');

    for (final id in depsIdsFor(mode).where((id) => id != first)) {
      fake.result(id, DepsStatus.pass);
      await tester.pump();
    }
    fake.doneFrame();
    await tester.pump();
    expect(_rowText('通过'), findsNWidgets(total));
    _expectLayout(tester, mode, dialog, list, rects);
    expect(
      find.text('共 $total 项依赖能力 · 全部就绪'),
      findsOneWidget,
    );
    await tester.pump(const Duration(milliseconds: 400));
    // 胶囊 InkWell 的水波淡出比行打勾动画更久,须一并跑完才算静止。
    await tester.pump(const Duration(milliseconds: 400));
    expect(tester.binding.hasScheduledFrame, isFalse);
  });

  testWidgets('结果、长明细与清单外帧均不改变三卡布局', (tester) async {
    final fake = _FakeDeps();
    await _boot(tester, WorkMode.traditional, fake);
    await _openDialog(tester);
    const mode = WorkMode.traditional;
    final dialog = _dialogRect(tester);
    final list = tester.getRect(find.byKey(const Key('deps-list')));
    final rects = _rowRects(tester, mode);
    final cards = {
      for (final center in DepsCenter.values)
        center: tester.getRect(_cardBox(center)),
    };

    for (final id in depsIdsFor(mode)) {
      fake.result(id, DepsStatus.pass, '$id 检查通过，详细结果仍保持单行显示，不撑高卡片');
      await tester.pump();
      _expectLayout(tester, mode, dialog, list, rects);
      for (final center in DepsCenter.values) {
        expect(tester.getRect(_cardBox(center)), cards[center]);
      }
    }
    fake.result('unexpected', DepsStatus.fail, '清单外结果不得追加新行');
    await tester.pump();
    _expectLayout(tester, mode, dialog, list, rects);
    expect(find.text('清单外结果不得追加新行'), findsNothing);
    expect(_allRows(), findsNWidgets(depsIdsFor(mode).length));

    fake.doneFrame();
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 400));
    _expectLayout(tester, mode, dialog, list, rects);
  });

  testWidgets('降级落在对应卡片，admin 无缺失级', (tester) async {
    final fake = _FakeDeps();
    await _boot(tester, WorkMode.ai, fake);
    await _openDialog(tester);
    const mode = WorkMode.ai;
    await _emitAll(tester, fake, mode, status: {
      'session': DepsStatus.degraded,
      'modelweights': DepsStatus.degraded,
    }, detail: {
      'session': '登录已过期',
      'modelweights': '权重清单不完整',
    });

    final t = tester.element(find.byKey(const Key('deps-check-dialog'))).tokens;
    expect(_rowText('缺失'), findsNothing);
    expect(_rowText('降级可用'), findsNWidgets(2));
    expect(_rowText('登录已过期'), findsOneWidget);
    expect(find.text('2 项降级可用 · 不影响开始任务'), findsOneWidget);
    expect(find.byKey(const Key('deps-check-recheck')), findsOneWidget);
    expect(_stateText(tester, DepsCenter.resource), '全部通过');
    expect(_stateText(tester, DepsCenter.model), '1 项降级');
    expect(_noteText(tester, DepsCenter.model), depsLabel('modelweights'));
    expect(_stateText(tester, DepsCenter.license), '1 项降级');
    expect(_noteText(tester, DepsCenter.license), depsLabel('session'));
    _expectCardBorder(tester, DepsCenter.resource, t.border);
    _expectCardBorder(tester, DepsCenter.model, t.violet.withValues(alpha: .35));
    _expectCardBorder(
        tester, DepsCenter.license, t.primary.withValues(alpha: .35));
    expect(_ringText(tester, DepsCenter.resource), '1/1');
    expect(_ringText(tester, DepsCenter.model), '2/3');
    expect(_ringText(tester, DepsCenter.license), '0/1');
    final total = depsIdsFor(mode).length;
    expect(
      find.text('${mode.label} · ${total - 2}/$total 通过 · 2 降级'),
      findsOneWidget,
    );
    expect(
      find.descendant(
        of: _card(DepsCenter.license),
        matching: find.byKey(const Key('deps-row-session')),
      ),
      findsOneWidget,
    );
  });

  testWidgets('全部通过后三卡状态、环计数与说明回落', (tester) async {
    final fake = _FakeDeps();
    await _boot(tester, WorkMode.traditional, fake);
    await _openDialog(tester);
    const mode = WorkMode.traditional;
    await _emitAll(tester, fake, mode);
    final t = tester.element(find.byKey(const Key('deps-check-dialog'))).tokens;
    for (final center in DepsCenter.values) {
      final ids = depsGroupsFor(mode)[center]!;
      expect(_ringText(tester, center), '${ids.length}/${ids.length}');
      expect(
        _stateText(tester, center),
        center == DepsCenter.license ? '授权有效' : '全部通过',
      );
      expect(_noteText(tester, center), '全部就绪');
      _expectCardBorder(tester, center, t.border);
      expect(_cardText(center, '降级可用'), findsNothing);
    }
    for (final id in depsIdsFor(mode)) {
      expect(find.text(depsDescription(id)), findsOneWidget);
    }
    expect(_rowText('通过'), findsNWidgets(depsIdsFor(mode).length));
    expect(
      find.text('共 ${depsIdsFor(mode).length} 项依赖能力 · 全部就绪'),
      findsOneWidget,
    );
  });

  testWidgets('重检取消旧订阅并重新检查同一模式', (tester) async {
    final fake = _FakeDeps();
    await _boot(tester, WorkMode.traditional, fake);
    await _openDialog(tester);
    const mode = WorkMode.traditional;
    final total = depsIdsFor(mode).length;
    await _emitAll(tester, fake, mode, detail: {'engine': '旧检查结果'});
    expect(_rowText('旧检查结果'), findsOneWidget);

    await tester.tap(find.byKey(const Key('deps-check-recheck')));
    await tester.pump();
    expect(fake.requested, [mode, mode]);
    expect(fake.cancels, greaterThanOrEqualTo(1));
    expect(find.text('${mode.label} · 0/$total 通过'), findsOneWidget);
    expect(_rowText('检查中'), findsNWidgets(total));
    expect(find.text('旧检查结果'), findsNothing);
    expect(find.text('正在检查 $total 项依赖能力…'), findsOneWidget);
    for (final center in DepsCenter.values) {
      expect(_stateText(tester, center), '检查中');
      expect(_ringText(tester, center), '0/${depsGroupsFor(mode)[center]!.length}');
    }
    fake.done();
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 400));
    expect(find.text('$total 项待完成'), findsOneWidget);
  });

  testWidgets('引擎未连接与传输错误保留三卡固定布局', (tester) async {
    final fake = _FakeDeps();
    await _boot(tester, WorkMode.ai, fake);
    await _openDialog(tester);
    const mode = WorkMode.ai;
    final total = depsIdsFor(mode).length;
    final rects = _rowRects(tester, mode);
    final listTopBefore =
        tester.getRect(find.byKey(const Key('deps-list'))).top;

    fake.engineDown();
    await tester.pump();
    expect(find.byKey(const Key('deps-engine-down')), findsOneWidget);
    expect(tester.getRect(find.byKey(const Key('deps-engine-down'))).height, 38);
    expect(_rowText('待检查'), findsNWidgets(total));
    expect(find.text('引擎未连接 · 检查已中断'), findsOneWidget);
    final errorDialog = _dialogRect(tester);
    final errorList = tester.getRect(find.byKey(const Key('deps-list')));
    expect(errorDialog.height, closeTo(_dialogHeight(mode) + 38, 0.01));
    final listShift = errorList.top - listTopBefore;
    for (final id in depsIdsFor(mode)) {
      expect(
        tester.getRect(find.byKey(Key('deps-row-$id'))),
        rects[id]!.shift(Offset(0, listShift)),
      );
    }
    _expectThreeCards(tester, mode);

    await tester.tap(find.byKey(const Key('deps-check-recheck')));
    await tester.pump();
    fake.error('依赖检查失败(HTTP 500)服务端错误');
    await tester.pump();
    expect(find.byKey(const Key('deps-error')), findsOneWidget);
    expect(find.text('依赖检查失败(HTTP 500)服务端错误'), findsOneWidget);
    expect(find.byKey(const Key('deps-check-recheck')), findsOneWidget);
    _expectLayout(tester, mode, errorDialog, errorList, {
      for (final id in depsIdsFor(mode))
        id: rects[id]!.shift(Offset(0, listShift)),
    });
  });

  testWidgets('双关闭入口均关闭对话框并取消订阅', (tester) async {
    final fake = _FakeDeps();
    await _boot(tester, WorkMode.ai, fake);
    await _openDialog(tester);
    final dialog = find.byKey(const Key('deps-check-dialog'));
    final dialogRect = tester.getRect(
      find.descendant(of: dialog, matching: find.byType(Material)).first,
    );
    final x = find.byKey(const Key('deps-check-dialog-x'));
    final xButton = tester.widget<IconButton>(x);
    expect(xButton.color, tester.element(x).tokens.faint);
    expect(xButton.splashRadius, 16);
    final xIcon =
        tester.widget<Icon>(find.descendant(of: x, matching: find.byType(Icon)));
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
    await _boot(
      tester,
      WorkMode.ai,
      fake,
      onOpenModelCenter: () async {
        opens++;
      },
      onManageLicense: () {
        manages++;
      },
    );
    await _openDialog(tester);
    final open = find.byKey(const Key('deps-open-model-center'));
    final manage = find.byKey(const Key('deps-manage-license'));
    final detail = find.byKey(const Key('deps-resource-detail'));
    expect(open, findsOneWidget);
    expect(manage, findsOneWidget);
    expect(detail, findsOneWidget);
    expect(tester.widget(open), isA<FilledButton>());
    expect(tester.widget(manage), isA<OutlinedButton>());
    expect(tester.widget(detail), isA<OutlinedButton>());
    expect(
      find.descendant(of: open, matching: find.text('打开模型中心 ↗')),
      findsOneWidget,
    );
    expect(
      find.descendant(of: manage, matching: find.text('管理授权')),
      findsOneWidget,
    );
    expect(
      find.descendant(of: detail, matching: find.text('查看资源明细')),
      findsOneWidget,
    );
    expect(
      find.descendant(of: _card(DepsCenter.model), matching: open),
      findsOneWidget,
    );
    expect(
      find.descendant(of: _card(DepsCenter.license), matching: manage),
      findsOneWidget,
    );
    expect(
      find.descendant(of: _card(DepsCenter.resource), matching: detail),
      findsOneWidget,
    );
    for (final button in [open, manage, detail]) {
      expect(tester.getRect(button).height, 28);
    }
    await tester.tap(open);
    await tester.pump();
    expect(opens, 1);
    await tester.tap(manage);
    await tester.pump();
    expect(manages, 1);
    expect(find.byKey(const Key('deps-check-dialog')), findsOneWidget);
  });

  testWidgets('未注入回调时不显示模型/授权动作且三卡仍等高', (tester) async {
    final fake = _FakeDeps();
    await _boot(tester, WorkMode.ai, fake);
    await _openDialog(tester);
    expect(find.byKey(const Key('deps-open-model-center')), findsNothing);
    expect(find.byKey(const Key('deps-manage-license')), findsNothing);
    expect(find.byKey(const Key('deps-resource-detail')), findsOneWidget);
    _expectThreeCards(tester, WorkMode.ai);
    for (final center in DepsCenter.values) {
      expect(
        tester.getRect(_cardBox(center)).height,
        closeTo(_cardHeight(WorkMode.ai), 0.01),
      );
    }
  });

  testWidgets('资源明细副弹窗实时投影主弹窗并可双入口关闭', (tester) async {
    final fake = _FakeDeps();
    await _boot(tester, WorkMode.ai, fake);
    await _openDialog(tester);
    const mode = WorkMode.ai;
    final ids = depsGroupsFor(mode)[DepsCenter.resource]!;
    expect(ids, ['engine']);

    await tester.tap(find.byKey(const Key('deps-resource-detail')));
    await tester.pump();
    final detailDialog = find.byKey(const Key('deps-resource-detail-dialog'));
    expect(detailDialog, findsOneWidget);
    expect(find.byKey(const Key('deps-check-dialog')), findsOneWidget);
    expect(_detailDialogRect(tester).width, 672);
    expect(find.text('资源中心 · 明细'), findsOneWidget);
    expect(find.text('${ids.length} 项 · 与主弹窗同步更新'), findsOneWidget);
    for (final id in ids) {
      expect(find.byKey(Key('deps-detail-row-$id')), findsOneWidget);
      expect(
        find.descendant(
          of: find.byKey(Key('deps-detail-row-$id')),
          matching: find.text(depsDescription(id)),
        ),
        findsOneWidget,
      );
    }
    expect(_detailText('正在检查，结果将在此处显示…'), findsNWidgets(ids.length));
    expect(find.byKey(const Key('deps-open-model-center')), findsNothing);

    fake.result('engine', DepsStatus.pass, '引擎可用');
    await tester.pump();
    expect(_detailText('引擎可用'), findsOneWidget);
    expect(_rowText('引擎可用'), findsOneWidget);
    expect(_detailText('通过'), findsOneWidget);
    fake.result('modelcenter', DepsStatus.degraded, '中心未连接');
    await tester.pump();
    expect(_detailText('中心未连接'), findsNothing);
    expect(_rowText('中心未连接'), findsOneWidget);
    fake.doneFrame();
    await tester.pump();
    expect(_detailText('检查已暂停，可重新检查'), findsNothing);
    expect(_detailText('${ids.length} 项 · 与主弹窗同步更新'), findsOneWidget);

    await tester.tap(find.byKey(const Key('deps-resource-detail-close')));
    await tester.pumpAndSettle();
    expect(detailDialog, findsNothing);
    expect(find.byKey(const Key('deps-check-dialog')), findsOneWidget);
    expect(_rowText('引擎可用'), findsOneWidget);
    expect(tester.takeException(), isNull);

    await tester.tap(find.byKey(const Key('deps-resource-detail')));
    await tester.pump();
    expect(_detailText('引擎可用'), findsOneWidget);
    await tester.tap(find.byKey(const Key('deps-resource-detail-x')));
    await tester.pumpAndSettle();
    expect(detailDialog, findsNothing);
    expect(tester.takeException(), isNull);

    await tester.tap(find.byKey(const Key('deps-check-recheck')));
    await tester.pump();
    await tester.tap(find.byKey(const Key('deps-resource-detail')));
    await tester.pump();
    expect(_detailText('正在检查，结果将在此处显示…'), findsNWidgets(ids.length));
    expect(_detailText('引擎可用'), findsNothing);
    await tester.tap(find.byKey(const Key('deps-resource-detail-close')));
    // 重检后等待动画持续转动,只能定时推进,不能 pumpAndSettle。
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 300));
    expect(detailDialog, findsNothing);
    expect(tester.takeException(), isNull);
  });

  for (final closeStream in [false, true]) {
    testWidgets(
        '${closeStream ? '流关闭' : 'done 帧'}不把未返回的依赖伪造成通过', (tester) async {
      final fake = _FakeDeps();
      await _boot(tester, WorkMode.ai, fake);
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
      expect(_rowText('待检查'), findsNWidgets(total - 1));
      expect(find.text('${total - 1} 项待完成'), findsOneWidget);
      expect(_stateText(tester, DepsCenter.resource), '全部通过');
      expect(_stateText(tester, DepsCenter.model), '3 待完成');
      expect(_stateText(tester, DepsCenter.license), '1 待完成');
      expect(find.text('共 $total 项依赖能力 · 全部就绪'), findsNothing);
      await tester.tap(find.byKey(const Key('deps-check-dialog-close')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('deps-check-dialog')), findsNothing);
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
      expect(depsGroupsFor(mode).keys, DepsCenter.values);
      expect(depsGroupsFor(mode)[DepsCenter.resource], ['engine']);
      expect(depsGroupsFor(mode)[DepsCenter.model],
          ['modelcenter', 'modelcomponents', 'modelweights']);
      expect(depsGroupsFor(mode)[DepsCenter.license], ['session']);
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
}
