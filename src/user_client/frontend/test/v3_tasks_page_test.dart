import 'package:flutter/foundation.dart';
import 'package:flutter/gestures.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_user_client/modes/ai/app_state.dart';
import 'package:fengshen_user_client/cardkey.dart';
import 'package:fengshen_user_client/modes/ai/engine_client.dart';
import 'package:fengshen_user_client/modes/ai/models.dart';
import 'package:fengshen_user_client/modes/ai/pages/tasks_page.dart';
import 'package:fengshen_user_client/theme.dart';

TaskInfo demoTask({
  String id = 'job-1',
  int sequence = 1,
  String name = '捕蟹王',
  String status = 'succeeded',
  String remoteStatus = '',
  String remoteId = '',
  String imageState = 'validated',
  bool runRequested = true,
  bool autoDownload = true,
  bool downloadRequested = false,
  bool createUnknown = false,
  PortraitVideoInput? input,
  List<ArtifactInfo> artifacts = const [],
  TaskErrorInfo? lastError,
}) =>
    TaskInfo(
      sequence: sequence,
      id: id,
      name: name,
      status: status,
      remoteStatus: remoteStatus,
      remoteId: remoteId,
      runRequested: runRequested,
      autoDownload: autoDownload,
      downloadRequested: downloadRequested,
      createUnknown: createUnknown,
      input: input ?? const PortraitVideoInput(
        image: ImageRefInfo(imageId: 'image-1', sha256: 'abc123'),
        templateId: 'portrait-ocean',
        templateVersion: 3,
        resolution: '768P',
        durationSeconds: 8,
        ratio: '16:9',
      ),
      imageState: imageState,
      outputDir: r'W:\output',
      artifacts: artifacts,
      lastError: lastError,
      createdAt: DateTime.utc(2026, 10, 1, 1, 2, 3),
      updatedAt: DateTime.utc(2026, 10, 1, 1, 2, 4),
    );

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

  Future<void> pump(WidgetTester t, AppState state,
      {Size size = const Size(1280, 860)}) async {
    t.view.physicalSize = size;
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: TasksPage(state: state)),
    ));
    await t.pump(const Duration(milliseconds: 100));
  }

  // 回归:顶部 60px 内曾无条件 jumpTo(0)(loadNewerTasks 空操作也回拽),
  // 滚轮单 notch 与滚动条拖拽永远逃不出顶部,表现为整页「不能滚动」。
  testWidgets('任务页:滚轮单格与滚动条拖拽能逃出顶部回拽区', (t) async {
    debugDefaultTargetPlatformOverride = TargetPlatform.windows;
    final state = makeState();
    state.taskList = [
      for (var i = 12; i >= 1; i--) demoTask(id: 'job-$i', sequence: i),
    ];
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
    // 本文件 pump 只等 100ms,滚动条 painter 的 post-frame 几何须 settle 后才可抓
    await t.pumpAndSettle();
    await t.dragFrom(
        Offset(bar.right - 5, bar.top + thumbH / 2), const Offset(0, 300));
    await t.pumpAndSettle();
    expect(position.pixels, greaterThan(60),
        reason: '滚动条拖拽应能离开顶部回拽区');
    debugDefaultTargetPlatformOverride = null;
  });

  testWidgets('任务页:空态打开截图模板表单，不再出现 Prompt 或 V2 素材流程', (t) async {
    final state = makeState();
    state.config = {
      'templates': [
        {
          'id': 'portrait-ocean',
          'version': 3,
          'name': '海边口播',
          'visual_requirement': '清晨海边',
          'camera_requirement': '固定机位',
          'dialogue_text': '大家好',
        },
      ],
    };
    state.cardkey = const CardkeyStatus(
        true, 'ABCD-****-****-NPQR', '0123-4567-89AB-CDEF', 0, 1893456000, 4);
    await pump(t, state);
    expect(t.takeException(), isNull);
    expect(find.text('还没有任务'), findsOneWidget);
    await t.tap(find.text('创建任务'));
    await t.pumpAndSettle();
    expect((state.client as _FakeClient).reconcileCalls, 1);
    expect(find.text('创建正脸截图视频任务'), findsOneWidget);
    expect(find.text('正脸截图'), findsOneWidget);
    expect(find.text('文本模板'), findsOneWidget);
    expect(find.text('AI生成分辨率'), findsOneWidget);
    expect(find.text('成品分辨率'), findsOneWidget);
    expect(find.text('画面比例'), findsOneWidget);
    expect(find.text('时长（秒）'), findsOneWidget);
    expect(find.text('输出目录'), findsOneWidget);
    expect(find.text('视频描述'), findsNothing);
    expect(find.byKey(const ValueKey('generation-prompt')), findsNothing);
    expect(find.text('素材目录'), findsNothing);
    expect(find.text('母版文件'), findsNothing);
    expect(find.text('总切片数'), findsNothing);
    await t.tap(find.text('取消'));
    await t.pumpAndSettle();
    expect(find.text('还没有任务'), findsOneWidget);
  });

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
    expect(find.text('创建正脸截图视频任务'), findsNothing);
    await t.pump(const Duration(seconds: 3));
    await t.pumpAndSettle();
  });

  testWidgets('任务页:本地/远端/交付分开，失败与下载可见且窄窗不溢出', (t) async {
    final state = makeState();
    state.taskList = [
      demoTask(
          id: 'job-running',
          status: 'running',
          remoteStatus: 'succeeded',
          artifacts: const [
            ArtifactInfo(id: 'video-1', kind: 'video', state: 'delivering'),
          ]),
      demoTask(
          id: 'job-done',
          status: 'succeeded',
          remoteStatus: 'succeeded',
          artifacts: const [
            ArtifactInfo(
                id: 'video-2',
                kind: 'video',
                state: 'delivered',
                deliveryPath: r'W:\output\done.mp4'),
          ]),
      demoTask(
          id: 'job-failed',
          status: 'failed',
          remoteStatus: 'failed',
          lastError: const TaskErrorInfo(message: '远端生成失败')),
      demoTask(
          id: 'job-download',
          status: 'running',
          remoteStatus: 'succeeded',
          artifacts: const [ArtifactInfo(id: 'video-3', state: 'ready')]),
    ];
    await pump(t, state, size: const Size(731, 2400));
    expect(t.takeException(), isNull);
    expect(find.text('本地：运行中'), findsNWidgets(2));
    expect(find.text('远端：已完成'), findsNWidgets(3));
    expect(find.text('本地：失败'), findsOneWidget);
    expect(find.text('远端生成失败'), findsOneWidget);
    expect(find.text('远端生成已完成，本地仍在下载或交付文件。'), findsNWidgets(2));
    expect(find.text('文件已交付'), findsOneWidget);
    expect(find.text('下载产物'), findsNWidgets(2));
    expect(find.text('续跑'), findsNothing);
  });

  testWidgets('任务页:关闭自动下载后提示等待手动交付', (t) async {
    final state = makeState();
    state.taskList = [
      demoTask(
        status: 'running',
        remoteStatus: 'succeeded',
        runRequested: false,
        autoDownload: false,
        artifacts: const [ArtifactInfo(id: 'video-wait', state: 'ready')],
      ),
    ];
    await pump(t, state);

    expect(t.takeException(), isNull);
    expect(find.text('本地：待下载'), findsOneWidget);
    expect(find.text('远端已生成，等待手动下载；重启不会自动下载。'), findsOneWidget);
    expect(find.text('远端生成已完成，本地仍在下载或交付文件。'), findsNothing);
    expect(find.text('下载产物'), findsOneWidget);
    expect(find.text('取消任务'), findsNothing);
  });

  testWidgets('任务页:needs_review 与重启恢复有明确状态', (t) async {
    final state = makeState();
    state.taskList = [
      demoTask(
          id: 'job-review', status: 'needs_review', createUnknown: true),
    ];
    state.recoveredTaskIds.add('job-review');
    await pump(t, state);
    expect(t.takeException(), isNull);
    expect(find.text('本地：需要人工核查'), findsOneWidget);
    expect(find.text('重启恢复'), findsOneWidget);
    expect(find.textContaining('创建结果未知'), findsOneWidget);
    expect(find.textContaining('不会盲目重复创建'), findsOneWidget);
    expect(find.text('运行'), findsNothing);
  });

  testWidgets('任务页:截图模板与文本微调恢复阶段清晰可见', (t) async {
    final state = makeState();
    state.taskList = [
      demoTask(status: 'running', remoteStatus: 'refining'),
    ];
    state.recoveredTaskIds.add('job-1');
    await pump(t, state);
    expect(t.takeException(), isNull);
    expect(find.text('模板：portrait-ocean · v3'), findsOneWidget);
    expect(find.text('截图：正脸校验通过'), findsOneWidget);
    expect(find.text('阶段：文本微调中'), findsOneWidget);
    expect(find.text('重启恢复'), findsOneWidget);
  });

  testWidgets('任务页:点击卡片经 onOpenTask 传出字符串 job ID', (t) async {
    final state = makeState();
    state.taskList = [demoTask(id: 'job-7'), demoTask(id: 'job-5', sequence: 0)];
    String? opened;
    state.onOpenTask = (id) => opened = id;
    await pump(t, state);
    await t.tap(find.text('捕蟹王 · job-7'));
    await t.pumpAndSettle();
    expect(opened, 'job-7');
    expect(state.selectedTaskId, 'job-7');
  });

  testWidgets('任务页:删除需二次确认(取消则不删)', (t) async {
    final state = makeState();
    state.taskList = [demoTask(id: 'job-delete')];
    await pump(t, state);
    await t.tap(find.text('删除'));
    await t.pumpAndSettle();
    expect(find.text('删除任务 job-delete「捕蟹王」及本地任务记录?此操作不可恢复。'),
        findsOneWidget);
    await t.tap(find.text('取消'));
    await t.pumpAndSettle();
    expect(state.taskList.length, 1);
  });

  testWidgets('任务页:活动任务可取消且禁止删除，未运行 queued 草稿可运行', (t) async {
    final state = makeState();
    state.taskList = [
      demoTask(id: 'job-active', status: 'running', remoteStatus: 'running'),
      demoTask(id: 'job-queued', status: 'queued'),
      demoTask(id: 'job-draft', status: 'queued', runRequested: false),
    ];
    state.activeTaskIds = ['job-active', 'job-queued'];
    state.running = true;
    state.runningTaskId = 'job-active';
    await pump(t, state);

    OutlinedButton btnOf(Finder label) =>
        t.widget<OutlinedButton>(find.ancestor(
            of: label,
            matching: find.byWidgetPredicate((w) => w is OutlinedButton)));
    Finder inCard(String id, String what) => find.descendant(
        of: find.ancestor(
            of: find.text('捕蟹王 · $id'),
            matching: find.byWidgetPredicate((w) => w is Card)),
        matching: find.text(what));

    expect(btnOf(inCard('job-active', '取消任务')).onPressed, isNotNull);
    expect(btnOf(inCard('job-active', '删除')).onPressed, isNull);
    expect(btnOf(inCard('job-queued', '取消任务')).onPressed, isNotNull);
    expect(btnOf(inCard('job-queued', '删除')).onPressed, isNull);
    expect(btnOf(inCard('job-draft', '运行')).onPressed, isNotNull);
    expect(btnOf(inCard('job-draft', '删除')).onPressed, isNotNull);
    expect(find.text('本地：排队等待'), findsNWidgets(2));
  });
}
