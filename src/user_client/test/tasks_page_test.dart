import 'dart:convert';

import 'package:crypto/crypto.dart';
import 'package:flutter/foundation.dart';
import 'package:flutter/gestures.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_user_client/modes/traditional/app_state.dart';
import 'package:fengshen_user_client/cardkey.dart';
import 'package:fengshen_user_client/modes/traditional/engine_client.dart';
import 'package:fengshen_user_client/modes/traditional/models.dart';
import 'package:fengshen_user_client/modes/traditional/pages/tasks_page.dart';
import 'package:fengshen_user_client/theme.dart';

TaskInfo demoTask({
  int id = 1,
  String name = '捕蟹王',
  String status = 'done',
  int done = 5,
  int target = 30,
  bool manual = false,
  String masterFile = '',
  String taskMode = 'standard',
  int? plannedTotal,
  SubtitleTaskOptions subtitle = SubtitleTaskOptions.off,
}) =>
    TaskInfo(
      id,
      name,
      r'W:\src',
      manual ? '' : r'^第(\d+)集\.mp4$',
      manual ? [r'W:\src\第1集.mp4'] : const [],
      r'W:\src\切片',
      '捕蟹王-{prefix}{seq:03d}.mp4',
      status,
      target,
      done,
      1,
      1756700000,
      0,
      0,
      r'W:\ws\tasks\1',
      0,
      masterFile,
      taskMode,
      plannedTotal,
      null,
      subtitle,
    );

// 建任务前会对账一次绑定关系;不覆盖 cardkeyReconcile 会打真 HTTP。
class _FakeClient extends EngineClient {
  CardkeyStatus reconcileResponse = const CardkeyStatus(
      true, 'ABCD-****-****-NPQR', '0123-4567-89AB-CDEF', 0, 1893456000, 4, 'active');
  int reconcileCalls = 0;

  @override
  Future<CardkeyStatus> cardkeyReconcile() async {
    reconcileCalls++;
    return reconcileResponse;
  }
}

void main() {
  AppState makeState() => AppState(_FakeClient());

  Future<void> pump(WidgetTester t, AppState state, {Size size = const Size(1280, 860)}) async {
    t.view.physicalSize = size;
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: TasksPage(state: state)),
    ));
    await t.pumpAndSettle();
  }

  testWidgets('任务页:空态 + 创建任务弹出四步向导', (t) async {
    final state = makeState();
    // 授权闸门:未激活时「创建任务」禁用,本用例先置为已激活
    state.cardkey = const CardkeyStatus(
        true, 'ABCD-****-****-NPQR', '0123-4567-89AB-CDEF', 0, 1893456000, 4);
    await pump(t, state);
    expect(t.takeException(), isNull);
    expect(find.text('还没有任务'), findsOneWidget);
    expect(find.text('创建任务'), findsOneWidget);
    await t.tap(find.text('创建任务'));
    await t.pumpAndSettle();
    // 建任务前对账过一次(绑定仍有效 → 放行)
    expect((state.client as _FakeClient).reconcileCalls, 1);
    // 向导第一步:选取目录
    expect(find.textContaining('第 1 步 / 共 4 步 · 选取目录'), findsOneWidget);
    expect(find.text('素材目录'), findsOneWidget);
    await t.tap(find.text('取消'));
    await t.pumpAndSettle();
    expect(find.text('还没有任务'), findsOneWidget);
  });

  // 管理端解绑后点「创建任务」:对账回落未激活 → 不弹向导,提示去重新激活。
  // 不这么拦的话用户走完四步向导才在运行阶段撞授权失败。
  testWidgets('任务页:解绑后建任务被对账拦下并提示重新激活', (t) async {
    final state = makeState();
    final c = state.client as _FakeClient;
    state.cardkey = const CardkeyStatus(
        true, 'ABCD-****-****-NPQR', '0123-4567-89AB-CDEF', 0, 1893456000, 4);
    await pump(t, state);
    c.reconcileResponse = CardkeyStatus.inactive;
    await t.tap(find.text('创建任务'));
    await t.pumpAndSettle();
    expect(c.reconcileCalls, 1);
    expect(state.cardkey.isInactive, isTrue);
    expect(find.text('授权已失效,请在左侧授权卡片重新激活'), findsOneWidget);
    expect(find.textContaining('第 1 步 / 共 4 步'), findsNothing);
    await t.pump(const Duration(seconds: 4));
    await t.pumpAndSettle();
  });

  testWidgets('任务页头部:不再显示并发/目标统计胶囊', (t) async {
    final state = makeState();
    state.taskList = [demoTask(id: 7, status: 'running', done: 0, target: 3)];
    state.running = true;
    state.runningTaskId = 7;
    state.selectedTaskId = 7;
    state.versionWorkers = 7;
    await pump(t, state);
    expect(t.takeException(), isNull);
    expect(find.text('并发数'), findsNothing);
    expect(find.text('目标数'), findsNothing);
    expect(find.text('创建任务'), findsOneWidget);
  });

  testWidgets('任务页:卡片渲染三种状态 + 模式徽标,窄窗不溢出', (t) async {
    final state = makeState();
    state.taskList = [
      demoTask(id: 3, status: 'running', done: 2),
      demoTask(id: 2, status: 'done', done: 30),
      demoTask(id: 1, status: 'failed', done: 8, manual: true),
    ];
    await pump(t, state, size: const Size(731, 860));
    expect(t.takeException(), isNull);
    expect(find.text('运行中'), findsOneWidget);
    expect(find.text('已完成'), findsOneWidget);
    expect(find.text('失败'), findsOneWidget);
    expect(find.text('自动识别'), findsNWidgets(2));
    expect(find.text('手动指定'), findsOneWidget);
    // 已完成任务不再提供运行入口:仅 running/failed 两张卡有续跑
    expect(find.text('续跑'), findsNWidgets(2));
    expect(find.text('运行'), findsNothing);
  });

  testWidgets('任务页:零产出 partial 显示失败并允许续跑', (t) async {
    final state = makeState();
    state.taskList = [demoTask(status: 'partial', done: 0, target: 2)];
    await pump(t, state);
    expect(find.text('失败'), findsOneWidget);
    expect(find.text('部分完成'), findsNothing);
    final resume = t.widget<OutlinedButton>(find.ancestor(
        of: find.text('续跑'),
        matching: find.byWidgetPredicate((w) => w is OutlinedButton)));
    expect(resume.onPressed, isNotNull);
  });

  testWidgets('任务页:自定义母版卡片显示母版路径,徽标为自定义母版', (t) async {
    final state = makeState();
    state.taskList = [
      demoTask(id: 9, status: 'created', done: 0, target: 30,
          masterFile: r'W:\母版\我的母带.mp4'),
      demoTask(id: 8, status: 'done', done: 30),
    ];
    await pump(t, state);
    expect(t.takeException(), isNull);
    expect(find.text('自定义母版'), findsOneWidget);
    expect(find.text(r'母版: W:\母版\我的母带.mp4'), findsOneWidget);
    // 自定义母版卡片不显示素材行(素材根只是母版所在目录);普通卡片照旧
    expect(find.textContaining('素材: '), findsOneWidget);
    expect(find.text('自动识别'), findsOneWidget);
  });

  testWidgets('任务页:点击卡片经 onOpenTask 传出任务 id', (t) async {
    final state = makeState();
    state.taskList = [demoTask(id: 7), demoTask(id: 5)];
    int? opened;
    state.onOpenTask = (id) => opened = id;
    await pump(t, state);
    await t.tap(find.text('#7 捕蟹王'));
    await t.pumpAndSettle();
    expect(opened, 7);
    expect(state.selectedTaskId, 7);
  });

  testWidgets('任务页:删除需二次确认(取消则不删)', (t) async {
    final state = makeState();
    state.taskList = [demoTask(id: 1)];
    await pump(t, state);
    await t.tap(find.text('删除'));
    await t.pumpAndSettle();
    expect(find.text('删除任务 #1「捕蟹王」及其工作区?此操作不可恢复。'), findsOneWidget);
    await t.tap(find.text('取消'));
    await t.pumpAndSettle();
    expect(state.taskList.length, 1); // 未删除
  });

  testWidgets('任务页:运行中的任务出暂停键且禁止删除;其它任务忙时也可运行(入队)', (t) async {
    final state = makeState();
    state.taskList = [
      demoTask(id: 1, status: 'running', done: 3),
      demoTask(id: 2, status: 'stopped', done: 30),
      demoTask(id: 3, status: 'queued', done: 0),
    ];
    state.running = true;
    state.runningTaskId = 1;
    await pump(t, state);
    // find.byType 按 runtimeType 精确匹配,OutlinedButton.icon 是私有子类,须用谓词;
    // 多张卡片有同名按钮(删除/暂停),先定位卡片再找其内部按钮;续跑唯一
    OutlinedButton btnOf(Finder label) =>
        t.widget<OutlinedButton>(find.ancestor(
            of: label,
            matching: find.byWidgetPredicate((w) => w is OutlinedButton)));
    Finder inCard(int id, String what) => find.descendant(
        of: find.ancestor(
            of: find.text('#$id 捕蟹王'),
            matching: find.byWidgetPredicate((w) => w is Card)),
        matching: find.text(what));
    // 运行中 → 暂停键可用,删除禁用(停止即暂停,断点保留可续跑)
    expect(btnOf(inCard(1, '暂停')).onPressed, isNotNull);
    expect(btnOf(inCard(1, '删除')).onPressed, isNull);
    // 排队中 → 暂停键可用(移出队列),排队徽标在
    expect(find.text('排队中'), findsOneWidget);
    expect(btnOf(inCard(3, '暂停')).onPressed, isNotNull);
    // 其它任务:引擎忙也可点续跑(入队,不再禁用)
    expect(btnOf(find.text('续跑')).onPressed, isNotNull);
  });

  testWidgets('任务页:普通/高光文字徽章与实际计划数投影', (t) async {
    final state = makeState();
    state.taskList = [
      demoTask(id: 3, status: 'created', done: 0),
      demoTask(id: 2, status: 'running', done: 0, target: 10,
          taskMode: 'highlight'),
      demoTask(id: 1, status: 'done', done: 3, target: 10,
          taskMode: 'highlight', plannedTotal: 3),
    ];
    await pump(t, state);
    expect(t.takeException(), isNull);
    expect(find.text('前段切片'), findsOneWidget);
    expect(find.text('高光切片'), findsNWidgets(2));
    expect(find.text('出片 0/最多 10 · 失败 1'), findsOneWidget);
    expect(find.text('出片 3/3 · 失败 1'), findsOneWidget);
    expect(state.taskList.last.progress, 1.0);
  });

  testWidgets('任务页:中心快照卡片不显示执行摘要行', (t) async {
    final state = makeState();
    final policy = <String, dynamic>{
      'schema': 1,
      'export_duration_seconds': <String, dynamic>{'min': 3, 'max': 60, 'default': 60},
    };
    state.taskList = [TaskInfo.fromJson({
      'id': 17, 'name': '冻结高光', 'task_mode': 'highlight', 'target': 1,
      'params_json': jsonEncode({'highlight_center_execution': {
        'schema': 2, 'model_execution': 'center', 'score_route': 'center',
        'analysis_chain': highlightAudioTextStreamChain,
        'audio_feature_schema': highlightAudioFeatureSchema,
        'prompt_version': highlightAudioTextPrompt, 'vision_enabled': false,
        'export': {
          'duration_sec': 37,
          'policy': policy,
          'policy_ref': {
            'kind': 'highlight_export', 'version': 1,
            'sha256': sha256.convert(utf8.encode(jsonEncode(policy))).toString(),
          },
        },
      }}),
    })];
    expect(state.taskList.single.highlightExecution?.frozenExport, isNotNull);
    await pump(t, state);
    expect(t.takeException(), isNull);
    expect(find.text('#17 冻结高光'), findsOneWidget);
    expect(find.textContaining('本机模型中心'), findsNothing);
    expect(find.textContaining('单集连续区间'), findsNothing);
  });

  // 回归:顶部 60px 内曾无条件 jumpTo(0)(loadNewerTasks 空操作也回拽),
  // 滚轮单 notch 与滚动条拖拽永远逃不出顶部,表现为整页「不能滚动」。
  testWidgets('任务页:滚轮单格与滚动条拖拽能逃出顶部回拽区', (t) async {
    debugDefaultTargetPlatformOverride = TargetPlatform.windows;
    final state = makeState();
    state.taskList = [for (var i = 12; i >= 1; i--) demoTask(id: i)];
    state.taskTotal = 12;
    await pump(t, state);
    final position =
        t.state<ScrollableState>(find.byType(Scrollable).first).position;
    expect(position.maxScrollExtent, greaterThan(0));

    final pointer = TestPointer(1, PointerDeviceKind.mouse);
    final center = t.getCenter(find.byType(ListView));
    pointer.hover(center);
    await t.sendEventToBinding(pointer.scroll(const Offset(0, 50)));
    await t.pump();
    expect(position.pixels, greaterThan(0),
        reason: '滚轮单格(50px,回拽区内)应累积而不是被拽回 0');

    final bar = t.getRect(find.byType(Scrollbar).first);
    final thumbH = bar.height *
        position.viewportDimension /
        (position.viewportDimension + position.maxScrollExtent);
    await t.dragFrom(
        Offset(bar.right - 5, bar.top + thumbH / 2), const Offset(0, 300));
    await t.pumpAndSettle();
    expect(position.pixels, greaterThan(60),
        reason: '滚动条拖拽应能离开顶部回拽区');
    debugDefaultTargetPlatformOverride = null;
  });

  // 标题 Flexible 与行尾 Spacer 平级会平分余量,标题用不掉的那半按 start 落到行尾,
  // 时间戳右侧空出一块像"缺了控件"的白。锁时间戳与进度条同右缘防回归
  testWidgets('任务卡头部:创建时间贴齐内容右缘,短标题与长标题都不留空位', (t) async {
    final state = makeState();
    state.taskList = [
      demoTask(id: 30, name: '一院烟火', status: 'failed', done: 0, target: 1),
      demoTask(id: 29, name: '一院烟火，岁岁向南' * 8, done: 1, target: 1),
    ];
    await pump(t, state);
    expect(t.takeException(), isNull);
    for (final id in [30, 29]) {
      final card = find.ancestor(
          of: find.textContaining('#$id '),
          matching: find.byWidgetPredicate((w) => w is Card));
      double rightOf(Finder f) =>
          t.getTopRight(find.descendant(of: card, matching: f)).dx;
      expect(rightOf(find.textContaining('创建于 ')),
          moreOrLessEquals(rightOf(find.byType(LinearProgressIndicator)),
              epsilon: 0.5));
    }
  });
}
