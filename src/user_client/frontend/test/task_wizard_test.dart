import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_user_client/app_state.dart';
import 'package:fengshen_user_client/engine_client.dart';
import 'package:fengshen_user_client/theme.dart';
import 'package:fengshen_user_client/widgets/param_field.dart';
import 'package:fengshen_user_client/widgets/task_wizard_dialog.dart';

void main() {
  Future<List<TaskWizardResult?>> showWizard(WidgetTester t, AppState state) async {
    t.view.physicalSize = const Size(1100, 800);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final box = <TaskWizardResult?>[];
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(
        body: Builder(
          builder: (context) => Center(
            child: FilledButton(
              onPressed: () async => box.add(await showTaskWizard(context, state)),
              child: const Text('open'),
            ),
          ),
        ),
      ),
    ));
    await t.tap(find.text('open'));
    await t.pumpAndSettle();
    return box;
  }

  Future<void> enterValidBasics(WidgetTester t) async {
    await t.enterText(find.byKey(const ValueKey('generation-prompt')), '清晨海边的帆船');
    await t.ensureVisible(find.byKey(const ValueKey('output-dir')));
    await t.enterText(find.byKey(const ValueKey('output-dir')), r'W:\videos');
  }

  test('官方生成枚举完整且不含其他值', () {
    expect(generationResolutions, ['768P', '2K']);
    expect(generationRatios, ['21:9', '16:9', '4:3', '1:1', '3:4', '9:16']);
  });

  testWidgets('生成表单:选择官方枚举并返回严格 V3 参数', (t) async {
    final state = AppState(EngineClient());
    final box = await showWizard(t, state);
    expect(find.byType(StyledDropdown), findsNWidgets(2));
    expect(state.ffmpegReady, isFalse);
    expect(find.text('创建并运行'), findsOneWidget);

    await t.enterText(find.byKey(const ValueKey('task-name')), '海边测试');
    await enterValidBasics(t);
    await t.ensureVisible(find.byKey(const ValueKey('resolution-dropdown')));
    await t.tap(find.byKey(const ValueKey('resolution-dropdown')));
    await t.pumpAndSettle();
    await t.tap(find.text('2K').last);
    await t.pumpAndSettle();
    await t.tap(find.byKey(const ValueKey('ratio-dropdown')));
    await t.pumpAndSettle();
    await t.tap(find.text('9:16').last);
    await t.pumpAndSettle();
    await t.ensureVisible(find.byKey(const ValueKey('duration-seconds')));
    await t.enterText(find.byKey(const ValueKey('duration-seconds')), '15');
    await t.tap(find.text('创建并运行'));
    await t.pumpAndSettle();

    expect(box, hasLength(1));
    final result = box.single!;
    expect(result.name, '海边测试');
    expect(result.prompt, '清晨海边的帆船');
    expect(result.resolution, '2K');
    expect(result.ratio, '9:16');
    expect(result.durationSeconds, 15);
    expect(result.outputDir, r'W:\videos');
    expect(result.runNow, isTrue);
    state.dispose();
  });

  testWidgets('生成表单:仅创建保留默认规格且 runNow=false', (t) async {
    final state = AppState(EngineClient());
    final box = await showWizard(t, state);
    await enterValidBasics(t);
    await t.tap(find.text('仅创建'));
    await t.pumpAndSettle();
    final result = box.single!;
    expect(result.resolution, '768P');
    expect(result.ratio, '16:9');
    expect(result.durationSeconds, 8);
    expect(result.runNow, isFalse);
    state.dispose();
  });

  testWidgets('生成表单:prompt 必填且按 Unicode rune 执行 7000 上限', (t) async {
    final state = AppState(EngineClient());
    final box = await showWizard(t, state);
    await t.tap(find.text('仅创建'));
    await t.pump();
    expect(find.text('请输入视频描述（1～7000 字符）'), findsOneWidget);
    expect(box, isEmpty);

    final tooLong = List.filled(7001, '😀').join();
    await t.enterText(find.byKey(const ValueKey('generation-prompt')), tooLong);
    await t.pump();
    expect(find.text('7001 / 7000'), findsOneWidget);
    await t.ensureVisible(find.byKey(const ValueKey('output-dir')));
    await t.enterText(find.byKey(const ValueKey('output-dir')), r'W:\videos');
    await t.tap(find.text('仅创建'));
    await t.pump();
    expect(find.text('视频描述不能超过 7000 字符'), findsOneWidget);
    expect(box, isEmpty);

    final atLimit = List.filled(7000, '😀').join();
    await t.enterText(find.byKey(const ValueKey('generation-prompt')), atLimit);
    await t.tap(find.text('仅创建'));
    await t.pumpAndSettle();
    expect(box.single!.prompt.runes.length, 7000);
    state.dispose();
  });

  testWidgets('生成表单:时长只接受 4～15 整数', (t) async {
    final state = AppState(EngineClient());
    final box = await showWizard(t, state);
    await enterValidBasics(t);
    await t.ensureVisible(find.byKey(const ValueKey('duration-seconds')));
    for (final invalid in ['3', '16', '4.5']) {
      await t.enterText(find.byKey(const ValueKey('duration-seconds')), invalid);
      await t.tap(find.text('仅创建'));
      await t.pump();
      expect(find.text('时长必须是 4～15 秒的整数'), findsOneWidget);
      expect(box, isEmpty);
    }
    await t.enterText(find.byKey(const ValueKey('duration-seconds')), '4');
    await t.tap(find.text('仅创建'));
    await t.pumpAndSettle();
    expect(box.single!.durationSeconds, 4);
    state.dispose();
  });

  testWidgets('生成表单:使用 V3 授权配置的通用 prompt placeholder', (t) async {
    final state = AppState(EngineClient());
    state.config = {
      'client': {
        'ui': {'prompt_placeholder': '授权服务下发的描述提示'},
      },
    };
    await showWizard(t, state);
    expect(find.text('授权服务下发的描述提示'), findsOneWidget);
    state.dispose();
  });
}
