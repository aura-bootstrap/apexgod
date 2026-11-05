import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:fengshen_admin_client/theme.dart';
import 'package:fengshen_admin_client/widgets/work_mode_capsule.dart';
import 'package:fengshen_admin_client/work_mode.dart';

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
    expect(WorkMode.fromWire('unknown'), WorkMode.ai);
  });

  testWidgets('胶囊与双模式对话框使用统一工作模式文案', (tester) async {
    await tester.pumpWidget(
      harness(current: WorkMode.ai, onSwitch: (_) async => null),
    );
    final capsule = find.byKey(const Key('work-mode-capsule'));
    expect(capsule, findsOneWidget);
    expect(find.text('生成模式'), findsOneWidget);
    expect(find.text('工作模式'), findsNothing);
    expect(find.byKey(const Key('work-mode-badge')), findsNothing);
    final icon = tester.widget<Icon>(find.byIcon(Icons.repeat));
    expect(icon.size, 14);
    expect(icon.color, tester.element(capsule).tokens.primaryInk);
    final padding = tester.widget<Padding>(
      find.descendant(of: capsule, matching: find.byType(Padding)),
    );
    expect(padding.padding, const EdgeInsets.symmetric(horizontal: 10));

    await openDialog(tester);
    final dialog = find.byKey(const Key('work-mode-dialog'));
    final t = tester.element(dialog).tokens;
    expect(dialog, findsOneWidget);
    expect(find.descendant(of: dialog, matching: find.text('切片模式')), findsOneWidget);
    expect(find.descendant(of: dialog, matching: find.text('生成模式')), findsOneWidget);
    expect(find.text('当前为生成模式，请选择要切换到的目标模式。'), findsOneWidget);
    expect(find.byKey(const Key('work-mode-current-summary')), findsOneWidget);
    expect(find.text('当前使用'), findsOneWidget);
    expect(find.text('点击选择'), findsOneWidget);
    final currentCard = modeCard(tester, WorkMode.ai);
    expect(currentCard.color, t.surface);
    expect((currentCard.shape! as RoundedRectangleBorder).side, BorderSide(color: t.border));
    expect(
      find.descendant(
        of: find.byKey(const Key('work-mode-card-ai')),
        matching: find.byType(Icon),
      ),
      findsNothing,
    );
    final targetCard = modeCard(tester, WorkMode.traditional);
    expect(targetCard.color, t.surface);
    expect((targetCard.shape! as RoundedRectangleBorder).side, BorderSide(color: t.border));
    expect(find.byKey(const Key('deps-list')), findsNothing);
    expect(find.text('请选择目标模式'), findsOneWidget);
    expect(find.text('确认切换'), findsNothing);
    expect(confirmEnabled(tester), isFalse);
  });

  testWidgets('确认后切换到选定模式并关闭对话框', (tester) async {
    final received = <WorkMode>[];
    await tester.pumpWidget(harness(
      current: WorkMode.traditional,
      onSwitch: (target) async {
        received.add(target);
        return null;
      },
    ));
    await openDialog(tester);
    await tester.tap(find.byKey(const Key('work-mode-ai')));
    await tester.pumpAndSettle();
    expect(find.text('将切换到此模式'), findsOneWidget);
    expect(find.text('已选定'), findsNothing);
    expect(find.text('切换到生成模式'), findsOneWidget);
    expect(confirmEnabled(tester), isTrue);
    final t = tester.element(find.byKey(const Key('work-mode-dialog'))).tokens;
    final targetCard = modeCard(tester, WorkMode.ai);
    expect(targetCard.color, t.primarySoft);
    expect(
      (targetCard.shape! as RoundedRectangleBorder).side,
      BorderSide(color: t.primary, width: 1.5),
    );
    final currentCard = modeCard(tester, WorkMode.traditional);
    expect(currentCard.color, t.surface);
    expect((currentCard.shape! as RoundedRectangleBorder).side, BorderSide(color: t.border));
    expect(find.byIcon(Icons.radio_button_checked), findsOneWidget);

    await tester.tap(find.byKey(const Key('work-mode-confirm')));
    await tester.pumpAndSettle();
    expect(received, [WorkMode.ai]);
    expect(find.byKey(const Key('work-mode-dialog')), findsNothing);
  });

  testWidgets('切换失败保留对话框并显示原因', (tester) async {
    const reason = '当前配置仍在保存，请稍后切换。';
    await tester.pumpWidget(
      harness(current: WorkMode.ai, onSwitch: (_) async => reason),
    );
    await openDialog(tester);
    await tester.tap(find.byKey(const Key('work-mode-traditional')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('work-mode-confirm')));
    await tester.pumpAndSettle();

    expect(find.byKey(const Key('work-mode-error')), findsOneWidget);
    expect(find.text(reason), findsOneWidget);
    expect(find.byKey(const Key('work-mode-dialog')), findsOneWidget);
  });
}
