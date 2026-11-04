import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:fengshen_dev_client/theme.dart';
import 'package:fengshen_dev_client/widgets/work_mode_capsule.dart';
import 'package:fengshen_dev_client/work_mode.dart';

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

void main() {
  testWidgets('胶囊展示当前模式徽章与「工作模式」文案', (tester) async {
    await tester.pumpWidget(harness(current: WorkMode.ai, onSwitch: (_) async => null));
    expect(find.byKey(const Key('work-mode-capsule')), findsOneWidget);
    expect(find.text('AI'), findsOneWidget);
    expect(find.text('工作模式'), findsOneWidget);
    expect(find.byIcon(Icons.repeat), findsOneWidget);
  });

  testWidgets('点胶囊弹对话框:两模式卡片+简介,当前项标记「当前使用」', (tester) async {
    await tester.pumpWidget(
        harness(current: WorkMode.traditional, onSwitch: (_) async => null));
    await tester.tap(find.byKey(const Key('work-mode-switch')));
    await tester.pumpAndSettle();

    expect(find.byKey(const Key('work-mode-dialog')), findsOneWidget);
    expect(find.byKey(const Key('work-mode-traditional')), findsOneWidget);
    expect(find.byKey(const Key('work-mode-ai')), findsOneWidget);
    expect(find.text('传统模式'), findsOneWidget);
    expect(find.text('AI模式'), findsOneWidget);
    expect(find.text('母版拼接 · 重叠检测 · 批量切片'), findsOneWidget);
    expect(find.text('模板编排 · 素材生成 · 下载分发'), findsOneWidget);
    expect(find.text('当前使用'), findsOneWidget);
    expect(find.text('点击切换'), findsOneWidget);
  });

  testWidgets('切换成功:回调收到目标模式且对话框关闭', (tester) async {
    final received = <WorkMode>[];
    await tester.pumpWidget(harness(
        current: WorkMode.ai,
        onSwitch: (target) async {
          received.add(target);
          return null;
        }));
    await tester.tap(find.byKey(const Key('work-mode-switch')));
    await tester.pumpAndSettle();

    await tester.tap(find.byKey(const Key('work-mode-traditional')));
    await tester.pumpAndSettle();

    expect(received, [WorkMode.traditional]);
    expect(find.byKey(const Key('work-mode-dialog')), findsNothing);
  });

  testWidgets('切换失败:对话框保留并展示中文原因', (tester) async {
    await tester.pumpWidget(harness(
        current: WorkMode.ai,
        onSwitch: (_) async => '当前有运行中或排队的任务，请先停止或等待完成后再切换。'));
    await tester.tap(find.byKey(const Key('work-mode-switch')));
    await tester.pumpAndSettle();

    await tester.tap(find.byKey(const Key('work-mode-traditional')));
    await tester.pumpAndSettle();

    expect(find.byKey(const Key('work-mode-dialog')), findsOneWidget);
    expect(find.byKey(const Key('work-mode-error')), findsOneWidget);
    expect(find.text('当前有运行中或排队的任务，请先停止或等待完成后再切换。'),
        findsOneWidget);
  });

  testWidgets('点击当前模式不触发切换回调', (tester) async {
    var calls = 0;
    await tester.pumpWidget(harness(
        current: WorkMode.ai,
        onSwitch: (_) async {
          calls++;
          return null;
        }));
    await tester.tap(find.byKey(const Key('work-mode-switch')));
    await tester.pumpAndSettle();

    await tester.tap(find.byKey(const Key('work-mode-ai')));
    await tester.pumpAndSettle();

    expect(calls, 0);
    expect(find.byKey(const Key('work-mode-dialog')), findsOneWidget);
  });
}
