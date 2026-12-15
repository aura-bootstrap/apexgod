import 'dart:io';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_user_client/modes/traditional/app_state.dart';
import 'package:fengshen_user_client/cardkey.dart';
import 'package:fengshen_user_client/modes/traditional/engine_client.dart';
import 'package:fengshen_user_client/modes/traditional/models.dart';
import 'package:fengshen_user_client/modes/traditional/pages/config_page.dart';
import 'package:fengshen_user_client/modes/traditional/pages/tasks_page.dart';
import 'package:fengshen_user_client/theme.dart';
import 'package:fengshen_user_client/modes/traditional/widgets/activate_dialog.dart';
import 'package:fengshen_user_client/modes/traditional/widgets/param_field.dart';
import 'package:fengshen_user_client/modes/traditional/widgets/task_wizard_dialog.dart';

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
  int highlightServerReads = 0;
  Map<String, dynamic>? lastTaskPayload;
  Map<String, dynamic> savedConfig = {};

  @override
  Future<Map<String, dynamic>> getConfig() async => savedConfig;

  @override
  Future<void> putConfig(Map<String, dynamic> cfg) async {
    savedConfig = cfg;
  }

  @override
  Future<HighlightConfig> highlightServerConfig() async {
    highlightServerReads++;
    return const HighlightConfig(quality: {'max_highlights_per_episode': 20});
  }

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
    String taskMode = 'standard',
    String name = '',
    required String srcDir,
    String episodeRegex = '',
    List<String> episodeFiles = const [],
    String masterFile = '',
    String outDir = '',
    int target = 0,
    bool runNow = false,
    String modelExecution = '',
    int? exportDurationSec,
    HighlightExportPolicyRef? exportPolicyRef,
  }) async {
    lastTaskPayload = {
      if (taskMode == 'highlight') 'task_mode': taskMode,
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
    expect(c.highlightServerReads, 1);
    expect(st.highlightServer?.quality['max_highlights_per_episode'], 20);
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

  test('cardkeyHint 错误码映射(与 Go 同表)并在末尾附错误码', () {
    expect(cardkeyHint('CARD_BANNED: banned'), '该授权码已被封禁,请联系发行方 [CARD_BANNED]');
    expect(cardkeyHint('CARD_BOUND_OTHER: x'), contains('绑定其他电脑'));
    expect(cardkeyHint('CARD_EXPIRED: x'), contains('已到期'));
    expect(cardkeyHint('TS_SKEW: x'), contains('系统时间'));
    // 未知码/已是中文:原样透传(Go 侧 Hint 已带好码,不二次追加)
    expect(cardkeyHint('网络连接失败,请检查网络'), '网络连接失败,请检查网络');
    expect(cardkeyHint('设备身份校验失败,请联系发行方处理 [DEVICE_PROOF_INVALID]'),
        '设备身份校验失败,请联系发行方处理 [DEVICE_PROOF_INVALID]');
  });

  // 一机一码校验失败的码必须可定位:截图里只有中文时发行方分不清是哪道校验挂的。
  test('一机一码/设备身份类错误码齐备且提示带码', () {
    const deviceCodes = [
      'DEVICE_PROOF_REQUIRED',
      'DEVICE_PROOF_INVALID',
      'HARDWARE_UNAVAILABLE',
      'HARDWARE_MISMATCH',
      'DEVICE_MIGRATION_CONFLICT',
      'CARD_BOUND_OTHER',
      'CARD_NOT_ACTIVATED',
      'CREDENTIAL_INVALID',
      'LOCAL_AUTH_ERROR',
    ];
    for (final code in deviceCodes) {
      expect(cardkeyHints.containsKey(code), isTrue, reason: '$code 缺中文提示');
      expect(cardkeyHint('$code: raw'), endsWith(' [$code]'), reason: '$code 未带码');
    }
  });

  // 与 Go 侧 codeHints 文案逐字对齐:同一错误码在引擎回的中文与前端回退的中文
  // 必须一致,否则同一故障在不同路径下显示两种说法,报障时对不上。
  test('码表文案与 Go 侧 codeHints 逐字一致', () {
    const goHints = <String, String>{
      'CARD_NOT_FOUND': '授权码不存在,请核对后重新输入',
      'CARD_NOT_ACTIVATED': '该授权码未激活或已被解绑,请重新激活',
      'CARD_BANNED': '该授权码已被封禁,请联系发行方',
      'CARD_BOUND_OTHER': '该授权码已绑定其他电脑,或本机授权数据已丢失;请联系发行方解绑后重新激活',
      'CARD_EXPIRED': '授权码已到期,请续期或购买新授权码',
      'REPLAY': '请求被拒绝(防重放),请重试',
      'TS_SKEW': '本机时间与服务器偏差过大,请校准系统时间后重试',
      'RATE_LIMITED': '操作过于频繁,请稍后再试',
      'TASK_INFO_INVALID': '任务参数非法(客户端版本过旧),请升级软件',
      'UNAUTHORIZED': '未授权访问',
      'SERVER_BUSY': '服务繁忙,请稍后再试',
      'NO_PARAMS': '参数库未配置,请联系发行方',
      'BAD_REQUEST': '请求非法(客户端版本过旧),请升级软件',
      'DEVICE_PROOF_REQUIRED': '设备身份凭据缺失,请重启软件后重试',
      'DEVICE_PROOF_INVALID': '设备身份校验失败,请联系发行方处理',
      'HARDWARE_UNAVAILABLE': '无法采集有效硬件信息,请检查系统权限后重试',
      'HARDWARE_MISMATCH': '当前硬件与授权记录不匹配,请联系发行方处理',
      'DEVICE_MIGRATION_CONFLICT': '设备身份迁移冲突,请重试或联系发行方',
    };
    for (final e in goHints.entries) {
      expect(cardkeyHints[e.key], e.value, reason: '${e.key} 与 Go 侧文案漂移');
    }
    // Dart 侧只允许多出引擎本地态码(服务端不下发)
    expect(cardkeyHints.keys.toSet().difference(goHints.keys.toSet()),
        {'LOCAL_AUTH_ERROR', 'CREDENTIAL_INVALID'});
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
    expect(
        find.descendant(
            of: find.byType(AlertDialog),
            matching: find.text('该授权码已被封禁,请联系发行方')),
        findsOneWidget);
    expect(c.lastKey, 'AAAA-BBBB-CCCC-DDDD'); // 上行已格式化

    // 引擎回的提示已带 [错误码],对话框须原样渲染(不截断、不二次加工)
    c.activateError =
        const ApiException(409, '设备身份校验失败,请联系发行方处理 [DEVICE_PROOF_INVALID]');
    await t.enterText(find.byType(TextField), 'aaaabbbbcccc2222');
    await t.pumpAndSettle();
    await t.tap(find.text('激活'));
    await t.pumpAndSettle();
    expect(
        find.descendant(
            of: find.byType(AlertDialog),
            matching: find.text('设备身份校验失败,请联系发行方处理 [DEVICE_PROOF_INVALID]')),
        findsOneWidget);

    // 200 但仍 inactive:不得关闭,错误留在框内
    c.activateError = null;
    c.activateResponse = CardkeyStatus.inactive;
    await t.enterText(find.byType(TextField), 'eeeeffff00001111');
    await t.pumpAndSettle();
    await t.tap(find.text('激活'));
    await t.pumpAndSettle();
    expect(
        find.descendant(
            of: find.byType(AlertDialog),
            matching: find.text('激活未完成,请重试')),
        findsOneWidget);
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
    // 走完错误 Toast 的自动消失定时器与退场动画,避免 pending timer 报错
    await t.pump(const Duration(seconds: 3));
    await t.pumpAndSettle();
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
    expect(find.textContaining('第 4 步 / 共 4 步 · 确认运行'), findsOneWidget);
    expect(find.textContaining('色带'), findsNothing);
    expect(find.textContaining('字幕处理'), findsNothing);
    await t.tap(find.text('暂不运行,仅创建'));
    await t.pumpAndSettle();
    expect(box.single, isNotNull);
  });

  testWidgets('配置页:前段只显示本地配置,裁剪区间与蒙版页开放', (t) async {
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
        expect(find.textContaining('核心参数为只读'), findsWidgets,
            reason: p.navId);
        expect(find.byType(Switch), findsNothing, reason: p.navId);
      } else {
        // 自动保存模型:无「保存配置」按钮;非托管页不显示只读说明
        expect(find.text('保存配置'), findsNothing, reason: p.navId);
        expect(find.textContaining('核心参数为只读'), findsNothing,
            reason: p.navId);
      }
      if (p.navId == 'master') {
        expect(p.groups.expand((g) => g.fields).map((f) => f.key),
            containsAll(localMasterFieldPaths));
        expect(p.serverManaged, isFalse);
        expect(p.groups.map((g) => g.title), ['裁剪', '片头片尾拼接']);
        expect(find.byKey(const Key('config-group-toggle-拼接')), findsNothing);
        expect(find.byKey(const Key('config-group-toggle-重叠检测')), findsNothing);
        expect(find.byType(RangeSlider), findsOneWidget);
        expect(find.text('转场启用概率'), findsNothing);
        expect(find.text('裁剪模式', findRichText: true), findsOneWidget);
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
        isEmpty);
  });

  testWidgets('配置页:字幕九叶保留 false/none 并按模式与字体开关联动', (t) async {
    t.view.physicalSize = const Size(1440, 1200);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final st = AppState(_FakeClient());
    addTearDown(st.dispose);
    st.config = {
      'subtitle': {
        'processing': {'mode': 'off'},
        'text': {'conversion': 'none', 'rewrite': false},
        'style': {
          'override_font': false,
          'font_file': bundledFontFiles.first,
          'auto_fit_font_size': false,
          'font_size': 48,
        },
        'detection': {'enabled': true},
        'output': {'format': 'ass'},
      },
    };
    final page = configPages.singleWhere((p) => p.navId == 'subtitle');
    expect(page.groups.map((g) => g.title), ['处理模式', '检测与修复', '台词文本', '字幕样式']);
    expect(page.groups.expand((g) => g.fields).map((f) => f.key),
        localSubtitleFieldPaths);
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(
        body: AnimatedBuilder(
          animation: st,
          builder: (context, _) => ConfigPageView(state: st, page: page),
        ),
      ),
    ));
    await t.pumpAndSettle();

    for (final label in ['字幕处理模式', '简繁转换', '保守台词微改', '更换预植字体', '字幕字体']) {
      expect(find.text(label, findRichText: true), findsOneWidget);
    }
    expect(t.widgetList<Switch>(find.byType(Switch)).map((s) => s.value),
        everyElement(isFalse));
    expect(find.text('不转换 (none)'), findsOneWidget);
    expect(getPath(st.config, 'subtitle.text.conversion'), 'none');
    expect(getPath(st.config, 'subtitle.text.rewrite'), isFalse);
    expect(getPath(st.config, 'subtitle.style.override_font'), isFalse);
    expect(fieldDisabled(st.config, 'subtitle.processing.mode'), isFalse);
    for (final key in localSubtitleFieldPaths.skip(1)) {
      expect(fieldDisabled(st.config, key), isTrue, reason: key);
    }

    await t.tap(find.byWidgetPredicate(
        (w) => w is StyledDropdown && w.value == 'off'));
    await t.pumpAndSettle();
    await t.tap(find.text('去字幕后重做字幕 (remaster)'));
    await t.pumpAndSettle();
    expect(getPath(st.config, 'subtitle.processing.mode'), 'remaster');
    for (final key in localSubtitleFieldPaths.skip(1)) {
      expect(fieldDisabled(st.config, key), key == 'subtitle.style.font_file',
          reason: key);
    }

    await t.tap(find.byType(Switch).at(0));
    await t.pumpAndSettle();
    expect(getPath(st.config, 'subtitle.text.rewrite'), isTrue);
    expect(fieldDisabled(st.config, 'subtitle.style.font_size'), isFalse);
    expect(getPath(st.config, 'subtitle.style.font_size'), 48);
    await t.tap(find.byType(Switch).at(2));
    await t.pumpAndSettle();
    expect(getPath(st.config, 'subtitle.style.auto_fit_font_size'), isTrue);
    expect(fieldDisabled(st.config, 'subtitle.style.font_size'), isTrue);
    expect(getPath(st.config, 'subtitle.style.font_size'), 0);
    await t.tap(find.byType(Switch).at(2));
    await t.pumpAndSettle();
    expect(getPath(st.config, 'subtitle.style.auto_fit_font_size'), isFalse);
    expect(fieldDisabled(st.config, 'subtitle.style.font_size'), isFalse);
    expect(getPath(st.config, 'subtitle.style.font_size'), 48);
    await t.tap(find.byType(Switch).at(1));
    await t.pumpAndSettle();
    expect(getPath(st.config, 'subtitle.style.override_font'), isTrue);
    expect(fieldDisabled(st.config, 'subtitle.style.font_file'), isFalse);
    expect(find.byWidgetPredicate(
        (w) => w is StyledDropdown && w.options == bundledFontFiles),
        findsOneWidget);
    await t.pump(const Duration(seconds: 2));
    await t.pumpAndSettle();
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
