import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_dev_client/app_shell.dart';
import 'package:fengshen_dev_client/app_state.dart';
import 'package:fengshen_dev_client/engine_client.dart';
import 'package:fengshen_dev_client/product_version_switcher.dart';
import 'package:fengshen_dev_client/theme.dart';

class _RunStateClient extends EngineClient {
  _RunStateClient(this.response);
  final Map<String, dynamic> response;
  int calls = 0;

  @override
  Future<Map<String, dynamic>> runState() async {
    calls++;
    return response;
  }
}

ProductVersionSwitcher _switcher(
  AppState state, {
  required List<String> order,
  bool exists = true,
  bool failLaunch = false,
}) {
  return ProductVersionSwitcher(
    currentExecutablePath: () => r'C:\release\v2\fengshen-dev-v2.exe',
    refreshRunState: () async {
      order.add('refresh');
      await state.refreshRunState(propagateError: true);
    },
    hasActiveWork: () =>
        state.running ||
        state.activeTaskIds.isNotEmpty ||
        state.queuedCount > 0,
    fileExists: (_) async => exists,
    launchProcess: (executable, workingDirectory) async {
      order.add('launch:$executable|$workingDirectory');
      if (failLaunch) throw StateError('模拟启动失败');
    },
    closeApplication: () async => order.add('close'),
  );
}

Future<void> _pumpShell(
  WidgetTester tester, {
  Future<String?> Function(String version)? onVersionSwitch,
}) async {
  tester.view.physicalSize = const Size(1440, 900);
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.resetPhysicalSize);
  addTearDown(tester.view.resetDevicePixelRatio);
  final state = AppState(EngineClient());
  addTearDown(state.dispose);
  await tester.pumpWidget(
    MaterialApp(
      theme: buildAppTheme(),
      home: AppShell(
        state: state,
        currentNav: 'tasks',
        onNav: (_) {},
        themeMode: ThemeMode.light,
        onCycleTheme: () {},
        onVersionSwitch: onVersionSwitch,
        child: const SizedBox(),
      ),
    ),
  );
  await tester.pump();
}

void main() {
  test('发布根路径同时解析 V2 引擎与 V3 UI', () {
    expect(
      releaseRootExecutable(
        r'C:\release\v2\fengshen-dev-v2.exe',
        'fengshen-engine-v2.exe',
      ),
      r'C:\release\fengshen-engine-v2.exe',
    );
    expect(
      releaseRootExecutable(
        r'C:\release\v2\fengshen-dev-v2.exe',
        'fengshen-slicer-ui.exe',
      ),
      r'C:\release\fengshen-slicer-ui.exe',
    );
  });

  test('当前 V2 无操作：不刷新、不启动、不关窗', () async {
    final state = AppState(_RunStateClient({}));
    final order = <String>[];
    final switcher = _switcher(state, order: order);

    expect(await switcher.switchTo('v2'), isNull);
    expect(order, isEmpty);
  });

  for (final entry in <String, Map<String, dynamic>>{
    '运行中': {'running': true},
    '活动任务': {
      'active_task_ids': [12],
    },
    '排队任务': {'queued': 2},
  }.entries) {
    test('${entry.key}门禁：刷新后不启动且保留 V2', () async {
      final client = _RunStateClient(entry.value);
      final state = AppState(client);
      final order = <String>[];
      final switcher = _switcher(state, order: order);

      final error = await switcher.switchTo('v3');

      expect(client.calls, 1);
      expect(error, contains('运行中或排队任务'));
      expect(order, ['refresh']);
      expect(order.any((step) => step.startsWith('launch:')), isFalse);
      expect(order, isNot(contains('close')));
    });
  }

  test('空闲切换成功：启动发布根 V3，随后执行关窗 teardown', () async {
    final state = AppState(_RunStateClient({}));
    final order = <String>[];
    final switcher = _switcher(state, order: order);

    expect(await switcher.switchTo('v3'), isNull);
    expect(order, [
      'refresh',
      r'launch:C:\release\fengshen-slicer-ui.exe|C:\release',
      'close',
    ]);
  });

  test('目标缺失与启动失败均保留 V2 且不关窗', () async {
    for (final failure in ['missing', 'launch']) {
      final state = AppState(_RunStateClient({}));
      final order = <String>[];
      final switcher = _switcher(
        state,
        order: order,
        exists: failure != 'missing',
        failLaunch: failure == 'launch',
      );

      final error = await switcher.switchTo('v3');

      expect(error, contains('已保留 V2'));
      expect(order, isNot(contains('close')));
      expect(
        order.any((step) => step.startsWith('launch:')),
        failure == 'launch',
      );
    }
  });

  testWidgets('状态栏产品胶囊替代数值版本，侧栏应用版本保留', (tester) async {
    await _pumpShell(tester);

    final capsule = find.byKey(const Key('status-version-capsule'));
    expect(capsule, findsOneWidget);
    expect(find.byKey(const Key('status-version-switch')), findsOneWidget);
    expect(find.byKey(const Key('status-version-badge')), findsOneWidget);
    expect(
      find.descendant(of: capsule, matching: find.text('V2')),
      findsOneWidget,
    );
    expect(
      find.descendant(of: capsule, matching: find.text('产品版本')),
      findsOneWidget,
    );
    expect(
      find.descendant(of: capsule, matching: find.byIcon(Icons.repeat)),
      findsOneWidget,
    );
    expect(find.text('v$kAppVersion'), findsNothing);
    expect(find.text('切片生成器 $kAppEdition v$kAppVersion'), findsOneWidget);
  });

  testWidgets('双版本卡对话框与管理版 keys 一致，当前 V2 点击无操作', (tester) async {
    final selected = <String>[];
    await _pumpShell(
      tester,
      onVersionSwitch: (version) async {
        selected.add(version);
        return null;
      },
    );

    await tester.tap(find.byKey(const Key('status-version-switch')));
    await tester.pumpAndSettle();

    expect(find.byKey(const Key('config-version-dialog')), findsOneWidget);
    expect(find.text('V2'), findsWidgets);
    expect(find.text('V3'), findsOneWidget);
    expect(find.text('当前使用'), findsOneWidget);
    expect(find.text('点击切换'), findsOneWidget);
    expect(
      tester.getSize(find.byKey(const Key('config-version-v2'))).height,
      112,
    );
    expect(
      tester.getSize(find.byKey(const Key('config-version-v3'))).height,
      112,
    );

    await tester.tap(find.byKey(const Key('config-version-v2')));
    await tester.pumpAndSettle();
    expect(selected, ['v2']);
    expect(find.byKey(const Key('config-version-dialog')), findsOneWidget);

    await tester.tap(find.byKey(const Key('config-version-dialog-close')));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('config-version-dialog')), findsNothing);
  });

  testWidgets('切换错误留在对话框中展示，不自动关闭', (tester) async {
    await _pumpShell(
      tester,
      onVersionSwitch: (_) async => '当前有运行中或排队任务，已保留 V2。',
    );
    await tester.tap(find.byKey(const Key('status-version-switch')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('config-version-v3')));
    await tester.pumpAndSettle();

    expect(find.byKey(const Key('config-version-error')), findsOneWidget);
    expect(find.text('当前有运行中或排队任务，已保留 V2。'), findsOneWidget);
    expect(find.byKey(const Key('config-version-dialog')), findsOneWidget);
  });
}
