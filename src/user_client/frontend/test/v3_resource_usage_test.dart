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
      20,
    );
    expect(
      find.ancestor(of: find.text('MEM 18%'), matching: find.byType(Tooltip)),
      findsNothing,
    );

    Container badge(String label) => t.widget<Container>(
          find
              .ancestor(
                of: find.text(label),
                matching: find.byWidgetPredicate(
                    (w) => w is Container && w.decoration is BoxDecoration),
              )
              .first,
        );
    final cpuDecoration = badge('CPU 27%').decoration! as BoxDecoration;
    final gpuDecoration = badge('GPU 64%').decoration! as BoxDecoration;
    final memDecoration = badge('MEM 18%').decoration! as BoxDecoration;
    expect(cpuDecoration.color, usageBadgeColor(27.4));
    expect(gpuDecoration.color, usageBadgeColor(63.6));
    expect(memDecoration.color, usageBadgeColor(18.2));
    expect(cpuDecoration.color, isNot(gpuDecoration.color));
    expect(memDecoration.color, isNot(gpuDecoration.color));
    expect(t.takeException(), isNull);
  });

  testWidgets('资源徽章保持扁胶囊形状,且个位与两位数百分比尺寸一致', (t) async {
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
      return t.getSize(find
          .ancestor(
            of: find.text(label),
            matching: find.byWidgetPredicate(
                (w) => w is Container && w.decoration is BoxDecoration),
          )
          .first);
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

  test('资源徽章颜色从蓝色连续过渡到红色', () {
    expect(HSVColor.fromColor(usageBadgeColor(0)).hue, 240);
    expect(HSVColor.fromColor(usageBadgeColor(50)).hue, 120);
    expect(HSVColor.fromColor(usageBadgeColor(100)).hue, 0);
    expect(usageBadgeColor(-1), usageBadgeColor(0));
    expect(usageBadgeColor(101), usageBadgeColor(100));
  });
}
