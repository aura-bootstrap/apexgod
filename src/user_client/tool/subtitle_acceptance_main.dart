import 'dart:async';
import 'dart:convert';
import 'dart:developer' as developer;

import 'package:crypto/crypto.dart';
import 'package:flutter/gestures.dart';
import 'package:flutter/material.dart';
import 'package:flutter/scheduler.dart';

import 'package:fengshen_user_client/cardkey.dart';
import 'package:fengshen_user_client/modes/traditional/app_state.dart';
import 'package:fengshen_user_client/modes/traditional/engine_client.dart';
import 'package:fengshen_user_client/modes/traditional/models.dart';
import 'package:fengshen_user_client/modes/traditional/pages/config_page.dart';
import 'package:fengshen_user_client/modes/traditional/pages/run_page.dart';
import 'package:fengshen_user_client/modes/traditional/widgets/task_wizard_dialog.dart';
import 'package:fengshen_user_client/theme.dart';

/// 字幕重制真实窗口验收入口。
///
/// 不初始化正式 Root、不启动引擎，也不调用 AppState.init。字幕全局配置页和运行页
/// 均复用生产组件；所有引擎接口、任务创建、产物存在性与打开路径能力在此进程内隔离。
typedef _SceneDriver = Future<Map<String, Object?>> Function(String scene);

_SceneDriver? _sceneDriver;

void main() {
  WidgetsFlutterBinding.ensureInitialized();
  developer.registerExtension('ext.subtitle.acceptance', (_, parameters) async {
    try {
      final driver = _sceneDriver;
      if (driver == null) throw StateError('验收入口尚未就绪');
      final result = await driver(parameters['scene'] ?? '');
      return developer.ServiceExtensionResponse.result(jsonEncode(result));
    } catch (error) {
      return developer.ServiceExtensionResponse.error(
        developer.ServiceExtensionResponse.extensionError,
        error.toString(),
      );
    }
  });
  runApp(const SubtitleAcceptanceApp());
}

Future<void> _nextFrame() async {
  final frame = Completer<void>();
  SchedulerBinding.instance.addPostFrameCallback((_) => frame.complete());
  SchedulerBinding.instance.scheduleFrame();
  await frame.future;
}

Future<void> _settle() async {
  await Future<void>.delayed(const Duration(milliseconds: 80));
  await _nextFrame();
  await _nextFrame();
}

List<Element> _elements() {
  final result = <Element>[];
  final root = WidgetsBinding.instance.rootElement;
  if (root == null) return result;
  void visit(Element element) {
    result.add(element);
    element.visitChildren(visit);
  }

  visit(root);
  return result;
}

RenderBox _boxFor(Element element) {
  RenderBox? found;
  void visit(Element candidate) {
    if (found != null) return;
    final render = candidate.renderObject;
    if (render is RenderBox && render.attached && render.hasSize) {
      found = render;
      return;
    }
    candidate.visitChildren(visit);
  }

  visit(element);
  final box = found;
  if (box == null) throw StateError('验收控件尚未布局');
  return box;
}

Element _text(String value) {
  final matches = _elements().where(
    (element) => element.widget is Text && (element.widget as Text).data == value,
  );
  if (matches.isEmpty) throw StateError('找不到验收文字 $value');
  return matches.last;
}

bool _hasText(String value) => _elements().any(
      (element) => element.widget is Text && (element.widget as Text).data == value,
    );

Future<void> _waitForText(String value) async {
  for (var attempt = 0; attempt < 120; attempt++) {
    if (_hasText(value)) {
      await _settle();
      return;
    }
    await Future<void>.delayed(const Duration(milliseconds: 25));
    await _nextFrame();
  }
  throw StateError('等待验收文字超时 $value');
}

Future<void> _tapText(String value) async {
  final element = _text(value);
  await Scrollable.ensureVisible(
    element,
    duration: const Duration(milliseconds: 160),
    alignment: 0.5,
  );
  await _settle();
  final box = _boxFor(element);
  final position = box.localToGlobal(box.size.center(Offset.zero));
  const pointer = 71;
  GestureBinding.instance.handlePointerEvent(PointerDownEvent(
    pointer: pointer,
    kind: PointerDeviceKind.touch,
    position: position,
    buttons: kPrimaryButton,
  ));
  await Future<void>.delayed(const Duration(milliseconds: 30));
  GestureBinding.instance.handlePointerEvent(const PointerUpEvent(
    pointer: pointer,
    kind: PointerDeviceKind.touch,
  ).copyWith(position: position));
  await _settle();
}

void _setEditable(int index, String value) {
  final fields = _elements()
      .where((element) => element.widget is EditableText)
      .map((element) => element.widget as EditableText)
      .toList();
  if (index < 0 || index >= fields.length) throw StateError('输入框 $index 不存在');
  final field = fields[index];
  field.controller.value = TextEditingValue(
    text: value,
    selection: TextSelection.collapsed(offset: value.length),
  );
  field.onChanged?.call(value);
}

Future<void> _scrollToEnd() async {
  ScrollableState? target;
  for (final element in _elements()) {
    if (element is StatefulElement && element.state is ScrollableState) {
      final state = element.state as ScrollableState;
      if (state.position.maxScrollExtent > 0) target = state;
    }
  }
  target?.position.jumpTo(target.position.maxScrollExtent);
  await _settle();
}

Future<void> _scrollToStart() async {
  ScrollableState? target;
  for (final element in _elements()) {
    if (element is StatefulElement && element.state is ScrollableState) {
      final state = element.state as ScrollableState;
      if (state.position.maxScrollExtent > 0) target = state;
    }
  }
  target?.position.jumpTo(0);
  await _settle();
}

const _activeCardkey = CardkeyStatus(
  true,
  'ABCD-****-****-NPQR',
  '0123-4567-89AB-CDEF',
  0,
  1893456000,
  4,
  'active',
);

const _longFont = 'SourceHanSerifCN-Regular.ttf';
const _testSourceDir = r'W:\subtitle-acceptance\materials';
const _testOutputDir = r'W:\subtitle-acceptance\outputs';

Map<String, dynamic> _policyJson() {
  final policy = <String, dynamic>{
    'schema': 1,
    'export_duration_seconds': <String, dynamic>{
      'min': 3,
      'max': 60,
      'default': 60,
    },
  };
  return <String, dynamic>{
    'policy': policy,
    'policy_ref': <String, dynamic>{
      'kind': 'highlight_export',
      'version': 1,
      'sha256': sha256.convert(utf8.encode(jsonEncode(policy))).toString(),
    },
  };
}

/// 仅提供配置页、隔离创建和运行页会触达的内存响应，任何方法都不访问正式服务。
class _AcceptanceEngineClient extends EngineClient {
  @override
  Future<void> start(String engineExe, {String appVersion = ''}) async {
    throw StateError('字幕验收隔离：禁止启动引擎');
  }

  final putBodies = <Map<String, dynamic>>[];
  final createBodies = <Map<String, dynamic>>[];
  Map<String, dynamic> _config = <String, dynamic>{'versions_per_process': 2};

  @override
  Future<Map<String, dynamic>> getConfig() async =>
      jsonDecode(jsonEncode(_config)) as Map<String, dynamic>;

  @override
  Future<void> putConfig(Map<String, dynamic> cfg) async {
    final body = jsonDecode(jsonEncode(cfg)) as Map<String, dynamic>;
    putBodies.add(body);
    _config = body;
  }

  @override
  Future<CardkeyStatus> cardkeyStatus() async => _activeCardkey;

  @override
  Future<CardkeyStatus> cardkeyReconcile() async => _activeCardkey;

  @override
  Future<HighlightExportPolicyResponse> highlightExportPolicy() async =>
      HighlightExportPolicyResponse.fromJson(_policyJson());

  @override
  Future<Map<String, dynamic>> smartScan(String dir) async =>
      <String, dynamic>{
        'candidates': <Map<String, dynamic>>[
          <String, dynamic>{
            'name': '字幕验收剧集',
            'regex': r'^第(\d+)集\.mp4$',
            'count': 2,
            'first': 1,
            'last': 2,
            'size_bytes': 2 * 1024 * 1024,
            'samples': <String>['第1集.mp4', '第2集.mp4'],
          },
        ],
      };

  @override
  Future<List<Map<String, dynamic>>> scanFiles(String dir) async =>
      <Map<String, dynamic>>[
        <String, dynamic>{
          'name': '第1集.mp4',
          'path': r'W:\subtitle-acceptance\materials\第1集.mp4',
          'size': 1024 * 1024,
        },
        <String, dynamic>{
          'name': '第2集.mp4',
          'path': r'W:\subtitle-acceptance\materials\第2集.mp4',
          'size': 1024 * 1024,
        },
      ];

  @override
  Future<Map<String, dynamic>> ffmpegStatus() async => <String, dynamic>{
        'ready': true,
        'phase': 'ready',
        'source': '验收隔离',
        'pct': 1.0,
      };

  @override
  Future<Map<String, dynamic>> runState() async => <String, dynamic>{
        'running': false,
        'task_id': 0,
        'queued': 0,
        'done': 0,
        'total': 0,
      };

  @override
  Future<TaskWindow> tasks({
    int beforeId = 0,
    int afterId = 0,
    int limit = 100,
  }) async =>
      const TaskWindow(<TaskInfo>[], 0, false, false);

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
    final body = <String, dynamic>{
      'task_mode': taskMode,
      'name': name,
      'src_dir': srcDir,
      'episode_regex': episodeRegex,
      'episode_files': episodeFiles,
      'master_file': masterFile,
      'out_dir': outDir,
      'target': target,
      'run_now': runNow,
      'model_execution': modelExecution,
      if (exportDurationSec != null) 'export_duration_sec': exportDurationSec,
      if (exportPolicyRef != null) 'export_policy_ref': exportPolicyRef.toJson(),
    };
    createBodies.add(body);
    return TaskInfo.fromJson(<String, dynamic>{
      'id': 200 + createBodies.length,
      'name': name,
      'src_dir': srcDir,
      'out_dir': outDir,
      'status': runNow ? 'running' : 'created',
      'target': target,
      'params_json': '{}',
    });
  }

  @override
  Future<String> runTask(int id) async => 'isolated';

  @override
  Future<void> stop() async {}

  @override
  Future<void> stopTask(int id) async {}

  @override
  Future<void> deleteTask(int id) async {}
}

/// 运行页按钮保持真实可用状态，但续跑/暂停只记录，不推进状态、不启动轮询。
class _AcceptanceAppState extends AppState {
  _AcceptanceAppState(super.client);

  final runRequests = <int>[];
  int stopRequests = 0;

  @override
  Future<String> runTask(int id) async {
    runRequests.add(id);
    return 'isolated';
  }

  @override
  Future<void> stopRun() async {
    stopRequests++;
  }
}

enum _RunScene {
  versionStages(
    '06-run-version-stages',
    '两个版本展示不同的真实 stage_progress 字段',
  ),
  partialArtifacts(
    '07-run-partial-artifacts',
    'remaster partial 1/2；MP4/SRT/报告存在，ASS 缺失',
  ),
  zeroOutputError(
    '08-run-zero-output-error',
    'remaster partial 0 产出按失败处理，并保留续跑入口',
  ),
  removeArtifacts(
    '09-run-remove-artifacts',
    'remove partial 有输出；仅成片与报告，无 SRT/ASS',
  );

  const _RunScene(this.id, this.description);

  final String id;
  final String description;
}

class SubtitleAcceptanceApp extends StatefulWidget {
  const SubtitleAcceptanceApp({super.key});

  @override
  State<SubtitleAcceptanceApp> createState() =>
      _SubtitleAcceptanceAppState();
}

class _SubtitleAcceptanceAppState extends State<SubtitleAcceptanceApp> {
  final _navigatorKey = GlobalKey<NavigatorState>();
  final _messengerKey = GlobalKey<ScaffoldMessengerState>();
  final _openedPaths = <String>[];
  late final _AcceptanceAppState _configState;
  late final Map<_RunScene, _AcceptanceAppState> _runStates;
  _RunScene? _selectedScene;
  String? _selectedConfigScene;
  String _configStatus = '尚未保存全局字幕配置；所有创建都在此进程内隔离记录。';

  @override
  void initState() {
    super.initState();
    _sceneDriver = _driveScene;
    _configState = _newState(_RunScene.versionStages, includeRunFixture: false);
    _runStates = <_RunScene, _AcceptanceAppState>{
      for (final scene in _RunScene.values) scene: _newState(scene),
    };
  }

  @override
  void dispose() {
    if (_sceneDriver == _driveScene) _sceneDriver = null;
    _configState.dispose();
    unawaited(_configState.client.dispose());
    for (final state in _runStates.values) {
      state.dispose();
      unawaited(state.client.dispose());
    }
    super.dispose();
  }

  _AcceptanceAppState _newState(
    _RunScene scene, {
    bool includeRunFixture = true,
  }) {
    final state = _AcceptanceAppState(_AcceptanceEngineClient());
    state.config = <String, dynamic>{'versions_per_process': 2};
    state.cardkey = _activeCardkey;
    state.ffmpegReady = true;
    state.ffmpegPhase = 'ready';
    state.ffmpegSource = '验收隔离';
    state.ffmpegInfo = 'ffmpeg 就绪(验收隔离)';
    state.engineConnected = true;
    if (!includeRunFixture) return state;

    final task = switch (scene) {
      _RunScene.versionStages => _task(
          id: 106,
          name: '字幕阶段独立进度',
          status: 'running',
          target: 2,
          done: 0,
          subtitle: const SubtitleTaskOptions(
            mode: 'remaster',
            conversion: 's2t',
            rewrite: true,
            overrideFont: true,
            fontFile: _longFont,
          ),
        ),
      _RunScene.partialArtifacts => _task(
          id: 107,
          name: '重制字幕部分交付',
          status: 'partial',
          target: 2,
          done: 1,
          failed: 1,
          subtitle: const SubtitleTaskOptions(
            mode: 'remaster',
            conversion: 's2t',
            rewrite: true,
            overrideFont: true,
            fontFile: 'TaskFont.otf',
          ),
        ),
      _RunScene.zeroOutputError => _task(
          id: 108,
          name: '重制字幕零产出失败',
          status: 'partial',
          target: 2,
          done: 0,
          failed: 2,
          subtitle: const SubtitleTaskOptions(
            mode: 'remaster',
            conversion: 't2s',
            rewrite: true,
          ),
        ),
      _RunScene.removeArtifacts => _task(
          id: 109,
          name: '仅去字幕部分交付',
          status: 'partial',
          target: 2,
          done: 1,
          failed: 1,
          subtitle: const SubtitleTaskOptions(mode: 'remove'),
        ),
    };
    state.taskList = <TaskInfo>[task];
    state.selectedTaskId = task.id;
    state.targetTotal = task.target;
    state.doneCount = task.done;
    state.failCount = task.failed;

    switch (scene) {
      case _RunScene.versionStages:
        state.running = true;
        state.runningTaskId = task.id;
        state.stage = '出片';
        state.versionWorkers = 2;
        _addVersionStages(state);
      case _RunScene.partialArtifacts:
        state.stage = '字幕微改';
      case _RunScene.zeroOutputError:
        state.stage = '字幕微改';
        state.tasks[1] = TaskState(1)
          ..status = 'failed'
          ..pct = 1
          ..msg = '字幕微改失败：请检查文本模型配置与网络；敏感内容已隐藏。';
        state.logs.add(const LogLine(
          '12:00:03',
          '版本 1: 字幕微改失败：请检查文本模型配置与网络；敏感内容已隐藏。',
          LogKind.err,
        ));
      case _RunScene.removeArtifacts:
        state.stage = '字幕清理';
    }
    return state;
  }

  TaskInfo _task({
    required int id,
    required String name,
    required String status,
    required int target,
    required int done,
    int failed = 0,
    required SubtitleTaskOptions subtitle,
  }) =>
      TaskInfo.fromJson(<String, dynamic>{
        'id': id,
        'name': name,
        'src_dir': _testSourceDir,
        'out_dir': _testOutputDir,
        'out_name': '{prefix}-{task}-{seq:03d}.mp4',
        'status': status,
        'target': target,
        'done': done,
        'failed': failed,
        'params_json': jsonEncode(<String, dynamic>{
          'subtitle': subtitle.toJson(),
        }),
      });

  void _addVersionStages(_AcceptanceAppState state) {
    // ignore: invalid_use_of_visible_for_testing_member
    state.handleEvent(EngineEvent('task_start', '', 1, 0, '', '12:00:00'));
    // ignore: invalid_use_of_visible_for_testing_member
    state.handleEvent(EngineEvent('task_start', '', 2, 0, '', '12:00:00'));
    // ignore: invalid_use_of_visible_for_testing_member
    state.handleEvent(EngineEvent.fromJson(<String, dynamic>{
      'type': 'stage_progress',
      'taskId': 1,
      'pct': 0.2,
      'msg': '检测硬字幕',
      'ts': '12:00:01',
      'stageId': 'subtitle_detect',
      'stagePct': 0.5,
      'framesDone': 12,
      'framesTotal': 30,
      'eventsDone': 4,
      'eventsTotal': 8,
      'cuesDone': 6,
      'cuesTotal': 12,
      'segmentIndex': 1,
      'segmentCount': 3,
      'cacheHit': true,
    }));
    // ignore: invalid_use_of_visible_for_testing_member
    state.handleEvent(EngineEvent.fromJson(<String, dynamic>{
      'type': 'stage_progress',
      'taskId': 2,
      'pct': 0.4,
      'msg': '台词文本处理',
      'ts': '12:00:02',
      'stageId': 'subtitle_text',
      'stagePct': 0.25,
      'cuesDone': 8,
      'cuesTotal': 20,
      'cacheHit': false,
    }));
  }

  bool _fileExists(_RunScene scene, String path) {
    final video = path.endsWith('.mp4');
    final srt = path.endsWith('.srt');
    final report = path.endsWith('.subtitle-report.json');
    return switch (scene) {
      _RunScene.partialArtifacts => video || srt || report,
      _RunScene.removeArtifacts => video || report,
      _RunScene.versionStages || _RunScene.zeroOutputError => false,
    };
  }

  Future<void> _recordPath(String path) async {
    _openedPaths.add(path);
    _messengerKey.currentState
      ?..hideCurrentSnackBar()
      ..showSnackBar(SnackBar(
        content: Text('验收隔离：仅记录，未打开文件\n$path'),
        duration: const Duration(seconds: 2),
      ));
  }

  Future<Map<String, dynamic>> _saveAndCreate([
    Map<String, Object?> expectedValues = const <String, Object?>{},
  ]) async {
    final current = _configState.config['subtitle'];
    final subtitle = current is Map
        ? current.cast<String, dynamic>()
        : <String, dynamic>{};
    await _configState.mergeConfigAndSave(<String, dynamic>{
      'subtitle': subtitle,
    });
    if (_configState.savePhase != SavePhase.saved) {
      throw StateError('全局字幕配置保存失败：${_configState.saveError}');
    }
    final client = _configState.client as _AcceptanceEngineClient;
    if (client.putBodies.isEmpty) throw StateError('全局字幕配置未先落盘');
    final saved = client.putBodies.last;
    final savedSubtitle = saved['subtitle'];
    if (savedSubtitle is! Map ||
        savedSubtitle.length != 3 ||
        !savedSubtitle.containsKey('processing') ||
        !savedSubtitle.containsKey('text') ||
        !savedSubtitle.containsKey('style')) {
      throw StateError('用户版只能保存 processing/text/style 三个字幕子块');
    }
    for (final entry in expectedValues.entries) {
      if (getPath(saved, entry.key) != entry.value) {
        throw StateError(
          '字幕保存值漂移：${entry.key}=${getPath(saved, entry.key)}，'
          '预期 ${entry.value}',
        );
      }
    }
    await _configState.createTask(
      name: '字幕验收任务',
      srcDir: _testSourceDir,
      outDir: _testOutputDir,
      target: 2,
    );
    final body = client.createBodies.last;
    if (body.containsKey('subtitle')) {
      throw StateError('新建任务请求不得包含 subtitle');
    }
    if (mounted) {
      setState(() {
        _configStatus = '全局字幕五叶已保存；随后创建任务 ${client.createBodies.length} 个，'
            '最新创建请求不含 subtitle；未启动正式引擎。';
      });
    }
    await _settle();
    return body;
  }

  Future<void> _showConfigScene(String scene) async {
    while (_navigatorKey.currentState?.canPop() ?? false) {
      _navigatorKey.currentState!.pop();
    }
    await _settle();
    if (_configState.config['subtitle'] is! Map) {
      _configState.editManyConfig(const <String, Object?>{
        'subtitle.processing.mode': 'off',
        'subtitle.text.conversion': 'none',
        'subtitle.text.rewrite': false,
        'subtitle.style.override_font': false,
        'subtitle.style.font_file': SubtitleTaskOptions.defaultFontFile,
      });
    }
    setState(() {
      _selectedScene = null;
      _selectedConfigScene = scene;
    });
    await _settle();
  }

  Future<Map<String, dynamic>> _driveConfigScene(String scene) async {
    final values = switch (scene) {
      '01-config-off' => <String, Object?>{
          'subtitle.processing.mode': 'off',
          'subtitle.text.conversion': 'none',
          'subtitle.text.rewrite': false,
          'subtitle.style.override_font': false,
          'subtitle.style.font_file': SubtitleTaskOptions.defaultFontFile,
        },
      '02-config-remove-disabled' => <String, Object?>{
          'subtitle.processing.mode': 'remove',
          'subtitle.text.conversion': 'none',
          'subtitle.text.rewrite': false,
          'subtitle.style.override_font': false,
          'subtitle.style.font_file': SubtitleTaskOptions.defaultFontFile,
        },
      '03-config-remaster-long-font' ||
      '05-config-create-wire' => <String, Object?>{
          'subtitle.processing.mode': 'remaster',
          'subtitle.text.conversion': 's2t',
          'subtitle.text.rewrite': true,
          'subtitle.style.override_font': true,
          'subtitle.style.font_file': _longFont,
        },
      '04-config-font-dependency' => <String, Object?>{
          'subtitle.processing.mode': 'remaster',
          'subtitle.text.conversion': 't2s',
          'subtitle.text.rewrite': true,
          'subtitle.style.override_font': false,
          'subtitle.style.font_file': SubtitleTaskOptions.defaultFontFile,
        },
      _ => throw StateError('未知字幕配置场景 $scene'),
    };
    await _showConfigScene(scene);
    _configState.editManyConfig(values);
    return _saveAndCreate(values);
  }

  Future<Map<String, dynamic>?> _driveWizard({required bool create}) async {
    await _showConfigScene('10-wizard-summary');
    _configState.editManyConfig(const <String, Object?>{
      'subtitle.processing.mode': 'remaster',
      'subtitle.text.conversion': 's2t',
      'subtitle.text.rewrite': true,
      'subtitle.style.override_font': true,
      'subtitle.style.font_file': _longFont,
    });
    final subtitle = (_configState.config['subtitle'] as Map).cast<String, dynamic>();
    await _configState.mergeConfigAndSave(<String, dynamic>{'subtitle': subtitle});
    if (_configState.savePhase != SavePhase.saved) {
      throw StateError('全局字幕配置保存失败：${_configState.saveError}');
    }
    if (!mounted) return null;
    final hostContext = _navigatorKey.currentState?.overlay?.context;
    if (hostContext == null || !hostContext.mounted) {
      throw StateError('验收入口尚未就绪');
    }
    final client = _configState.client as _AcceptanceEngineClient;
    final dialog = showTaskWizard(hostContext, _configState, onSubmit: (result) async {
      await _configState.createTask(
        taskMode: result.taskMode,
        name: result.name,
        srcDir: result.srcDir,
        episodeRegex: result.episodeRegex,
        episodeFiles: result.episodeFiles,
        masterFile: result.masterFile,
        outDir: result.outDir,
        target: result.target,
        runNow: result.runNow,
        modelExecution: result.modelExecution,
        exportDurationSec: result.exportDurationSec,
        exportPolicyRef: result.exportPolicyRef,
      );
    });
    await _waitForText('下一步');
    _setEditable(0, _testSourceDir);
    await _settle();
    await _tapText('下一步');
    await _tapText('自动识别');
    await _waitForText('使用这部剧');
    await _tapText('使用这部剧');
    await _tapText('下一步');
    _setEditable(0, '字幕验收任务');
    _setEditable(1, _testOutputDir);
    _setEditable(2, '2');
    await _settle();
    await _tapText('下一步');
    await _waitForText('确认任务信息,选择创建方式:');
    if (!create) {
      unawaited(dialog);
      return null;
    }
    await _tapText('暂不运行,仅创建');
    await dialog;
    final body = client.createBodies.last;
    if (body.containsKey('subtitle')) {
      throw StateError('新建任务请求不得包含 subtitle');
    }
    if (mounted) {
      setState(() {
        _configStatus = '真实四步向导已创建任务；全局五叶先保存，创建请求不含 subtitle。';
      });
    }
    await _settle();
    return body;
  }

  Future<Map<String, Object?>> _driveScene(String requestedScene) async {
    final scrollToEnd = requestedScene.endsWith(':bottom');
    final scrollToStart = requestedScene.endsWith(':top');
    final scene = requestedScene.replaceFirst(RegExp(r':(bottom|top)$'), '');
    Map<String, dynamic>? createBody;
    switch (scene) {
      case '01-config-off':
      case '02-config-remove-disabled':
      case '03-config-remaster-long-font':
      case '04-config-font-dependency':
      case '05-config-create-wire':
        createBody = await _driveConfigScene(scene);
      case '10-wizard-summary':
        await _driveWizard(create: false);
      case '11-wizard-create':
        createBody = await _driveWizard(create: true);
      case '06-run-version-stages':
      case '07-run-partial-artifacts':
      case '08-run-zero-output-error':
      case '09-run-remove-artifacts':
        final selected = _RunScene.values.where((item) => item.id == scene);
        if (selected.isEmpty) throw StateError('未知运行场景 $scene');
        setState(() {
          _selectedConfigScene = null;
          _selectedScene = selected.single;
        });
        await _settle();
      default:
        throw StateError('未知用户版验收场景 $scene');
    }
    if (scrollToEnd) await _scrollToEnd();
    if (scrollToStart) await _scrollToStart();
    return <String, Object?>{
      'ok': true,
      'scene': scene,
      'scrollToEnd': scrollToEnd,
      'scrollToStart': scrollToStart,
      if (createBody != null) 'createBody': createBody,
      if (createBody != null) 'createHasSubtitle': createBody.containsKey('subtitle'),
    };
  }

  @override
  Widget build(BuildContext context) {
    final scene = _selectedScene;
    final configScene = _selectedConfigScene;
    return MaterialApp(
      title: '字幕重制真实窗口验收',
      debugShowCheckedModeBanner: false,
      navigatorKey: _navigatorKey,
      scaffoldMessengerKey: _messengerKey,
      theme: buildAppTheme(),
      home: Scaffold(
        appBar: AppBar(
          leading: scene == null && configScene == null
              ? null
              : IconButton(
                  tooltip: '返回验收入口',
                  onPressed: () => setState(() {
                    _selectedScene = null;
                    _selectedConfigScene = null;
                  }),
                  icon: const Icon(Icons.arrow_back),
                ),
          title: Text(scene?.id ?? configScene ?? '字幕重制真实窗口验收'),
        ),
        body: configScene != null
            ? _buildConfigScene()
            : scene == null
                ? Builder(builder: _buildHome)
                : _buildRunScene(scene),
      ),
    );
  }

  Widget _buildHome(BuildContext context) {
    return ListView(
      padding: const EdgeInsets.all(32),
      children: [
        Text(
          'Subtitle Remaster · Profile 验收入口',
          style: Theme.of(context).textTheme.headlineSmall,
        ),
        const SizedBox(height: 10),
        const Text(
          '复用真实字幕全局配置页与运行页；先保存全局五叶，再在隔离内创建不含 subtitle 的任务。',
        ),
        const SizedBox(height: 8),
        const Text(
          '配置保存与任务创建只写入内存响应，不访问正式服务、不启动引擎；历史运行快照仍只读展示。',
        ),
        const SizedBox(height: 20),
        FilledButton.icon(
          onPressed: () => _showConfigScene('01-config-off'),
          icon: const Icon(Icons.subtitles_outlined),
          label: const Text('01–05｜打开真实字幕全局配置页'),
        ),
        const SizedBox(height: 8),
        Text(_configStatus),
        Text('已记录隔离创建 ${(_configState.client as _AcceptanceEngineClient).createBodies.length} 次。'),
        const Divider(height: 36),
        for (final scene in _RunScene.values) ...[
          OutlinedButton(
            onPressed: () => setState(() {
              _selectedConfigScene = null;
              _selectedScene = scene;
            }),
            child: Align(
              alignment: Alignment.centerLeft,
              child: Text('${scene.id}｜${scene.description}'),
            ),
          ),
          const SizedBox(height: 10),
        ],
        const SizedBox(height: 8),
        Text('已记录打开路径 ${_openedPaths.length} 条；从未调用系统打开器。'),
      ],
    );
  }

  Widget _buildConfigScene() {
    final page = configPages.singleWhere((item) => item.navId == 'subtitle');
    return Column(children: [
      Expanded(
        child: AnimatedBuilder(
          animation: _configState,
          builder: (context, _) => ConfigPageView(state: _configState, page: page),
        ),
      ),
      Padding(
        padding: const EdgeInsets.fromLTRB(24, 8, 24, 16),
        child: Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
          Text(_configStatus),
          const SizedBox(height: 8),
          FilledButton.icon(
            onPressed: _saveAndCreate,
            icon: const Icon(Icons.save_outlined),
            label: const Text('保存全局字幕配置并创建无 subtitle 隔离任务'),
          ),
        ]),
      ),
    ]);
  }

  Widget _buildRunScene(_RunScene scene) {
    return RunPage(
      state: _runStates[scene]!,
      pathOpener: _recordPath,
      fileExists: (path) => _fileExists(scene, path),
    );
  }
}
