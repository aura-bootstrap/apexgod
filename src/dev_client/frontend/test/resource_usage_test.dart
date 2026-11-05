import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_dev_client/modes/traditional/app_shell.dart';
import 'package:fengshen_dev_client/work_mode.dart';
import 'package:fengshen_dev_client/modes/traditional/app_state.dart';
import 'package:fengshen_dev_client/modes/traditional/engine_client.dart';
import 'package:fengshen_dev_client/modes/traditional/models.dart';
import 'package:fengshen_dev_client/theme.dart';

class _ResourceClient extends EngineClient {
  bool isRunning = true;
  int ffmpegCalls = 0;

  @override
  Future<Map<String, dynamic>> runState() async => {
        'running': isRunning,
        'done': 0,
        'total': 1,
        'stage': isRunning ? 'encoding' : '',
      };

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
  Future<String> runTask(int id) async => 'started';

  @override
  Future<TaskWindow> tasks(
          {int beforeId = 0, int afterId = 0, int limit = 100}) async =>
      const TaskWindow([], 0, false, false);
}

void main() {
  testWidgets('点击续跑后立即启动资源轮询', (t) async {
    final client = _ResumeResourceClient();
    final state = AppState(client);

    await state.runTask(7);
    await t.pump();

    expect(state.running, isTrue);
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
    expect(state.ffmpegCpuUsage, 0);
    expect(state.ffmpegGpuUsage, 0);
    expect(state.ffmpegMemUsage, 0);
    expect(state.ffmpegProcessCount, 0);

    await t.pump(const Duration(seconds: 1));
    expect(client.ffmpegCalls, 2);
  });

  testWidgets('状态栏同时显示动态 CPU、GPU 和 MEM 百分比', (t) async {
    t.view.physicalSize = const Size(1600, 900);
    t.view.devicePixelRatio = 1;
    addTearDown(t.view.resetPhysicalSize);

    final state = AppState(EngineClient())
      ..ffmpegReady = true
      ..ffmpegPhase = 'ready'
      ..ffmpegInfo = 'ffmpeg 就绪(内置)'
      ..ffmpegCpuUsage = 27.4
      ..ffmpegGpuUsage = 63.6
      ..ffmpegMemUsage = 18.2
      ..ffmpegProcessCount = 2;
    addTearDown(state.dispose);

    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: MediaQuery(
        data: const MediaQueryData(textScaler: TextScaler.linear(0.6)),
        child: AppShell(
          state: state,
          currentNav: 'tasks',
          onNav: (_) {},
          workMode: WorkMode.traditional,
          onSwitchWorkMode: (_) async => null,
          child: const SizedBox(),
        ),
      ),
    ));
    await t.pump();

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
        ..ffmpegInfo = 'ffmpeg 就绪(内置)'
        ..ffmpegCpuUsage = value
        ..ffmpegGpuUsage = value
        ..ffmpegMemUsage = value;
      addTearDown(state.dispose);

      await t.pumpWidget(MaterialApp(
        theme: buildAppTheme(),
        home: MediaQuery(
          data: const MediaQueryData(textScaler: TextScaler.linear(0.6)),
          child: AppShell(
            state: state,
            currentNav: 'tasks',
            onNav: (_) {},
            workMode: WorkMode.traditional,
            onSwitchWorkMode: (_) async => null,
            child: const SizedBox(),
          ),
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
