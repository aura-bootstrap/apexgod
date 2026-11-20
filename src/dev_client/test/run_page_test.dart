import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_dev_client/modes/traditional/app_state.dart';
import 'package:fengshen_dev_client/modes/traditional/engine_client.dart';
import 'package:fengshen_dev_client/modes/traditional/models.dart';
import 'package:fengshen_dev_client/modes/traditional/pages/run_page.dart';
import 'package:fengshen_dev_client/theme.dart';

import 'tasks_page_test.dart' show demoTask;

void main() {
  AppState makeState() => AppState(EngineClient());

  Future<void> pump(WidgetTester t, AppState state) async {
    t.view.physicalSize = const Size(1280, 860);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: RunPage(state: state)),
    ));
    await t.pumpAndSettle();
  }

  testWidgets('运行页头部:运行中指明任务名并带队列数,暂停键可用', (t) async {
    final state = makeState();
    state.taskList = [
      demoTask(id: 1, status: 'running'),
      demoTask(id: 2, status: 'queued'),
      demoTask(id: 3, status: 'queued'),
    ];
    // queuedCount 是 run/state 字段(排队任务可能在滚动窗口外,不从 taskList 派生)
    state.queuedCount = 2;
    state.running = true;
    state.runningTaskId = 1;
    state.selectedTaskId = 1;
    state.ffmpegReady = true;
    await pump(t, state);
    expect(t.takeException(), isNull);
    expect(find.text('正在运行:#1「捕蟹王」 · 目标 30 版本 · 队列中还有 2 个任务'),
        findsOneWidget);
    // 主按钮是开始生成/暂停同一颗的两种状态:忙时(运行中或队列非空)
    // 变红色「暂停全部」(FilledButton)且可用,不再有独立的开始生成键
    final stop = t.widget<FilledButton>(find.ancestor(
        of: find.text('暂停全部'),
        matching: find.byWidgetPredicate((w) => w is FilledButton)));
    expect(stop.onPressed, isNotNull);
    expect(find.text('开始生成'), findsNothing);
    expect(find.byType(OutlinedButton), findsNothing);
  });

  testWidgets('运行页头部:空闲时已选已完成任务,主键禁用且不显示任务参数胶囊', (t) async {
    final state = makeState();
    state.taskList = [demoTask(id: 5)];
    state.selectedTaskId = 5;
    state.ffmpegReady = true;
    state.config = {
      'concurrency': {
        'tasks': {'worker_count': 4, 'versions_per_task': 3},
      },
      'versions_per_process': 30,
    };
    await pump(t, state);
    expect(find.text('已选任务 #5「捕蟹王」 · 目标 30 版本 · 已完成'),
        findsOneWidget);
    expect(find.textContaining('队列中'), findsNothing);
    expect(find.text('并发数'), findsNothing);
    expect(find.text('3'), findsNothing);
    expect(find.text('处理模式'), findsNothing);
    expect(find.text('串行'), findsNothing);
    expect(find.text('目标数'), findsNothing);
    expect(find.text('30'), findsNothing);
    expect(find.byType(TextField), findsNothing);
    // 已完成任务:主操作键显示「已完成」且禁用(不再提供续跑入口)
    final start = t.widget<FilledButton>(find.ancestor(
        of: find.text('已完成'),
        matching: find.byWidgetPredicate((w) => w is FilledButton)));
    expect(start.onPressed, isNull);
  });

  testWidgets('运行页:重连后从已完成任务恢复统计和总进度', (t) async {
    final state = makeState();
    state.taskList = [TaskInfo.fromJson({
      'id': 6,
      'name': '历史任务',
      'status': 'done',
      'target': 2,
      'done': 2,
      'failed': 0,
      'task_mode': 'highlight',
      'planned_total': 2,
    })];
    state.selectedTaskId = 6;
    state.ffmpegReady = true;
    state.running = false;
    state.doneCount = 0;
    state.failCount = 0;
    state.targetTotal = 0;
    await pump(t, state);
    expect(
        find.byWidgetPredicate(
            (w) => w is RichText && w.text.toPlainText() == '2 / 2'),
        findsOneWidget);
    final failedCard = find.ancestor(
        of: find.text('失败'), matching: find.byType(Card));
    expect(
        find.descendant(
            of: failedCard,
            matching: find.byWidgetPredicate(
                (w) => w is RichText && w.text.toPlainText() == '0')),
        findsOneWidget);
    expect(find.text('100.0%'), findsOneWidget);
    expect(find.text('上次出片 2 个'), findsOneWidget);
    expect(find.text('出片 2 / 2'), findsOneWidget);
    expect(find.text('未开始'), findsNothing);
  });

  test('运行页状态:活动任务不被持久化快照覆盖', () {
    final state = makeState();
    state.taskList = [TaskInfo.fromJson({
      'id': 6,
      'status': 'running',
      'target': 4,
      'done': 2,
      'failed': 0,
    })];
    state.selectedTaskId = 6;
    state.running = true;
    state.runningTaskId = 6;
    state.doneCount = 1;
    state.failCount = 1;
    state.targetTotal = 4;
    state.stage = '出片';
    expect(state.displayDoneCount, 1);
    expect(state.displayFailCount, 1);
    expect(state.displayTargetTotal, 4);
    expect(state.totalProgress, 0.25);
  });

  testWidgets('运行页头部:高光文字标识与实际零计划', (t) async {
    final state = makeState();
    state.taskList = [
      demoTask(id: 55, status: 'done', done: 0, target: 10,
          taskMode: 'highlight', plannedTotal: 0),
    ];
    state.selectedTaskId = 55;
    state.ffmpegReady = true;
    await pump(t, state);
    expect(find.text('已选任务 #55「捕蟹王」 · 高光切片 · 目标 0 个高光成片 · 已完成'),
        findsOneWidget);
    expect(find.text('目标 10 版本'), findsNothing);
  });

  testWidgets('运行页不显示执行位置摘要,续跑不读取全局配置', (t) async {
    Map<String, dynamic> taskJson(String execution, String status,
            {bool vision = true}) =>
        {
          'id': 56,
          'name': '快照任务',
          'status': status,
          'target': 4,
          'task_mode': 'highlight',
          'params_json': '''{"highlight":{
            "version":9,
            "analysis_chain":"audio_text_v1",
            "model_execution":"$execution",
            "score_route":"${execution == 'local' ? 'loopback' : 'direct'}",
            "scoring":{
              "provider":"${execution == 'local' ? 'local' : 'volcano'}",
              "model":"explicit-model",
              "timeout_sec":120,
              "vision_enabled":false
            },
            "local_vision":{
              "enabled":$vision,
              "base_url":"http://[::1]:11434/v1",
              "model":"llava:latest",
              "timeout_sec":90
            }
          }}''',
        };
    final state = makeState();
    state.taskList = [TaskInfo.fromJson(taskJson('local', 'running'))];
    state.selectedTaskId = 56;
    state.running = true;
    state.runningTaskId = 56;
    // 当前全局配置故意与任务快照相反，运行页不得读取它。
    state.config = {
      'highlight': {'model_execution': 'cloud', 'score_route': 'direct'},
    };
    await pump(t, state);
    expect(find.byKey(const Key('run-highlight-execution')), findsNothing);
    expect(find.textContaining('执行位置：'), findsNothing);

    state.taskList = [TaskInfo.fromJson(taskJson('local', 'stopped'))];
    state.running = false;
    state.runningTaskId = 0;
    await pump(t, state);
    expect(find.textContaining('执行位置：'), findsNothing);

    state.taskList = [
      TaskInfo.fromJson(taskJson('cloud', 'stopped', vision: false))
    ];
    state.selectedTaskId = 56;
    await pump(t, state);
    expect(find.textContaining('执行位置：'), findsNothing);
  });

  test('高光 ambiguous 错误固定脱敏,普通任务错误保持原文', () {
    final state = makeState();
    final ambiguous = TaskInfo.fromJson(const {
      'id': 90,
      'name': 'ambiguous',
      'task_mode': 'highlight',
      'params_json': '{"highlight":{"version":4,"analysis_chain":"audio_text_v1","model_execution":"local","score_route":"direct","scoring":{"provider":"volcano"}}}',
    });
    state.taskList = [ambiguous];
    state.selectedTaskId = 90;
    state.runningTaskId = 90;
    state.running = true;
    String? toast;
    state.onErrorToast = (message) => toast = message;
    const raw = 'ambiguous snapshot sk-secret 绝密台词和模型原始响应';
    state.handleEvent(EngineEvent('error', '', 0, 0, raw, '12:00'));
    expect(toast,
        '高光任务配置快照无法判定，请重新读取任务详情；不会改用当前全局配置。');
    expect(state.logs.last.text, isNot(contains('sk-secret')));
    expect(state.logs.last.text, isNot(contains('绝密台词')));

    state.taskList = [demoTask(id: 91)];
    state.selectedTaskId = 91;
    state.runningTaskId = 91;
    state.handleEvent(EngineEvent('error', '', 0, 0, 'ordinary-error', '12:01'));
    expect(toast, 'ordinary-error');
  });

  testWidgets('运行页头部:空闲时已选未完成任务,「续跑任务」可点', (t) async {
    final state = makeState();
    state.taskList = [demoTask(id: 6, status: 'stopped', done: 5)];
    state.selectedTaskId = 6;
    state.ffmpegReady = true;
    await pump(t, state);
    expect(find.text('已选任务 #6「捕蟹王」 · 目标 30 版本 · 断点续跑已开启'),
        findsOneWidget);
    final start = t.widget<FilledButton>(find.ancestor(
        of: find.text('续跑任务'),
        matching: find.byWidgetPredicate((w) => w is FilledButton)));
    expect(start.onPressed, isNotNull);
  });

  testWidgets('运行页头部:未选任务时引导去任务页', (t) async {
    final state = makeState();
    await pump(t, state);
    expect(find.text('尚未选择任务——到「任务」页创建或点击一个任务'), findsOneWidget);
    expect(find.byKey(const Key('run-empty-selection')), findsOneWidget);
    expect(find.text('选择任务后查看生成与交付详情'), findsOneWidget);
    expect(find.text('这里会显示远端状态、本地产物文件、取消/失败和重启恢复状态。'),
        findsOneWidget);
    expect(find.text('已出片'), findsNothing);
    expect(find.text('总进度'), findsNothing);
  });

  testWidgets('运行页头部:任务参数胶囊移出,主按钮固定尺寸', (t) async {
    final state = makeState();
    state.taskList = [demoTask(id: 7, status: 'stopped', done: 0, target: 3)];
    state.selectedTaskId = 7;
    state.ffmpegReady = true;
    state.config = {
      'concurrency': {
        'tasks': {'worker_count': 4, 'versions_per_task': 2},
      },
      'versions_per_process': 30,
    };
    await pump(t, state);
    expect(find.text('并发数'), findsNothing);
    expect(find.text('目标数'), findsNothing);
    expect(find.text('2'), findsNothing);
    // 主按钮固定 132x40:切换 开始/暂停/已完成 状态时大小位置不变
    final btn = find.ancestor(
        of: find.text('续跑任务'),
        matching: find.byWidgetPredicate((w) => w is FilledButton));
    expect(t.getSize(btn), const Size(132, 40));
  });

  testWidgets('运行页头部:不显示引擎实际并发胶囊', (t) async {
    final state = makeState();
    state.taskList = [demoTask(id: 8, status: 'running')];
    state.running = true;
    state.runningTaskId = 8;
    state.selectedTaskId = 8;
    state.ffmpegReady = true;
    state.versionWorkers = 7;
    state.config = {
      'concurrency': {
        'tasks': {'worker_count': 4, 'versions_per_task': 2},
      },
      'versions_per_process': 30,
    };
    await pump(t, state);
    expect(find.text('并发数'), findsNothing);
    expect(find.text('目标数'), findsNothing);
    expect(find.text('7'), findsNothing);
    expect(find.text('2'), findsNothing);
  });

  testWidgets('运行日志:任务开始前隐藏,开始运行后无日志也显示', (t) async {
    final state = makeState();
    state.taskList = [demoTask(id: 9, status: 'created', done: 0)];
    state.selectedTaskId = 9;
    state.ffmpegReady = true;
    await pump(t, state);
    expect(find.byKey(const Key('run-log-console')), findsNothing);

    state.taskList = [demoTask(id: 9, status: 'running', done: 0)];
    state.running = true;
    state.runningTaskId = 9;
    await pump(t, state);
    expect(find.byKey(const Key('run-log-console')), findsOneWidget);
    expect(find.text('点击「开始生成」后此处实时输出引擎日志'), findsOneWidget);
  });

  testWidgets('运行日志:右上角拷贝按钮一键复制全部日志', (t) async {
    final state = makeState();
    state.taskList = [demoTask(id: 9, status: 'running')];
    state.selectedTaskId = 9;
    state.logs.add(const LogLine('12:49:16', '==== 开始运行 ====', LogKind.stage));
    state.logs.add(const LogLine('12:49:20', '版本 1: 成功', LogKind.ok));
    String? clip;
    t.binding.defaultBinaryMessenger.setMockMethodCallHandler(
        SystemChannels.platform, (call) async {
      if (call.method == 'Clipboard.setData') {
        clip = call.arguments['text'] as String?;
      }
      return null;
    });
    addTearDown(() => t.binding.defaultBinaryMessenger
        .setMockMethodCallHandler(SystemChannels.platform, null));
    await pump(t, state);
    await t.tap(find.byTooltip('复制全部日志'));
    await t.pump();
    expect(clip, '[12:49:16] ==== 开始运行 ====\n[12:49:20] 版本 1: 成功');
    expect(find.text('已复制 2 行日志'), findsOneWidget);
    // 排空 TopToast 的 2.4s 自动消失定时器,否则测试收尾报 pending timer
    await t.pump(const Duration(seconds: 3));
  });

  testWidgets('运行日志:跟随开关——向上翻暂停不拽回,翻回底部或点击恢复跟随', (t) async {
    final state = makeState();
    state.taskList = [demoTask(id: 9, status: 'running')];
    state.selectedTaskId = 9;
    for (var i = 0; i < 80; i++) {
      state.logs.add(LogLine('12:50:00', '日志行 $i', LogKind.plain));
    }
    await pump(t, state);
    expect(find.byIcon(Icons.vertical_align_bottom), findsOneWidget);
    final logList = find.descendant(
        of: find.byKey(const Key('run-log-console')),
        matching: find.byType(Scrollable));
    // pumpWidget 会重建 ScrollPosition,逐次实时取,避免持有失效对象
    ScrollPosition logPos() => t.state<ScrollableState>(logList).position;
    expect(logPos().pixels, logPos().maxScrollExtent);

    await t.drag(logList, const Offset(0, 120));
    await t.pumpAndSettle();
    expect(find.byIcon(Icons.vertical_align_top), findsOneWidget);
    final pausedPixels = logPos().pixels;
    expect(pausedPixels, lessThan(logPos().maxScrollExtent));

    for (var i = 0; i < 5; i++) {
      state.logs.add(LogLine('12:50:01', '新日志 $i', LogKind.plain));
    }
    await pump(t, state);
    expect(logPos().pixels, pausedPixels);
    expect(find.byIcon(Icons.vertical_align_top), findsOneWidget);

    for (var i = 0; i < 8; i++) {
      await t.drag(logList, const Offset(0, -150));
    }
    await t.pumpAndSettle();
    expect(find.byIcon(Icons.vertical_align_bottom), findsOneWidget);
    expect(logPos().pixels, logPos().maxScrollExtent);

    await t.drag(logList, const Offset(0, 120));
    await t.pumpAndSettle();
    expect(find.byIcon(Icons.vertical_align_top), findsOneWidget);
    await t.tap(find.byKey(const Key('run-log-follow')));
    await t.pumpAndSettle();
    expect(find.byIcon(Icons.vertical_align_bottom), findsOneWidget);
    expect(logPos().pixels, logPos().maxScrollExtent);
  });

  testWidgets('运行日志:放大窗——大字号独立跟随,退出放大回到内嵌', (t) async {
    final state = makeState();
    state.taskList = [demoTask(id: 9, status: 'running')];
    state.selectedTaskId = 9;
    for (var i = 0; i < 80; i++) {
      state.logs.add(LogLine('12:50:00', '日志行 $i', LogKind.plain));
    }
    await pump(t, state);
    expect(find.byKey(const Key('run-log-console-zoom')), findsNothing);
    await t.tap(find.byTooltip('放大查看日志'));
    await t.pumpAndSettle();
    const zoomKey = Key('run-log-console-zoom');
    expect(find.byKey(zoomKey), findsOneWidget);
    expect(find.byKey(const Key('run-log-console')), findsOneWidget);
    // 放大窗占满屏幕留边;日志字号 14,内嵌保持 12。
    // 两窗都跟随到底,取末行(屏内可见)断言字号;首行已滚出屏外被回收。
    expect(t.getSize(find.byKey(zoomKey)), const Size(1184, 764));
    RichText lineOf(Key k) => t.widget<RichText>(find.descendant(
        of: find.byKey(k),
        matching: find.byWidgetPredicate((w) =>
            w is RichText && w.text.toPlainText() == '[12:50:00] 日志行 79')));
    expect(lineOf(zoomKey).text.style!.fontSize, 14);
    expect(lineOf(const Key('run-log-console')).text.style!.fontSize, 12);

    final zoomList = find.descendant(
        of: find.byKey(zoomKey), matching: find.byType(Scrollable));
    ScrollPosition zoomPos() => t.state<ScrollableState>(zoomList).position;
    expect(zoomPos().pixels, zoomPos().maxScrollExtent);
    await t.drag(zoomList, const Offset(0, 200));
    await t.pumpAndSettle();
    expect(
        find.descendant(of: find.byKey(zoomKey), matching: find.byIcon(Icons.vertical_align_top)),
        findsOneWidget);
    // 内嵌控制台不受放大窗内操作影响,仍在跟随
    expect(find.byIcon(Icons.vertical_align_bottom), findsOneWidget);
    final paused = zoomPos().pixels;
    for (var i = 0; i < 5; i++) {
      state.logs.add(LogLine('12:50:01', '新日志 $i', LogKind.plain));
    }
    await pump(t, state);
    expect(zoomPos().pixels, paused);
    await t.tap(find.byKey(const Key('run-log-follow-zoom')));
    await t.pumpAndSettle();
    expect(zoomPos().pixels, zoomPos().maxScrollExtent);

    await t.tap(find.descendant(
        of: find.byKey(zoomKey), matching: find.byTooltip('退出放大')));
    await t.pumpAndSettle();
    expect(find.byKey(zoomKey), findsNothing);
    expect(find.byKey(const Key('run-log-console')), findsOneWidget);
  });

  test('版本卡相位消息:pct<0 只更新状态文本,正常进度顺带清除', () {
    final st = makeState();
    st.handleEvent(EngineEvent('task_start', '', 7, 0, '', ''));
    st.handleEvent(EngineEvent('task_progress', '', 7, 0.4, '', ''));
    expect(st.tasks[7]!.pct, 0.4);
    // 相位消息(预处理中/后处理中/等 GPU 槽/会话重试等静默段):pct 不动
    st.handleEvent(
        EngineEvent('task_progress', '', 7, -1, '预处理中…', ''));
    expect(st.tasks[7]!.pct, 0.4);
    expect(st.tasks[7]!.msg, contains('预处理中'));
    // 正常进度事件的空 msg 顺带清除相位文本
    st.handleEvent(EngineEvent('task_progress', '', 7, 0.55, '', ''));
    expect(st.tasks[7]!.pct, 0.55);
    expect(st.tasks[7]!.msg, '');
  });

  test('预计剩余:按引擎实际生效并发折算,并发未知时不折算', () {
    final st = makeState();
    final now = DateTime.now();
    for (final id in [1, 2]) {
      final task = TaskState(id);
      task.startedAt = now.subtract(const Duration(seconds: 600));
      task.finishedAt = now;
      st.tasks[id] = task;
    }
    st.targetTotal = 10;
    st.doneCount = 2;
    // 平均 600s × 剩余 8 ÷ 并发 4 = 1200s
    st.versionWorkers = 4;
    expect(st.etaSeconds, closeTo(1200, 1));
    // 并发未知(0)按 1 兜底:600 × 8 = 4800s
    st.versionWorkers = 0;
    expect(st.etaSeconds, closeTo(4800, 1));
  });

  testWidgets('版本卡:相位段转伪进度条并显示阶段文本', (t) async {
    t.view.physicalSize = const Size(1280, 860);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final state = makeState();
    state.taskList = [demoTask(id: 1, status: 'running')];
    state.selectedTaskId = 1;
    state.tasks[3] = TaskState(3)
      ..pct = 0.4
      ..msg = '后处理中…';
    state.tasks[4] = TaskState(4)..pct = 0.4; // 正常进度对照
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: RunPage(state: state)),
    ));
    // 伪进度条是不确定动画,永不 settle,只能单帧 pump
    await t.pump();
    expect(
        find.byWidgetPredicate(
            (w) => w is LinearProgressIndicator && w.value == null),
        findsOneWidget);
    expect(find.text('后处理中…'), findsOneWidget);
    // 伪进度段不显示百分比数字;处理段显示「处理中…」+真实百分比
    expect(find.text('40%'), findsOneWidget);
    expect(find.text('处理中…'), findsOneWidget);
    // 无相位文本的卡仍是确定进度
    expect(
        find.byWidgetPredicate(
            (w) => w is LinearProgressIndicator && w.value == 0.4),
        findsOneWidget);
  });

  test('高光总进度:无需版本卡即可跨阶段单调推进', () {
    final st = makeState();
    st.running = true;
    st.handleEvent(EngineEvent('stage_progress', '', 0, 0, '准备', '',
        stageId: 'highlight_prepare', overallPct: 0));
    expect(st.totalProgress, 0);
    expect(st.tasks, isEmpty);

    st.handleEvent(EngineEvent('stage_progress', '', 0, 0.64, '评分', '',
        stageId: 'highlight_score', overallPct: 0.32));
    expect(st.stageId, 'highlight_score');
    expect(st.totalProgress, 0.32);
    st.handleEvent(EngineEvent('stage', '', 0, 0, '传统切片', '',
        stageId: 'traditional_generate', overallPct: 0.6));
    expect(st.stagePct, 0);
    expect(st.totalProgress, 0.6);
    st.handleEvent(EngineEvent('stage_progress', '', 0, -1, '', '',
        stageId: 'traditional_generate', overallPct: 0.75));
    expect(st.totalProgress, 0.75);
    expect(st.totalPseudo, isFalse);
    st.handleEvent(EngineEvent('stage_progress', '', 0, 0.2, '', '',
        stageId: 'traditional_generate', overallPct: 0.7));
    expect(st.totalProgress, 0.75);
    st.handleEvent(EngineEvent('stage_progress', '', 0, 1, '', '',
        stageId: 'traditional_generate', overallPct: 2));
    expect(st.totalProgress, 1);
  });

  testWidgets('高光总进度卡:传统无度量阶段仍显示总体百分比', (t) async {
    final state = makeState();
    state.taskList = [
      demoTask(id: 1, status: 'running', taskMode: 'highlight')
    ];
    state.selectedTaskId = 1;
    state.running = true;
    state.stage = '传统切片';
    state.handleEvent(EngineEvent('stage_progress', '', 0, -1, '', '',
        stageId: 'traditional_generate', overallPct: 0.75));
    await pump(t, state);
    expect(find.text('75.0%'), findsOneWidget);
    expect(
        find.byWidgetPredicate(
            (w) => w is LinearProgressIndicator && w.value == 0.75),
        findsOneWidget);
  });

  test('总进度伪进度相位:无度量阶段(母带校验/扫描)数值钳 0,下个阶段事件归位', () {
    final st = makeState();
    st.running = true;
    st.handleEvent(EngineEvent('stage', '', 0, 0, '母带校验', ''));
    st.handleEvent(EngineEvent('stage_progress', '', 0, -1, '', ''));
    // pct=-1=无度量相位(与版本卡同型):数值按 0 处理,条转滚动
    expect(st.totalPseudo, isTrue);
    expect(st.totalProgress, 0);
    // 下个阶段事件重置 stagePct=0,伪进度归位
    st.handleEvent(EngineEvent('stage', '', 0, 0, '出片准备', ''));
    expect(st.totalPseudo, isFalse);
  });

  testWidgets('总进度卡:伪进度相位转滚动条并隐藏百分比', (t) async {
    t.view.physicalSize = const Size(1280, 860);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final state = makeState();
    state.taskList = [demoTask(id: 1, status: 'running')];
    state.selectedTaskId = 1;
    state.running = true;
    state.handleEvent(EngineEvent('stage', '', 0, 0, '母带校验', ''));
    state.handleEvent(EngineEvent('stage_progress', '', 0, -1, '', ''));
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: RunPage(state: state)),
    ));
    // 伪进度条是不确定动画,永不 settle,只能单帧 pump
    await t.pump();
    expect(
        find.byWidgetPredicate(
            (w) => w is LinearProgressIndicator && w.value == null),
        findsWidgets);
    expect(find.text('当前阶段:母带校验'), findsOneWidget);
    // 伪进度相位隐藏百分比,避免停在上一阶段末端数值像卡死
    expect(find.textContaining('%'), findsNothing);
  });
}
