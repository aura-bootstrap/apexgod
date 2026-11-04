import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:fengshen_user_client/deps_check.dart';
import 'package:fengshen_user_client/theme.dart';
import 'package:fengshen_user_client/widgets/work_mode_capsule.dart';
import 'package:fengshen_user_client/work_mode.dart';

/// 可控的假依赖检查处理器:每次被调用(选定/重检)新建一个 sync 单订阅控制器,
/// 测试侧逐帧投递,记录被请求的目标模式序列。sync 保证投递即时,消除微任务时序抖动。
class _FakeDeps {
  StreamController<DepsFrame>? _current;
  final requested = <WorkMode>[];
  int get calls => requested.length;

  DepsCheckHandler get handler => (mode) {
        final controller = StreamController<DepsFrame>(sync: true);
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

Widget harness({
  required WorkMode current,
  required WorkModeSwitchHandler onSwitch,
  DepsCheckHandler? onCheckDeps,
}) =>
    MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(
        body: Align(
          alignment: Alignment.bottomRight,
          child: WorkModeCapsule(
            currentMode: current,
            onSwitch: onSwitch,
            onCheckDeps: onCheckDeps,
          ),
        ),
      ),
    );

Future<void> openDialog(WidgetTester tester) async {
  await tester.tap(find.byKey(const Key('work-mode-switch')));
  await tester.pumpAndSettle();
}

Future<void> select(WidgetTester tester, WorkMode mode) async {
  await tester.tap(find.byKey(Key('work-mode-${mode.wire}')));
  await tester.pump(); // streaming=true,详单预置「检查中」(勿 settle:有无限进度环)
}

/// 逐行投递某模式全部依赖结果(默认全通过)后终止;结束后 settle 收敛打勾动画。
/// 全行解析完毕 + done 后不再有无限进度环,pumpAndSettle 安全。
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

bool confirmEnabled(WidgetTester tester) =>
    tester.widget<FilledButton>(find.byKey(const Key('work-mode-confirm'))).onPressed !=
    null;

void main() {
  testWidgets('胶囊展示当前模式徽章与「工作模式」文案', (tester) async {
    await tester.pumpWidget(
        harness(current: WorkMode.ai, onSwitch: (_) async => null));
    expect(find.byKey(const Key('work-mode-capsule')), findsOneWidget);
    expect(find.text('AI'), findsOneWidget);
    expect(find.text('工作模式'), findsOneWidget);
    expect(find.byIcon(Icons.repeat), findsOneWidget);
  });

  testWidgets('点胶囊弹对话框:两模式卡片+简介,当前项「当前使用」,未选定确认禁用',
      (tester) async {
    await tester.pumpWidget(
        harness(current: WorkMode.traditional, onSwitch: (_) async => null));
    await openDialog(tester);

    expect(find.byKey(const Key('work-mode-dialog')), findsOneWidget);
    expect(find.byKey(const Key('work-mode-traditional')), findsOneWidget);
    expect(find.byKey(const Key('work-mode-ai')), findsOneWidget);
    expect(find.text('传统模式'), findsOneWidget);
    expect(find.text('AI模式'), findsOneWidget);
    expect(find.text('母版拼接 · 重叠检测 · 批量切片'), findsOneWidget);
    expect(find.text('模板编排 · 素材生成 · 下载分发'), findsOneWidget);
    expect(find.text('当前使用'), findsOneWidget);
    expect(find.text('点击选择并检查依赖'), findsOneWidget);
    // 未选定 → 无详单、确认按钮禁用、标签回落「确认切换」。
    expect(find.byKey(const Key('deps-list')), findsNothing);
    expect(find.text('确认切换'), findsOneWidget);
    expect(confirmEnabled(tester), isFalse);
  });

  testWidgets('选定非当前模式即触发依赖检查(请求目标模式)并预置详单「检查中」',
      (tester) async {
    final fake = _FakeDeps();
    await tester.pumpWidget(harness(
        current: WorkMode.ai,
        onSwitch: (_) async => null,
        onCheckDeps: fake.handler));
    await openDialog(tester);
    await select(tester, WorkMode.traditional);

    expect(fake.requested, [WorkMode.traditional]);
    expect(find.text('传统模式依赖检查'), findsOneWidget);
    expect(find.text('已选定 · 见下方依赖检查'), findsOneWidget);
    expect(find.byKey(const Key('deps-list')), findsOneWidget);
    // 全部预置为「检查中」(需求 3.9:检查中态先于结果展示)。
    expect(find.text('检查中'), findsNWidgets(depsIdsFor(WorkMode.traditional).length));
    // 检查进行中 → 确认禁用(需求 3.10)。
    expect(confirmEnabled(tester), isFalse);
  });

  testWidgets('逐行独立回流:首项通过后仅该行「通过」,其余仍「检查中」(需求 3.8)',
      (tester) async {
    final fake = _FakeDeps();
    await tester.pumpWidget(harness(
        current: WorkMode.ai,
        onSwitch: (_) async => null,
        onCheckDeps: fake.handler));
    await openDialog(tester);
    await select(tester, WorkMode.traditional);

    final ids = depsIdsFor(WorkMode.traditional);
    fake.result(ids.first, DepsStatus.pass);
    await tester.pump();

    // 仅首行翻「通过」,其余仍在「检查中」——不等其余项(逐项独立刷新)。
    expect(find.text('通过'), findsOneWidget);
    expect(find.text('检查中'), findsNWidgets(ids.length - 1));

    await _emitAll(tester, fake, WorkMode.traditional);
    expect(find.text('通过'), findsNWidgets(ids.length));
  });

  testWidgets('全部通过 + done → 确认可用;点确认回调收到目标且关框', (tester) async {
    final fake = _FakeDeps();
    final received = <WorkMode>[];
    await tester.pumpWidget(harness(
        current: WorkMode.traditional,
        onSwitch: (target) async {
          received.add(target);
          return null;
        },
        onCheckDeps: fake.handler));
    await openDialog(tester);
    await select(tester, WorkMode.ai);
    await _emitAll(tester, fake, WorkMode.ai);

    expect(confirmEnabled(tester), isTrue);
    expect(find.text('切换到AI模式'), findsOneWidget);

    await tester.tap(find.byKey(const Key('work-mode-confirm')));
    await tester.pumpAndSettle();

    expect(received, [WorkMode.ai]);
    expect(find.byKey(const Key('work-mode-dialog')), findsNothing);
  });

  testWidgets('任一必备项缺失 → 确认禁用 + 展示「缺失」与明细(需求 3.10)', (tester) async {
    final fake = _FakeDeps();
    await tester.pumpWidget(harness(
        current: WorkMode.ai,
        onSwitch: (_) async => null,
        onCheckDeps: fake.handler));
    await openDialog(tester);
    await select(tester, WorkMode.traditional);
    await _emitAll(tester, fake, WorkMode.traditional, status: {
      'mask': DepsStatus.fail,
    }, detail: {
      'mask': '缺少 mode1 模板集',
    });

    expect(find.text('缺失'), findsOneWidget);
    expect(find.text('缺少 mode1 模板集'), findsOneWidget);
    expect(find.text('通过'), findsNWidgets(depsIdsFor(WorkMode.traditional).length - 1));
    expect(confirmEnabled(tester), isFalse);
  });

  testWidgets('degraded(非致命)→ 展示「降级可用」且确认仍可用(需求 3.12)', (tester) async {
    final fake = _FakeDeps();
    await tester.pumpWidget(harness(
        current: WorkMode.ai,
        onSwitch: (_) async => null,
        onCheckDeps: fake.handler));
    await openDialog(tester);
    await select(tester, WorkMode.traditional);
    await _emitAll(tester, fake, WorkMode.traditional, status: {
      'opencl': DepsStatus.degraded,
      'sidemodel': DepsStatus.degraded,
      'voices': DepsStatus.degraded,
    });

    expect(find.text('降级可用'), findsNWidgets(3));
    expect(confirmEnabled(tester), isTrue);
  });

  testWidgets('引擎未连接 → 整态横幅 + 确认禁用 + 保留重检入口(需求 3.7)', (tester) async {
    final fake = _FakeDeps();
    await tester.pumpWidget(harness(
        current: WorkMode.ai,
        onSwitch: (_) async => null,
        onCheckDeps: fake.handler));
    await openDialog(tester);
    await select(tester, WorkMode.traditional);
    fake.engineDown();
    await tester.pumpAndSettle();

    expect(find.byKey(const Key('deps-engine-down')), findsOneWidget);
    expect(find.byKey(const Key('deps-list')), findsNothing);
    expect(confirmEnabled(tester), isFalse);
    // 重检入口仍在且可用(streaming 已停)。
    expect(
      tester
          .widget<TextButton>(find.byKey(const Key('work-mode-recheck')))
          .onPressed,
      isNotNull,
    );
  });

  testWidgets('传输错误帧 → 错误横幅 + 确认禁用', (tester) async {
    final fake = _FakeDeps();
    await tester.pumpWidget(harness(
        current: WorkMode.ai,
        onSwitch: (_) async => null,
        onCheckDeps: fake.handler));
    await openDialog(tester);
    await select(tester, WorkMode.traditional);
    fake.error('依赖检查失败(HTTP 500)服务端错误');
    await tester.pumpAndSettle();

    expect(find.byKey(const Key('deps-error')), findsOneWidget);
    expect(find.text('依赖检查失败(HTTP 500)服务端错误'), findsOneWidget);
    expect(confirmEnabled(tester), isFalse);
  });

  testWidgets('重检 → 重新单趟并发(再次请求目标模式),详单回到检查中(需求 3.11)',
      (tester) async {
    final fake = _FakeDeps();
    await tester.pumpWidget(harness(
        current: WorkMode.ai,
        onSwitch: (_) async => null,
        onCheckDeps: fake.handler));
    await openDialog(tester);
    await select(tester, WorkMode.traditional);
    await _emitAll(tester, fake, WorkMode.traditional);
    expect(confirmEnabled(tester), isTrue);

    await tester.tap(find.byKey(const Key('work-mode-recheck')));
    await tester.pump(); // 新一轮 streaming=true

    expect(fake.requested, [WorkMode.traditional, WorkMode.traditional]);
    expect(find.text('检查中'), findsNWidgets(depsIdsFor(WorkMode.traditional).length));
    expect(confirmEnabled(tester), isFalse);

    await _emitAll(tester, fake, WorkMode.traditional);
    expect(confirmEnabled(tester), isTrue);
  });

  testWidgets('运行中任务门禁:onSwitch 返回原因 → 红字优先展示且对话框保留(需求 4.1)',
      (tester) async {
    final fake = _FakeDeps();
    const reason = '当前有运行中或排队的任务，请先停止或等待完成后再切换。';
    await tester.pumpWidget(harness(
        current: WorkMode.ai,
        onSwitch: (_) async => reason,
        onCheckDeps: fake.handler));
    await openDialog(tester);
    await select(tester, WorkMode.traditional);
    await _emitAll(tester, fake, WorkMode.traditional);
    expect(confirmEnabled(tester), isTrue);

    await tester.tap(find.byKey(const Key('work-mode-confirm')));
    await tester.pumpAndSettle();

    expect(find.byKey(const Key('work-mode-error')), findsOneWidget);
    expect(find.text(reason), findsOneWidget);
    expect(find.byKey(const Key('work-mode-dialog')), findsOneWidget);
    // 详单保留(依赖结论不被红字覆盖)。
    expect(find.text('通过'), findsNWidgets(depsIdsFor(WorkMode.traditional).length));
  });

  testWidgets('点击当前模式卡片不触发选择/检查/切换', (tester) async {
    final fake = _FakeDeps();
    var switchCalls = 0;
    await tester.pumpWidget(harness(
        current: WorkMode.ai,
        onSwitch: (_) async {
          switchCalls++;
          return null;
        },
        onCheckDeps: fake.handler));
    await openDialog(tester);

    await tester.tap(find.byKey(const Key('work-mode-ai')));
    await tester.pumpAndSettle();

    expect(fake.calls, 0);
    expect(switchCalls, 0);
    expect(find.byKey(const Key('deps-list')), findsNothing);
    expect(confirmEnabled(tester), isFalse);
    expect(find.byKey(const Key('work-mode-dialog')), findsOneWidget);
  });

  testWidgets('未接线依赖检查(onCheckDeps=null):选定即可确认,展示未接线提示',
      (tester) async {
    await tester.pumpWidget(
        harness(current: WorkMode.traditional, onSwitch: (_) async => null));
    await openDialog(tester);
    await select(tester, WorkMode.ai);
    await tester.pumpAndSettle();

    expect(find.text('依赖检查未接线'), findsOneWidget);
    expect(find.byKey(const Key('deps-list')), findsNothing);
    expect(confirmEnabled(tester), isTrue);
  });
}
