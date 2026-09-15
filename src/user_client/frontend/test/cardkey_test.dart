import 'dart:io';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_user_client/app_state.dart';
import 'package:fengshen_user_client/cardkey.dart';
import 'package:fengshen_user_client/engine_client.dart';
import 'package:fengshen_user_client/models.dart';
import 'package:fengshen_user_client/pages/config_page.dart';
import 'package:fengshen_user_client/pages/tasks_page.dart';
import 'package:fengshen_user_client/theme.dart';
import 'package:fengshen_user_client/widgets/activate_dialog.dart';
import 'package:fengshen_user_client/widgets/task_wizard_dialog.dart';

class _NativeHttpOverrides extends HttpOverrides {
  @override
  HttpClient createHttpClient(SecurityContext? context) {
    final client = super.createHttpClient(context);
    client.userAgent = null;
    return client;
  }
}

/// 激活链路假客户端:响应/异常字段分别控制查询与激活。
class _FakeClient extends EngineClient {
  bool activated = false;
  Object? statusError;
  Object? activateError;
  CardkeyStatus? statusResponse;
  CardkeyStatus? activateResponse;
  String? lastKey;
  Map<String, dynamic>? lastTaskPayload;

  @override
  Future<CardkeyStatus> cardkeyStatus() async {
    final err = statusError;
    if (err != null) throw err;
    final response = statusResponse;
    if (response != null) return response;
    return activated
        ? const CardkeyStatus(true, 'ABCD-****-****-NPQR',
            '0123-4567-89AB-CDEF', 0, 1893456000, 4, 'active')
        : CardkeyStatus.inactive;
  }

  @override
  Future<CardkeyStatus> cardkeyActivate(String cardKey) async {
    lastKey = cardKey;
    final err = activateError;
    if (err != null) throw err;
    final response = activateResponse;
    if (response != null) return response;
    activated = true;
    return cardkeyStatus();
  }

  @override
  Future<List<Map<String, dynamic>>> scanFiles(String dir) async => [
        {'name': '第1集.mp4', 'path': '$dir\\第1集.mp4', 'size': 1000},
        {'name': '第2集.mp4', 'path': '$dir\\第2集.mp4', 'size': 2000},
      ];

  @override
  Future<TaskInfo> createTask({
    String name = '',
    required String srcDir,
    String episodeRegex = '',
    List<String> episodeFiles = const [],
    String masterFile = '',
    String outDir = '',
    int target = 0,
    bool runNow = false,
  }) async {
    lastTaskPayload = {
      'target': target,
      'master_file': masterFile,
    };
    return TaskInfo(1, name, srcDir, episodeRegex, episodeFiles, outDir, '',
        'created', target, 0, 0, 0, 0, 0, '', 0, masterFile);
  }
}

void main() {
  test('CardKeyFormatter 自动分组大写', () {
    final f = CardKeyFormatter();
    TextEditingValue fmt(String s) => f.formatEditUpdate(
        TextEditingValue.empty, TextEditingValue(text: s));
    expect(fmt('abcd').text, 'ABCD');
    expect(fmt('abcde').text, 'ABCD-E');
    expect(fmt('abcd1234wxyz56').text, 'ABCD-1234-WXYZ-56');
    expect(fmt('ab-cd 12!').text, 'ABCD-12');
    // 超 16 位仍继续分组(长度校验交给提交门禁,不在格式化层截断)
    expect(fmt('a' * 18).text, 'AAAA-AAAA-AAAA-AAAA-AA');
  });

  test('CardkeyStatus 兼容旧载荷并严格识别新状态', () {
    final oldActive = CardkeyStatus.fromJson({
      'activated': true,
      'card_key': 'AAAA-****-****-DDDD',
    });
    expect(oldActive.isActive, isTrue);
    expect(oldActive.status, 'active');
    expect(oldActive.display, '已激活');

    final oldInactive = CardkeyStatus.fromJson({'activated': false});
    expect(oldInactive.isInactive, isTrue);
    expect(oldInactive.display, '未激活');

    final active = CardkeyStatus.fromJson({
      'activated': true,
      'status': 'active',
      'param_version': 7,
    });
    expect(active.isActive, isTrue);
    expect(active.paramVersion, 7);

    final unknown = CardkeyStatus.fromJson({
      'activated': true,
      'status': 'pending',
    });
    expect(unknown.isActive, isFalse);
    expect(unknown.isError, isTrue);
  });

  test('CardkeyStatus 解析 error 的 code/message/display', () {
    final status = CardkeyStatus.fromJson({
      'activated': false,
      'status': 'error',
      'code': 'CARD_EXPIRED',
      'message': '本地授权凭据已过期',
    });
    expect(status.isError, isTrue);
    expect(status.code, 'CARD_EXPIRED');
    expect(status.message, '本地授权凭据已过期');
    expect(status.display, '本地授权凭据已过期');

    final codeOnly = CardkeyStatus.fromJson({
      'activated': false,
      'status': 'error',
      'code': 'CARD_EXPIRED',
    });
    expect(codeOnly.displayMessage, contains('已到期'));
  });

  test('refreshCardkey 失败保留 active,首次错误可见,成功后清除', () async {
    final c = _FakeClient()..activated = true;
    final st = AppState(c);
    await st.refreshCardkey();
    expect(st.cardkey.isActive, isTrue);

    c.statusError = const ApiException(503, '授权状态服务不可用', 'SERVER_BUSY');
    await st.refreshCardkey();
    expect(st.cardkey.isActive, isTrue);
    expect(st.cardkeyError, '授权状态服务不可用');

    final firstClient = _FakeClient()
      ..statusResponse = CardkeyStatus.fromJson({
        'activated': false,
        'status': 'error',
        'code': 'CREDENTIAL_INVALID',
        'message': '本地授权状态损坏',
      });
    final first = AppState(firstClient);
    await first.refreshCardkey();
    expect(first.cardkey.isInactive, isTrue);
    expect(first.cardkeyError, '本地授权状态损坏');

    firstClient.statusResponse = CardkeyStatus.inactive;
    await first.refreshCardkey();
    expect(first.cardkey.isInactive, isTrue);
    expect(first.cardkeyError, isEmpty);
  });

  test('activateCard 只有明确 active 才写状态,失败保留旧状态', () async {
    final c = _FakeClient()
      ..activateResponse = CardkeyStatus.fromJson({
        'activated': false,
        'status': 'inactive',
      });
    final st = AppState(c)
      ..cardkey = const CardkeyStatus(
          true, 'OLD-****-****-CARD', '1234-5678-90AB-CDEF', 0, 0, 1, 'active');

    await expectLater(
        st.activateCard('AAAA-BBBB-CCCC-DDDD'),
        throwsA(isA<ApiException>()
            .having((e) => e.message, 'message', '激活未完成,请重试')));
    expect(st.cardkey.cardKey, 'OLD-****-****-CARD');
    expect(st.cardkey.isActive, isTrue);

    c.activateResponse = const CardkeyStatus(
        true, 'NEW-****-****-CARD', '1234-5678-90AB-CDEF', 0, 0, 2, 'active');
    await st.activateCard('AAAA-BBBB-CCCC-DDDD');
    expect(st.cardkey.cardKey, 'NEW-****-****-CARD');
    expect(st.cardkey.isActive, isTrue);
  });

  test('EngineClient:200 inactive 激活失败,非2xx 解析 code/message', () async {
    var response = 0;
    final server = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
    final serving = server.listen((request) async {
      response++;
      request.response.headers.contentType = ContentType.json;
      if (response == 1) {
        request.response.statusCode = 200;
        request.response.write('{"activated":false,"status":"inactive"}');
      } else if (response == 2) {
        request.response.statusCode = 399;
        request.response.write(
            '{"code":"CREDENTIAL_INVALID","message":"本地凭据无效"}');
      } else {
        request.response.statusCode = 503;
        request.response.write(
            '{"code":"SERVER_BUSY","message":"ignored","error":"服务繁忙"}');
      }
      await request.response.close();
    });
    await HttpOverrides.runZoned(() async {
      final client = EngineClient()
        ..baseUrl = 'http://${server.address.address}:${server.port}';
      try {
        await expectLater(
            client.cardkeyActivate('AAAA-BBBB-CCCC-DDDD'),
            throwsA(isA<ApiException>()
                .having((e) => e.status, 'status', 200)
                .having((e) => e.message, 'message', '激活未完成,请重试')));
        await expectLater(
            client.cardkeyActivate('AAAA-BBBB-CCCC-DDDD'),
            throwsA(isA<ApiException>()
                .having((e) => e.status, 'status', 399)
                .having((e) => e.code, 'code', 'CREDENTIAL_INVALID')
                .having((e) => e.message, 'message', '本地凭据无效')));
        await expectLater(
            client.cardkeyActivate('AAAA-BBBB-CCCC-DDDD'),
            throwsA(isA<ApiException>()
                .having((e) => e.status, 'status', 503)
                .having((e) => e.code, 'code', 'SERVER_BUSY')
                .having((e) => e.message, 'message', '服务繁忙')));
      } finally {
        await client.dispose();
      }
    }, createHttpClient: _NativeHttpOverrides().createHttpClient);
    await server.close(force: true);
    await serving.cancel();
  });

  test('cardkeyHint 错误码映射(与 Go 同表)', () {
    expect(cardkeyHint('CARD_BANNED: banned'), '该授权码已被封禁,请联系发行方');
    expect(cardkeyHint('CARD_BOUND_OTHER: x'), contains('绑定其他电脑'));
    expect(cardkeyHint('CARD_EXPIRED: x'), contains('已到期'));
    expect(cardkeyHint('TS_SKEW: x'), contains('系统时间'));
    // 未知码/已是中文:原样透传
    expect(cardkeyHint('网络连接失败,请检查网络'), '网络连接失败,请检查网络');
  });

  test('运行级失败事件触发 onErrorToast(授权码经 cardkeyHint 转中文)', () {
    final st = AppState(_FakeClient());
    final got = <String>[];
    st.onErrorToast = got.add;
    st.handleEvent(EngineEvent('error', 'error', 0, 0, 'CARD_EXPIRED: x', ''));
    expect(got, ['CARD_EXPIRED: x']);
    expect(cardkeyHint(got.single), contains('已到期'));
    expect(st.running, isFalse);
    // 普通错误原样透传(cardkeyHint 不变造)
    expect(cardkeyHint('磁盘已满'), '磁盘已满');
  });

  testWidgets('激活对话框:格式不完整禁激活 → 失败原因展示 → 成功 pop(true)', (t) async {
    final c = _FakeClient()..activateError = const ApiException(409, '该授权码已被封禁,请联系发行方');
    final st = AppState(c);
    final box = <bool?>[];
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(
        body: Builder(
          builder: (ctx) => FilledButton(
            onPressed: () async => box.add(await showActivateDialog(ctx, st)),
            child: const Text('go'),
          ),
        ),
      ),
    ));
    await t.tap(find.text('go'));
    await t.pumpAndSettle();

    // 格式不完整:激活按钮禁用
    await t.enterText(find.byType(TextField), 'abcd');
    await t.pumpAndSettle();
    FilledButton act = t.widget(find.ancestor(
        of: find.text('激活'), matching: find.byType(FilledButton)));
    expect(act.onPressed, isNull);
    // 输入自动分组
    expect(find.text('ABCD'), findsOneWidget);

    // 完整格式 → 激活失败展示原因
    await t.enterText(find.byType(TextField), 'aaaabbbbccccdddd');
    await t.pumpAndSettle();
    await t.tap(find.text('激活'));
    await t.pumpAndSettle();
    expect(find.text('该授权码已被封禁,请联系发行方'), findsOneWidget);
    expect(c.lastKey, 'AAAA-BBBB-CCCC-DDDD'); // 上行已格式化

    // 200 但仍 inactive:不得关闭,错误留在框内
    c.activateError = null;
    c.activateResponse = CardkeyStatus.inactive;
    await t.enterText(find.byType(TextField), 'eeeeffff00001111');
    await t.pumpAndSettle();
    await t.tap(find.text('激活'));
    await t.pumpAndSettle();
    expect(find.text('激活未完成,请重试'), findsOneWidget);
    expect(box, isEmpty);
    expect(st.cardkey.isActive, isFalse);

    // 明确 active 才成功 pop(true) 且状态翻转
    c.activateResponse = const CardkeyStatus(
        true, 'EEEE-****-****-1111', '0123-4567-89AB-CDEF', 0, 1893456000,
        4, 'active');
    await t.tap(find.text('激活'));
    await t.pumpAndSettle();
    expect(box, [true]);
    expect(st.cardkey.isActive, isTrue);
  });

  testWidgets('向导:不再显示逐任务色带选项', (t) async {
    t.view.physicalSize = const Size(1280, 960);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final c = _FakeClient();
    final st = AppState(c);
    st.config = {'versions_per_process': 30};
    st.ffmpegReady = true;
    st.ffmpegPhase = 'ready';
    st.ffmpegSource = '内置';
    st.ffmpegInfo = 'ffmpeg 就绪(内置)';
    final box = <TaskWizardResult?>[];
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(
        body: Builder(
          builder: (ctx) => FilledButton(
            onPressed: () async => box.add(await showTaskWizard(ctx, st)),
            child: const Text('go'),
          ),
        ),
      ),
    ));
    await t.tap(find.text('go'));
    await t.pumpAndSettle();

    await t.enterText(find.byType(TextField).first, r'W:\素材');
    await t.pumpAndSettle();
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    await t.tap(find.text('手动选取'));
    await t.pumpAndSettle();
    await t.tap(find.text('确定'));
    await t.pumpAndSettle();

    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    expect(find.byType(SwitchListTile), findsNothing);
    expect(find.textContaining('色带'), findsNothing);

    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    expect(find.textContaining('色带'), findsNothing);
    await t.tap(find.text('暂不运行,仅创建'));
    await t.pumpAndSettle();
    expect(box.single, isNotNull);
  });

  testWidgets('配置页:服务器托管页只读,裁剪区间与色带页开放', (t) async {
    t.view.physicalSize = const Size(1280, 960);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final st = AppState(_FakeClient());
    st.config = {};
    for (final p in configPages) {
      await t.pumpWidget(MaterialApp(
        theme: buildAppTheme(),
        home: Scaffold(
          body: ConfigPageView(key: ValueKey(p.navId), state: st, page: p),
        ),
      ));
      await t.pumpAndSettle();
      if (p.serverManaged) {
        expect(find.textContaining('核心参数由服务器按任务下发'), findsWidgets,
            reason: p.navId);
        expect(find.text('保存配置'), findsNothing, reason: p.navId);
      } else {
        expect(find.text('保存配置'), findsOneWidget, reason: p.navId);
      }
      if (p.navId == 'clip') {
        expect(p.groups.expand((g) => g.fields).map((f) => f.key), [
          'clip.cropping.window_duration_sec',
          'clip.transition.probability',
          'clip.transition.kind',
          'clip.transition.frames',
          'clip.cropping.micro_segment_count',
          'clip.shuffle_align_shot',
          'clip.scene_threshold',
          'clip.avoid_bad_frames',
          'clip.black_min_dur',
          'clip.black_pix_th',
          'clip.freeze_min_dur',
          'clip.seg_black_budget',
        ]);
        // 托管转场组只读徽章,可编辑滑杆仍仅窗口截取区间一个
        expect(find.byType(RangeSlider), findsOneWidget);
        expect(find.text('转场启用概率'), findsOneWidget);
      }
      if (p.navId == 'overlay') {
        expect(p.groups.expand((g) => g.fields).map((f) => f.key),
            containsAll(
                ['overlay.top_band.enabled', 'overlay.bottom_band.enabled']));
        // 下色带区块在视口外(ListView 懒构建不进树),只断言可见的上色带开关
        expect(find.text('启用上色带', findRichText: true), findsOneWidget);
        expect(find.byType(Switch), findsWidgets);
      }
    }
    expect(configPages.where((p) => p.serverManaged).map((p) => p.navId),
        ['master']);
  });

  testWidgets('任务页:未激活时「创建任务」禁用', (t) async {
    t.view.physicalSize = const Size(1280, 960);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final st = AppState(_FakeClient());
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(
        // 与真实宿主 main.dart 一致:页面重建走 AnimatedBuilder 监听 AppState
        body: AnimatedBuilder(
          animation: st,
          builder: (context, _) => TasksPage(state: st),
        ),
      ),
    ));
    await t.pumpAndSettle();
    FilledButton btn = t.widget(find.ancestor(
        of: find.text('创建任务'), matching: find.byType(FilledButton)));
    expect(btn.onPressed, isNull);

    // 激活后解禁
    (st.client as _FakeClient).activated = true;
    await st.refreshCardkey();
    await t.pumpAndSettle();
    btn = t.widget(find.ancestor(
        of: find.text('创建任务'), matching: find.byType(FilledButton)));
    expect(btn.onPressed, isNotNull);
  });
}
