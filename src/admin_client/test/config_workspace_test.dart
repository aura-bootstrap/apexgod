import 'dart:async';
import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_localizations/flutter_localizations.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_admin_client/api.dart';
import 'package:fengshen_admin_client/config_def.dart';
import 'package:fengshen_admin_client/highlight_params.dart';
import 'package:fengshen_admin_client/main.dart';
import 'package:fengshen_admin_client/pages/highlight_config_section.dart';
import 'package:fengshen_admin_client/params_store.dart';
import 'package:fengshen_admin_client/state.dart';
import 'package:fengshen_admin_client/theme.dart';
import 'package:fengshen_admin_client/widgets/config_workspace.dart';

import 'highlight_domain_fixture.dart';

class _PutRequest {
  final int baseVersion;
  final Map<String, dynamic> payload;
  final Completer<int> completer = Completer<int>();
  _PutRequest(this.baseVersion, this.payload);
}

class _ConfigApi extends AdminApi {
  _ConfigApi() : super('', '');

  String username = 'admin1';
  int logoutCalls = 0;
  int renewCalls = 0;
  bool deferParams = false;
  bool deferPuts = false;
  (int, String) value = (2, jsonEncode({'marker': 'v2-remote'}));

  final paramRequests = <Completer<ParamsSnapshot>>[];
  final putRequests = <_PutRequest>[];
  final putPayloads = <Map<String, dynamic>>[];

  @override
  Future<Session> login(String user, String password) async {
    username = user;
    return Session('tok-$user', user, 'admin');
  }

  @override
  Future<({String username, String role})> me() async =>
      (username: username, role: 'admin');

  @override
  Future<Session> renew() async {
    renewCalls++;
    return Session('tok-renewed', username, 'admin');
  }

  @override
  Future<void> logout({bool revoke = true}) async {
    logoutCalls++;
  }

  @override
  Future<CardPage> cards(CardFilter f, {String cursor = '', int limit = 50}) async =>
      const CardPage([], '');

  @override
  Future<Map<String, dynamic>> resourceUsage() async =>
      {'cpu_usage': 0.0, 'gpu_usage': 0.0, 'mem_usage': 0.0};

  @override
  Future<ParamsSnapshot> params() async {
    if (deferParams) {
      final completer = Completer<ParamsSnapshot>();
      paramRequests.add(completer);
      return completer.future;
    }
    return ParamsSnapshot(value.$1, value.$2);
  }

  @override
  Future<int> putParams(
    Map<String, dynamic> payload, {
    required int baseVersion,
  }) async {
    putPayloads.add(Map<String, dynamic>.from(payload));
    if (deferPuts) {
      final request = _PutRequest(baseVersion, payload);
      putRequests.add(request);
      return request.completer.future;
    }
    final next = value.$1 + 1;
    value = (next, jsonEncode(payload));
    return next;
  }
}

Future<AdminState> _loggedState(_ConfigApi api, [String user = 'admin1']) async {
  final state = AdminState()..apiFactory = (_, _) => api;
  await state.login(user, 'pw');
  return state;
}

Widget _material(Widget child) => MaterialApp(
  locale: const Locale('zh', 'CN'),
  localizationsDelegates: const [
    GlobalMaterialLocalizations.delegate,
    GlobalWidgetsLocalizations.delegate,
    GlobalCupertinoLocalizations.delegate,
  ],
  supportedLocales: const [Locale('zh', 'CN'), Locale('en')],
  theme: buildAppTheme(),
  home: child,
);

Widget _app(AdminState state) => _material(AdminShell(state: state));

void _viewport(WidgetTester tester, Size size) {
  tester.view.physicalSize = size;
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.resetPhysicalSize);
  addTearDown(tester.view.resetDevicePixelRatio);
}

void main() {
  testWidgets('登出使在途加载失效且迟到 401 不再触发会话处理', (tester) async {
    await tester.runAsync(() async {
      final api = _ConfigApi();
      final state = await _loggedState(api);
      addTearDown(state.dispose);
      api.deferParams = true;
      final loadingSuccess = state.paramsV2.load();
      final loadingUnauthorized = state.paramsV2.load();
      await state.logout(revoke: false);
      var notifications = 0;
      void listener() => notifications++;
      state.paramsV2.addListener(listener);

      api.paramRequests[0].complete(
        ParamsSnapshot(20, jsonEncode({'marker': 'late'})),
      );
      api.paramRequests[1].completeError(
        const ApiException(401, 'UNAUTHORIZED', '旧会话失效'),
      );
      await loadingSuccess;
      await loadingUnauthorized;

      expect(state.paramsV2.data, isEmpty);
      expect(state.paramsV2.version, 0);
      expect(state.paramsV2.loadFailed, isFalse);
      expect(state.loggedIn, isFalse);
      expect(api.renewCalls, 0);
      expect(notifications, 0);
      state.paramsV2.removeListener(listener);
    });
  });

  testWidgets('账号切换后旧保存成功或 401 均不覆盖新会话状态', (tester) async {
    await tester.runAsync(() async {
      final api = _ConfigApi();
      final state = await _loggedState(api, 'old-account');
      addTearDown(state.dispose);
      state.paramsV2.applyRemote({'marker': 'old-base'}, version: 1);
      api.deferPuts = true;
      final oldSave = state.paramsV2.mergeConfigAndSave({'marker': 'old-edit'});
      final oldPut = api.putRequests.single;

      await state.logout(revoke: false);
      await state.login('new-account', 'pw');
      api.value = (4, jsonEncode({'marker': 'new-remote'}));
      await state.paramsV2.load();
      final newSave = state.paramsV2.mergeConfigAndSave({'marker': 'new-edit'});
      final newPut = api.putRequests[1];
      var notifications = 0;
      void listener() => notifications++;
      state.paramsV2.addListener(listener);

      oldPut.completer.completeError(
        const ApiException(401, 'UNAUTHORIZED', '旧账号会话失效'),
      );
      await oldSave;
      expect(state.loggedIn, isTrue);
      expect(state.username, 'new-account');
      expect(state.paramsV2.data['marker'], 'new-edit');
      expect(state.paramsV2.version, 4);
      expect(state.paramsV2.savePhase, SavePhase.saving);
      expect(notifications, 0);

      api.value = (5, jsonEncode({'marker': 'new-saved'}));
      newPut.completer.complete(5);
      await newSave;
      expect(state.paramsV2.data['marker'], 'new-saved');
      expect(state.paramsV2.version, 5);
      expect(state.paramsV2.savePhase, SavePhase.saved);
      expect(newPut.baseVersion, 4);
      state.paramsV2.removeListener(listener);
    });
  });

  testWidgets('宽屏侧栏平铺,在途保存期间页面 State 保持稳定', (tester) async {
    _viewport(tester, const Size(1280, 900));
    final api = _ConfigApi();
    final state = await _loggedState(api);
    addTearDown(state.dispose);
    await tester.pumpWidget(_app(state));
    await tester.pumpAndSettle();

    expect(find.byKey(const Key('nav-item-v2:master')), findsOneWidget);
    expect(find.byKey(const Key('nav-item-v2:versions')), findsOneWidget);
    expect(find.byKey(const Key('nav-group-v3')), findsNothing);
    expect(find.byKey(const Key('nav-item-v3:templates')), findsNothing);
    expect(find.byKey(const Key('nav-item-v3:versions')), findsNothing);
    expect(find.text('模板管理'), findsNothing);
    expect(find.text('生成配置'), findsNothing);
    expect(find.text('配置发布'), findsNothing);

    await tester.tap(find.byKey(const Key('nav-item-v2:master')));
    await tester.pumpAndSettle();
    final pageState = tester.state(find.byKey(const ValueKey('v2:master')));

    api.deferPuts = true;
    late final Future<void> saving;
    await tester.runAsync(() async {
      saving = state.paramsV2.mergeConfigAndSave({'marker': '平铺导航期间保存'});
    });
    await tester.pump();
    expect(find.byKey(const Key('nav-item-v2:master')), findsOneWidget);
    expect(find.byKey(const ValueKey('v2:master')), findsOneWidget);
    expect(identical(tester.state(find.byKey(const ValueKey('v2:master'))), pageState), isTrue);

    api.value = (3, jsonEncode({'marker': '平铺导航期间保存'}));
    await tester.runAsync(() async {
      api.putRequests.single.completer.complete(3);
      await saving;
    });
    await tester.pumpAndSettle();
    expect(state.paramsV2.version, 3);
    expect(state.paramsV2.savePhase, SavePhase.saved);
    expect(state.paramsV2.data['marker'], '平铺导航期间保存');
  });

  testWidgets('前段合并七组且高光独立成页', (tester) async {
    _viewport(tester, const Size(1440, 1000));
    final api = _ConfigApi();
    api.value = (
      7,
      jsonEncode({
        'marker': 'v2-remote',
        'highlight': highlightDomainFixture(
          overrides: {'min_highlight_score': 0.91},
        ),
      }),
    );
    final state = await _loggedState(api);
    addTearDown(state.dispose);
    await tester.pumpWidget(_app(state));
    await tester.pumpAndSettle();

    await tester.tap(find.byKey(const Key('nav-item-v2:master')));
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('v2:master')), findsOneWidget);
    // 原拼接/重叠检测保持最前,原剪辑五组依次追加;高光仍独立成页。
    final master = configPages.singleWhere((p) => p.navId == 'master');
    expect(master.groups.map((g) => g.title), [
      '拼接', '重叠检测', '裁剪', '镜头吸附', '帧缺陷避开', '片头片尾拼接', '段间转场',
    ]);
    expect(find.byKey(const Key('nav-item-v2:clip')), findsNothing);
    expect(find.byKey(const Key('config-section-nav-traditional-highlight')), findsNothing);
    expect(find.byKey(const Key('highlight-config-section')), findsNothing);
    expect(api.putPayloads, isEmpty);
    expect(tester.takeException(), isNull);

    await tester.tap(find.byKey(const Key('nav-item-v2:highlight')));
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('v2:highlight')), findsOneWidget);
    expect(find.byKey(const Key('config-section-nav-highlight-export')), findsOneWidget);
    expect(find.byKey(const Key('config-section-nav-highlight-analysis')), findsNothing);
    expect(find.byKey(const Key('config-section-nav-highlight-quality')), findsOneWidget);
    expect(find.byKey(const Key('highlight-config-section')), findsOneWidget);
    expect(state.paramsV2.version, 7);
    expect(
      tester.widget<TextField>(
        find.descendant(
          of: find.byKey(const Key('highlight-field-min_highlight_score')),
          matching: find.byType(TextField),
        ),
      ).controller!.text,
      '0.91',
    );
    expect(
      (state.paramsV2.data['highlight'] as Map).containsKey('scoring'),
      isFalse,
    );
    // 高光不再有独立版本中心:历史入口只在统一版本管理页。
    expect(find.byKey(const Key('highlight-history-open')), findsNothing);

    await tester.enterText(
      find.descendant(
        of: find.byKey(const Key('highlight-field-candidate_workers')),
        matching: find.byType(TextField),
      ),
      '3',
    );
    final highlightSection = tester.widget<HighlightConfigSection>(
      find.byWidgetPredicate(
        (widget) =>
            widget is HighlightConfigSection &&
            widget.group == HighlightConfigGroup.quality,
      ),
    );
    expect(highlightSection.group, HighlightConfigGroup.quality);

    await tester.pump(const Duration(seconds: 1));
    await tester.pumpAndSettle();
    expect(api.putPayloads.single['marker'], 'v2-remote');
    expect(
      getPath(
        api.putPayloads.single,
        highlightAnalysisPath('candidate_workers'),
      ),
      3,
    );
    expect(state.paramsV2.version, 8);
    expect(find.text('已自动保存 · 版本 8'), findsNothing); // saved 不播报
    expect(tester.takeException(), isNull);
  });

  testWidgets('前段页导航保留取段/拼接两簇,七组按迁移顺序排布', (tester) async {
    _viewport(tester, const Size(1440, 1000));
    final api = _ConfigApi();
    final state = await _loggedState(api);
    addTearDown(state.dispose);
    await tester.pumpWidget(_app(state));
    await tester.pumpAndSettle();

    await tester.tap(find.byKey(const Key('nav-item-v2:master')));
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('v2:master')), findsOneWidget);
    expect(find.byKey(const Key('nav-item-v2:clip')), findsNothing);

    final take = find.byKey(const Key('config-nav-cluster-取段'));
    final join = find.byKey(const Key('config-nav-cluster-拼接'));
    expect(take, findsOneWidget);
    expect(join, findsOneWidget);
    double top(int index) => tester
        .getTopLeft(find.byKey(Key('config-section-nav-master-$index')))
        .dy;
    expect(top(0), lessThan(top(1)));
    expect(top(1), lessThan(tester.getTopLeft(take).dy));
    expect(tester.getTopLeft(take).dy, lessThan(top(2)));
    expect(top(2), lessThan(top(3)));
    expect(top(3), lessThan(top(4)));
    expect(top(4), lessThan(tester.getTopLeft(join).dy));
    expect(tester.getTopLeft(join).dy, lessThan(top(5)));
    expect(top(5), lessThan(top(6)));
    expect(tester.takeException(), isNull);
  });

  testWidgets('窄屏紧凑导航:簇头独占一行,胶囊仍按簇先后排布', (tester) async {
    _viewport(tester, const Size(520, 900));
    final master = configPages.singleWhere((p) => p.navId == 'master');
    await tester.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(
        body: ConfigWorkspace(
          icon: Icons.content_cut,
          title: master.title,
          sectionLabel: '用户配置',
          subtitle: master.subtitle,
          sections: [
            for (final (index, g) in master.groups.indexed)
              ConfigWorkspaceSection(
                id: 'master-$index',
                title: g.title,
                caption: g.caption,
                icon: Icons.tune,
                navSection: g.section,
                child: const SizedBox(height: 40),
              ),
          ],
        ),
      ),
    ));
    await tester.pumpAndSettle();

    final navCard =
        find.ancestor(of: find.text('导航'), matching: find.byType(Card));
    expect(tester.getSize(navCard.first).width, greaterThan(300));
    final take = find.byKey(const Key('config-nav-cluster-取段'));
    final join = find.byKey(const Key('config-nav-cluster-拼接'));
    expect(take, findsOneWidget);
    expect(join, findsOneWidget);
    double top(int index) => tester
        .getTopLeft(find.byKey(Key('config-section-nav-master-$index')))
        .dy;
    expect(tester.getTopLeft(take).dy, lessThan(top(2)));
    expect(top(4), lessThan(tester.getTopLeft(join).dy));
    expect(tester.getTopLeft(join).dy, lessThan(top(5)));
    expect(tester.takeException(), isNull);
  });

  testWidgets('单项簇不出簇头:宽屏列表与窄屏胶囊两分支一致', (tester) async {
    for (final size in [const Size(1440, 1000), const Size(520, 900)]) {
      _viewport(tester, size);
      await tester.pumpWidget(MaterialApp(
        theme: buildAppTheme(),
        home: Scaffold(
          body: ConfigWorkspace(
            icon: Icons.content_cut,
            title: '混排',
            sectionLabel: '用户配置',
            subtitle: '单项簇与多项簇混排',
            sections: const [
              ConfigWorkspaceSection(
                  id: 'm-0',
                  title: '裁剪',
                  caption: '',
                  icon: Icons.tune,
                  navSection: '取段',
                  child: SizedBox(height: 40)),
              ConfigWorkspaceSection(
                  id: 'm-1',
                  title: '片头片尾拼接',
                  caption: '',
                  icon: Icons.tune,
                  navSection: '拼接',
                  child: SizedBox(height: 40)),
              ConfigWorkspaceSection(
                  id: 'm-2',
                  title: '段间转场',
                  caption: '',
                  icon: Icons.tune,
                  navSection: '拼接',
                  child: SizedBox(height: 40)),
            ],
          ),
        ),
      ));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('config-nav-cluster-取段')), findsNothing,
          reason: '$size 单项簇不应出簇头');
      expect(find.byKey(const Key('config-nav-cluster-拼接')), findsOneWidget,
          reason: '$size 多项簇应出簇头');
      expect(tester.takeException(), isNull);
    }
  });

  testWidgets('状态栏只留主题与依赖检查入口,资源徽章居左', (tester) async {
    _viewport(tester, const Size(1280, 900));
    final api = _ConfigApi();
    final state = await _loggedState(api);
    addTearDown(state.dispose);
    await tester.pumpWidget(_app(state));
    await tester.pumpAndSettle();

    final statusBar = find.byKey(const Key('admin-status-bar'));
    final theme = find.byKey(const Key('theme-color-switch'));
    final deps = find.byKey(const Key('deps-check-switch'));
    expect(theme, findsOneWidget);
    expect(deps, findsOneWidget);
    expect(find.byKey(const Key('work-mode-switch')), findsNothing);
    expect(find.byKey(const Key('brand-version-switch')), findsNothing);
    expect(find.byKey(const Key('status-version-switch')), findsNothing);
    expect(tester.getSize(statusBar).height, 34);
    expect(tester.getCenter(theme).dx, lessThan(tester.getCenter(deps).dx));
    for (final label in ['CPU 0%', 'GPU 0%', 'MEM 0%']) {
      expect(
        find.descendant(of: statusBar, matching: find.text(label)),
        findsOneWidget,
      );
    }
    expect(
      tester.getTopLeft(find.byKey(const ValueKey('usage-CPU'))).dx,
      8,
    );
    expect(find.descendant(of: deps, matching: find.text('依赖检查')), findsOneWidget);
    expect(tester.takeException(), isNull);
  });
}