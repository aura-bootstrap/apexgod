import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_user_client/modes/ai/app_shell.dart';
import 'package:fengshen_user_client/modes/ai/app_state.dart';
import 'package:fengshen_user_client/modes/ai/engine_client.dart';
import 'package:fengshen_user_client/modes/ai/models.dart';
import 'package:fengshen_user_client/theme.dart';
import 'package:fengshen_user_client/work_mode.dart';

class _ResourceClient extends EngineClient {
  bool isRunning = true;
  int ffmpegCalls = 0;

  @override
  Future<RunStateInfo> runState() async => RunStateInfo(
        running: isRunning,
        activeTaskIds: isRunning ? const ['job-1'] : const [],
        stage: isRunning ? 'generation' : '',
      );

  @override
  Future<Map<String, dynamic>> ffmpegStatus() async {
    ffmpegCalls++;
    if (ffmpegCalls == 1) {
      return {
        'cpu_usage': 12.4,
        'gpu_usage': 35.6,
        'mem_usage': 4.8,
        'process_count': 2,
      };
    }
    return {
      'cpu_usage': 51.2,
      'gpu_usage': 67.8,
      'mem_usage': 12.3,
      'process_count': 3,
    };
  }
}

class _ResumeResourceClient extends _ResourceClient {
  @override
  Future<String> runTask(String id) async => 'queued';

  @override
  Future<TaskWindow> tasks(
          {int beforeSequence = 0,
          int afterSequence = 0,
          int limit = 100}) async =>
      const TaskWindow([], 0, false, false);
}

class _BubbleClient extends EngineClient {
  double cpu = 92;

  @override
  Future<Map<String, dynamic>> ffmpegStatus() async => {
        'phase': 'ready',
        'ready': true,
        'cpu_usage': cpu,
        'gpu_usage': 10,
        'mem_usage': 10,
        'process_count': 1,
      };
}

void main() {
  testWidgets('请求运行后立即启动资源轮询', (t) async {
    final client = _ResumeResourceClient();
    final state = AppState(client);

    await state.runTask('job-1');
    await t.pump();

    expect(state.running, isTrue);
    expect(state.activeTaskIds, ['job-1']);
    expect(client.ffmpegCalls, 1);
    expect(state.ffmpegCpuUsage, 12.4);
    expect(state.ffmpegGpuUsage, 35.6);
    expect(state.ffmpegMemUsage, 4.8);
    expect(state.ffmpegProcessCount, 2);
    state.dispose();
  });

  testWidgets('运行时每秒刷新资源占用,空闲后立即归零', (t) async {
    final client = _ResourceClient();
    final state = AppState(client);
    addTearDown(state.dispose);

    await state.refreshRunState();
    await t.pump();
    expect(state.activeTaskIds, ['job-1']);
    expect(state.ffmpegCpuUsage, 12.4);
    expect(state.ffmpegGpuUsage, 35.6);
    expect(state.ffmpegMemUsage, 4.8);
    expect(state.ffmpegProcessCount, 2);

    await t.pump(const Duration(seconds: 1));
    await t.pump();
    expect(client.ffmpegCalls, 2);
    expect(state.ffmpegCpuUsage, 51.2);
    expect(state.ffmpegGpuUsage, 67.8);
    expect(state.ffmpegMemUsage, 12.3);
    expect(state.ffmpegProcessCount, 3);

    client.isRunning = false;
    await state.refreshRunState();
    expect(state.activeTaskIds, isEmpty);
    expect(state.ffmpegCpuUsage, 0);
    expect(state.ffmpegGpuUsage, 0);
    expect(state.ffmpegMemUsage, 0);
    expect(state.ffmpegProcessCount, 0);

    await t.pump(const Duration(seconds: 1));
    expect(client.ffmpegCalls, 2);
  });

  testWidgets('状态栏同时显示动态 CPU、GPU 和 MEM 百分比', (t) async {
    t.view.physicalSize = const Size(1440, 900);
    t.view.devicePixelRatio = 1;
    addTearDown(t.view.resetPhysicalSize);

    final state = AppState(EngineClient())
      ..engineConnected = true
      ..generationStatusChecked = true
      ..generationConnected = true
      ..faceDetectionAvailable = true
      ..ffmpegReady = true
      ..ffmpegPhase = 'ready'
      ..ffmpegInfo = 'FFmpeg 已连接(内置)'
      ..ffmpegOpenCLChecked = true
      ..ffmpegCpuUsage = 27.4
      ..ffmpegGpuUsage = 63.6
      ..ffmpegMemUsage = 18.2
      ..ffmpegProcessCount = 2;
    addTearDown(state.dispose);

    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: AppShell(
        state: state,
        currentNav: 'tasks',
        onNav: (_) {},
        workMode: WorkMode.ai,
        onSwitchWorkMode: (_) async => null,
        child: const SizedBox(),
      ),
    ));
    await t.pump();

    expect(find.text('引擎连接状态'), findsNothing);
    expect(find.text('FFmpeg 已连接(内置)'), findsNothing);
    expect(find.text('OpenCL 不可用'), findsNothing);
    expect(find.text('OpenCV 已连接'), findsNothing);
    expect(find.text('CPU 27%'), findsOneWidget);
    expect(find.text('GPU 64%'), findsOneWidget);
    expect(find.text('MEM 18%'), findsOneWidget);
    expect(
      t.getTopLeft(find.ancestor(
        of: find.text('CPU 27%'),
        matching: find.byType(Row),
      ).first).dx,
      8,
    );
    expect(
      find.ancestor(of: find.text('MEM 18%'), matching: find.byType(Tooltip)),
      findsNothing,
    );

    final base = buildAppTheme().extension<AppTokens>()!.primary;
    Color bulb(String prefix) =>
        (t.widget<Container>(find.byKey(ValueKey('usage-bulb-$prefix')))
                .decoration! as BoxDecoration)
            .color!;
    expect(bulb('CPU'), usageBadgeColor(27.4, base));
    expect(bulb('GPU'), usageBadgeColor(63.6, base));
    expect(bulb('MEM'), usageBadgeColor(18.2, base));
    expect(bulb('CPU'), isNot(bulb('GPU')));
    expect(bulb('MEM'), isNot(bulb('GPU')));
    expect(t.takeException(), isNull);
  });

  testWidgets('监控徽章个位与两位数百分比尺寸一致且高度不超过 20', (t) async {
    t.view.physicalSize = const Size(1440, 900);
    t.view.devicePixelRatio = 1;
    addTearDown(t.view.resetPhysicalSize);

    Future<Size> badgeSize(double value, String label) async {
      final state = AppState(EngineClient())
        ..ffmpegReady = true
        ..ffmpegPhase = 'ready'
        ..ffmpegInfo = 'FFmpeg 已连接(内置)'
        ..ffmpegCpuUsage = value
        ..ffmpegGpuUsage = value
        ..ffmpegMemUsage = value;
      addTearDown(state.dispose);

      await t.pumpWidget(MaterialApp(
        theme: buildAppTheme(),
        home: AppShell(
          state: state,
          currentNav: 'tasks',
          onNav: (_) {},
          workMode: WorkMode.ai,
          onSwitchWorkMode: (_) async => null,
          child: const SizedBox(),
        ),
      ));
      await t.pump();
      return t.getSize(
          find.byKey(ValueKey('usage-${label.split(' ').first}')));
    }

    final cpuSingle = await badgeSize(7, 'CPU 7%');
    final cpuDouble = await badgeSize(42, 'CPU 42%');
    final memSingle = await badgeSize(7, 'MEM 7%');
    final memDouble = await badgeSize(42, 'MEM 42%');

    expect(cpuSingle, cpuDouble);
    expect(memSingle, memDouble);
    expect(cpuSingle.height, lessThanOrEqualTo(20));
    expect(memSingle.height, lessThanOrEqualTo(20));
    expect(t.takeException(), isNull);
  });

  test('资源徽章颜色低载取主题色,随负载渐入琥珀与红', () {
    const base = Color(0xFF7C3AED);
    const amber = Color(0xFFF59E0B);
    const red = Color(0xFFEF4444);
    const redDeep = Color(0xFFDC2626);
    expect(usageBadgeColor(0, base), base);
    expect(usageBadgeColor(35, base), base);
    expect(usageBadgeColor(60, base), amber);
    expect(usageBadgeColor(85, base), red);
    expect(usageBadgeColor(100, base), redDeep);
    expect(usageBadgeColor(50, base), isNot(base));
    expect(usageBadgeColor(-1, base), usageBadgeColor(0, base));
    expect(usageBadgeColor(101, base), usageBadgeColor(100, base));
  });

  testWidgets('高载汞柱末端冒泡,回落低载后停止', (t) async {
    t.view.physicalSize = const Size(1440, 900);
    t.view.devicePixelRatio = 1;
    addTearDown(t.view.resetPhysicalSize);

    final client = _BubbleClient();
    final state = AppState(client)
      ..engineConnected = true
      ..generationStatusChecked = true
      ..generationConnected = true
      ..faceDetectionAvailable = true
      ..ffmpegReady = true
      ..ffmpegPhase = 'ready'
      ..ffmpegInfo = 'FFmpeg 已连接(内置)'
      ..ffmpegOpenCLChecked = true;
    addTearDown(state.dispose);
    await state.refreshFFmpeg();

    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: AnimatedBuilder(
        animation: state,
        builder: (context, _) => AppShell(
          state: state,
          currentNav: 'tasks',
          onNav: (_) {},
          workMode: WorkMode.ai,
          onSwitchWorkMode: (_) async => null,
          child: const SizedBox(),
        ),
      ),
    ));
    await t.pump();
    expect(find.byKey(const ValueKey('usage-bubble-CPU')), findsOneWidget);
    expect(find.byKey(const ValueKey('usage-bubble-GPU')), findsNothing);
    await t.pump(const Duration(milliseconds: 400));
    expect(find.byKey(const ValueKey('usage-bubble-CPU')), findsOneWidget);

    client.cpu = 40;
    await state.refreshFFmpeg();
    await t.pump();
    await t.pump(const Duration(milliseconds: 900));
    expect(find.byKey(const ValueKey('usage-bubble-CPU')), findsNothing);
    expect(t.takeException(), isNull);
  });
}
