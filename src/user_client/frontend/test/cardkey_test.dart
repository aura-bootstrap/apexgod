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

/// 激活链路假客户端:activateBehavior 控制成功/失败。
class _FakeClient extends EngineClient {
  bool activated = false;
  Object? activateError;
  String? lastKey;
  Map<String, dynamic>? lastTaskPayload;

  @override
  Future<CardkeyStatus> cardkeyStatus() async => activated
      ? const CardkeyStatus(true, 'ABCD-****-****-NPQR', '01234567…', 0,
          1893456000, 4)
      : CardkeyStatus.inactive;

  @override
  Future<CardkeyStatus> cardkeyActivate(String cardKey) async {
    lastKey = cardKey;
    final err = activateError;
    if (err != null) throw err;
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
    bool? band,
  }) async {
    lastTaskPayload = {
      'band': band,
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

    // 改一张好卡 → 成功 pop(true) 且状态翻转
    c.activateError = null;
    await t.enterText(find.byType(TextField), 'eeeeffff00001111');
    await t.pumpAndSettle();
    await t.tap(find.text('激活'));
    await t.pumpAndSettle();
    expect(box, [true]);
    expect(st.cardkey.activated, isTrue);
  });

  testWidgets('向导:色带默认勾选,关掉后摘要与载荷 band=false', (t) async {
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

    // ①目录 → ②手动选取(假客户端给 2 个文件;对话框默认全选,直接确定)
    await t.enterText(find.byType(TextField).first, r'W:\素材');
    await t.pumpAndSettle();
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    await t.tap(find.text('手动选取'));
    await t.pumpAndSettle();
    await t.tap(find.text('确定'));
    await t.pumpAndSettle();

    // ③默认带色带
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    final sw = t.widget<SwitchListTile>(find.byType(SwitchListTile));
    expect(sw.value, isTrue);
    await t.tap(find.byType(SwitchListTile)); // 关掉
    await t.pumpAndSettle();

    // ④摘要体现无色带;完成载荷 band=false
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    expect(find.text('无色带'), findsOneWidget);
    await t.tap(find.text('暂不运行,仅创建'));
    await t.pumpAndSettle();
    expect(box.single?.band, isFalse);
  });

  testWidgets('配置页:concat/clip/dedup 只读说明页(无保存按钮),texts/encode 可编辑', (t) async {
    t.view.physicalSize = const Size(1280, 960);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final st = AppState(_FakeClient());
    st.config = {};
    for (final p in configPages) {
      await t.pumpWidget(MaterialApp(
        theme: buildAppTheme(),
        home: Scaffold(body: ConfigPageView(state: st, page: p)),
      ));
      await t.pumpAndSettle();
      if (p.serverManaged) {
        expect(find.textContaining('核心参数由服务器按任务下发'), findsWidgets,
            reason: p.navId);
        expect(find.text('保存配置'), findsNothing, reason: p.navId);
      } else {
        expect(find.text('保存配置'), findsOneWidget, reason: p.navId);
      }
    }
    // 三页托管断言
    expect(configPages.where((p) => p.serverManaged).map((p) => p.navId),
        ['concat', 'clip', 'dedup']);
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
