import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_user_client/app_shell.dart';
import 'package:fengshen_user_client/app_state.dart';
import 'package:fengshen_user_client/engine_client.dart';
import 'package:fengshen_user_client/models.dart';
import 'package:fengshen_user_client/product_version_switch.dart';
import 'package:fengshen_user_client/theme.dart';

class _RunStateClient extends EngineClient {
  bool fail = false;

  @override
  Future<RunStateInfo> runState() async {
    if (fail) throw StateError('offline');
    return const RunStateInfo();
  }
}

void main() {
  group('产品版本切换 helper', () {
    test('选择当前 V3 不刷新、不启动、不关窗', () async {
      var refreshes = 0;
      var launches = 0;
      var closes = 0;
      final error = await switchProductVersion(
        currentVersion: 'v3',
        targetVersion: 'v3',
        refreshRunState: () async {
          refreshes++;
          return true;
        },
        hasActiveTasks: () => false,
        launchTarget: () async => launches++,
        closeCurrent: () async => closes++,
      );

      expect(error, isNull);
      expect(refreshes, 0);
      expect(launches, 0);
      expect(closes, 0);
    });

    test('状态刷新失败或未确认时不启动不关闭', () async {
      var launches = 0;
      var closes = 0;
      Future<String?> select(Future<bool> Function() refresh) {
        return switchProductVersion(
          currentVersion: 'v3',
          targetVersion: 'v2',
          refreshRunState: refresh,
          hasActiveTasks: () => false,
          launchTarget: () async => launches++,
          closeCurrent: () async => closes++,
        );
      }

      expect(await select(() async => false), contains('无法确认任务状态'));
      expect(
        await select(() async => throw StateError('offline')),
        contains('无法确认任务状态'),
      );
      expect(launches, 0);
      expect(closes, 0);
    });

    test('运行中或排队任务禁止切换', () async {
      var refreshes = 0;
      var launches = 0;
      var closes = 0;
      Future<String?> select(bool active) => switchProductVersion(
            currentVersion: 'v3',
            targetVersion: 'v2',
            refreshRunState: () async {
              refreshes++;
              return true;
            },
            hasActiveTasks: () => active,
            launchTarget: () async => launches++,
            closeCurrent: () async => closes++,
          );

      expect(await select(true), contains('运行中或排队'));
      expect(await select(true), contains('运行中或排队'));
      expect(refreshes, 2);
      expect(launches, 0);
      expect(closes, 0);
    });

    test('目标启动失败保留当前 V3', () async {
      var closes = 0;
      final error = await switchProductVersion(
        currentVersion: 'v3',
        targetVersion: 'v2',
        refreshRunState: () async => true,
        hasActiveTasks: () => false,
        launchTarget: () async => throw StateError('missing executable'),
        closeCurrent: () async => closes++,
      );

      expect(error, contains('启动 V2 失败'));
      expect(error, contains('missing executable'));
      expect(closes, 0);
    });

    test('空闲时先启动 V2，成功后才执行关窗清理', () async {
      final order = <String>[];
      final error = await switchProductVersion(
        currentVersion: 'v3',
        targetVersion: 'v2',
        refreshRunState: () async {
          order.add('refresh');
          return true;
        },
        hasActiveTasks: () => false,
        launchTarget: () async => order.add('launch'),
        closeCurrent: () async => order.add('close'),
      );

      expect(error, isNull);
      expect(order, ['refresh', 'launch', 'close']);
    });

    test('AppState 向切换门禁报告状态刷新是否成功', () async {
      final client = _RunStateClient();
      final state = AppState(client);
      addTearDown(state.dispose);

      expect(await state.refreshRunState(), isTrue);
      client.fail = true;
      expect(await state.refreshRunState(), isFalse);
    });
  });

  group('产品版本胶囊与对话框', () {
    Future<AppState> pumpShell(
      WidgetTester t,
      ProductVersionSwitchHandler onSwitch,
    ) async {
      t.view.physicalSize = const Size(1440, 900);
      t.view.devicePixelRatio = 1;
      addTearDown(t.view.resetPhysicalSize);
      final state = AppState(EngineClient());
      await t.pumpWidget(MaterialApp(
        theme: buildAppTheme(),
        home: AppShell(
          state: state,
          currentNav: 'tasks',
          onNav: (_) {},
          themeMode: ThemeMode.light,
          onCycleTheme: () {},
          onSwitchProductVersion: onSwitch,
          child: const SizedBox(),
        ),
      ));
      await t.pump();
      return state;
    }

    testWidgets('胶囊替换右下角版本文本，侧栏应用版本保留', (t) async {
      final state = await pumpShell(t, (_) async => null);
      addTearDown(state.dispose);

      expect(find.byKey(const Key('status-version-capsule')), findsOneWidget);
      expect(find.byKey(const Key('status-version-switch')), findsOneWidget);
      expect(find.byKey(const Key('status-version-badge')), findsOneWidget);
      expect(find.text('V3'), findsOneWidget);
      expect(find.text('产品版本'), findsOneWidget);
      expect(find.byIcon(Icons.repeat), findsOneWidget);
      expect(find.text('v$kAppVersion'), findsNothing);
      expect(find.text('切片生成器 用户版 v$kAppVersion'), findsOneWidget);

      await t.tap(find.byKey(const Key('status-version-switch')));
      await t.pumpAndSettle();
      expect(find.byKey(const Key('product-version-dialog')), findsOneWidget);
      expect(find.byKey(const Key('product-version-v2')), findsOneWidget);
      expect(find.byKey(const Key('product-version-v3')), findsOneWidget);
      expect(find.text('当前使用'), findsOneWidget);
      expect(find.text('点击切换'), findsOneWidget);
    });

    testWidgets('当前 V3 卡片无操作，关闭按钮只关闭对话框', (t) async {
      final selected = <String>[];
      final state = await pumpShell(t, (version) async {
        selected.add(version);
        return null;
      });
      addTearDown(state.dispose);
      await t.tap(find.byKey(const Key('status-version-switch')));
      await t.pumpAndSettle();

      await t.tap(find.byKey(const Key('product-version-v3')));
      await t.pump();
      expect(selected, isEmpty);
      expect(find.byKey(const Key('product-version-dialog')), findsOneWidget);

      await t.tap(find.byKey(const Key('product-version-dialog-close')));
      await t.pumpAndSettle();
      expect(find.byKey(const Key('product-version-dialog')), findsNothing);
    });

    testWidgets('切换错误留在对话框内显示且不关闭 V3 界面', (t) async {
      final state = await pumpShell(
        t,
        (_) async => '当前有运行中或排队的任务，不能切换',
      );
      addTearDown(state.dispose);
      await t.tap(find.byKey(const Key('status-version-switch')));
      await t.pumpAndSettle();

      await t.tap(find.byKey(const Key('product-version-v2')));
      await t.pumpAndSettle();

      expect(find.byKey(const Key('product-version-dialog')), findsOneWidget);
      expect(find.byKey(const Key('product-version-error')), findsOneWidget);
      expect(find.text('当前有运行中或排队的任务，不能切换'), findsOneWidget);
      expect(find.byKey(const Key('status-version-switch')), findsOneWidget);
    });
  });
}
