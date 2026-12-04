import 'dart:async';
import 'dart:convert';
import 'dart:developer' as developer;

import 'package:crypto/crypto.dart';
import 'package:flutter/material.dart';
import 'package:flutter/scheduler.dart';

import 'package:fengshen_user_client/cardkey.dart';
import 'package:fengshen_user_client/modes/traditional/app_state.dart';
import 'package:fengshen_user_client/modes/traditional/engine_client.dart';
import 'package:fengshen_user_client/modes/traditional/models.dart';
import 'package:fengshen_user_client/modes/traditional/pages/run_page.dart';
import 'package:fengshen_user_client/modes/traditional/widgets/task_wizard_dialog.dart';
import 'package:fengshen_user_client/theme.dart';

/// 字幕重制真实窗口验收入口。
///
/// 不初始化正式 Root、不启动引擎，也不调用 AppState.init。任务向导和运行页
/// 均复用生产组件；所有引擎接口、产物存在性与打开路径能力在此进程内隔离。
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

Element _keyed(String key) {
  final matches = _elements().where((element) => element.widget.key == Key(key));
  if (matches.isEmpty) throw StateError('找不到验收控件 $key');
  return matches.last;
}

Element _text(String value) {
  final matches = _elements().where(
    (element) => element.widget is Text && (element.widget as Text).data == value,
  );
  if (matches.isEmpty) throw StateError('找不到验收文字 $value');
  return matches.last;
}

bool _invoke(Element element) {
  final widget = element.widget;
  if (widget is SwitchListTile) {
    widget.onChanged?.call(!widget.value);
    return widget.onChanged != null;
  }
  if (widget is ButtonStyleButton) {
    widget.onPressed?.call();
    return widget.onPressed != null;
  }
  if (widget is InkResponse) {
    widget.onTap?.call();
    return widget.onTap != null;
  }
  if (widget is GestureDetector) {
    widget.onTap?.call();
    return widget.onTap != null;
  }
  return false;
}

Future<void> _tapElement(Element element) async {
  if (_invoke(element)) {
    await _settle();
    return;
  }
  Element? activated;
  bool ancestor(Element candidate) {
    if (activated != null) return false;
    if (_invoke(candidate)) {
      activated = candidate;
      return false;
    }
    return true;
  }

  element.visitAncestorElements(ancestor);
  if (activated == null) {
    void descendant(Element candidate) {
      if (activated != null) return;
      if (_invoke(candidate)) {
        activated = candidate;
        return;
      }
      candidate.visitChildren(descendant);
    }

    element.visitChildren(descendant);
  }
  if (activated == null) throw StateError('验收控件不可激活');
  await _settle();
}

Future<void> _tapText(String value) async {
  try {
    await _tapElement(_text(value));
  } catch (error) {
    throw StateError('点击「$value」失败：$error');
  }
}

Future<void> _tapKey(String key) async {
  try {
    await _tapElement(_keyed(key));
  } catch (error) {
    throw StateError('点击控件「$key」失败：$error');
  }
}

void _setEditable(int index, String value) {
  final fields = _elements()
      .where((element) => element.widget is EditableText)
      .map((element) => element.widget as EditableText)
      .toList();
  if (index >= fields.length) throw StateError('输入框 $index 不存在');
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

const _longFont =
    'NotoSansCJK-Very-Long-Font-Name-For-Subtitle-Remaster-Acceptance.ttc';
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

/// 仅提供向导和运行页会触达的内存响应，任何方法都不访问正式服务。
class _AcceptanceEngineClient extends EngineClient {
  @override
  Future<void> start(String engineExe, {String appVersion = ''}) async {
    throw StateError('字幕验收隔离：禁止启动引擎');
  }

  bool omitDefaultFont = false;

  @override
  Future<List<String>> fonts() async => [
        if (!omitDefaultFont) SubtitleTaskOptions.defaultFontFile,
        'TaskFont.otf',
        _longFont,
      ];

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
    SubtitleTaskOptions? subtitle,
  }) async {
    throw StateError('字幕验收隔离：禁止创建任务');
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
  final _messengerKey = GlobalKey<ScaffoldMessengerState>();
  final _openedPaths = <String>[];
  final _wizardSubmissions = <TaskWizardResult>[];
  late final _AcceptanceAppState _wizardState;
  late final Map<_RunScene, _AcceptanceAppState> _runStates;
  _RunScene? _selectedScene;
  String _wizardStatus = '尚未打开向导；所有提交都会被隔离拦截。';

  @override
  void initState() {
    super.initState();
    _sceneDriver = _driveScene;
    _wizardState = _newState(_RunScene.versionStages, includeRunFixture: false);
    _runStates = <_RunScene, _AcceptanceAppState>{
      for (final scene in _RunScene.values) scene: _newState(scene),
    };
  }

  @override
  void dispose() {
    if (_sceneDriver == _driveScene) _sceneDriver = null;
    _wizardState.dispose();
    unawaited(_wizardState.client.dispose());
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

  Future<void> _recordWizardSubmission(TaskWizardResult result) async {
    _wizardSubmissions.add(result);
  }

  Future<void> _openWizard(BuildContext context) async {
    await _wizardState.refreshCardkey(reconcile: true);
    if (!context.mounted || !_wizardState.cardkey.isActive) return;
    final result = await showTaskWizard(
      context,
      _wizardState,
      onSubmit: _recordWizardSubmission,
    );
    if (!mounted) return;
    setState(() {
      _wizardStatus = result == null
          ? '向导已取消；未创建任务、未启动引擎。'
          : '已隔离记录${result.runNow ? '立即运行' : '仅创建'}提交：'
              '${result.subtitle.modeLabel} / ${result.subtitle.fontLabel}；'
              '未创建任务、未启动引擎。';
    });
  }

  Future<void> _startWizard({bool omitDefaultFont = false}) async {
    if (_elements().any(
      (element) => element.widget is Text &&
          (element.widget as Text).data == '创建任务',
    )) {
      await _tapText('取消');
    }
    setState(() => _selectedScene = null);
    await _settle();
    (_wizardState.client as _AcceptanceEngineClient).omitDefaultFont =
        omitDefaultFont;
    await _tapText('01–05｜打开真实 TaskWizardDialog（字幕向导）');
  }

  Future<void> _reachSubtitleStep() async {
    _setEditable(0, _testSourceDir);
    await _settle();
    await _tapText('下一步');
    await _tapText('自动识别');
    await _tapText('使用这部剧');
    await _tapText('下一步');
    _setEditable(0, '字幕验收任务');
    _setEditable(1, _testOutputDir);
    _setEditable(2, '2');
    await _settle();
    await _tapText('下一步');
  }

  Future<void> _configureLongFont() async {
    await _tapText('重做字幕');
    await _tapKey('subtitle-conversion');
    await _tapText('简体转繁体');
    await _tapKey('subtitle-rewrite');
    await _tapKey('subtitle-override-font');
    await _tapKey('subtitle-font');
    await _tapText(_longFont);
  }

  Future<Map<String, Object?>> _driveScene(String requestedScene) async {
    final scrollToEnd = requestedScene.endsWith(':bottom');
    final scrollToStart = requestedScene.endsWith(':top');
    final scene = requestedScene.replaceFirst(RegExp(r':(bottom|top)$'), '');
    switch (scene) {
      case '01-wizard-off':
        await _startWizard();
        await _reachSubtitleStep();
      case '02-wizard-remove-disabled':
        await _startWizard();
        await _reachSubtitleStep();
        await _tapText('仅去字幕');
      case '03-wizard-remaster-long-font':
      case '05-wizard-summary':
        await _startWizard();
        await _reachSubtitleStep();
        await _configureLongFont();
        if (scene == '05-wizard-summary') await _tapText('下一步');
      case '04-wizard-font-missing':
        await _startWizard(omitDefaultFont: true);
        await _reachSubtitleStep();
        await _tapText('重做字幕');
        await _tapKey('subtitle-override-font');
      case '06-run-version-stages':
      case '07-run-partial-artifacts':
      case '08-run-zero-output-error':
      case '09-run-remove-artifacts':
        if (_elements().any(
          (element) => element.widget is Text &&
              (element.widget as Text).data == '创建任务',
        )) {
          await _tapText('取消');
        }
        final selected = _RunScene.values.where((item) => item.id == scene);
        if (selected.isEmpty) throw StateError('未知运行场景 $scene');
        setState(() => _selectedScene = selected.single);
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
    };
  }

  @override
  Widget build(BuildContext context) {
    final scene = _selectedScene;
    return MaterialApp(
      title: '字幕重制真实窗口验收',
      debugShowCheckedModeBanner: false,
      scaffoldMessengerKey: _messengerKey,
      theme: buildAppTheme(),
      home: Scaffold(
        appBar: AppBar(
          leading: scene == null
              ? null
              : IconButton(
                  tooltip: '返回验收入口',
                  onPressed: () => setState(() => _selectedScene = null),
                  icon: const Icon(Icons.arrow_back),
                ),
          title: Text(scene?.id ?? '字幕重制真实窗口验收'),
        ),
        body: scene == null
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
          '仅复用真实主题、任务向导与运行页。不会启动引擎、访问正式服务、创建任务或打开本地产物。',
        ),
        const SizedBox(height: 8),
        const Text(
          '向导目录请直接输入固定测试值 $_testSourceDir；自动识别和手动选取均返回内存数据。'
          '系统目录/文件浏览只负责选择，最终创建与运行提交会被 onSubmit 隔离。',
        ),
        const SizedBox(height: 20),
        Builder(
          builder: (context) => FilledButton.icon(
            onPressed: () => _openWizard(context),
            icon: const Icon(Icons.subtitles_outlined),
            label: const Text('01–05｜打开真实 TaskWizardDialog（字幕向导）'),
          ),
        ),
        const SizedBox(height: 8),
        Text(_wizardStatus),
        Text('已记录向导提交 ${_wizardSubmissions.length} 次。'),
        const Divider(height: 36),
        for (final scene in _RunScene.values) ...[
          OutlinedButton(
            onPressed: () => setState(() => _selectedScene = scene),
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

  Widget _buildRunScene(_RunScene scene) {
    return RunPage(
      state: _runStates[scene]!,
      pathOpener: _recordPath,
      fileExists: (path) => _fileExists(scene, path),
    );
  }
}
