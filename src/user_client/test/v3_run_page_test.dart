import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_user_client/modes/ai/app_state.dart';
import 'package:fengshen_user_client/modes/ai/engine_client.dart';
import 'package:fengshen_user_client/modes/ai/models.dart';
import 'package:fengshen_user_client/modes/ai/pages/run_page.dart';
import 'package:fengshen_user_client/theme.dart';

import 'v3_tasks_page_test.dart' show demoTask;

void main() {
  AppState makeState() => AppState(EngineClient());

  Future<void> pump(WidgetTester t, AppState state,
      {Size size = const Size(1280, 860)}) async {
    t.view.physicalSize = size;
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: RunPage(state: state)),
    ));
    await t.pump(const Duration(milliseconds: 100));
  }

  testWidgets('运行页:远端完成不等于本地完成，交付中与取消清晰可见', (t) async {
    final state = makeState();
    state.taskList = [
      demoTask(
        id: 'job-running',
        status: 'running',
        remoteStatus: 'succeeded',
        artifacts: const [
          ArtifactInfo(id: 'video-1', kind: 'video', state: 'delivering'),
        ],
      ),
    ];
    state.selectedTaskId = 'job-running';
    state.activeTaskIds = ['job-running'];
    state.running = true;
    state.runningTaskId = 'job-running';
    await pump(t, state);
    expect(t.takeException(), isNull);
    expect(find.text('本地：运行中'), findsOneWidget);
    expect(find.text('远端：已完成'), findsOneWidget);
    expect(find.text('远端已生成，本地下载/交付仍在进行。'), findsOneWidget);
    expect(find.text('本地产物交付：0/1'), findsOneWidget);
    expect(find.text('下载交付中'), findsOneWidget);
    final cancel = t.widget<FilledButton>(find.ancestor(
        of: find.text('取消任务'),
        matching: find.byWidgetPredicate((w) => w is FilledButton)));
    expect(cancel.onPressed, isNotNull);
  });

  testWidgets('运行日志:跟随开关——向上翻暂停不拽回,点击恢复滚到底', (t) async {
    final state = makeState();
    state.taskList = [demoTask(id: 'job-follow', status: 'running')];
    state.selectedTaskId = 'job-follow';
    for (var i = 0; i < 80; i++) {
      state.logs.add(LogLine('12:50:00', '日志行 $i', LogKind.plain));
    }
    await pump(t, state, size: const Size(1280, 1600));
    expect(find.byIcon(Icons.vertical_align_bottom), findsOneWidget);
    final logList = find.descendant(
        of: find.byKey(const Key('run-log-console')),
        matching: find.byType(Scrollable));
    // pumpWidget 会重建 ScrollPosition,逐次实时取,避免持有失效对象
    ScrollPosition logPos() => t.state<ScrollableState>(logList).position;
    expect(logPos().pixels, logPos().maxScrollExtent);

    await t.drag(logList, const Offset(0, 120));
    await t.pump(const Duration(milliseconds: 100));
    expect(find.byIcon(Icons.vertical_align_top), findsOneWidget);
    final pausedPixels = logPos().pixels;
    expect(pausedPixels, lessThan(logPos().maxScrollExtent));

    for (var i = 0; i < 5; i++) {
      state.logs.add(LogLine('12:50:01', '新日志 $i', LogKind.plain));
    }
    await pump(t, state, size: const Size(1280, 1600));
    expect(logPos().pixels, pausedPixels);
    expect(find.byIcon(Icons.vertical_align_top), findsOneWidget);

    await t.tap(find.byKey(const Key('run-log-follow')));
    await t.pump(const Duration(milliseconds: 100));
    expect(find.byIcon(Icons.vertical_align_bottom), findsOneWidget);
    expect(logPos().pixels, logPos().maxScrollExtent);
  });

  testWidgets('运行日志:放大窗——大字号独立跟随,退出放大回到内嵌', (t) async {
    final state = makeState();
    state.taskList = [demoTask(id: 'job-zoom', status: 'running')];
    state.selectedTaskId = 'job-zoom';
    for (var i = 0; i < 80; i++) {
      state.logs.add(LogLine('12:50:00', '日志行 $i', LogKind.plain));
    }
    await pump(t, state, size: const Size(1280, 1600));
    expect(find.byKey(const Key('run-log-console-zoom')), findsNothing);
    await t.tap(find.byTooltip('放大查看日志'));
    await t.pump();
    await t.pump(const Duration(milliseconds: 300));
    const zoomKey = Key('run-log-console-zoom');
    expect(find.byKey(zoomKey), findsOneWidget);
    expect(find.byKey(const Key('run-log-console')), findsOneWidget);
    // 放大窗占满屏幕留边;日志字号 14,内嵌保持 12。
    // 两窗都跟随到底,取末行(屏内可见)断言字号;首行已滚出屏外被回收。
    expect(t.getSize(find.byKey(zoomKey)), const Size(1184, 1504));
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
    await t.pump(const Duration(milliseconds: 100));
    expect(
        find.descendant(of: find.byKey(zoomKey), matching: find.byIcon(Icons.vertical_align_top)),
        findsOneWidget);
    // 内嵌控制台不受放大窗内操作影响,仍在跟随
    expect(find.byIcon(Icons.vertical_align_bottom), findsOneWidget);
    final paused = zoomPos().pixels;
    for (var i = 0; i < 5; i++) {
      state.logs.add(LogLine('12:50:01', '新日志 $i', LogKind.plain));
    }
    await pump(t, state, size: const Size(1280, 1600));
    expect(zoomPos().pixels, paused);
    await t.tap(find.byKey(const Key('run-log-follow-zoom')));
    await t.pump(const Duration(milliseconds: 100));
    expect(zoomPos().pixels, zoomPos().maxScrollExtent);

    await t.tap(find.descendant(
        of: find.byKey(zoomKey), matching: find.byTooltip('退出放大')));
    await t.pump();
    await t.pump(const Duration(milliseconds: 300));
    expect(find.byKey(zoomKey), findsNothing);
    expect(find.byKey(const Key('run-log-console')), findsOneWidget);
  });

  testWidgets('运行页:关闭自动下载后显示待下载并退出活动任务', (t) async {
    final state = makeState();
    state.taskList = [
      demoTask(id: 'job-awaiting', status: 'running', remoteStatus: 'running'),
    ];
    state.selectedTaskId = 'job-awaiting';
    state.activeTaskIds = ['job-awaiting'];
    state.running = true;
    state.runningTaskId = 'job-awaiting';
    final idle = demoTask(
      id: 'job-awaiting',
      status: 'running',
      remoteStatus: 'succeeded',
      runRequested: false,
      autoDownload: false,
      artifacts: const [ArtifactInfo(id: 'video-manual', state: 'pending')],
    );
    state.handleEvent(EngineEvent(
        type: 'v3_job', jobId: 'job-awaiting', task: idle));
    expect(state.activeTaskIds, isEmpty);
    expect(state.running, isFalse);
    expect(idle.awaitingDownload, isTrue);
    expect(idle.statusLabel, '待下载');
    await pump(t, state);
    expect(t.takeException(), isNull);
    expect(find.text('本地：待下载'), findsOneWidget);
    expect(find.text('远端：已完成'), findsOneWidget);
    expect(find.text('远端已生成，等待手动下载；重启不会自动下载。'), findsOneWidget);
    expect(find.text('下载产物'), findsOneWidget);
    await t.scrollUntilVisible(
      find.byKey(const Key('run-log-console')),
      300,
      scrollable: find.byType(Scrollable).first,
    );
    expect(find.byKey(const Key('run-log-console')), findsOneWidget);
    expect(find.text('取消任务'), findsNothing);
  });

  testWidgets('运行页:已交付 Artifact 显示文件路径和打开能力', (t) async {
    final state = makeState();
    state.taskList = [
      demoTask(
        id: 'job-delivered',
        status: 'succeeded',
        remoteStatus: 'succeeded',
        artifacts: const [
          ArtifactInfo(
            id: 'video-delivered',
            kind: 'video',
            state: 'delivered',
            deliveryPath: r'W:\output\delivered.mp4',
            deliverySize: 2048,
          ),
        ],
      ),
    ];
    state.selectedTaskId = 'job-delivered';
    await pump(t, state);
    expect(t.takeException(), isNull);
    expect(find.text('全部文件已交付'), findsOneWidget);
    expect(find.text(r'W:\output\delivered.mp4'), findsOneWidget);
    expect(find.text('打开已交付文件'), findsOneWidget);
    expect(find.text('已交付大小：2.0 KB'), findsOneWidget);
    expect(find.text('下载产物'), findsNothing);
    expect(find.text('取消任务'), findsNothing);
    expect(find.text('运行任务'), findsNothing);
  });

  testWidgets('运行页:needs_review 和重启恢复说明不暗示自动重提', (t) async {
    final state = makeState();
    state.taskList = [
      demoTask(id: 'job-review', status: 'needs_review', createUnknown: true),
    ];
    state.selectedTaskId = 'job-review';
    state.recoveredTaskIds.add('job-review');
    await pump(t, state);
    expect(find.text('本地：需要人工核查'), findsOneWidget);
    expect(find.text('重启恢复'), findsWidgets);
    expect(find.textContaining('创建结果未知，需要按幂等记录核查'), findsOneWidget);
    expect(find.textContaining('重启恢复：此任务来自启动时的持久化活动快照'), findsOneWidget);
    expect(find.textContaining('不会盲目重复创建'), findsOneWidget);
    expect(find.text('运行任务'), findsNothing);
  });

  testWidgets('运行页:五阶段与截图模板恢复状态在窄窗完整展示', (t) async {
    final state = makeState();
    state.taskList = [
      demoTask(status: 'running', remoteStatus: 'refining'),
    ];
    state.selectedTaskId = 'job-1';
    state.recoveredTaskIds.add('job-1');
    await pump(t, state, size: const Size(731, 1000));
    expect(t.takeException(), isNull);
    for (final label in taskStageLabels) {
      expect(find.text('${taskStageLabels.indexOf(label) + 1}. $label'), findsOneWidget);
    }
    expect(find.text('当前阶段：文本微调中'), findsOneWidget);
    expect(find.text('正脸截图：正脸校验通过'), findsOneWidget);
    expect(find.text('文本模板：portrait-ocean · v3'), findsOneWidget);
    expect(find.text('重启恢复'), findsWidgets);
  });

  testWidgets('运行页:旧 attached 任务只提示保留远端恢复能力', (t) async {
    final state = makeState();
    state.taskList = [
      demoTask(
        status: 'running',
        remoteStatus: 'running',
        remoteId: 'legacy-remote',
        imageState: 'legacy',
        input: const PortraitVideoInput(),
      ),
    ];
    state.selectedTaskId = 'job-1';
    await pump(t, state);
    expect(t.takeException(), isNull);
    expect(find.text('正脸截图：旧任务保留远端恢复'), findsOneWidget);
    expect(find.text('旧版任务：仅保留安全的远端恢复与本地产物交付'), findsOneWidget);
    expect(find.text('当前阶段：视频生成中'), findsOneWidget);
  });

  testWidgets('运行页:失败只展示规范化错误', (t) async {
    final state = makeState();
    state.taskList = [
      demoTask(
        id: 'job-failed',
        status: 'failed',
        remoteStatus: 'failed',
        lastError: const TaskErrorInfo(
            code: 'generation_failed', message: '生成失败，请稍后重试'),
      ),
    ];
    state.selectedTaskId = 'job-failed';
    await pump(t, state);
    expect(find.text('本地：失败'), findsOneWidget);
    expect(find.text('远端：失败'), findsOneWidget);
    expect(find.text('生成失败，请稍后重试'), findsOneWidget);
    expect(find.textContaining('generation_failed'), findsNothing);
  });

  testWidgets('运行页:queued 未请求运行草稿提供运行入口', (t) async {
    final state = makeState();
    state.taskList = [
      demoTask(id: 'job-draft', status: 'queued', runRequested: false),
    ];
    state.selectedTaskId = 'job-draft';
    await pump(t, state);
    final run = t.widget<FilledButton>(find.ancestor(
        of: find.text('运行任务'),
        matching: find.byWidgetPredicate((w) => w is FilledButton)));
    expect(run.onPressed, isNotNull);
    expect(find.text('取消任务'), findsNothing);
  });

  testWidgets('运行页:任务开始前隐藏日志,请求运行后无日志也显示', (t) async {
    final state = makeState();
    state.taskList = [
      demoTask(id: 'job-draft', status: 'queued', runRequested: false),
    ];
    state.selectedTaskId = 'job-draft';
    await pump(t, state);
    expect(find.byKey(const Key('run-log-console')), findsNothing);

    state.taskList = [
      demoTask(
        id: 'job-draft',
        status: 'running',
        remoteStatus: 'running',
      ),
    ];
    await pump(t, state);
    expect(find.byKey(const Key('run-log-console')), findsOneWidget);
    expect(find.text('任务状态变化和引擎日志会显示在这里'), findsOneWidget);
  });

  testWidgets('运行页:未选任务时引导去任务页', (t) async {
    final state = makeState();
    await pump(t, state, size: const Size(731, 860));
    expect(t.takeException(), isNull);
    expect(find.text('运行'), findsOneWidget);
    expect(find.text('运行与交付'), findsNothing);
    expect(find.text('尚未选择任务——到「任务」页创建或点击一个任务'), findsOneWidget);
    expect(find.text('选择任务后查看生成与交付详情'), findsOneWidget);
    expect(find.byKey(const Key('run-empty-selection')), findsOneWidget);
    expect(find.byKey(const Key('run-log-console')), findsNothing);
  });

  test('V3 SSE 合并完整 Job：字符串 ID、交付状态和日志同步', () {
    final st = makeState();
    final before = demoTask(
      id: 'job-sse',
      status: 'running',
      remoteStatus: 'running',
      artifacts: const [ArtifactInfo(id: 'video-sse', state: 'delivering')],
    );
    final after = demoTask(
      id: 'job-sse',
      status: 'succeeded',
      remoteStatus: 'succeeded',
      artifacts: const [
        ArtifactInfo(
            id: 'video-sse',
            kind: 'video',
            state: 'delivered',
            deliveryPath: r'W:\output\sse.mp4'),
      ],
    );
    st.taskList = [before];
    st.selectedTaskId = 'job-sse';
    st.activeTaskIds = ['job-sse'];
    st.running = true;
    st.runningTaskId = 'job-sse';
    st.handleEvent(EngineEvent(type: 'v3_job', jobId: 'job-sse', task: after));
    expect(st.selectedTask!.id, 'job-sse');
    expect(st.selectedTask!.status, 'succeeded');
    expect(st.selectedTask!.artifacts.single.deliveryPath,
        r'W:\output\sse.mp4');
    expect(st.activeTaskIds, isEmpty);
    expect(st.running, isFalse);
    expect(st.logs.any((l) => l.text.contains('产物交付: 1/1')), isTrue);
    st.dispose();
  });

  testWidgets('运行日志:右上角拷贝按钮一键复制全部日志', (t) async {
    final state = makeState();
    state.taskList = [demoTask(id: 'job-1')];
    state.selectedTaskId = 'job-1';
    state.logs.add(const LogLine('12:49:16', '任务 job-1: 运行中', LogKind.stage));
    state.logs.add(const LogLine('12:49:20', '任务 job-1: 已完成', LogKind.ok));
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
    expect(find.byKey(const Key('run-log-console')), findsOneWidget);
    await t.tap(find.byTooltip('复制全部日志'));
    await t.pump();
    expect(clip, '[12:49:16] 任务 job-1: 运行中\n[12:49:20] 任务 job-1: 已完成');
    expect(find.text('已复制 2 行日志'), findsOneWidget);
    await t.pump(const Duration(seconds: 3));
  });
}
