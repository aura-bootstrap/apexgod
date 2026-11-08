import 'dart:convert';
import 'dart:io';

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

Map<String, dynamic> _execution({
  required String execution,
  bool localVision = false,
  int version = 3,
}) {
  final local = execution == 'local';
  return {
    'local': {'subtitle_enabled': true},
    'analysis': {'candidate_target_sec': 60},
    'scoring': {
      'provider': local ? 'local' : 'volcano',
      'base_url': local ? highlightLocalBaseUrl : 'https://cloud.invalid/v1',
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
        'base_url': highlightLocalBaseUrl,
        'model': 'vision-task',
        'timeout_sec': 120,
        'secret_revision': 'task-vision-revision',
      },
  };
}

TaskInfo _highlightTask({
  int id = 11,
  String execution = 'local',
  String status = 'created',
  bool localVision = false,
  int version = 3,
}) =>
    TaskInfo.fromJson({
      'id': id,
      'name': '高光 fake 任务',
      'status': status,
      'target': 4,
      'task_mode': 'highlight',
      'params_json': jsonEncode({
        'task_mode': 'highlight',
        'highlight_execution': _execution(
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
      HighlightConfig.fromJson({
        'version': 12,
        'scoring': {'provider': 'volcano'},
        'model_execution': 'cloud',
        'score_route': 'highlight_api',
      }),
      false,
    );
  }

  @override
  Future<Map<String, dynamic>> modelCenterCapabilities() async => {
        'custom_url_model_configurable': false,
        'center_inference_available': false,
      };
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
  test('任务快照解析本地、云端固定 ConfigRef、可选视觉与 ambiguous', () {
    final local = _highlightTask(localVision: true);
    expect(local.highlightExecution!.modelExecution, 'local');
    expect(local.highlightExecution!.scoreRoute, 'loopback');
    expect(local.highlightExecution!.localVision, isTrue);
    expect(local.highlightExecution!.executionLabel, contains('本地文本模型'));
    expect(local.highlightExecution!.executionLabel, contains('本地视觉补充'));

    final cloud = _highlightTask(execution: 'cloud', version: 12);
    expect(cloud.highlightExecution!.configRef.version, 12);
    expect(cloud.highlightExecution!.configRef.sha256, _hashB);
    expect(cloud.highlightExecution!.executionLabel, contains('云端文本模型'));
    expect(cloud.highlightExecution!.executionLabel, contains('ConfigRef traditional/v12'));

    final cloudWithLocalVision =
        _highlightTask(execution: 'cloud', localVision: true, version: 12);
    expect(cloudWithLocalVision.highlightExecution!.isAmbiguous, isTrue);

    final ambiguous = TaskInfo.fromJson({
      'task_mode': 'highlight',
      'params_json': jsonEncode({
        'highlight_execution': {
          'analysis_chain': highlightAudioTextChain,
          'model_execution': 'local',
          // 缺路由、版本、ConfigRef，禁止猜测。
        }
      }),
    });
    expect(ambiguous.highlightExecution!.isAmbiguous, isTrue);
    expect(ambiguous.highlightExecution!.executionLabel, '执行快照无法判定');
    final incompleteLegacy = TaskInfo.fromJson({
      'task_mode': 'highlight',
      'params_json': jsonEncode({
        'highlight_execution': {'local': {}, 'analysis': {}, 'scoring': {}}
      }),
    });
    expect(incompleteLegacy.highlightExecution!.isAmbiguous, isTrue);

    final standard = TaskInfo.fromJson(const {'id': 1, 'params_json': '{}'});
    expect(standard.highlightExecution, isNull);
  });

  test('fake 后端：已有本地任务续跑零 resolve，且不读取全局高光配置', () async {
    final client = _FakeTaskClient(_highlightTask());
    final state = AppState(client);
    addTearDown(state.dispose);
    final task = client.createdTask;
    state.taskList = [task];
    expect(task.highlightExecution!.modelExecution, 'local');

    final status = await state.runTask(task.id);
    expect(status, 'queued');
    expect(client.runIds, [task.id]);
    expect(client.resolveCalls, 0);
    expect(client.highlightConfigCalls, 0);
    expect(state.selectedTask!.highlightExecution!.configRef.version, 3);
  });

  test('fake 后端：云端创建固定服务器 ConfigRef，续跑只传任务 ID', () async {
    final client = _FakeTaskClient(_highlightTask(execution: 'cloud', version: 12));
    final state = AppState(client);
    addTearDown(state.dispose);
    final task = await state.createTask(taskMode: 'highlight', srcDir: r'W:\fake\cloud');
    expect(task.highlightExecution!.configRef.track, 'traditional');
    expect(task.highlightExecution!.configRef.version, 12);
    expect(task.highlightExecution!.configRef.sha256, _hashB);
    expect(client.highlightConfigCalls, 1); // 新建仅读公开配置做能力预检。
    await state.runTask(task.id);
    expect(client.runIds, [task.id]);
    expect(client.resolveCalls, 0);
    expect(client.highlightConfigCalls, 1); // 续跑不重新读取当前配置。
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
  });

  testWidgets('运行页按任务快照显示本地与视觉，后续全局修改不影响续跑标识', (t) async {
    final client = _FakeTaskClient(_highlightTask(status: 'stopped', localVision: true));
    final state = AppState(client);
    addTearDown(state.dispose);
    state.taskList = [client.createdTask];
    state.selectedTaskId = client.createdTask.id;
    state.config = {'highlight_execution': 'local'};
    await _pumpRunPage(t, state);
    final label = find.byKey(const Key('run-highlight-execution'));
    expect(t.widget<Text>(label).data, contains('本地文本模型'));
    expect(t.widget<Text>(label).data, contains('本地视觉补充'));

    state.config = {'highlight_execution': 'cloud', 'model': 'changed-global'};
    state.taskList = [client.createdTask];
    await t.pump();
    expect(t.widget<Text>(label).data, contains('本地文本模型'));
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
    expect(find.text('执行快照无法判定'), findsOneWidget);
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

  test('分类中文诊断覆盖音频、转写、本地、云端授权/模型、视觉且全部脱敏', () {
    const sensitive = 'Key=sk-secret；台词=敏感正文；Base64=QUJD；raw=模型原始响应';
    final cases = [
      (highlightDiagnostic('ffmpeg audio failed $sensitive'), '音频处理失败'),
      (
        highlightDiagnostic(
          'HIGHLIGHT_PREPARATION_FAILED: all_episodes_failed $sensitive',
          execution: 'local',
        ),
        '音频处理失败',
      ),
      (highlightDiagnostic('whisper transcription failed $sensitive'), '语音转写失败'),
      (highlightDiagnostic('ollama 401 $sensitive', execution: 'local'), '本地模型调用失败'),
      (highlightDiagnostic('HTTP 401 unauthorized $sensitive', execution: 'cloud'), '云端授权失败'),
      (highlightDiagnostic('provider 500 $sensitive', execution: 'cloud'), '云端模型调用失败'),
      (highlightDiagnostic('local_vision invalid $sensitive'), '本地视觉处理失败'),
    ];
    for (final item in cases) {
      expect(item.$1, contains(item.$2));
      expect(item.$1, isNot(contains('sk-secret')));
      expect(item.$1, isNot(contains('敏感正文')));
      expect(item.$1, isNot(contains('QUJD')));
      expect(item.$1, isNot(contains('模型原始响应')));
    }
  });

  test('共享错误码 fixture 与 Go 稳定码保持相同中文分类和脱敏文案', () {
    final fixture = jsonDecode(
      File('../../testdata/highlight_error_contract.json').readAsStringSync(),
    ) as Map<String, dynamic>;
    const categories = <String, HighlightDiagnosticCategory>{
      'audio': HighlightDiagnosticCategory.audio,
      'transcription': HighlightDiagnosticCategory.transcription,
      'local_model': HighlightDiagnosticCategory.localModel,
      'cloud_authorization': HighlightDiagnosticCategory.cloudAuthorization,
      'cloud_model': HighlightDiagnosticCategory.cloudModel,
      'local_vision': HighlightDiagnosticCategory.localVision,
      'ambiguous_snapshot': HighlightDiagnosticCategory.ambiguousSnapshot,
      'configuration': HighlightDiagnosticCategory.configuration,
    };
    for (final rawCase in fixture['cases'] as List<dynamic>) {
      final item = rawCase as Map<String, dynamic>;
      final diagnostic = diagnoseHighlightError(
        '[${item['code']}] sk-live-secret 台词正文 raw model response',
        execution: item['execution'] as String,
      );
      expect(diagnostic.category, categories[item['category']], reason: item['code']);
      expect(diagnostic.message, item['user_message'], reason: item['code']);
      expect(diagnostic.message, isNot(contains('sk-live-secret')));
      expect(diagnostic.message, isNot(contains('台词正文')));
      expect(diagnostic.message, isNot(contains('raw model response')));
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
      'ollama api_key=never-show 台词=不能出现',
      '12:00:00',
    ));
    expect(toast, contains('本地模型调用失败'));
    expect(state.logs.last.text, contains('本地模型调用失败'));
    expect(state.logs.last.text, isNot(contains('never-show')));
    expect(state.logs.last.text, isNot(contains('不能出现')));
    state.handleEvent(EngineEvent(
      'log', 'error', 999, 0, 'ollama api_key=version-id-secret', '12:00:02'));
    expect(state.logs.last.text, contains('本地模型调用失败'));
    expect(state.logs.last.text, isNot(contains('version-id-secret')));
    state.tasks[999] = TaskState(999);
    state.handleEvent(EngineEvent(
      'task_done', '', 999, 0, 'ollama failed api_key=done-secret', '12:00:03'));
    expect(state.logs.last.text, contains('本地模型调用失败'));
    expect(state.logs.last.text, isNot(contains('done-secret')));

    final ordinary = TaskInfo.fromJson(const {'id': 2, 'status': 'running'});
    state.taskList = [ordinary];
    state.selectedTaskId = ordinary.id;
    state.runningTaskId = ordinary.id;
    state.handleEvent(EngineEvent('error', 'error', 2, 0, 'ordinary-detail', '12:00:01'));
    expect(toast, 'ordinary-detail');
    expect(state.logs.last.text, contains('ordinary-detail'));
  });
}
