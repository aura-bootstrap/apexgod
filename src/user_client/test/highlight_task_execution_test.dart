import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_user_client/modes/traditional/app_state.dart';
import 'package:fengshen_user_client/modes/traditional/engine_client.dart';
import 'package:fengshen_user_client/modes/traditional/highlight_diagnostics.dart';
import 'package:fengshen_user_client/modes/traditional/models.dart';
import 'package:fengshen_user_client/modes/traditional/pages/run_page.dart';
import 'package:fengshen_user_client/theme.dart';

const _hashA = 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa';
const _hashB = 'bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb';

/// 删除前的历史执行档字节:直连/云端身份、独立视觉子域与本机 whisper 路径都还在。
/// 客户端只把它当只读证据(ConfigRef),不再判定可运行性。
Map<String, dynamic> _legacyExecution({
  required String execution,
  bool localVision = false,
  int version = 3,
}) {
  final local = execution == 'local';
  return {
    'local': {
      'subtitle_enabled': true,
      'whisper_cli_path': 'C:/whisper/main.exe',
      'whisper_model_path': 'C:/models/ggml-large.bin',
      'vad_model_path': 'C:/models/silero_vad.onnx',
    },
    'analysis': {'candidate_target_sec': 60},
    'scoring': {
      'provider': local ? 'local' : 'volcano',
      'base_url': local ? 'http://127.0.0.1:11434/v1' : 'https://cloud.invalid/v1',
      'model': local ? 'qwen-task' : 'server-task-model',
      'timeout_sec': 120,
      'vision_enabled': false,
    },
    'config_ref': {
      'track': 'traditional',
      'version': version,
      'sha256': local ? _hashA : _hashB,
      'secret_revision': local ? 'task-secret-revision' : 'server-config-revision',
    },
    'analysis_chain': highlightAudioTextChain,
    'audio_feature_schema': highlightAudioFeatureSchema,
    'prompt_version': highlightAudioTextPrompt,
    'model_execution': execution,
    'score_route': local ? 'loopback' : 'highlight_api',
    if (local) 'local_config_version': version,
    if (local) 'local_config_sha256': _hashA,
    if (localVision)
      'local_vision': {
        'enabled': true,
        'base_url': 'http://127.0.0.1:11434/v1',
        'model': 'vision-task',
        'timeout_sec': 120,
        'secret_revision': 'task-vision-revision',
      },
  };
}

const _policy = <String, dynamic>{
  'schema': 1,
  'export_duration_seconds': <String, dynamic>{'min': 3, 'max': 60, 'default': 60},
};

HighlightExportPolicyResponse get _policyResponse =>
    HighlightExportPolicyResponse.fromJson({
      'policy': _policy,
      'policy_ref': {
        'kind': 'highlight_export',
        'version': 1,
        'sha256': HighlightExportPolicy.fromJson(_policy).sha256Hex,
      },
    });

Map<String, dynamic> _centerExecution({int durationSec = 37}) => {
      'schema': 2,
      'model_execution': 'center',
      'score_route': 'center',
      'analysis_chain': highlightAudioTextChain,
      'audio_feature_schema': highlightAudioFeatureSchema,
      'prompt_version': highlightAudioTextPrompt,
      'vision_enabled': false,
      'export': {
        'duration_sec': durationSec,
        'policy': _policy,
        'policy_ref': _policyResponse.policyRef.toJson(),
      },
    };

TaskInfo _highlightTask({
  int id = 11,
  String execution = 'local',
  String status = 'created',
  bool localVision = false,
  int version = 3,
  int done = 0,
  int? plannedTotal,
}) =>
    TaskInfo.fromJson({
      'id': id,
      'name': '高光 fake 任务',
      'status': status,
      'target': 4,
      'done': done,
      if (plannedTotal != null) 'planned_total': plannedTotal,
      'task_mode': 'highlight',
      'params_json': jsonEncode({
        'task_mode': 'highlight',
        'highlight_execution': _legacyExecution(
          execution: execution,
          localVision: localVision,
          version: version,
        ),
      }),
    });

class _FakeTaskClient extends EngineClient {
  _FakeTaskClient(this.createdTask);

  TaskInfo createdTask;
  String? lastTaskMode;
  String? lastSrcDir;
  final List<int> runIds = [];
  int highlightConfigCalls = 0;
  int policyCalls = 0;
  int resolveCalls = 0;
  Object? runError;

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
    lastTaskMode = taskMode;
    lastSrcDir = srcDir;
    return createdTask;
  }

  @override
  Future<String> runTask(int id) async {
    runIds.add(id);
    final error = runError;
    if (error != null) throw error;
    return 'queued';
  }

  @override
  Future<TaskWindow> tasks({int beforeId = 0, int afterId = 0, int limit = 100}) async =>
      TaskWindow([createdTask], 1, false, false);

  @override
  Future<TaskInfo> taskDetail(int id) async => createdTask;

  @override
  Future<List<ConfigHistEntry>> configHistory() async => [];

  @override
  Future<Map<String, dynamic>> runState() async => {
        'running': false,
        'queued': 1,
        'done': 0,
        'total': createdTask.target,
      };

  @override
  Future<Map<String, dynamic>> ffmpegStatus() async => {'ready': true, 'phase': 'ready'};

  @override
  Future<HighlightConfigResponse> highlightConfig() async {
    highlightConfigCalls++;
    return HighlightConfigResponse(
      HighlightConfig.fromJson({'version': 12}),
      false,
    );
  }

  @override
  Future<HighlightExportPolicyResponse> highlightExportPolicy() async {
    policyCalls++;
    return _policyResponse;
  }
}

Future<void> _pumpRunPage(WidgetTester t, AppState state) async {
  t.view.physicalSize = const Size(1280, 860);
  t.view.devicePixelRatio = 1;
  addTearDown(t.view.resetPhysicalSize);
  addTearDown(t.view.resetDevicePixelRatio);
  await t.pumpWidget(MaterialApp(
    theme: buildAppTheme(),
    home: Scaffold(body: RunPage(state: state)),
  ));
  await t.pumpAndSettle();
}

void main() {
  test('历史执行档一律折叠为 legacy 并保留只读 ConfigRef，中心 schema2 才可续跑', () {
    for (final execution in ['local', 'cloud']) {
      for (final vision in [false, true]) {
        final task = _highlightTask(execution: execution, localVision: vision, version: 12);
        final snapshot = task.highlightExecution!;
        expect(snapshot.kind, HighlightSnapshotKind.legacy, reason: '$execution/$vision');
        expect(snapshot.isLegacy, isTrue);
        expect(snapshot.isAmbiguous, isFalse);
        expect(snapshot.configRef.track, 'traditional');
        expect(snapshot.configRef.version, 12);
        expect(snapshot.configRef.sha256, execution == 'local' ? _hashA : _hashB);
        expect(snapshot.frozenExport, isNull);
      }
    }

    final center = TaskInfo.fromJson({
      'task_mode': 'highlight',
      'params_json': jsonEncode({'highlight_center_execution': _centerExecution()}),
    }).highlightExecution!;
    expect(center.kind, HighlightSnapshotKind.center);
    expect(center.isLegacy, isFalse);
    expect(center.frozenExport?.durationSec, 37);

    // 两套执行键互斥:同时在场即无法判定,禁止猜测。
    final mixed = TaskInfo.fromJson({
      'task_mode': 'highlight',
      'params_json': jsonEncode({
        'highlight_center_execution': _centerExecution(),
        'highlight_execution': _legacyExecution(execution: 'local'),
      }),
    }).highlightExecution!;
    expect(mixed.isAmbiguous, isTrue);

    for (final raw in [
      'not-json',
      {'highlight_execution': 'broken'},
      {'highlight_execution': 42},
    ]) {
      final params = raw is String ? raw : jsonEncode(raw);
      expect(TaskInfo.fromJson({'task_mode': 'highlight', 'params_json': params})
          .highlightExecution!
          .isAmbiguous, isTrue, reason: '$raw');
    }

    final standard = TaskInfo.fromJson(const {'id': 1, 'params_json': '{}'});
    expect(standard.highlightExecution, isNull);
  });

  test('fake 后端：历史任务续跑零 resolve，且不读取全局高光配置', () async {
    final client = _FakeTaskClient(_highlightTask());
    final state = AppState(client);
    addTearDown(state.dispose);
    final task = client.createdTask;
    state.taskList = [task];
    expect(task.highlightExecution!.isLegacy, isTrue);

    final status = await state.runTask(task.id);
    expect(status, 'queued');
    expect(client.runIds, [task.id]);
    expect(client.resolveCalls, 0);
    expect(client.highlightConfigCalls, 0);
    expect(state.selectedTask!.highlightExecution!.configRef.version, 3);
  });

  test('fake 后端：中心创建只读导出策略，续跑只传任务 ID', () async {
    final client = _FakeTaskClient(TaskInfo.fromJson({
      'id': 12,
      'task_mode': 'highlight',
      'params_json': jsonEncode({'highlight_center_execution': _centerExecution()}),
    }));
    final state = AppState(client);
    addTearDown(state.dispose);
    final task = await state.createTask(
        taskMode: 'highlight', modelExecution: 'center', srcDir: r'W:\fake\center',
        exportPolicyRef: _policyResponse.policyRef);
    expect(task.highlightExecution!.kind, HighlightSnapshotKind.center);
    expect(client.policyCalls, 1); // 新建只校验当前导出策略。
    expect(client.highlightConfigCalls, 0); // 已下线的公开配置预检不再触达。
    await state.runTask(task.id);
    expect(client.runIds, [task.id]);
    expect(client.resolveCalls, 0);
    expect(client.policyCalls, 1); // 续跑不重新读取策略。
    expect(client.highlightConfigCalls, 0);
  });

  test('fake 后端：普通创建保持 standard，不引入高光配置或 resolve', () async {
    final client = _FakeTaskClient(TaskInfo.fromJson(const {'id': 20, 'target': 2}));
    final state = AppState(client);
    addTearDown(state.dispose);
    final task = await state.createTask(srcDir: r'W:\fake\standard', target: 2);
    expect(client.lastTaskMode, 'standard');
    expect(taskCreateModeField(client.lastTaskMode!), isEmpty);
    expect(task.highlightExecution, isNull);
    expect(client.resolveCalls, 0);
    expect(client.highlightConfigCalls, 0);
    expect(client.policyCalls, 0);
  });

  testWidgets('运行页不显示高光执行摘要，全局修改也不读取高光配置', (t) async {
    final client = _FakeTaskClient(_highlightTask(status: 'stopped', localVision: true));
    final state = AppState(client);
    addTearDown(state.dispose);
    state.taskList = [client.createdTask];
    state.selectedTaskId = client.createdTask.id;
    state.config = {'highlight_execution': 'local'};
    await _pumpRunPage(t, state);
    expect(find.byKey(const Key('run-highlight-execution')), findsNothing);
    expect(find.textContaining('本地文本模型'), findsNothing);
    expect(find.textContaining('两阶段：高光母版'), findsNothing);

    state.config = {'highlight_execution': 'cloud', 'model': 'changed-global'};
    state.taskList = [client.createdTask];
    await t.pump();
    expect(find.textContaining('changed-global'), findsNothing);
    expect(client.highlightConfigCalls, 0);
  });

  testWidgets('ambiguous 续跑展示固定中文脱敏诊断，不回落全局配置', (t) async {
    final task = TaskInfo.fromJson({
      'id': 31,
      'name': '含混快照',
      'status': 'stopped',
      'target': 2,
      'task_mode': 'highlight',
      'params_json': jsonEncode({
        'highlight_execution': {
          'analysis_chain': highlightAudioTextChain,
          'model_execution': 'cloud',
        }
      }),
    });
    final client = _FakeTaskClient(task)
      ..runError = const ApiException(
        409,
        'HIGHLIGHT_AMBIGUOUS_EXECUTION api_key=TOPSECRET prompt=秘密台词 raw=模型原文',
      );
    final state = AppState(client);
    addTearDown(state.dispose);
    state.taskList = [task];
    state.selectedTaskId = task.id;
    await _pumpRunPage(t, state);
    expect(find.text('执行快照无法判定'), findsNothing);
    await t.tap(find.text('续跑任务'));
    await t.pump();
    await t.pump(const Duration(milliseconds: 100));
    expect(client.runIds, [task.id]);
    expect(find.textContaining('不会改用当前全局配置'), findsOneWidget);
    expect(find.textContaining('TOPSECRET'), findsNothing);
    expect(find.textContaining('秘密台词'), findsNothing);
    expect(find.textContaining('模型原文'), findsNothing);
    expect(client.highlightConfigCalls, 0);
    await t.pump(const Duration(seconds: 3));
  });

  testWidgets('历史档续跑被拒时展示可读的重新创建提示，不泄漏冻结内容', (t) async {
    final task = _highlightTask(id: 33, status: 'stopped');
    final client = _FakeTaskClient(task)
      ..runError = const ApiException(
        422,
        'highlight_legacy_snapshot_unsupported whisper_cli_path=C:/secret api_key=TOPSECRET',
      );
    final state = AppState(client);
    addTearDown(state.dispose);
    state.taskList = [task];
    state.selectedTaskId = task.id;
    await _pumpRunPage(t, state);
    await t.tap(find.text('续跑任务'));
    await t.pump();
    await t.pump(const Duration(milliseconds: 100));
    expect(find.textContaining('请用当前版本重新创建高光任务'), findsOneWidget);
    expect(find.textContaining('TOPSECRET'), findsNothing);
    expect(find.textContaining('C:/secret'), findsNothing);
    await t.pump(const Duration(seconds: 3));
  });

  testWidgets('部分完成任务显示原目标缺口且不提供无效续跑', (t) async {
    final task = _highlightTask(status: 'partial', done: 2, plannedTotal: 2);
    final client = _FakeTaskClient(task);
    final state = AppState(client);
    addTearDown(state.dispose);
    state.taskList = [task];
    state.selectedTaskId = task.id;

    await _pumpRunPage(t, state);

    expect(find.textContaining('成片 2/4 个，缺口 2 条'), findsOneWidget);
    expect(find.text('部分完成'), findsWidgets);
    expect(find.text('续跑任务'), findsNothing);
    expect(client.runIds, isEmpty);
  });

  test('分类中文诊断覆盖音频、转写、授权与历史档且全部脱敏', () {
    const sensitive = 'Key=sk-secret；台词=敏感正文；Base64=QUJD；raw=模型原始响应';
    final cases = [
      (highlightDiagnostic('ffmpeg audio failed $sensitive'), '音频处理失败'),
      (
        highlightDiagnostic('HIGHLIGHT_PREPARATION_FAILED: all_episodes_failed $sensitive'),
        '音频处理失败',
      ),
      (highlightDiagnostic('whisper transcription failed $sensitive'), '语音转写失败'),
      (
        highlightDiagnostic('center_whisper_window_unstable 第2集 流式转写窗口无法稳定 $sensitive'),
        '语音转写窗口无法稳定',
      ),
      (highlightDiagnostic('HTTP 401 unauthorized $sensitive'), '云端授权失败'),
      (highlightDiagnostic('provider 500 $sensitive'), '高光操作失败'),
      (
        highlightDiagnostic('highlight_output_shortfall 完成 0/4 $sensitive'),
        '没有可导出的不重复高光',
      ),
      (
        highlightDiagnostic('highlight_output_shortfall 完成 1/2 $sensitive'),
        '已成功生成的成片会保留',
      ),
      (
        highlightDiagnostic('highlight_legacy_snapshot_unsupported $sensitive'),
        '请用当前版本重新创建高光任务',
      ),
      (
        highlightDiagnostic('HIGHLIGHT_INPUT_CHANGED: episode 12 source identity changed $sensitive'),
        '部分保留的源剧集已被修改、替换或移动',
      ),
      (
        highlightDiagnostic(
            'HIGHLIGHT_INPUT_CHANGED: episode 12 changed $sensitive; highlight_output_shortfall 完成 598/2000'),
        '已删除的剧集不影响续跑',
      ),
      (
        highlightDiagnostic('HIGHLIGHT_CATALOG_INVALID: stream resume identity mismatch $sensitive'),
        '任务标识或执行配置不一致',
      ),
      (
        highlightDiagnostic(
            'HIGHLIGHT_CATALOG_INVALID: stream resume identity mismatch $sensitive; highlight_output_shortfall 完成 598/2000'),
        '恢复原任务配置后重试',
      ),
      (
        highlightDiagnostic('HIGHLIGHT_CATALOG_INVALID: malformed stream catalog JSON $sensitive'),
        '高光断点目录校验失败或已损坏',
      ),
    ];
    for (final item in cases) {
      expect(item.$1, contains(item.$2));
      expect(item.$1, isNot(contains('sk-secret')));
      expect(item.$1, isNot(contains('敏感正文')));
      expect(item.$1, isNot(contains('QUJD')));
      expect(item.$1, isNot(contains('模型原始响应')));
    }
  });

  test('高光删集续跑错误与高光亮总结日志经 _eventError 保持明确文案', () {
    final state = AppState(EngineClient());
    state.taskList = [
      const TaskInfo(1, 'hl', '/src', '', [], '/out', 'o', 'running', 2000, 598, 0,
          0, 0, 0, '/work', 0, '', 'highlight'),
    ];
    state.selectedTaskId = 1;
    state.handleEvent(EngineEvent(
        'log', 'error', 1, 0, 'HIGHLIGHT_INPUT_CHANGED: episode 12 size changed sk-secret', '12:00:01'));
    expect(state.logs.last.kind, LogKind.err);
    expect(state.logs.last.text, contains('已删除的剧集不影响续跑'));
    expect(state.logs.last.text, isNot(contains('sk-secret')));

    for (final summary in [
      '高光任务总结：处理成功 12 集，失败 0 集，成片 598/2000 条',
      '高光目标理论上限提示：当前集数与导出时长最多约 1500 条，低于目标 2000 条',
    ]) {
      state.handleEvent(EngineEvent('log', 'warn', 1, 0, summary, '12:00:02'));
      expect(state.logs.last.kind, LogKind.warn);
      expect(state.logs.last.text, summary);
    }
  });

  test('共享错误码 fixture 与 Go 稳定码保持相同中文分类和脱敏文案', () {
    // Mirrors the Go stable codes and their localized copy. Kept inline so the
    // contract lives with the client that renders it, not in a shared fixture.
    // 直连/云端/独立视觉的执行档已随传输层删除,其稳定码不再由中心链产出,
    // 统一落到 configuration 兜底而不是伪造已下线的分类。
    const contract = <Map<String, String>>[
      {'code': 'HIGHLIGHT_CONFIG_INVALID', 'category': 'configuration', 'message': '高光操作失败：请检查配置与本机引擎状态；敏感详情已隐藏。'},
      {'code': 'HIGHLIGHT_REQUEST_INVALID', 'category': 'configuration', 'message': '高光操作失败：请检查配置与本机引擎状态；敏感详情已隐藏。'},
      {'code': 'HIGHLIGHT_UNAUTHORIZED', 'category': 'cloud_authorization', 'message': '云端授权失败：请检查设备授权、服务器授权状态与配额；秘密内容已隐藏。'},
      {'code': 'HIGHLIGHT_QUOTA_EXCEEDED', 'category': 'configuration', 'message': '高光操作失败：请检查配置与本机引擎状态；敏感详情已隐藏。'},
      {'code': 'HIGHLIGHT_PROVIDER_TIMEOUT', 'category': 'configuration', 'message': '高光操作失败：请检查配置与本机引擎状态；敏感详情已隐藏。'},
      {'code': 'HIGHLIGHT_PROVIDER_UNAVAILABLE', 'category': 'configuration', 'message': '高光操作失败：请检查配置与本机引擎状态；敏感详情已隐藏。'},
      {'code': 'HIGHLIGHT_RESPONSE_INVALID', 'category': 'configuration', 'message': '高光操作失败：请检查配置与本机引擎状态；敏感详情已隐藏。'},
      {'code': 'HIGHLIGHT_CANCELED', 'category': 'configuration', 'message': '高光操作失败：请检查配置与本机引擎状态；敏感详情已隐藏。'},
      {'code': 'HIGHLIGHT_AUDIO_ANALYSIS_FAILED', 'category': 'audio', 'message': '音频处理失败：请检查源片音轨、音频解码与本机音频工具。'},
      {'code': 'HIGHLIGHT_TRANSCRIPT_FAILED', 'category': 'transcription', 'message': '语音转写失败：请检查 Whisper 模型、音频输入与本机转写工具。'},
      {'code': 'HIGHLIGHT_LOCAL_MODEL_CONFIG_INVALID', 'category': 'configuration', 'message': '高光操作失败：请检查配置与本机引擎状态；敏感详情已隐藏。'},
      {'code': 'HIGHLIGHT_LOCAL_ENDPOINT_REJECTED', 'category': 'configuration', 'message': '高光操作失败：请检查配置与本机引擎状态；敏感详情已隐藏。'},
      {'code': 'HIGHLIGHT_LOCAL_SECRET_UNAVAILABLE', 'category': 'configuration', 'message': '高光操作失败：请检查配置与本机引擎状态；敏感详情已隐藏。'},
      {'code': 'HIGHLIGHT_LOCAL_MODEL_UNAVAILABLE', 'category': 'configuration', 'message': '高光操作失败：请检查配置与本机引擎状态；敏感详情已隐藏。'},
      {'code': 'HIGHLIGHT_AUDIO_FEATURES_INVALID', 'category': 'configuration', 'message': '高光操作失败：请检查配置与本机引擎状态；敏感详情已隐藏。'},
      {'code': 'HIGHLIGHT_ANALYSIS_CHAIN_INVALID', 'category': 'configuration', 'message': '高光操作失败：请检查配置与本机引擎状态；敏感详情已隐藏。'},
      {'code': 'HIGHLIGHT_AMBIGUOUS_EXECUTION', 'category': 'ambiguous_snapshot', 'message': '高光任务配置快照无法判定，请重新读取任务详情；不会改用当前全局配置。'},
      {'code': 'HIGHLIGHT_LOCAL_VISION_FAILED', 'category': 'configuration', 'message': '高光操作失败：请检查配置与本机引擎状态；敏感详情已隐藏。'},
      {'code': 'HIGHLIGHT_LEGACY_SNAPSHOT_UNSUPPORTED', 'category': 'legacy_snapshot', 'message': highlightLegacySnapshotMessage},
    ];
    const categories = <String, HighlightDiagnosticCategory>{
      'audio': HighlightDiagnosticCategory.audio,
      'transcription': HighlightDiagnosticCategory.transcription,
      'cloud_authorization': HighlightDiagnosticCategory.cloudAuthorization,
      'ambiguous_snapshot': HighlightDiagnosticCategory.ambiguousSnapshot,
      'legacy_snapshot': HighlightDiagnosticCategory.legacySnapshot,
      'configuration': HighlightDiagnosticCategory.configuration,
    };
    for (final item in contract) {
      final diagnostic = diagnoseHighlightError(
        '[${item['code']}] sk-live-secret 台词正文 raw model response',
      );
      expect(diagnostic.category, categories[item['category']], reason: item['code']);
      expect(diagnostic.message, item['message'], reason: item['code']);
      expect(diagnostic.message, isNot(contains('sk-live-secret')));
      expect(diagnostic.message, isNot(contains('台词正文')));
      expect(diagnostic.message, isNot(contains('raw model response')));
    }
  });

  test('剧集正则无匹配给出可操作诊断,不落通用脱敏兜底', () {
    for (final raw in [
      r'剧集正则在目录 "D:\挂载\某剧" 中无匹配: "^某剧-8-(\d+)\.mp4$"',
      r'在 D:\挂载\某剧 里没找到匹配 "^某剧-8-(\d+)\.mp4$" 的剧集文件',
    ]) {
      final diagnostic = diagnoseHighlightError(raw);
      expect(diagnostic.category, HighlightDiagnosticCategory.configuration);
      expect(diagnostic.message, contains('历史成片'));
      expect(diagnostic.message, contains('重新创建任务'));
      expect(diagnostic.message, isNot(contains('敏感详情已隐藏')));
      expect(diagnostic.message, isNot(contains('D:\\挂载')));
    }
  });

  test('高光 SSE 错误脱敏，普通任务原错误通路不变', () {
    final highlight = _highlightTask(status: 'running');
    final client = _FakeTaskClient(highlight);
    final state = AppState(client);
    addTearDown(state.dispose);
    state.taskList = [highlight];
    state.selectedTaskId = highlight.id;
    state.runningTaskId = highlight.id;
    String? toast;
    state.onErrorToast = (message) => toast = message;
    state.handleEvent(EngineEvent(
      'error',
      'error',
      highlight.id,
      0,
      'center api_key=never-show 台词=不能出现',
      '12:00:00',
    ));
    expect(toast, contains('云端授权失败'));
    expect(state.logs.last.text, contains('云端授权失败'));
    expect(state.logs.last.text, isNot(contains('never-show')));
    expect(state.logs.last.text, isNot(contains('不能出现')));
    state.handleEvent(EngineEvent(
      'log', 'error', 999, 0, 'center api_key=version-id-secret', '12:00:02'));
    expect(state.logs.last.text, contains('云端授权失败'));
    expect(state.logs.last.text, isNot(contains('version-id-secret')));
    state.tasks[999] = TaskState(999);
    state.handleEvent(EngineEvent(
      'task_done', '', 999, 0, 'center failed api_key=done-secret', '12:00:03'));
    expect(state.logs.last.text, contains('云端授权失败'));
    expect(state.logs.last.text, isNot(contains('done-secret')));

    final ordinary = TaskInfo.fromJson(const {'id': 2, 'status': 'running'});
    state.taskList = [ordinary];
    state.selectedTaskId = ordinary.id;
    state.runningTaskId = ordinary.id;
    state.handleEvent(EngineEvent('error', 'error', 2, 0, 'ordinary-detail', '12:00:01'));
    expect(toast, 'ordinary-detail');
    expect(state.logs.last.text, contains('ordinary-detail'));
  });

  test('高光部分完成只记录警告并结束运行，不弹错误', () async {
    final highlight = _highlightTask(status: 'running');
    final state = AppState(_FakeTaskClient(highlight));
    addTearDown(state.dispose);
    state.taskList = [highlight];
    state.selectedTaskId = highlight.id;
    state.runningTaskId = highlight.id;
    state.running = true;
    String? toast;
    state.onErrorToast = (message) => toast = message;

    state.handleEvent(EngineEvent('partial_done', 'warn', highlight.id, 0,
        '高光任务总结：处理成功 20 集，失败 2 集，成片 220/1000 条', '12:00:00'));

    expect(state.running, isFalse);
    expect(toast, isNull);
    expect(state.logs.last.text,
        '==== 高光任务总结：处理成功 20 集，失败 2 集，成片 220/1000 条 ====');
    expect(state.logs.last.kind, LogKind.warn);
    await Future<void>.delayed(const Duration(milliseconds: 1800));
  });
}