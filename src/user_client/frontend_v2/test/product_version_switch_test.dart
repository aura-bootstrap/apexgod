import 'dart:io';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_user_client/app_shell.dart';
import 'package:fengshen_user_client/app_state.dart';
import 'package:fengshen_user_client/engine_client.dart';
import 'package:fengshen_user_client/product_version_switch.dart';
import 'package:fengshen_user_client/theme.dart';

class _RunStateClient extends EngineClient {
  bool isRunning = false;
  int queued = 0;
  int runStateCalls = 0;
  bool failRunState = false;

  @override
  Future<Map<String, dynamic>> runState() async {
    runStateCalls++;
    if (failRunState) throw StateError('engine disconnected');
    return {'running': isRunning, 'queued': queued};
  }
}

void main() {
  group('产品版本切换 helper', () {
    late Directory releaseRoot;
    late String currentExecutable;
    late String v3Executable;
    late _RunStateClient client;
    late AppState state;

    setUp(() {
      releaseRoot = Directory.systemTemp.createTempSync('fengshen-v2-switch-');
      Directory('${releaseRoot.path}\\v2').createSync();
      currentExecutable = '${releaseRoot.path}\\v2\\fengshen-slicer-ui-v2.exe';
      v3Executable = '${releaseRoot.path}\\fengshen-slicer-ui.exe';
      client = _RunStateClient();
      state = AppState(client);
    });

    tearDown(() {
      state.dispose();
      if (releaseRoot.existsSync()) releaseRoot.deleteSync(recursive: true);
    });

    test('V2 引擎与 V3 UI 均解析到当前 exe 上两级的发布根目录', () {
      expect(releaseRootForV2Executable(currentExecutable), releaseRoot.path);
      expect(
        v2EngineExecutableFor(currentExecutable),
        '${releaseRoot.path}\\fengshen-engine-v2.exe',
      );
      expect(v3ExecutableForV2(currentExecutable), v3Executable);
    });

    test('选择当前 V2 不刷新、不启动、不关窗', () async {
      var launches = 0;
      var closes = 0;
      final switcher = ProductVersionSwitcher(
        state: state,
        currentExecutable: currentExecutable,
        launchV3: (_) async => launches++,
        closeApplication: () async => closes++,
      );

      await switcher.select('v2');

      expect(client.runStateCalls, 0);
      expect(launches, 0);
      expect(closes, 0);
    });

    test('running 或排队任务门禁先刷新状态且不启动不关闭', () async {
      var launches = 0;
      var closes = 0;
      final switcher = ProductVersionSwitcher(
        state: state,
        currentExecutable: currentExecutable,
        launchV3: (_) async => launches++,
        closeApplication: () async => closes++,
      );

      client.isRunning = true;
      await expectLater(
        switcher.select('v3'),
        throwsA(
          isA<ProductVersionSwitchException>().having(
            (e) => e.message,
            'message',
            contains('运行中或排队任务'),
          ),
        ),
      );
      client.isRunning = false;
      client.queued = 2;
      await expectLater(
        switcher.select('v3'),
        throwsA(isA<ProductVersionSwitchException>()),
      );

      expect(client.runStateCalls, 2);
      expect(launches, 0);
      expect(closes, 0);
    });

    test('状态刷新失败时禁止切换并保留 V2', () async {
      var launches = 0;
      var closes = 0;
      client.failRunState = true;
      final switcher = ProductVersionSwitcher(
        state: state,
        currentExecutable: currentExecutable,
        launchV3: (_) async => launches++,
        closeApplication: () async => closes++,
      );

      await expectLater(
        switcher.select('v3'),
        throwsA(
          isA<ProductVersionSwitchException>().having(
            (e) => e.message,
            'message',
            contains('无法确认任务状态'),
          ),
        ),
      );

      expect(client.runStateCalls, 1);
      expect(launches, 0);
      expect(closes, 0);
    });

    test('空闲时 detached 启动根目录 V3，成功后才执行关窗 teardown', () async {
      File(v3Executable).writeAsStringSync('test placeholder');
      final order = <String>[];
      V3LaunchRequest? request;
      final switcher = ProductVersionSwitcher(
        state: state,
        currentExecutable: currentExecutable,
        launchV3: (r) async {
          order.add('launch');
          request = r;
        },
        closeApplication: () async => order.add('close'),
      );

      await switcher.select('v3');

      expect(client.runStateCalls, 1);
      expect(request!.executablePath, v3Executable);
      expect(request!.workingDirectory, releaseRoot.path);
      expect(request!.mode, ProcessStartMode.detached);
      expect(order, ['launch', 'close']);
    });

    test('目标缺失或启动失败保留 V2，不执行关窗 teardown', () async {
      var launches = 0;
      var closes = 0;
      final switcher = ProductVersionSwitcher(
        state: state,
        currentExecutable: currentExecutable,
        launchV3: (_) async {
          launches++;
          throw StateError('cannot start');
        },
        closeApplication: () async => closes++,
      );

      await expectLater(
        switcher.select('v3'),
        throwsA(
          isA<ProductVersionSwitchException>().having(
            (e) => e.message,
            'message',
            contains('未找到 V3'),
          ),
        ),
      );
      expect(launches, 0);

      File(v3Executable).writeAsStringSync('test placeholder');
      await expectLater(
        switcher.select('v3'),
        throwsA(
          isA<ProductVersionSwitchException>().having(
            (e) => e.message,
            'message',
            contains('V3 启动失败'),
          ),
        ),
      );
      expect(launches, 1);
      expect(closes, 0);
    });
  });

  group('产品版本胶囊与对话框', () {
    Future<AppState> pumpShell(
      WidgetTester t,
      Future<void> Function(String version) onSelected,
    ) async {
      t.view.physicalSize = const Size(1440, 900);
      t.view.devicePixelRatio = 1;
      addTearDown(t.view.resetPhysicalSize);
      final state = AppState(EngineClient());
      await t.pumpWidget(
        MaterialApp(
          theme: buildAppTheme(),
          home: AppShell(
            state: state,
            currentNav: 'tasks',
            onNav: (_) {},
            themeMode: ThemeMode.light,
            onCycleTheme: () {},
            onVersionSelected: onSelected,
            child: const SizedBox(),
          ),
        ),
      );
      await t.pump();
      return state;
    }

    testWidgets('胶囊替换状态栏版本文本，侧栏应用版本保留', (t) async {
      final state = await pumpShell(t, (_) async {});
      addTearDown(state.dispose);

      expect(find.byKey(const Key('status-version-capsule')), findsOneWidget);
      expect(find.byKey(const Key('status-version-switch')), findsOneWidget);
      expect(find.byKey(const Key('status-version-badge')), findsOneWidget);
      expect(find.text('V2'), findsOneWidget);
      expect(find.text('产品版本'), findsOneWidget);
      expect(find.byIcon(Icons.repeat), findsOneWidget);
      expect(find.text('v2.14.4'), findsNothing);
      expect(find.text('切片生成器 用户版 v2.14.4'), findsOneWidget);

      await t.tap(find.byKey(const Key('status-version-switch')));
      await t.pumpAndSettle();
      expect(find.byKey(const Key('config-version-dialog')), findsOneWidget);
      expect(find.byKey(const Key('config-version-v2')), findsOneWidget);
      expect(find.byKey(const Key('config-version-v3')), findsOneWidget);
      expect(find.text('当前使用'), findsOneWidget);
      expect(find.text('点击切换'), findsOneWidget);
    });

    testWidgets('当前 V2 卡片无操作，关闭按钮只关闭对话框', (t) async {
      final selected = <String>[];
      final state = await pumpShell(
        t,
        (version) async => selected.add(version),
      );
      addTearDown(state.dispose);
      await t.tap(find.byKey(const Key('status-version-switch')));
      await t.pumpAndSettle();

      await t.tap(find.byKey(const Key('config-version-v2')));
      await t.pump();
      expect(selected, isEmpty);
      expect(find.byKey(const Key('config-version-dialog')), findsOneWidget);

      await t.tap(find.byKey(const Key('config-version-dialog-close')));
      await t.pumpAndSettle();
      expect(find.byKey(const Key('config-version-dialog')), findsNothing);
    });

    testWidgets('切换错误留在对话框内显示且不关闭 V2 界面', (t) async {
      final state = await pumpShell(t, (_) async {
        throw const ProductVersionSwitchException('当前有运行中或排队任务，不能切换');
      });
      addTearDown(state.dispose);
      await t.tap(find.byKey(const Key('status-version-switch')));
      await t.pumpAndSettle();

      await t.tap(find.byKey(const Key('config-version-v3')));
      await t.pumpAndSettle();

      expect(find.byKey(const Key('config-version-dialog')), findsOneWidget);
      expect(
        find.byKey(const Key('config-version-dialog-error')),
        findsOneWidget,
      );
      expect(find.text('当前有运行中或排队任务，不能切换'), findsOneWidget);
      expect(find.byKey(const Key('status-version-switch')), findsOneWidget);
    });
  });
}
