import 'dart:async';
import 'dart:convert';
import 'dart:developer' as developer;
import 'package:crypto/crypto.dart';
import 'package:file_selector_platform_interface/file_selector_platform_interface.dart';
import 'package:flutter/gestures.dart';
import 'package:flutter/material.dart';
import 'package:flutter/scheduler.dart';
import 'package:flutter/services.dart';

import 'package:fengshen_dev_client/modes/ai/ai_root.dart';
import 'package:fengshen_dev_client/modes/ai/engine_client.dart' as ai_api;
import 'package:fengshen_dev_client/modes/ai/models.dart' as ai_models;
import 'package:fengshen_dev_client/modes/traditional/app_state.dart' as traditional_state;
import 'package:fengshen_dev_client/modes/traditional/engine_client.dart' as traditional_api;
import 'package:fengshen_dev_client/modes/traditional/models.dart' as traditional_models;
import 'package:fengshen_dev_client/modes/traditional/pages/config_page.dart';
import 'package:fengshen_dev_client/modes/traditional/pages/run_page.dart' as traditional_run;
import 'package:fengshen_dev_client/modes/traditional/pages/versions_page.dart' as traditional_versions;
import 'package:fengshen_dev_client/modes/traditional/widgets/task_wizard_dialog.dart'
    as traditional_wizard;
import 'package:fengshen_dev_client/theme.dart';
import 'package:fengshen_dev_client/widgets/save_state_text.dart';

const _longFontFile =
    'Subtitle Remaster Acceptance Extremely Long Font Name 2026.otf';
const _virtualDirectory = r'W:\acceptance\素材';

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
  FileSelectorPlatform.instance = _AcceptanceFileSelector();
  runApp(const _SubtitleAcceptanceApp());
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

Future<void> _waitForKey(String key) async {
  for (var attempt = 0; attempt < 120; attempt++) {
    if (_elements().any((element) => element.widget.key == Key(key))) {
      await _settle();
      return;
    }
    await Future<void>.delayed(const Duration(milliseconds: 25));
    await _nextFrame();
  }
  throw StateError('等待验收控件超时 $key');
}

Future<void> _showText(String value) async {
  await Scrollable.ensureVisible(
    _text(value),
    duration: const Duration(milliseconds: 180),
    alignment: 0.45,
  );
  await _settle();
}

Future<void> _tapElement(Element element) async {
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

Future<void> _tapText(String value) => _tapElement(_text(value));

Future<void> _tapKey(String key) => _tapElement(_keyed(key));

void _applyEditable(EditableText field, String value) {
  field.controller.value = TextEditingValue(
    text: value,
    selection: TextSelection.collapsed(offset: value.length),
  );
  field.onChanged?.call(value);
}

void _setEditable(int index, String value) {
  final fields = _elements()
      .where((element) => element.widget is EditableText)
      .map((element) => element.widget as EditableText)
      .toList();
  if (index < 0 || index >= fields.length) throw StateError('输入框 $index 不存在');
  _applyEditable(fields[index], value);
}

void _setEditableKey(String key, String value) {
  EditableText? found;
  void visit(Element element) {
    if (found != null) return;
    if (element.widget is EditableText) {
      found = element.widget as EditableText;
      return;
    }
    element.visitChildren(visit);
  }

  visit(_keyed(key));
  final field = found;
  if (field == null) throw StateError('验收控件 $key 内没有输入框');
  _applyEditable(field, value);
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

Future<void> _controlClick(String key) async {
  HardwareKeyboard.instance.handleKeyEvent(const KeyDownEvent(
    physicalKey: PhysicalKeyboardKey.controlLeft,
    logicalKey: LogicalKeyboardKey.controlLeft,
    timeStamp: Duration.zero,
  ));
  try {
    await _tapKey(key);
  } finally {
    HardwareKeyboard.instance.handleKeyEvent(const KeyUpEvent(
      physicalKey: PhysicalKeyboardKey.controlLeft,
      logicalKey: LogicalKeyboardKey.controlLeft,
      timeStamp: Duration.zero,
    ));
  }
  await _settle();
}

class _SubtitleAcceptanceApp extends StatelessWidget {
  const _SubtitleAcceptanceApp();

  @override
  Widget build(BuildContext context) => MaterialApp(
        debugShowCheckedModeBanner: false,
        title: 'Subtitle Remaster 窗口验收',
        theme: buildAppTheme(),
        themeMode: ThemeMode.light,
        home: const _AcceptanceHome(),
      );
}

class _AcceptanceHome extends StatefulWidget {
  const _AcceptanceHome();

  @override
  State<_AcceptanceHome> createState() => _AcceptanceHomeState();
}

class _AcceptanceHomeState extends State<_AcceptanceHome> {
  bool _driving = false;

  @override
  void initState() {
    super.initState();
    _sceneDriver = _driveScene;
  }

  @override
  void dispose() {
    if (_sceneDriver == _driveScene) _sceneDriver = null;
    super.dispose();
  }

  Future<void> _resetHome() async {
    Navigator.of(context).popUntil((route) => route.isFirst);
    await Future<void>.delayed(const Duration(milliseconds: 360));
    await _settle();
  }

  Future<void> _openScene(String id) async {
    await _resetHome();
    await _tapKey('acceptance-$id');
  }

  Future<void> _reachConfirmStep() async {
    _setEditable(0, _virtualDirectory);
    await _settle();
    await _tapText('下一步');
    await _tapText('自动识别');
    await _waitForText('使用这部剧');
    await _tapText('使用这部剧');
    await _tapText('下一步');
    _setEditable(0, '字幕验收任务');
    _setEditable(1, r'W:\acceptance\输出');
    _setEditable(2, '2');
    await _settle();
    await _tapText('下一步');
  }

  Future<void> _driveWizard({
    required bool missingDefaultFont,
    bool stopAtSummary = false,
  }) async {
    final id = missingDefaultFont ? '06-wizard-font-missing' : '07-wizard-summary';
    await _openScene(id);
    await _reachConfirmStep();
    await _waitForText('确认任务信息,选择创建方式:');
    if (stopAtSummary) return;
    await _tapText('暂不运行,仅创建');
    await _waitForText('创建请求不含 subtitle；字幕五叶已先写入全局配置');
  }

  Future<void> _driveHistory(String subscene) async {
    await _openScene('05-config-history');
    await _waitForKey('version-item-3');
    switch (subscene) {
      case '':
      case 'diff':
        // 最新 v3 已由 VersionsPage 自己选中；Ctrl+点击 v2 走真实双版本选择。
        await _controlClick('version-item-2');
        await _waitForKey('sign-chip-2');
      case 'legacy':
        await _tapKey('version-item-1');
      case 'copy':
        await _tapKey('version-item-2');
        await _tapKey('copy-btn');
      case 'rollback':
        await _tapKey('version-item-2');
        await _tapKey('rollback-btn');
        await _waitForText('回滚到版本 v2');
        await _tapText('回滚');
        await _waitForKey('version-item-4');
      case 'lock':
        await _tapKey('version-item-2');
        await _tapKey('lock-version-button');
        await _settle();
        _setEditableKey('lock-max-version-field', '3.13.15');
        await _settle();
        await _tapKey('lock-confirm-button');
        await _waitForKey('lock-chip-2');
      case 'autosave':
        await _tapKey('acceptance-config-conflict');
        await _waitForText('● 保存失败');
      default:
        throw StateError('未知历史子场景 $subscene');
    }
  }

  Future<Map<String, Object?>> _driveScene(String requestedScene) async {
    if (_driving) throw StateError('另一个验收场景正在执行');
    _driving = true;
    try {
      final parts = requestedScene.split('/');
      final scene = parts.first;
      final subscene = parts.length == 2 ? parts[1] : '';
      if (requestedScene.isEmpty || parts.length > 2) {
        throw StateError('未知 dev 验收场景 $requestedScene');
      }
      switch (scene) {
        case '01-config-remove-detection':
          if (subscene.isNotEmpty) {
            throw StateError('未知 Remove 配置子场景 $subscene');
          }
          await _openScene(scene);
          await _showText('不转换 (none)');
        case '02-config-text-style':
          await _openScene(scene);
          if (subscene == 'text') {
            await _tapKey('config-section-nav-subtitle-1');
            await _showText('简体转繁体 (s2t)');
          } else if (subscene.isEmpty || subscene == 'style') {
            await _tapKey('config-section-nav-subtitle-2');
            await _showText('思源宋体 Regular');
          } else {
            throw StateError('未知文本样式子场景 $subscene');
          }
        case '03-config-form-json':
          await _openScene(scene);
          await _showText('不转换 (none)');
        case '04-config-invalid-json':
          await _openScene(scene);
        case '08-run-version-stages':
          await _openScene(scene);
          if (subscene == 'bottom') {
            await _scrollToEnd();
          } else if (subscene.isNotEmpty) {
            throw StateError('未知双版本运行子场景 $subscene');
          }
        case '09-run-partial-artifacts':
          await _openScene(scene);
          if (subscene == 'open-srt') {
            await _tapElement(_elements().firstWhere(
              (element) =>
                  element.widget is Text &&
                  (element.widget as Text).data == 'SRT',
            ));
          } else if (subscene.isNotEmpty) {
            throw StateError('未知部分产物子场景 $subscene');
          }
        case '10-run-zero-output':
          await _openScene(scene);
          if (subscene == 'bottom') {
            await _scrollToEnd();
          } else if (subscene == 'resume') {
            await _tapText('续跑任务');
          } else if (subscene.isNotEmpty) {
            throw StateError('未知零产出子场景 $subscene');
          }
        case '05-config-history':
          await _driveHistory(subscene);
        case '06-wizard-font-missing':
          if (subscene.isNotEmpty) throw StateError('未知向导子场景 $subscene');
          await _driveWizard(missingDefaultFont: true);
        case '07-wizard-summary':
          if (subscene.isNotEmpty && subscene != 'summary') {
            throw StateError('未知向导子场景 $subscene');
          }
          await _driveWizard(
            missingDefaultFont: false,
            stopAtSummary: subscene == 'summary',
          );
        case '11-ai-generation-isolation':
          await _openScene(scene);
          await _waitForText('创建任务');
          await _tapText('创建任务');
          await _waitForText('创建正脸截图视频任务');
        default:
          throw StateError('未知 dev 验收场景 $requestedScene');
      }
      await _settle();
      return <String, Object?>{
        'ok': true,
        'scene': scene,
        if (subscene.isNotEmpty) 'subscene': subscene,
      };
    } finally {
      _driving = false;
    }
  }

  Future<void> _openWizard(
    BuildContext context, {
    required bool missingDefaultFont,
  }) async {
    final client = _MemoryTraditionalClient(
      fontFiles: missingDefaultFont
          ? const ['TaskFont.otf', _longFontFile]
          : const [
              traditional_models.defaultSubtitleFontFile,
              'TaskFont.otf',
              _longFontFile,
            ],
    );
    final nextConfig = client.configSnapshot;
    final subtitle = nextConfig['subtitle'] as Map<String, dynamic>;
    (subtitle['processing'] as Map<String, dynamic>)['mode'] = 'remaster';
    (subtitle['text'] as Map<String, dynamic>)['conversion'] = 's2t';
    (subtitle['text'] as Map<String, dynamic>)['rewrite'] = true;
    final style = subtitle['style'] as Map<String, dynamic>;
    style['override_font'] = true;
    style['font_file'] = missingDefaultFont
        ? traditional_models.defaultSubtitleFontFile
        : _longFontFile;
    await client.putConfig(nextConfig, baseVersion: client.currentVersion);
    if (!context.mounted) return;
    final appState = _traditionalState(client);
    try {
      final result = await traditional_wizard.showTaskWizard(
        context,
        appState,
        onSubmit: (submission) => appState.createTask(
          name: submission.name,
          srcDir: submission.srcDir,
          episodeRegex: submission.episodeRegex,
          episodeFiles: submission.episodeFiles,
          masterFile: submission.masterFile,
          outDir: submission.outDir,
          target: submission.target,
          runNow: submission.runNow,
          taskMode: submission.taskMode,
          modelExecution: submission.modelExecution,
          exportDurationSec: submission.exportDurationSec,
          exportPolicyRef: submission.exportPolicyRef,
        ),
      );
      if (result != null) {
        if (client.createBodies.length != 1 ||
            client.createBodies.single.containsKey('subtitle')) {
          throw StateError('开发版创建请求必须且只能发送一次，且不得包含 subtitle');
        }
      }
      if (result != null && context.mounted) {
        ScaffoldMessenger.of(context).showSnackBar(
          const SnackBar(
            content: Text('创建请求不含 subtitle；字幕五叶已先写入全局配置'),
          ),
        );
      }
    } finally {
      appState.dispose();
      await client.dispose();
    }
  }

  void _open(BuildContext context, String id) {
    switch (id) {
      case '06-wizard-font-missing':
        _openWizard(context, missingDefaultFont: true);
        return;
      case '07-wizard-summary':
        _openWizard(context, missingDefaultFont: false);
        return;
    }
    final Widget page = switch (id) {
      '01-config-remove-detection' => _ConfigScene(
          sceneId: id,
          mode: 'remove',
        ),
      '02-config-text-style' => _ConfigScene(
          sceneId: id,
          mode: 'remaster',
          longFont: true,
        ),
      '03-config-form-json' => _ConfigScene(
          sceneId: id,
          mode: 'remaster',
          initialTab: _ConfigTab.dual,
        ),
      '04-config-invalid-json' => _ConfigScene(
          sceneId: id,
          mode: 'remaster',
          initialTab: _ConfigTab.json,
          invalidInitialJson: true,
        ),
      '05-config-history' => _ConfigScene(
          sceneId: id,
          mode: 'remaster',
          initialTab: _ConfigTab.history,
        ),
      '08-run-version-stages' => _RunScene(sceneId: id),
      '09-run-partial-artifacts' => _RunScene(sceneId: id),
      '10-run-zero-output' => _RunScene(sceneId: id),
      '11-ai-generation-isolation' => const _AiScene(),
      _ => throw ArgumentError('未知验收入口: $id'),
    };
    Navigator.of(context).push(MaterialPageRoute<void>(builder: (_) => page));
  }

  @override
  Widget build(BuildContext context) {
    final tokens = context.tokens;
    const scenes = [
      ('01-config-remove-detection', 'Remove 五叶表单与文本/字体禁用', Icons.healing_outlined),
      ('02-config-text-style', 'Remaster 与用户版一致的五叶三分组', Icons.subtitles_outlined),
      ('03-config-form-json', '真实表单与 JSON 同屏联动', Icons.sync_alt),
      ('04-config-invalid-json', '非法 Remaster 输出组合不写回', Icons.error_outline),
      ('05-config-history', '真实历史 diff/copy/rollback/lock', Icons.history),
      ('06-wizard-font-missing', '全局缺失字体配置先行；向导不承载任务级字幕', Icons.font_download_off_outlined),
      ('07-wizard-summary', '全局五叶配置先行；创建请求不含 subtitle', Icons.fact_check_outlined),
      ('08-run-version-stages', '两个版本的独立字幕阶段与实测计数', Icons.dashboard_customize_outlined),
      ('09-run-partial-artifacts', 'partial 1/2：MP4/SRT/report 存在，ASS 缺失', Icons.inventory_2_outlined),
      ('10-run-zero-output', 'remove 零产出失败、脱敏诊断与续跑', Icons.report_gmailerrorred_outlined),
      ('11-ai-generation-isolation', '真实 AI 正脸生成页与完整工作区导航', Icons.face_retouching_natural),
    ];
    return Scaffold(
      appBar: AppBar(title: const Text('Subtitle Remaster · 真实窗口验收')),
      body: ListView(
        padding: const EdgeInsets.all(24),
        children: [
          Card(
            child: Padding(
              padding: const EdgeInsets.all(18),
              child: Row(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Icon(Icons.verified_user_outlined, color: tokens.primaryInk),
                  const SizedBox(width: 12),
                  Expanded(
                    child: Text(
                      '此 profile target 复用生产主题和真实业务页面。配置、历史、任务与 AI 数据均为内存深拷贝；'
                      '文件/目录选择返回虚拟路径，保存对话框始终取消；不连接正式服务、不启动引擎。',
                      style: TextStyle(height: 1.5, color: tokens.dim),
                    ),
                  ),
                ],
              ),
            ),
          ),
          const SizedBox(height: 14),
          for (final scene in scenes)
            Padding(
              padding: const EdgeInsets.only(bottom: 10),
              child: Card(
                child: ListTile(
                  key: Key('acceptance-${scene.$1}'),
                  leading: Icon(scene.$3, color: tokens.primaryInk),
                  title: Text(scene.$1),
                  subtitle: Text(scene.$2),
                  trailing: const Icon(Icons.arrow_forward_ios, size: 16),
                  onTap: () => _open(context, scene.$1),
                ),
              ),
            ),
        ],
      ),
    );
  }
}

Map<String, dynamic> _deepCopy(Map<String, dynamic> value) =>
    jsonDecode(jsonEncode(value)) as Map<String, dynamic>;

Map<String, dynamic> _acceptanceConfig(String mode) {
  final config = <String, dynamic>{
    // 隔离 JSON/diff 首屏优先展示完整字幕树；映射顺序不影响业务配置语义。
    'subtitle': _deepCopy(traditional_models.subtitleDefaults),
    'versions_per_process': 2,
    'master': <String, dynamic>{
      'assembly': <String, dynamic>{
        'target_duration_sec': 900,
        'minimum_overlap_sec': 1,
      },
      'overlap_detection': <String, dynamic>{
        'window_sec': 120,
        'sample_fps': 2,
        'hash_size': 8,
        'max_hamming_distance': 10,
      },
    },
    'dedup': <String, dynamic>{},
    'overlay': <String, dynamic>{},
    'encoding': <String, dynamic>{},
    'spec': <String, dynamic>{},
    'concurrency': <String, dynamic>{},
  };
  ((config['subtitle'] as Map<String, dynamic>)['processing']
      as Map<String, dynamic>)['mode'] = mode;
  return config;
}

traditional_state.AppState _traditionalState(_MemoryTraditionalClient client) {
  final state = traditional_state.AppState(client);
  state.config = client.configSnapshot;
  state.configBaseVersion = client.currentVersion;
  state.lastOrigin = traditional_state.EditOrigin.remote;
  state.ffmpegReady = true;
  state.ffmpegPhase = 'ready';
  state.ffmpegSource = '内存验收';
  state.ffmpegInfo = 'ffmpeg 就绪(内存验收)';
  return state;
}

enum _ConfigTab { form, json, dual, history }

class _ConfigScene extends StatefulWidget {
  final String sceneId;
  final String mode;
  final bool longFont;
  final _ConfigTab initialTab;
  final bool invalidInitialJson;

  const _ConfigScene({
    required this.sceneId,
    required this.mode,
    this.longFont = false,
    this.initialTab = _ConfigTab.form,
    this.invalidInitialJson = false,
  });

  @override
  State<_ConfigScene> createState() => _ConfigSceneState();
}

class _ConfigSceneState extends State<_ConfigScene> {
  late final _MemoryTraditionalClient client;
  late final traditional_state.AppState appState;
  late _ConfigTab tab = widget.initialTab;
  traditional_models.ConfigPage page = traditional_models.configPages
      .singleWhere((candidate) => candidate.navId == 'subtitle');

  @override
  void initState() {
    super.initState();
    client = _MemoryTraditionalClient(mode: widget.mode, withHistory: true);
    if (widget.longFont) {
      final subtitle = client.config['subtitle'] as Map<String, dynamic>;
      (subtitle['text'] as Map<String, dynamic>)['conversion'] = 's2t';
      (subtitle['text'] as Map<String, dynamic>)['rewrite'] = true;
      final style = subtitle['style'] as Map<String, dynamic>;
      style['override_font'] = true;
      style['font_file'] = 'SourceHanSerifCN-Regular.ttf';
      client.replaceCurrentForFixture();
    }
    appState = _traditionalState(client);
    appState.addListener(_onAppState);
    appState.onErrorToast = (message) {
      if (!mounted) return;
      ScaffoldMessenger.of(context)
        ..hideCurrentSnackBar()
        ..showSnackBar(SnackBar(content: Text(message)));
    };
  }

  void _onAppState() {
    if (mounted) setState(() {});
  }

  @override
  void dispose() {
    appState.removeListener(_onAppState);
    appState.dispose();
    unawaited(client.dispose());
    super.dispose();
  }

  void _triggerConflict() {
    client.armConflict();
    final detection = (appState.config['subtitle']
        as Map<String, dynamic>)['detection'] as Map<String, dynamic>;
    appState.editConfig(
      'subtitle.detection.motion',
      !(detection['motion'] as bool? ?? true),
    );
    ScaffoldMessenger.of(context).showSnackBar(
      const SnackBar(content: Text('已推进内存远端版本；本地编辑将在 1 秒防抖后收到真实 409 接管')),
    );
  }

  String? get _invalidInitialText {
    if (!widget.invalidInitialJson) return null;
    final invalid = appState.configSnapshotForEditor;
    final subtitle = invalid['subtitle'] as Map<String, dynamic>;
    (subtitle['output'] as Map<String, dynamic>)['write_ass'] = false;
    return const JsonEncoder.withIndent('    ').convert(invalid);
  }

  @override
  Widget build(BuildContext context) {
    final jsonEditor = _ConfigJsonEditor(
      key: const ValueKey('acceptance-config-json-editor'),
      state: appState,
      initialText: _invalidInitialText,
    );
    final form = ConfigPageView(state: appState, page: page);
    final Widget body = switch (tab) {
      _ConfigTab.form => form,
      _ConfigTab.json => jsonEditor,
      _ConfigTab.dual => Row(children: [
          Expanded(child: form),
          const VerticalDivider(width: 1),
          Expanded(child: jsonEditor),
        ]),
      _ConfigTab.history => traditional_versions.VersionsPage(state: appState),
    };
    return Scaffold(
      appBar: AppBar(title: Text(widget.sceneId)),
      body: Column(children: [
        Material(
          color: context.tokens.surface,
          child: Padding(
            padding: const EdgeInsets.fromLTRB(16, 10, 16, 10),
            child: Wrap(
              spacing: 8,
              runSpacing: 8,
              crossAxisAlignment: WrapCrossAlignment.center,
              children: [
                SegmentedButton<_ConfigTab>(
                  segments: const [
                    ButtonSegment(value: _ConfigTab.form, label: Text('真实表单')),
                    ButtonSegment(value: _ConfigTab.json, label: Text('JSON')),
                    ButtonSegment(value: _ConfigTab.dual, label: Text('同屏')),
                    ButtonSegment(value: _ConfigTab.history, label: Text('历史版本')),
                  ],
                  selected: {tab},
                  onSelectionChanged: (selection) =>
                      setState(() => tab = selection.first),
                ),
                if (tab != _ConfigTab.history)
                  DropdownButton<String>(
                    value: page.navId,
                    items: [
                      for (final candidate in traditional_models.configPages)
                        DropdownMenuItem(
                          value: candidate.navId,
                          child: Text(candidate.title),
                        ),
                    ],
                    onChanged: (id) => setState(() {
                      page = traditional_models.configPages
                          .singleWhere((candidate) => candidate.navId == id);
                    }),
                  ),
                OutlinedButton.icon(
                  key: const Key('acceptance-config-conflict'),
                  onPressed: _triggerConflict,
                  icon: const Icon(Icons.compare_arrows, size: 17),
                  label: const Text('编辑并触发 409'),
                ),
                OutlinedButton.icon(
                  onPressed: () => appState.reloadConfig(),
                  icon: const Icon(Icons.refresh, size: 17),
                  label: const Text('GET 重读'),
                ),
                SaveStateText(phase: appState.savePhase),
                Text(
                  '内存 v${client.currentVersion} · GET ${client.getCount} / PUT ${client.putCount}',
                  style: TextStyle(fontSize: 11.5, color: context.tokens.faint),
                ),
              ],
            ),
          ),
        ),
        const Divider(height: 1),
        Expanded(child: body),
      ]),
    );
  }
}

class _ConfigJsonEditor extends StatefulWidget {
  final traditional_state.AppState state;
  final String? initialText;

  const _ConfigJsonEditor({super.key, required this.state, this.initialText});

  @override
  State<_ConfigJsonEditor> createState() => _ConfigJsonEditorState();
}

class _ConfigJsonEditorState extends State<_ConfigJsonEditor> {
  late final TextEditingController controller;
  late String lastConfigEncoding;
  bool applyingEditor = false;

  @override
  void initState() {
    super.initState();
    controller = TextEditingController(
      text: widget.initialText ?? widget.state.configPrettyJson,
    );
    lastConfigEncoding = jsonEncode(widget.state.config);
    widget.state.addListener(_onState);
    if (widget.initialText != null) {
      WidgetsBinding.instance.addPostFrameCallback((_) {
        if (mounted) _submit(controller.text);
      });
    }
  }

  void _onState() {
    if (!mounted) return;
    final encoding = jsonEncode(widget.state.config);
    final configChanged = encoding != lastConfigEncoding;
    lastConfigEncoding = encoding;
    // 非法输入必须留在编辑器中；表单/409/回滚等外部变更才重排控制器。
    if (configChanged && !applyingEditor && widget.state.jsonError.isEmpty) {
      final formatted = widget.state.configPrettyJson;
      if (controller.text != formatted) {
        controller.value = TextEditingValue(
          text: formatted,
          selection: TextSelection.collapsed(offset: formatted.length),
        );
      }
    }
    setState(() {});
  }

  void _submit(String text) {
    applyingEditor = true;
    try {
      widget.state.setConfigJson(text);
    } finally {
      applyingEditor = false;
    }
  }

  @override
  void dispose() {
    widget.state.removeListener(_onState);
    controller.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) => Column(children: [
        Padding(
          padding: const EdgeInsets.fromLTRB(16, 12, 16, 8),
          child: Row(children: [
            Expanded(
              child: Text(
                'JSON 通过真实 AppState.setConfigJson 写回；合法编辑 1 秒自动保存并 GET 回读。',
                style: TextStyle(fontSize: 12, color: context.tokens.dim),
              ),
            ),
            TextButton.icon(
              onPressed: () {
                final formatted = widget.state.configPrettyJson;
                controller.value = TextEditingValue(
                  text: formatted,
                  selection: TextSelection.collapsed(offset: formatted.length),
                );
                _submit(formatted);
              },
              icon: const Icon(Icons.settings_backup_restore, size: 17),
              label: const Text('载入最后有效 JSON'),
            ),
          ]),
        ),
        if (widget.state.jsonError.isNotEmpty)
          Container(
            key: const Key('acceptance-config-json-error'),
            width: double.infinity,
            margin: const EdgeInsets.fromLTRB(16, 0, 16, 8),
            padding: const EdgeInsets.all(12),
            color: context.tokens.dangerSoft,
            child: Text(
              widget.state.jsonError,
              style: TextStyle(color: context.tokens.danger),
            ),
          ),
        Expanded(
          child: Padding(
            padding: const EdgeInsets.fromLTRB(16, 0, 16, 16),
            child: TextField(
              key: const Key('acceptance-config-json'),
              controller: controller,
              onChanged: _submit,
              expands: true,
              maxLines: null,
              minLines: null,
              textAlignVertical: TextAlignVertical.top,
              style: const TextStyle(fontFamily: AppConst.fontMono, fontSize: 12),
              decoration: const InputDecoration(
                alignLabelWithHint: true,
                labelText: '完整配置 JSON',
                border: OutlineInputBorder(),
              ),
            ),
          ),
        ),
      ]);
}

extension on traditional_state.AppState {
  Map<String, dynamic> get configSnapshotForEditor => _deepCopy(config);
}

class _RunScene extends StatefulWidget {
  final String sceneId;
  const _RunScene({required this.sceneId});

  @override
  State<_RunScene> createState() => _RunSceneState();
}

class _RunSceneState extends State<_RunScene> {
  late final _MemoryTraditionalClient client;
  late final traditional_state.AppState appState;
  late final traditional_models.TaskInfo task;
  final openedPaths = <String>[];
  final existingPaths = <String>{};

  @override
  void initState() {
    super.initState();
    task = switch (widget.sceneId) {
      '08-run-version-stages' => traditional_models.TaskInfo.fromJson(const {
          'id': 15,
          'name': '字幕任务',
          'status': 'running',
          'target': 2,
          'params_json': '{"subtitle":{"processing":{"mode":"remaster"}}}',
        }),
      '09-run-partial-artifacts' => traditional_models.TaskInfo.fromJson(const {
          'id': 60,
          'name': '剧集',
          'src_dir': r'W:\src',
          'out_dir': '切片',
          'out_name': '{prefix}-{task}-{seq:03d}.mp4',
          'status': 'partial',
          'done': 1,
          'target': 2,
          'params_json': '{"subtitle":{"processing":{"mode":"remaster"},"text":{"conversion":"none","rewrite":false},"style":{"override_font":false,"font_file":"TaskFont.otf"}}}',
        }),
      _ => traditional_models.TaskInfo.fromJson(const {
          'id': 61,
          'name': '剧集',
          'src_dir': r'W:\src',
          'out_dir': '切片',
          'out_name': '{prefix}-{task}-{seq:03d}.mp4',
          'status': 'partial',
          'done': 0,
          'failed': 1,
          'target': 1,
          'params_json': '{"subtitle":{"processing":{"mode":"remove"}}}',
        }),
    };
    client = _MemoryTraditionalClient(tasks: [task]);
    appState = _traditionalState(client);
    appState.taskList = [task];
    appState.selectedTaskId = task.id;
    appState.onErrorToast = (message) {
      if (mounted) ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(message)));
    };
    if (widget.sceneId == '08-run-version-stages') {
      appState.running = true;
      appState.runningTaskId = task.id;
      appState.targetTotal = 2;
      appState.stage = '字幕处理';
      // ignore: invalid_use_of_visible_for_testing_member
      appState.handleEvent(traditional_models.EngineEvent(
          'task_start', '', 1, 0, '', '12:00:00'));
      // ignore: invalid_use_of_visible_for_testing_member
      appState.handleEvent(traditional_models.EngineEvent(
          'task_start', '', 2, 0, '', '12:00:00'));
      // ignore: invalid_use_of_visible_for_testing_member
      appState.handleEvent(traditional_models.EngineEvent.fromJson({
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
      appState.handleEvent(traditional_models.EngineEvent.fromJson({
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
      client.runStateSnapshot = {
        'running': true,
        'done': 0,
        'total': 2,
        'stage': '字幕处理',
        'task_id': task.id,
        'queued': 0,
      };
    } else if (widget.sceneId == '09-run-partial-artifacts') {
      appState.tasks[1] = traditional_state.TaskState(1)
        ..status = 'done'
        ..pct = 1
        ..stagePct = 1
        ..stageId = 'subtitle_verify'
        ..stageMsg = '复检完成'
        ..msg = '成功';
      appState.tasks[2] = traditional_state.TaskState(2)
        ..status = 'failed'
        ..pct = 0.4
        ..stagePct = 0.25
        ..stageId = 'subtitle_text'
        ..stageMsg = '台词文本处理'
        ..msg = '字幕处理失败：请检查模型中心、字体与字幕配置；敏感详情已隐藏。';
      final video = traditional_run.taskVideoPath(task, 1)!;
      existingPaths.addAll({
        video,
        traditional_run.taskSubtitleArtifactPath(video, '.srt')!,
        traditional_run.taskSubtitleArtifactPath(video, '.subtitle-report.json')!,
      });
    } else {
      appState.tasks[1] = traditional_state.TaskState(1)
        ..status = 'failed'
        ..pct = 1
        ..stagePct = 0
        ..stageId = 'subtitle_detect'
        ..stageMsg = '字幕依赖检查'
        ..msg = traditional_models.subtitleDiagnostic(
              'subtitle_dependency_missing sk-secret /private/original.srt',
              subtitleTask: true,
              stageId: 'subtitle_detect',
            ) ??
            '字幕处理失败：敏感详情已隐藏。';
    }
    appState.addListener(_onAppState);
  }

  void _onAppState() {
    if (mounted) setState(() {});
  }

  @override
  void dispose() {
    appState.removeListener(_onAppState);
    appState.dispose();
    unawaited(client.dispose());
    super.dispose();
  }

  Future<void> _recordOpen(String path) async {
    openedPaths.add(path);
    if (mounted) setState(() {});
  }

  @override
  Widget build(BuildContext context) => Scaffold(
        appBar: AppBar(title: Text(widget.sceneId)),
        body: Column(children: [
          Expanded(
            child: traditional_run.RunPage(
              state: appState,
              pathOpener: _recordOpen,
              fileExists: (path) => existingPaths.contains(path),
            ),
          ),
          Material(
            color: context.tokens.primarySoft,
            child: Padding(
              padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 9),
              child: Row(children: [
                const Icon(Icons.lock_outline, size: 16),
                const SizedBox(width: 8),
                Expanded(
                  child: Text(
                    '隔离记录：打开 ${openedPaths.length} 次'
                    '${openedPaths.isEmpty ? '' : ' · 最近 ${openedPaths.last}'}'
                    ' · 续跑请求 ${client.runRequests.join(', ')}',
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(fontSize: 11.5, color: context.tokens.primaryInk),
                  ),
                ),
              ]),
            ),
          ),
        ]),
      );
}

class _AiScene extends StatefulWidget {
  const _AiScene();

  @override
  State<_AiScene> createState() => _AiSceneState();
}

class _AiSceneState extends State<_AiScene> {
  late final _MemoryAiClient client;

  @override
  void initState() {
    super.initState();
    client = _MemoryAiClient();
  }

  @override
  Widget build(BuildContext context) => Scaffold(
        appBar: AppBar(
          title: const Text('11-ai-generation-isolation'),
          bottom: PreferredSize(
            preferredSize: const Size.fromHeight(24),
            child: Padding(
              padding: const EdgeInsets.only(bottom: 5),
              child: Text(
                '真实 AiRoot / 正脸任务向导；导航仅含 AI 任务、运行、模板、生成、高光、版本',
                style: TextStyle(fontSize: 11, color: context.tokens.faint),
              ),
            ),
          ),
        ),
        body: AiRoot(
          engineClient: client,
          enablePolling: false,
          onSwitchWorkMode: (_) async => null,
        ),
      );
}

class _MemoryTraditionalClient implements traditional_api.EngineClient {
  _MemoryTraditionalClient({
    String mode = 'remaster',
    this.fontFiles = const [
      traditional_models.defaultSubtitleFontFile,
      'TaskFont.otf',
      _longFontFile,
    ],
    List<traditional_models.TaskInfo> tasks = const [],
    bool withHistory = false,
  }) : taskFixtures = List.of(tasks) {
    config = _acceptanceConfig(mode);
    if (withHistory) {
      final legacy = _acceptanceConfig('off')..remove('subtitle');
      final previous = _acceptanceConfig(mode);
      final previousSubtitle = previous['subtitle'] as Map<String, dynamic>;
      (previousSubtitle['detection'] as Map<String, dynamic>)['band_start'] = 0.60;
      (previousSubtitle['text'] as Map<String, dynamic>)['conversion'] = 's2t';
      (previousSubtitle['style'] as Map<String, dynamic>)['font_size'] = 42;
      history[1] = _deepCopy(legacy);
      history[2] = _deepCopy(previous);
      history[3] = _deepCopy(config);
      currentVersion = 3;
    } else {
      currentVersion = 1;
      history[1] = _deepCopy(config);
    }
  }

  late Map<String, dynamic> config;
  final Map<int, Map<String, dynamic>> history = {};
  final List<traditional_models.ParamLockEntry> locks = [];
  final List<String> fontFiles;
  final List<traditional_models.TaskInfo> taskFixtures;
  final List<int> runRequests = [];
  final List<Map<String, dynamic>> createBodies = [];
  final StreamController<traditional_models.EngineEvent> eventController =
      StreamController<traditional_models.EngineEvent>.broadcast();
  int currentVersion = 0;
  int getCount = 0;
  int putCount = 0;
  int createCount = 0;
  bool conflictNextPut = false;
  Map<String, dynamic> runStateSnapshot = {
    'running': false,
    'done': 0,
    'total': 0,
    'stage': '',
    'task_id': 0,
    'queued': 0,
  };

  Map<String, dynamic> get configSnapshot => _deepCopy(config);

  void replaceCurrentForFixture() {
    history[currentVersion] = _deepCopy(config);
  }

  void store(Map<String, dynamic> next) {
    config = _deepCopy(next);
    currentVersion++;
    history[currentVersion] = _deepCopy(config);
  }

  void armConflict() {
    final remote = _deepCopy(config);
    final subtitle = remote['subtitle'] as Map<String, dynamic>;
    final detection = subtitle['detection'] as Map<String, dynamic>;
    detection['edge_pad'] = ((detection['edge_pad'] as num?)?.toInt() ?? 2) + 1;
    store(remote);
    conflictNextPut = true;
  }

  @override
  Future<Map<String, dynamic>> getConfig() async {
    getCount++;
    return _deepCopy(config);
  }

  @override
  Future<int?> putConfig(
    Map<String, dynamic> next, {
    int? baseVersion,
  }) async {
    putCount++;
    if (conflictNextPut ||
        (baseVersion != null && baseVersion != currentVersion)) {
      conflictNextPut = false;
      throw traditional_api.ConfigVersionConflictException(
        '验收内存配置版本冲突',
        currentVersion,
        _deepCopy(config),
      );
    }
    store(next);
    return currentVersion;
  }

  @override
  Future<List<traditional_models.ConfigHistEntry>> configHistory() async => [
        for (final version in history.keys.toList()
          ..sort((a, b) => b.compareTo(a)))
          traditional_models.ConfigHistEntry(
            version: version,
            savedAt: 1700000000 + version,
          ),
      ];

  @override
  Future<Map<String, dynamic>> configHistoryPayload(int version) async {
    final payload = history[version];
    if (payload == null) throw StateError('未知内存配置版本 $version');
    return _deepCopy(payload);
  }

  @override
  Future<List<traditional_models.ParamLockEntry>> configLocks() async =>
      List.unmodifiable(locks);

  @override
  Future<traditional_models.ParamLockEntry> createConfigLock(
    int version,
    String maxClientVersion,
  ) async {
    if (!history.containsKey(version)) throw StateError('未知内存配置版本 $version');
    final entry = traditional_models.ParamLockEntry(
      locks.length + 1,
      maxClientVersion,
      version,
      1700001000 + locks.length,
      'subtitle-acceptance',
    );
    locks.add(entry);
    return entry;
  }

  @override
  Future<traditional_models.ParamLockDetail> configLockDetail(int id) async {
    final entry = locks.singleWhere((candidate) => candidate.id == id);
    return traditional_models.ParamLockDetail(
      entry.id,
      entry.maxClientVersion,
      entry.version,
      entry.createdAt,
      entry.actor,
      _deepCopy(history[entry.version]!),
    );
  }

  @override
  Future<void> deleteConfigLock(int id) async {
    locks.removeWhere((candidate) => candidate.id == id);
  }

  @override
  Future<List<String>> fonts() async => List.unmodifiable(fontFiles);

  @override
  Future<Map<String, dynamic>> smartScan(String dir) async => {
        'candidates': [
          {
            'name': '捕蟹王',
            'regex': r'^第(\d+)集\.mp4$',
            'count': 52,
            'first': 1,
            'last': 52,
            'size_bytes': 1024 * 1024 * 1024,
            'samples': ['第1集.mp4'],
          },
        ],
      };

  @override
  Future<Map<String, dynamic>> previewScan(String dir, String regex) async =>
      {'count': 52, 'samples': ['第1集.mp4']};

  @override
  Future<List<Map<String, dynamic>>> scanFiles(String dir) async => [
        {
          'name': '第1集.mp4',
          'path': r'W:\素材\第1集.mp4',
          'size': 1024 * 1024,
        },
        {
          'name': '第2集.mp4',
          'path': r'W:\素材\第2集.mp4',
          'size': 2048 * 1024,
        },
      ];

  @override
  Future<traditional_models.TaskWindow> tasks({
    int beforeId = 0,
    int afterId = 0,
    int limit = 100,
  }) async {
    final items = [
      for (final task in taskFixtures)
        if ((beforeId == 0 || task.id < beforeId) &&
            (afterId == 0 || task.id > afterId))
          task,
    ]..sort((a, b) => b.id.compareTo(a.id));
    return traditional_models.TaskWindow(
      List.unmodifiable(items.take(limit)),
      items.length,
      false,
      false,
    );
  }

  @override
  Future<traditional_models.TaskInfo?> latestTask() async =>
      taskFixtures.isEmpty ? null : taskFixtures.first;

  @override
  Future<traditional_models.TaskInfo> taskDetail(int id) async =>
      taskFixtures.singleWhere((candidate) => candidate.id == id);

  @override
  Future<traditional_models.TaskInfo> createTask({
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
    traditional_models.HighlightExportPolicyRef? exportPolicyRef,
  }) async {
    createCount++;
    createBodies.add(<String, dynamic>{
      if (modelExecution == 'center') 'model_execution': 'center',
      if (taskMode == 'highlight' && modelExecution == 'center') ...{
        if (exportDurationSec != null) 'export_duration_sec': exportDurationSec,
        'export_policy_ref': exportPolicyRef!.toJson(),
      },
      'name': name,
      'src_dir': srcDir,
      'episode_regex': episodeRegex,
      'episode_files': episodeFiles,
      'master_file': masterFile,
      'out_dir': outDir,
      'target': target,
      'run_now': runNow,
      ...traditional_api.taskCreateModeField(taskMode),
    });
    final task = traditional_models.TaskInfo.fromJson({
      'id': 9000 + createCount,
      'name': name,
      'src_dir': srcDir,
      'episode_regex': episodeRegex,
      'episode_files': episodeFiles,
      'master_file': masterFile,
      'out_dir': outDir,
      'out_name': '{prefix}-{task}-{seq:03d}.mp4',
      'status': runNow ? 'queued' : 'created',
      'target': target,
      'task_mode': taskMode,
      'params_json': jsonEncode({'subtitle': config['subtitle']}),
    });
    taskFixtures.insert(0, task);
    return task;
  }

  @override
  Future<String> runTask(int id) async {
    runRequests.add(id);
    // queued 保留固定版本卡和零产出诊断，不触发 AppState 的运行视图重置。
    return 'queued';
  }

  @override
  Future<void> stopTask(int id) async {}

  @override
  Future<void> deleteTask(int id) async {
    taskFixtures.removeWhere((candidate) => candidate.id == id);
  }

  @override
  Future<void> stop() async {}

  @override
  Future<Map<String, dynamic>> runState() async => _deepCopy(runStateSnapshot);

  @override
  Future<Map<String, dynamic>> ffmpegStatus() async => {
        'phase': 'ready',
        'ready': true,
        'source': '内存验收',
        'opencl': false,
        'cpu_usage': 0,
        'gpu_usage': 0,
        'mem_usage': 0,
        'process_count': 0,
      };

  @override
  Future<void> ffmpegRecheck() async {}

  @override
  Future<traditional_models.HighlightExportPolicyResponse>
      highlightExportPolicy() async {
    final policy = <String, dynamic>{
      'schema': 1,
      'export_duration_seconds': {'min': 3, 'max': 60, 'default': 30},
    };
    return traditional_models.HighlightExportPolicyResponse.fromJson({
      'policy': policy,
      'policy_ref': {
        'kind': 'highlight_export',
        'version': 1,
        'sha256': sha256.convert(utf8.encode(jsonEncode(policy))).toString(),
      },
    });
  }

  @override
  Stream<traditional_models.EngineEvent> events() => eventController.stream;

  @override
  Future<void> dispose() async {
    await eventController.close();
  }

  @override
  dynamic noSuchMethod(Invocation invocation) =>
      throw UnsupportedError('验收隔离客户端未允许 ${invocation.memberName}');
}

class _MemoryAiClient implements ai_api.EngineClient {
  final StreamController<ai_models.EngineEvent> eventController =
      StreamController<ai_models.EngineEvent>.broadcast();
  final List<ai_models.TaskInfo> memoryTasks = [];
  final List<ai_models.PortraitVideoDraft> createRequests = [];
  final Map<String, List<ai_models.TemplateDetail>> templateVersions = {};
  ai_models.HighlightConfig highlight = const ai_models.HighlightConfig(version: 1);
  Map<String, dynamic> generation = {
    'version': 1,
    'resolutions': ['480p', '768P', '1080p', '2K'],
    'resolution_credits': {'480p': 1, '768P': 1, '1080p': 2, '2K': 2},
    'duration_seconds': {'min': 4, 'max': 30, 'default': 8},
    'allowed_ratios': ['adaptive', '16:9', '9:16', '1:1'],
    'allowed_output_resolutions': ['original', '720P', '1080P'],
    'default_output_resolution': 'original',
  };

  _MemoryAiClient() {
    const detail = ai_models.TemplateDetail(
      template: ai_models.TextTemplateDetailInfo(
        id: 'acceptance-portrait',
        version: 1,
        name: '正脸验收文本模板',
        visualRequirement: '固定机位，人物面向镜头。',
        cameraRequirement: '中近景，保持人物表情自然。',
        dialogueText: '这是一段仅存在于 AI 工作区的内存模板台词。',
      ),
    );
    templateVersions[detail.template.id] = [detail];
  }

  List<ai_models.TemplateSummary> get summaries => [
        for (final versions in templateVersions.values)
          if (versions.isNotEmpty)
            ai_models.TemplateSummary(
              id: versions.last.template.id,
              version: versions.last.template.version,
              name: versions.last.template.name,
              savedAt: versions.last.savedAt,
            ),
      ];

  ai_models.TemplateDetail detailAt(String id, int version) {
    final versions = templateVersions[id] ??
        const <ai_models.TemplateDetail>[];
    if (versions.isEmpty) throw StateError('未知内存模板 $id');
    if (version <= 0) return versions.last;
    return versions.singleWhere((detail) => detail.template.version == version);
  }

  ai_models.TemplateDetail detailFromInput(
    Map<String, dynamic> input,
    int version,
  ) {
    final generationInput = input['generation'];
    return ai_models.TemplateDetail(
      template: ai_models.TextTemplateDetailInfo(
        id: input['id'] as String? ?? '',
        version: version,
        name: input['name'] as String? ?? '',
        visualRequirement: input['visual_requirement'] as String? ?? '',
        cameraRequirement: input['camera_requirement'] as String? ?? '',
        dialogueText: input['dialogue_text'] as String? ?? '',
      ),
      generation: generationInput is Map
          ? ai_models.GenerationConfig.fromJson(
              generationInput.cast<String, dynamic>())
          : const ai_models.GenerationConfig(),
      savedAt: DateTime.utc(2026, 1, 1, 0, version),
    );
  }

  ai_models.TemplateDetail appendDetail(ai_models.TemplateDetail detail) {
    templateVersions.putIfAbsent(detail.template.id, () => []).add(detail);
    return detail;
  }

  @override
  Stream<ai_models.EngineEvent> events() => eventController.stream;

  @override
  void closeEvents() {}

  @override
  Future<void> dispose() async {
    await eventController.close();
  }

  @override
  Future<Map<String, dynamic>> generationStatus() async => {
        'connected': false,
        'face_detection_available': false,
        'isolated': true,
      };

  @override
  Future<Map<String, dynamic>> ffmpegStatus() async => {
        'phase': 'ready',
        'ready': true,
        'source': '内存验收',
        'opencl': false,
        'opencl_checked': true,
        'cpu_usage': 0,
        'gpu_usage': 0,
        'mem_usage': 0,
        'process_count': 0,
      };

  @override
  Future<void> ffmpegRecheck() async {}

  @override
  Future<Map<String, dynamic>> getGenerationConfig() async =>
      {'config': _deepCopy(generation)};

  @override
  Future<Map<String, dynamic>> putGenerationConfig(
    Map<String, dynamic> config,
  ) async {
    generation = _deepCopy(config);
    generation['version'] = ((generation['version'] as num?)?.toInt() ?? 0) + 1;
    return {'config': _deepCopy(generation)};
  }

  @override
  Future<ai_models.TemplatePage> templates({
    String query = '',
    int page = 1,
    int pageSize = 20,
  }) async {
    final filtered = [
      for (final summary in summaries)
        if (query.trim().isEmpty ||
            summary.id.contains(query.trim()) ||
            summary.name.contains(query.trim()))
          summary,
    ];
    final start = ((page - 1) * pageSize).clamp(0, filtered.length).toInt();
    final end = (start + pageSize).clamp(start, filtered.length).toInt();
    return ai_models.TemplatePage(
      templates: List.unmodifiable(filtered.sublist(start, end)),
      total: filtered.length,
      page: page,
      pageSize: pageSize,
    );
  }

  @override
  Future<ai_models.TemplateDetail> templateDetail(String id, int version) async =>
      detailAt(id, version);

  @override
  Future<ai_models.TemplateDetail> createTemplate(
    Map<String, dynamic> input,
  ) async {
    final detail = detailFromInput(input, 1);
    if (detail.template.id.isEmpty || templateVersions.containsKey(detail.template.id)) {
      throw const ai_api.ApiException(409, '内存模板 ID 为空或已存在');
    }
    return appendDetail(detail);
  }

  @override
  Future<ai_models.TemplateDetail> updateTemplate(
    String id,
    Map<String, dynamic> input,
  ) async {
    final current = detailAt(id, 0);
    final nextInput = {...current.toInputJson(), ...input, 'id': id};
    return appendDetail(detailFromInput(nextInput, current.template.version + 1));
  }

  @override
  Future<ai_models.TemplateDetail> saveGeneration(
    String id,
    ai_models.GenerationConfig generationConfig,
  ) async {
    final current = detailAt(id, 0);
    return appendDetail(ai_models.TemplateDetail(
      template: ai_models.TextTemplateDetailInfo(
        id: current.template.id,
        version: current.template.version + 1,
        name: current.template.name,
        visualRequirement: current.template.visualRequirement,
        cameraRequirement: current.template.cameraRequirement,
        dialogueText: current.template.dialogueText,
      ),
      generation: generationConfig,
      savedAt: DateTime.utc(2026, 1, 1, 1, current.template.version + 1),
    ));
  }

  @override
  Future<void> deleteTemplate(String id) async {
    templateVersions.remove(id);
  }

  @override
  Future<List<ai_models.TemplateSummary>> templateHistory(String id) async => [
        for (final detail in (templateVersions[id] ??
                const <ai_models.TemplateDetail>[])
            .reversed)
          ai_models.TemplateSummary(
            id: detail.template.id,
            version: detail.template.version,
            name: detail.template.name,
            savedAt: detail.savedAt,
          ),
      ];

  @override
  Future<ai_models.TemplateDiff> templateDiff(
    String id,
    int from,
    int to,
  ) async =>
      ai_models.TemplateDiff(detailAt(id, from), detailAt(id, to));

  @override
  Future<ai_models.TemplateDetail> duplicateTemplate(
    String id,
    String newId,
  ) async =>
      duplicateTemplateVersion(id, detailAt(id, 0).template.version, newId);

  @override
  Future<ai_models.TemplateDetail> duplicateTemplateVersion(
    String id,
    int version,
    String newId,
  ) async {
    final source = detailAt(id, version);
    final input = {...source.toInputJson(), 'id': newId};
    if (newId.isEmpty || templateVersions.containsKey(newId)) {
      throw const ai_api.ApiException(409, '内存模板 ID 为空或已存在');
    }
    return appendDetail(detailFromInput(input, 1));
  }

  @override
  Future<ai_models.TemplateDetail> rollbackTemplate(
    String id,
    int version,
  ) async {
    final source = detailAt(id, version);
    final latest = detailAt(id, 0);
    return appendDetail(detailFromInput(
      {...source.toInputJson(), 'id': id},
      latest.template.version + 1,
    ));
  }

  @override
  Future<Map<String, dynamic>> exportTemplate(String id, int version) async =>
      _deepCopy(detailAt(id, version).toInputJson());

  @override
  Future<ai_models.TaskWindow> tasks({
    int beforeSequence = 0,
    int afterSequence = 0,
    int limit = 100,
  }) async {
    final items = [
      for (final task in memoryTasks)
        if ((beforeSequence == 0 || task.sequence < beforeSequence) &&
            (afterSequence == 0 || task.sequence > afterSequence))
          task,
    ]..sort((a, b) => b.sequence.compareTo(a.sequence));
    return ai_models.TaskWindow(
      List.unmodifiable(items.take(limit)),
      items.length,
      false,
      false,
    );
  }

  @override
  Future<ai_models.TaskInfo?> latestTask() async =>
      memoryTasks.isEmpty ? null : memoryTasks.last;

  @override
  Future<ai_models.TaskInfo> taskDetail(String id) async =>
      memoryTasks.singleWhere((task) => task.id == id);

  @override
  Future<ai_models.TaskInfo> createTask(ai_models.PortraitVideoDraft draft) async {
    createRequests.add(draft);
    final sequence = memoryTasks.length + 1;
    final now = DateTime.utc(2026, 1, 1).add(Duration(seconds: sequence));
    final task = ai_models.TaskInfo(
      sequence: sequence,
      id: 'acceptance-$sequence',
      name: draft.name.isEmpty ? '内存正脸任务 $sequence' : draft.name,
      status: 'queued',
      createdAt: now,
      updatedAt: now,
      input: ai_models.PortraitVideoInput(
        image: ai_models.ImageRefInfo(
          imageId: 'memory-image-$sequence',
          sha256: draft.imageSHA256,
        ),
        templateId: draft.templateId,
        templateVersion: draft.templateVersion,
        resolution: draft.resolution,
        durationSeconds: draft.durationSeconds,
        ratio: draft.ratio,
      ),
      localImagePath: draft.localImagePath,
      imageState: '',
      // AI 页面直接调用 openLocalPath；空目录/空产物确保没有真实打开入口。
      outputDir: '',
      outputResolution: draft.outputResolution,
      artifacts: const [],
      runRequested: false,
    );
    memoryTasks.add(task);
    return task;
  }

  @override
  Future<ai_models.TaskInfo> runTask(String id) async => taskDetail(id);

  @override
  Future<ai_models.TaskInfo> stopTask(String id) async => taskDetail(id);

  @override
  Future<ai_models.TaskInfo> downloadTask(String id) async => taskDetail(id);

  @override
  Future<List<ai_models.ArtifactInfo>> artifacts(String id) async => const [];

  @override
  Future<void> deleteTask(String id) async {
    memoryTasks.removeWhere((task) => task.id == id);
  }

  @override
  Future<ai_models.RunStateInfo> runState() async =>
      const ai_models.RunStateInfo();

  @override
  Future<Map<String, dynamic>> modelCenterStatus() async => {
        'available': false,
        'running': false,
        'status': 'isolated',
        'detail': '验收模式不启动或连接模型中心',
      };

  @override
  Future<Map<String, dynamic>> openModelCenter() async => modelCenterStatus();

  @override
  Future<ai_models.HighlightConfigResponse> highlightConfig() async =>
      ai_models.HighlightConfigResponse(highlight, false);

  @override
  Future<ai_models.HighlightConfigResponse> putHighlightConfig(
    ai_models.HighlightConfig config, {
    String apiKey = '',
  }) async {
    highlight = config;
    return ai_models.HighlightConfigResponse(highlight, false);
  }

  @override
  dynamic noSuchMethod(Invocation invocation) =>
      throw UnsupportedError('AI 验收隔离客户端未允许 ${invocation.memberName}');
}

class _AcceptanceFileSelector extends FileSelectorPlatform {
  static final Uint8List portraitPng = base64Decode(
    'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=',
  );

  @override
  Future<XFile?> openFile({
    List<XTypeGroup>? acceptedTypeGroups,
    String? initialDirectory,
    String? confirmButtonText,
  }) async {
    final extensions = [
      for (final group in acceptedTypeGroups ?? const <XTypeGroup>[])
        ...(group.extensions ?? const <String>[]),
    ].map((extension) => extension.toLowerCase()).toSet();
    if (extensions.any(const {'png', 'jpg', 'jpeg'}.contains)) {
      return XFile.fromData(
        portraitPng,
        mimeType: 'image/png',
        path: r'W:\acceptance\virtual-portrait.png',
      );
    }
    if (extensions.any(const {'mp4', 'mov', 'mkv', 'avi', 'm4v', 'webm', 'ts', 'm2ts'}.contains)) {
      // 传统页面只读取 path；空内存字节避免任何本地文件访问。
      return XFile.fromData(
        Uint8List(0),
        path: r'W:\acceptance\virtual-master.mp4',
      );
    }
    // JSON 导入等未审计文件读取一律视为取消。
    return null;
  }

  @override
  Future<List<XFile>> openFiles({
    List<XTypeGroup>? acceptedTypeGroups,
    String? initialDirectory,
    String? confirmButtonText,
  }) async =>
      const [];

  @override
  Future<FileSaveLocation?> getSaveLocation({
    List<XTypeGroup>? acceptedTypeGroups,
    SaveDialogOptions options = const SaveDialogOptions(),
  }) async =>
      null;

  @override
  Future<String?> getDirectoryPathWithOptions(FileDialogOptions options) async =>
      _virtualDirectory;

  @override
  Future<List<String>> getDirectoryPathsWithOptions(
    FileDialogOptions options,
  ) async =>
      const [_virtualDirectory];
}
