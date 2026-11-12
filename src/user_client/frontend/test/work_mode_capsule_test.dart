import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:fengshen_user_client/theme.dart';
import 'package:fengshen_user_client/widgets/work_mode_capsule.dart';
import 'package:fengshen_user_client/work_mode.dart';

Widget harness({
  required WorkMode current,
  required WorkModeSwitchHandler onSwitch,
}) =>
    MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(
        body: Align(
          alignment: Alignment.bottomRight,
          child: WorkModeCapsule(currentMode: current, onSwitch: onSwitch),
        ),
      ),
    );

Future<void> pumpCapsule(
  WidgetTester tester, {
  required WorkMode current,
  required WorkModeSwitchHandler onSwitch,
}) async {
  tester.view.physicalSize = const Size(1100, 900);
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.reset);
  await tester.pumpWidget(harness(current: current, onSwitch: onSwitch));
}

Future<void> openDialog(WidgetTester tester) async {
  await tester.tap(find.byKey(const Key('work-mode-switch')));
  await tester.pumpAndSettle();
}

bool confirmEnabled(WidgetTester tester) =>
    tester.widget<FilledButton>(find.byKey(const Key('work-mode-confirm'))).onPressed !=
    null;

Material modeCard(WidgetTester tester, WorkMode mode) =>
    tester.widget<Material>(find.byKey(Key('work-mode-card-${mode.wire}')));

void main() {
  test('显示名与内部 wire 解耦', () {
    expect(WorkMode.traditional.wire, 'traditional');
    expect(WorkMode.traditional.label, '切片模式');
    expect(WorkMode.traditional.badge, '切片');
    expect(WorkMode.ai.wire, 'ai');
    expect(WorkMode.ai.label, '生成模式');
    expect(WorkMode.ai.badge, '生成');
    expect(WorkMode.fromWire('traditional'), WorkMode.traditional);
    expect(WorkMode.fromWire('ai'), WorkMode.ai);
    expect(WorkMode.fromWire('unknown'), WorkMode.traditional);
  });

  testWidgets('胶囊保持当前模式文案与统一样式', (tester) async {
    await pumpCapsule(tester, current: WorkMode.ai, onSwitch: (_) async => null);
    final capsule = find.byKey(const Key('work-mode-capsule'));
    expect(capsule, findsOneWidget);
    expect(find.text('生成模式'), findsOneWidget);
    expect(find.byKey(const Key('work-mode-badge')), findsNothing);
    final icon = tester.widget<Icon>(find.byIcon(Icons.repeat));
    expect(icon.size, 14);
    expect(icon.color, tester.element(capsule).tokens.primaryInk);
  });

  testWidgets('默认选中当前模式并展示精简双卡', (tester) async {
    await pumpCapsule(tester, current: WorkMode.ai, onSwitch: (_) async => null);
    await openDialog(tester);

    final dialog = find.byKey(const Key('work-mode-dialog'));
    final t = tester.element(dialog).tokens;
    expect(find.text('工作区设置'), findsNothing);
    expect(find.text('切换工作模式'), findsOneWidget);
    expect(find.text('选择本次要使用的创作流程，目标模式会以绿色标出。'), findsNothing);
    final x = find.byKey(const Key('work-mode-dialog-dismiss'));
    final xButton = tester.widget<IconButton>(x);
    expect(xButton.color, t.faint);
    expect(xButton.splashRadius, 16);
    final xIcon = tester.widget<Icon>(find.descendant(of: x, matching: find.byType(Icon)));
    expect(xIcon.icon, Icons.close);
    expect(xIcon.size, 19);
    final close = find.byKey(const Key('work-mode-dialog-close'));
    expect(tester.widget(close), isA<TextButton>());
    final dialogRect = tester.getRect(
      find.descendant(of: dialog, matching: find.byType(Material)).first,
    );
    final xRect = tester.getRect(x);
    expect(dialogRect.right - xRect.center.dx, 32);
    expect(xRect.center.dy - dialogRect.top, 32);
    final closeRect = tester.getRect(close);
    expect(closeRect.center.dx, greaterThan(dialogRect.center.dx));
    expect(closeRect.center.dy, greaterThan(dialogRect.center.dy));
    expect(find.byKey(const Key('work-mode-current-summary')), findsNothing);
    expect(find.text('请选择目标模式'), findsNothing);
    expect(find.text('当前模式'), findsNothing);
    expect(
      find.descendant(
        of: find.byKey(const Key('work-mode-card-ai')),
        matching: find.text('生成模式'),
      ),
      findsOneWidget,
    );
    expect(find.text('目标'), findsNothing);
    expect(find.byKey(const Key('work-mode-status-traditional')), findsNothing);
    expect(find.text('当前'), findsOneWidget);
    final defaultStatus = tester.widget<Container>(
      find.byKey(const Key('work-mode-status-ai')),
    );
    expect((defaultStatus.decoration! as BoxDecoration).color, t.primaryAction);
    expect(tester.widget<Text>(find.text('当前')).style?.color, t.onPrimaryAction);
    expect(find.text('母版拼接 · 重叠检测 · 批量切片'), findsOneWidget);
    expect(find.text('敬请期待...'), findsOneWidget);
    expect(find.text('模板编排 · 素材生成 · 下载分发'), findsNothing);
    expect(
      tester.getTopLeft(find.byKey(const Key('work-mode-card-traditional'))).dx,
      lessThan(tester.getTopLeft(find.byKey(const Key('work-mode-card-ai'))).dx),
    );

    final unselectedCard = modeCard(tester, WorkMode.traditional);
    expect(unselectedCard.color, t.surface);
    expect((unselectedCard.shape! as RoundedRectangleBorder).side.color, t.border);
    expect(tester.getSize(find.byKey(const Key('work-mode-card-traditional'))).height, 156);
    final currentCard = modeCard(tester, WorkMode.ai);
    expect(currentCard.color, Color.lerp(t.surface, t.primarySoft, .42));
    expect((currentCard.shape! as RoundedRectangleBorder).side.color, t.primary);
    expect(find.byKey(const Key('work-mode-result')), findsNothing);
    expect(find.byKey(const Key('work-mode-transition')), findsNothing);
    expect(find.text('确认路径'), findsNothing);
    expect(find.text('选择当前模式时，无需重复切换。'), findsNothing);
    expect(find.text('切换到生成模式'), findsOneWidget);
    expect(confirmEnabled(tester), isFalse);
  });

  testWidgets('右上角X与右下角关闭均不切换模式并关闭对话框', (tester) async {
    var switchCalls = 0;
    await pumpCapsule(
      tester,
      current: WorkMode.ai,
      onSwitch: (_) async {
        switchCalls++;
        return null;
      },
    );
    await openDialog(tester);
    await tester.tap(find.byKey(const Key('work-mode-dialog-close')));
    await tester.pumpAndSettle();

    expect(switchCalls, 0);
    expect(find.byKey(const Key('work-mode-dialog')), findsNothing);

    await openDialog(tester);
    await tester.tap(find.byKey(const Key('work-mode-dialog-dismiss')));
    await tester.pumpAndSettle();
    expect(switchCalls, 0);
    expect(find.byKey(const Key('work-mode-dialog')), findsNothing);
  });

  testWidgets('选择当前模式保持主题色且禁用确认，重新选择目标后恢复', (tester) async {
    var switchCalls = 0;
    await pumpCapsule(
      tester,
      current: WorkMode.ai,
      onSwitch: (_) async {
        switchCalls++;
        return null;
      },
    );
    await openDialog(tester);
    await tester.tap(find.byKey(const Key('work-mode-ai')));
    await tester.pumpAndSettle();

    final dialog = find.byKey(const Key('work-mode-dialog'));
    final t = tester.element(dialog).tokens;
    final currentCard = modeCard(tester, WorkMode.ai);
    expect(currentCard.color, Color.lerp(t.surface, t.primarySoft, .42));
    expect((currentCard.shape! as RoundedRectangleBorder).side.color, t.primary);
    final currentStatus = tester.widget<Container>(
      find.byKey(const Key('work-mode-status-ai')),
    );
    expect((currentStatus.decoration! as BoxDecoration).color, t.primaryAction);
    expect(tester.widget<Text>(find.text('当前')).style?.color, t.onPrimaryAction);
    expect(find.text('目标'), findsNothing);
    expect(find.text('当前'), findsOneWidget);
    expect(find.text('选择当前模式时，无需重复切换。'), findsNothing);
    expect(find.text('切换到生成模式'), findsOneWidget);
    expect(find.text('当前已使用此模式'), findsNothing);
    expect(confirmEnabled(tester), isFalse);
    final confirm = tester.widget<FilledButton>(
      find.byKey(const Key('work-mode-confirm')),
    );
    expect(
      confirm.style?.backgroundColor?.resolve({WidgetState.disabled}),
      Color.lerp(t.surface, t.ink, .10),
    );
    expect(
      confirm.style?.foregroundColor?.resolve({WidgetState.disabled}),
      t.faint,
    );
    await tester.tap(find.byKey(const Key('work-mode-confirm')));
    await tester.pumpAndSettle();
    expect(switchCalls, 0);

    await tester.tap(find.byKey(const Key('work-mode-traditional')));
    await tester.pumpAndSettle();
    expect(find.text('目标'), findsNothing);
    expect(find.byKey(const Key('work-mode-status-traditional')), findsNothing);
    expect(find.byKey(const Key('work-mode-result')), findsNothing);
    expect(confirmEnabled(tester), isTrue);
  });

  testWidgets('未确认的选择在重新打开时重置为当前模式', (tester) async {
    await pumpCapsule(tester, current: WorkMode.ai, onSwitch: (_) async => null);
    await openDialog(tester);
    await tester.tap(find.byKey(const Key('work-mode-traditional')));
    await tester.pumpAndSettle();
    expect(confirmEnabled(tester), isTrue);

    await tester.tap(find.byKey(const Key('work-mode-dialog-close')));
    await tester.pumpAndSettle();
    await openDialog(tester);

    final t = tester.element(find.byKey(const Key('work-mode-dialog'))).tokens;
    final currentCard = modeCard(tester, WorkMode.ai);
    expect(currentCard.color, Color.lerp(t.surface, t.primarySoft, .42));
    expect((currentCard.shape! as RoundedRectangleBorder).side.color, t.primary);
    final unselectedCard = modeCard(tester, WorkMode.traditional);
    expect(unselectedCard.color, t.surface);
    expect((unselectedCard.shape! as RoundedRectangleBorder).side.color, t.border);
    expect(find.text('切换到生成模式'), findsOneWidget);
    expect(confirmEnabled(tester), isFalse);
  });

  testWidgets('生成模式暂不可用：选择后确认按钮置灰且不触发切换', (tester) async {
    final received = <WorkMode>[];
    await pumpCapsule(
      tester,
      current: WorkMode.traditional,
      onSwitch: (target) async {
        received.add(target);
        return null;
      },
    );
    await openDialog(tester);
    expect(find.text('切换到切片模式'), findsOneWidget);
    expect(confirmEnabled(tester), isFalse);

    await tester.tap(find.byKey(const Key('work-mode-ai')));
    await tester.pumpAndSettle();
    final t = tester.element(find.byKey(const Key('work-mode-dialog'))).tokens;
    expect(find.text('切换到生成模式'), findsOneWidget);
    expect(confirmEnabled(tester), isFalse);
    final confirm = tester.widget<FilledButton>(
      find.byKey(const Key('work-mode-confirm')),
    );
    expect(
      confirm.style?.backgroundColor?.resolve({WidgetState.disabled}),
      Color.lerp(t.surface, t.ink, .10),
    );
    expect(
      confirm.style?.foregroundColor?.resolve({WidgetState.disabled}),
      t.faint,
    );
    await tester.tap(find.byKey(const Key('work-mode-confirm')));
    await tester.pumpAndSettle();
    expect(received, isEmpty);
    expect(find.byKey(const Key('work-mode-dialog')), findsOneWidget);
  });

  testWidgets('从生成模式切回切片模式可确认并关闭对话框', (tester) async {
    final received = <WorkMode>[];
    await pumpCapsule(
      tester,
      current: WorkMode.ai,
      onSwitch: (target) async {
        received.add(target);
        return null;
      },
    );
    await openDialog(tester);
    await tester.tap(find.byKey(const Key('work-mode-traditional')));
    await tester.pumpAndSettle();
    expect(find.text('切换到切片模式'), findsOneWidget);
    expect(confirmEnabled(tester), isTrue);
    await tester.tap(find.byKey(const Key('work-mode-confirm')));
    await tester.pumpAndSettle();
    expect(received, [WorkMode.traditional]);
    expect(find.byKey(const Key('work-mode-dialog')), findsNothing);
  });

  testWidgets('切换失败保留对话框并显示原因', (tester) async {
    const reason = '当前有运行中或排队的任务，请先停止或等待完成后再切换。';
    await pumpCapsule(tester, current: WorkMode.ai, onSwitch: (_) async => reason);
    await openDialog(tester);
    await tester.tap(find.byKey(const Key('work-mode-traditional')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('work-mode-confirm')));
    await tester.pumpAndSettle();

    expect(find.byKey(const Key('work-mode-error')), findsOneWidget);
    expect(find.text(reason), findsOneWidget);
    expect(find.byKey(const Key('work-mode-dialog')), findsOneWidget);
  });

  testWidgets('窄屏下精简双卡与操作区无溢出', (tester) async {
    await pumpCapsule(tester, current: WorkMode.ai, onSwitch: (_) async => null);
    tester.view.physicalSize = const Size(480, 800);
    await tester.pump();
    await openDialog(tester);

    expect(tester.takeException(), isNull);
    expect(find.byKey(const Key('work-mode-result')), findsNothing);
    expect(find.byKey(const Key('work-mode-card-traditional')), findsOneWidget);
    expect(find.byKey(const Key('work-mode-card-ai')), findsOneWidget);
    expect(find.byKey(const Key('work-mode-transition')), findsNothing);
    expect(find.byKey(const Key('work-mode-confirm')), findsOneWidget);
  });
}
