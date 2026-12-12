import 'dart:async';
import 'dart:convert';
import 'dart:developer' as developer;

import 'package:flutter/gestures.dart';
import 'package:flutter/material.dart';
import 'package:flutter/scheduler.dart';
import 'package:flutter/services.dart';

import 'package:fengshen_admin_client/api.dart';
import 'package:fengshen_admin_client/config_def.dart';
import 'package:fengshen_admin_client/error_widget_capture.dart';
import 'package:fengshen_admin_client/highlight_params.dart';
import 'package:fengshen_admin_client/main.dart';
import 'package:fengshen_admin_client/params_store.dart';
import 'package:fengshen_admin_client/settings.dart';
import 'package:fengshen_admin_client/state.dart';
import 'package:fengshen_admin_client/widgets/param_field.dart';
import 'package:fengshen_admin_client/window_frame.dart';

/// 字幕重制真实窗口验收入口。
///
/// 页面、表单、自动保存状态机、版本 diff/回滚/锁定均复用生产 Widget。
/// 所有 API 响应来自本进程内存；继承到的任何未覆写 HTTP 方法都会在创建
/// client 前被拦截，不启动引擎，也不连接或改写正式服务。
typedef _SceneDriver = Future<Map<String, Object?>> Function(String scene);

_SceneDriver? _sceneDriver;

Future<void> main() async {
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
  installErrorWidgetCapture();
  await initAdminWindow(title: kAppDisplayName);
  final themeColor = await UiSettings.loadThemeColor();
  final api = _MemoryAdminApi();
  final state = AdminState(baseUrl: 'memory://subtitle-acceptance')
    ..apiFactory = (_, _) => api;
  await state.login('subtitle-acceptance', 'isolated');
  final acceptance = _SubtitleAcceptance(state, api);
  _sceneDriver = acceptance.drive;
  runApp(AdminApp(state: state, initialThemeColor: themeColor));
}

Future<void> _nextFrame() async {
  final frame = Completer<void>();
  SchedulerBinding.instance.addPostFrameCallback((_) => frame.complete());
  SchedulerBinding.instance.scheduleFrame();
  await frame.future;
}

Future<void> _settle([
  Duration delay = const Duration(milliseconds: 80),
]) async {
  await Future<void>.delayed(delay);
  await _nextFrame();
  await _nextFrame();
}

Future<void> _waitUntil(
  bool Function() condition,
  String description, {
  Duration timeout = const Duration(seconds: 5),
}) async {
  final watch = Stopwatch()..start();
  while (!condition()) {
    if (watch.elapsed >= timeout) {
      throw StateError('等待$description超时');
    }
    await Future<void>.delayed(const Duration(milliseconds: 50));
    await _nextFrame();
  }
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
    if (render is RenderBox &&
        render.attached &&
        render.hasSize &&
        render.size.width > 0 &&
        render.size.height > 0) {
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

Element? _keyedOrNull(String key) {
  final matches = _elements().where((element) => element.widget.key == Key(key));
  return matches.isEmpty ? null : matches.last;
}

Element _keyed(String key) {
  final element = _keyedOrNull(key);
  if (element == null) throw StateError('找不到验收控件 $key');
  return element;
}

Element _text(String value) {
  final matches = _elements().where(
    (element) => element.widget is Text && (element.widget as Text).data == value,
  );
  if (matches.isEmpty) throw StateError('找不到验收文字 $value');
  return matches.last;
}

bool _hasTextContaining(String value) => _elements().any(
  (element) =>
      element.widget is Text &&
      ((element.widget as Text).data ?? '').contains(value),
);

Future<void> _revealTextContaining(String value) async {
  final matches = _elements().where(
    (element) =>
        element.widget is Text &&
        ((element.widget as Text).data ?? '').contains(value),
  );
  if (matches.isEmpty) return;
  await Scrollable.ensureVisible(
    matches.last,
    duration: const Duration(milliseconds: 180),
    alignment: 0.2,
  );
  await _settle(const Duration(milliseconds: 220));
}

Future<void> _tapElement(Element element) async {
  await Scrollable.ensureVisible(
    element,
    duration: const Duration(milliseconds: 180),
    alignment: 0.35,
  );
  await _settle(const Duration(milliseconds: 220));
  final box = _boxFor(element);
  final position = box.localToGlobal(box.size.center(Offset.zero));
  const pointer = 71;
  GestureBinding.instance.handlePointerEvent(
    const PointerDownEvent(
      pointer: pointer,
      kind: PointerDeviceKind.touch,
      buttons: kPrimaryButton,
    ).copyWith(position: position),
  );
  await Future<void>.delayed(const Duration(milliseconds: 30));
  GestureBinding.instance.handlePointerEvent(
    const PointerUpEvent(
      pointer: pointer,
      kind: PointerDeviceKind.touch,
    ).copyWith(position: position),
  );
  await _settle();
}

Future<void> _tapText(String value) => _tapElement(_text(value));

Future<void> _tapKey(String key) => _tapElement(_keyed(key));

Element _field(String path) {
  final matches = _elements().where(
    (element) =>
        element.widget is FieldShell &&
        (element.widget as FieldShell).def.key == path,
  );
  if (matches.isEmpty) throw StateError('找不到参数字段 $path');
  return matches.last;
}

Element _descendant<T extends Widget>(Element ancestor) {
  Element? found;
  void visit(Element element) {
    if (found != null) return;
    if (element.widget is T) {
      found = element;
      return;
    }
    element.visitChildren(visit);
  }

  ancestor.visitChildren(visit);
  final element = found;
  if (element == null) throw StateError('找不到 ${T.toString()} 子控件');
  return element;
}

Future<void> _tapFieldControl<T extends Widget>(String path) =>
    _tapElement(_descendant<T>(_field(path)));

void _setEditableKey(String key, String value) {
  final field = _descendant<EditableText>(_keyed(key)).widget as EditableText;
  field.controller.value = TextEditingValue(
    text: value,
    selection: TextSelection.collapsed(offset: value.length),
  );
  field.onChanged?.call(value);
}

Future<void> _controlTap(Future<void> Function() action) async {
  HardwareKeyboard.instance.handleKeyEvent(
    const KeyDownEvent(
      physicalKey: PhysicalKeyboardKey.controlLeft,
      logicalKey: LogicalKeyboardKey.controlLeft,
      timeStamp: Duration.zero,
    ),
  );
  try {
    await action();
  } finally {
    HardwareKeyboard.instance.handleKeyEvent(
      const KeyUpEvent(
        physicalKey: PhysicalKeyboardKey.controlLeft,
        logicalKey: LogicalKeyboardKey.controlLeft,
        timeStamp: Duration.zero,
      ),
    );
  }
}

Map<String, dynamic> _deepCopy(Map<String, dynamic> value) =>
    (jsonDecode(jsonEncode(value)) as Map).cast<String, dynamic>();

Map<String, dynamic> _config({String mode = 'off'}) {
  final subtitle = _deepCopy(subtitleDefaults);
  (subtitle['processing'] as Map<String, dynamic>)['mode'] = mode;
  return <String, dynamic>{
    'versions_per_process': 2,
    // 字幕靠近 JSON 顶部，legacy/new diff 能在真实视口直接看到该域。
    'subtitle': subtitle,
    'master': <String, dynamic>{
      'assembly': <String, dynamic>{'target_duration_sec': 900},
    },
    'dedup': <String, dynamic>{},
    'overlay': <String, dynamic>{},
    'encoding': <String, dynamic>{},
    'spec': <String, dynamic>{},
    'concurrency': <String, dynamic>{},
    'highlight': <String, dynamic>{
      'analysis_chain': highlightAnalysisChainAudioTextStreamV1,
      'audio_feature_schema': highlightAudioFeatureSchemaV1,
      'export': <String, dynamic>{
        'export_duration_seconds': <String, dynamic>{'min': 3, 'max': 60},
      },
      'media': <String, dynamic>{
        'subtitle_enabled': true,
        'scene_threshold': 0.3,
      },
    },
  };
}

Map<String, dynamic> _legacyConfig() {
  final legacy = _config();
  legacy.remove('subtitle');
  return <String, dynamic>{
    // 标记置顶，真实只读列表的首屏即可证明打开的是 legacy payload。
    'acceptance_legacy': <String, dynamic>{
      'schema': 1,
      'read_only': true,
    },
    for (final entry in legacy.entries) entry.key: entry.value,
  };
}

Map<String, dynamic> _explicitSubtitleConfig() {
  final config = _config(mode: 'remaster');
  final subtitle = config['subtitle'] as Map<String, dynamic>;
  final text = subtitle['text'] as Map<String, dynamic>;
  text['conversion'] = 'none';
  text['rewrite'] = false;
  final style = subtitle['style'] as Map<String, dynamic>;
  style['override_font'] = false;
  style['font_size'] = 0;
  (subtitle['output'] as Map<String, dynamic>)['verify'] = false;
  config['future_extension'] = <String, dynamic>{
    'enabled': true,
    'mode': 'preserved',
  };
  return config;
}

class _SubtitleAcceptance {
  _SubtitleAcceptance(this.state, this.api);

  final AdminState state;
  final _MemoryAdminApi api;

  ConfigStore get store => state.paramsV2;

  Future<void> _openPage(String navId) async {
    await _tapKey('nav-item-$navId');
    await _settle(const Duration(milliseconds: 320));
  }

  Future<void> _reset(
    Map<String, dynamic> config, {
    Map<int, Map<String, dynamic>>? history,
    int version = 1,
  }) async {
    api.reset(config, history: history, version: version);
    store.reset();
    await store.ensureLoaded();
    await _settle();
  }

  Future<void> _prepareSubtitle(Map<String, dynamic> config) async {
    // 先离开旧页面，确保 ConfigWorkspace 的折叠/滚动状态不串场景。
    await _openPage('v2:master');
    await _reset(config);
    await _openPage('v2:subtitle');
  }

  Future<void> _prepareHighlight(Map<String, dynamic> config) async {
    await _openPage('v2:master');
    await _reset(config);
    await _openPage('v2:highlight');
  }

  Future<void> _prepareVersions(
    Map<String, dynamic> current,
    Map<int, Map<String, dynamic>> history,
  ) async {
    // VersionsPage 有内部选择缓存；每次从另一真实页面重新进入。
    await _openPage('v2:subtitle');
    await _reset(current, history: history, version: 2);
    await _openPage('v2:versions');
    await _waitUntil(
      () => _keyedOrNull('v2:version-item-${api.currentVersion}') != null,
      '历史版本列表',
    );
  }

  Future<Map<String, Object?>> drive(String requestedScene) async {
    await _waitUntil(
      () => _keyedOrNull('nav-item-v2:master') != null,
      '真实管理窗口首帧',
      timeout: const Duration(seconds: 15),
    );
    final separator = requestedScene.indexOf('/');
    final scene = separator < 0
        ? requestedScene
        : requestedScene.substring(0, separator);
    final subscene = separator < 0
        ? ''
        : requestedScene.substring(separator + 1);
    switch (scene) {
      case '01-subtitle-off':
        if (subscene.isNotEmpty) throw StateError('未知 Off 子场景 $subscene');
        await _prepareSubtitle(_config());
      case '02-subtitle-remove':
        await _prepareSubtitle(_config(mode: 'remove'));
        if (subscene.isEmpty || subscene == 'detection') {
          await _tapKey('config-section-nav-subtitle-1');
        } else if (subscene == 'text') {
          await _tapKey('config-section-nav-subtitle-2');
        } else {
          throw StateError('未知 Remove 配置子场景 $subscene');
        }
      case '03-subtitle-remaster':
        final config = _config(mode: 'remaster');
        final subtitle = config['subtitle'] as Map<String, dynamic>;
        final text = subtitle['text'] as Map<String, dynamic>;
        text['conversion'] = 's2t';
        text['rewrite'] = true;
        final style = subtitle['style'] as Map<String, dynamic>;
        style['override_font'] = true;
        style['font_file'] = 'SourceHanSerifCN-Regular.ttf';
        await _prepareSubtitle(config);
        if (subscene.isEmpty || subscene == 'text') {
          await _tapKey('config-section-nav-subtitle-2');
        } else if (subscene == 'style') {
          await _tapKey('config-section-nav-subtitle-3');
        } else if (subscene == 'output') {
          await _tapKey('config-section-nav-subtitle-4');
        } else {
          throw StateError('未知 Remaster 配置子场景 $subscene');
        }
      case '04-form-json-explicit-values':
        final config = _explicitSubtitleConfig();
        await _prepareVersions(config, <int, Map<String, dynamic>>{2: config});
        await _revealTextContaining('"subtitle": {');
      case '05-json-invalid-extension':
        await _invalidThenExtendedJson();
      case '06-autosave-readback':
        await _autosaveReadback();
      case '07-autosave-conflict':
        await _autosaveConflict();
      case '08-history-old-diff':
        await _legacyDiff();
      case '09-history-copy-rollback':
        await _copyRollback();
      case '10-history-lock':
        await _lockHistory();
      case '11-highlight-sidecar-copy':
        await _highlightSidecar();
      default:
        throw StateError('未知管理版验收场景 $scene');
    }
    await _settle();
    return <String, Object?>{
      'ok': true,
      'scene': scene,
      'version': store.version,
      'memoryVersion': api.currentVersion,
      'getCount': api.getCount,
      'putCount': api.putCount,
      'conflictCount': api.conflictCount,
    };
  }

  Future<void> _invalidThenExtendedJson() async {
    final valid = _explicitSubtitleConfig();
    final invalid = _deepCopy(valid);
    ((invalid['subtitle'] as Map<String, dynamic>)['output']
        as Map<String, dynamic>)['write_ass'] = false;
    await _prepareVersions(valid, <int, Map<String, dynamic>>{2: valid});
    final putsBefore = api.putCount;
    await _tapKey('paste-create-btn');
    _setEditableKey(
      'paste-json-field',
      const JsonEncoder.withIndent('    ').convert(invalid),
    );
    await _tapKey('paste-create-confirm');
    await _waitUntil(
      () => _hasTextContaining('subtitle.output.write_ass 必须开启'),
      '非法字幕输出校验',
    );
    if (api.putCount != putsBefore) {
      throw StateError('非法 Remaster 输出不应触发保存');
    }

    // 同一真实对话框改为合法 JSON；顶层未知扩展必须随完整 payload 保存并回读。
    _setEditableKey(
      'paste-json-field',
      const JsonEncoder.withIndent('    ').convert(valid),
    );
    await _tapKey('paste-create-confirm');
    await _waitUntil(
      () => api.currentVersion == 3 && store.version == 3,
      '合法扩展保存与回读',
    );
    if (getPath(store.data, 'future_extension.enabled') != true) {
      throw StateError('合法顶层未知扩展未保留');
    }
    await _waitUntil(
      () => _keyedOrNull('v2:version-item-3') != null,
      '新版本历史行',
    );
    await _tapKey('v2:version-item-3');
    await _revealTextContaining('"future_extension"');

    final second = _config(mode: 'remaster');
    final subtitle = second['subtitle'] as Map<String, dynamic>;
    final detection = subtitle['detection'] as Map<String, dynamic>;
    detection['band_start'] = 0.66;
    detection['scene_threshold'] = 0.8;
    detection['close_gap'] = 12;
    detection['edge_pad'] = 1;
    detection['motion'] = true;
    detection['alpha'] = true;
    detection['grain'] = false;
    final text = subtitle['text'] as Map<String, dynamic>;
    text['conversion'] = 't2s';
    text['rewrite'] = false;
    final style = subtitle['style'] as Map<String, dynamic>;
    style['override_font'] = false;
    style['font_size'] = 44;
    style['max_lines'] = 2;
    style['bottom_margin'] = 32;
    style['outline'] = 1;
    style['shadow'] = 2;
    final output = subtitle['output'] as Map<String, dynamic>;
    output['verify'] = false;
    output['crf'] = 23;

    await _tapKey('paste-create-btn');
    _setEditableKey(
      'paste-json-field',
      const JsonEncoder.withIndent('    ').convert(second),
    );
    await _tapKey('paste-create-confirm');
    await _waitUntil(
      () => api.currentVersion == 4 && store.version == 4,
      '第二组多字幕块保存与回读',
    );
    const expected = <String, Object?>{
      'subtitle.processing.mode': 'remaster',
      'subtitle.detection.band_start': 0.66,
      'subtitle.detection.scene_threshold': 0.8,
      'subtitle.detection.close_gap': 12,
      'subtitle.detection.edge_pad': 1,
      'subtitle.detection.motion': true,
      'subtitle.detection.alpha': true,
      'subtitle.detection.grain': false,
      'subtitle.text.conversion': 't2s',
      'subtitle.text.rewrite': false,
      'subtitle.style.override_font': false,
      'subtitle.style.font_size': 44,
      'subtitle.style.max_lines': 2,
      'subtitle.style.bottom_margin': 32,
      'subtitle.style.outline': 1,
      'subtitle.style.shadow': 2,
      'subtitle.output.write_srt': true,
      'subtitle.output.write_ass': true,
      'subtitle.output.burn_in': true,
      'subtitle.output.verify': false,
      'subtitle.output.crf': 23,
    };
    for (final entry in expected.entries) {
      if (getPath(store.data, entry.key) != entry.value) {
        throw StateError('多字幕块回读漂移：${entry.key}');
      }
    }
    await _tapKey('v2:version-item-4');
    await _revealTextContaining('"conversion": "t2s"');
  }

  Future<void> _autosaveReadback() async {
    final config = _config(mode: 'remaster');
    ((config['subtitle'] as Map<String, dynamic>)['text']
        as Map<String, dynamic>)['rewrite'] = true;
    await _prepareSubtitle(config);
    await _tapKey('config-section-nav-subtitle-2');
    final readsBefore = api.getCount;
    await _tapFieldControl<Switch>('subtitle.text.rewrite');
    await _waitUntil(
      () =>
          store.savePhase == SavePhase.saved &&
          store.version == 2 &&
          api.getCount > readsBefore,
      '自动保存及服务端回读',
    );
    if (getPath(store.data, 'subtitle.text.rewrite') != false ||
        getPath(api.lastPutPayload!, 'subtitle.text.rewrite') != false) {
      throw StateError('显式 false 未经过真实自动保存和回读');
    }
  }

  Future<void> _autosaveConflict() async {
    final config = _config(mode: 'remaster');
    ((config['subtitle'] as Map<String, dynamic>)['text']
        as Map<String, dynamic>)['rewrite'] = true;
    await _prepareSubtitle(config);
    await _tapKey('config-section-nav-subtitle-2');

    // 隔离内存中的“他人写入”：远端推进到 v2，本地 store 仍持 v1。
    final remote = _deepCopy(config);
    final remoteSubtitle = remote['subtitle'] as Map<String, dynamic>;
    final remoteText = remoteSubtitle['text'] as Map<String, dynamic>;
    remoteText['conversion'] = 's2t';
    remoteText['rewrite'] = true;
    (remoteSubtitle['detection'] as Map<String, dynamic>)['edge_pad'] = 7;
    api.advanceRemote(remote);

    // 本地把 rewrite 改为 false；真实防抖 PUT 收到 409 后必须由远端接管。
    await _tapFieldControl<Switch>('subtitle.text.rewrite');
    await _waitUntil(
      () =>
          api.conflictCount == 1 &&
          store.version == 2 &&
          store.lastOrigin == EditOrigin.remote &&
          _hasTextContaining('参数已被他人修改,已加载最新版本'),
      '409 冲突远端接管',
    );
    if (getPath(store.data, 'subtitle.text.rewrite') != true ||
        getPath(store.data, 'subtitle.text.conversion') != 's2t' ||
        getPath(store.data, 'subtitle.detection.edge_pad') != 7) {
      throw StateError('409 后页面未采用完整远端快照');
    }
    // 再等一个完整防抖窗口，确认被拒绝的本地 false 不会补发覆盖远端。
    await _settle(const Duration(milliseconds: 1200));
    if (api.putCount != 1 || api.currentVersion != 2) {
      throw StateError('409 接管后重放了被拒绝的本地编辑');
    }
  }

  Future<void> _legacyDiff() async {
    final legacy = _legacyConfig();
    final current = _config(mode: 'remove');
    ((current['subtitle'] as Map<String, dynamic>)['text']
        as Map<String, dynamic>)['rewrite'] = false;
    final legacyBefore = jsonEncode(legacy);
    await _prepareVersions(current, <int, Map<String, dynamic>>{
      1: legacy,
      2: current,
    });

    // 先打开 legacy 单版本只读视图，再 Ctrl+单击新版本进入真实双版本 diff。
    await _tapKey('v2:version-item-1');
    await _waitUntil(
      () => _hasTextContaining('"acceptance_legacy"'),
      'legacy 只读历史详情',
    );
    if (store.data.containsKey('subtitle') != true ||
        getPath(store.data, 'subtitle.processing.mode') != 'remove') {
      throw StateError('查看 legacy 历史改写了当前配置');
    }
    await _controlTap(() => _tapKey('v2:version-item-2'));
    await _waitUntil(
      () => _keyedOrNull('v2:sign-chip-2') != null,
      'legacy/new 双版本 diff',
    );
    await _revealTextContaining('"subtitle": {');
    if (jsonEncode(api.history[1]) != legacyBefore ||
        api.history[1]!.containsKey('subtitle')) {
      throw StateError('legacy 历史被迁移或补写了 subtitle 域');
    }
  }

  Future<void> _copyRollback() async {
    final historical = _explicitSubtitleConfig();
    final current = _config();
    final historicalBefore = jsonEncode(historical);
    await _prepareVersions(current, <int, Map<String, dynamic>>{
      1: historical,
      2: current,
    });
    await _tapKey('v2:copy-version-1');
    await _tapKey('v2:version-item-1');
    await _tapKey('rollback-btn');
    await _tapText('回滚');
    await _waitUntil(
      () => store.version == 3 && api.currentVersion == 3,
      '历史回滚及当前配置重读',
    );
    if (getPath(store.data, 'subtitle.text.conversion') != 'none' ||
        getPath(store.data, 'subtitle.text.rewrite') != false ||
        getPath(store.data, 'subtitle.style.font_size') != 0 ||
        getPath(store.data, 'future_extension.enabled') != true ||
        jsonEncode(api.history[1]) != historicalBefore) {
      throw StateError('回滚未完整保留字幕显式值/扩展，或改写了历史');
    }
  }

  Future<void> _lockHistory() async {
    final current = _explicitSubtitleConfig();
    final legacy = _legacyConfig();
    await _prepareVersions(current, <int, Map<String, dynamic>>{
      1: legacy,
      2: current,
    });
    await _tapKey('lock-version-button');
    _setEditableKey('lock-max-version-field', '3.13.15');
    await _tapKey('lock-confirm-button');
    await _waitUntil(
      () => api.locks.any((lock) => lock.version == 2),
      '字幕历史锁定线',
    );
    final snapshot = api.lockSnapshots[2];
    if (snapshot == null ||
        getPath(snapshot, 'subtitle.text.rewrite') != false ||
        getPath(snapshot, 'future_extension.enabled') != true ||
        api.history[1]!.containsKey('subtitle')) {
      throw StateError('锁定快照未保留完整字幕 payload 或 legacy 被补域');
    }
  }

  Future<void> _highlightSidecar() async {
    final config = _config();
    final subtitleBefore = jsonEncode(config['subtitle']);
    ((config['highlight'] as Map<String, dynamic>)['media']
        as Map<String, dynamic>)['subtitle_enabled'] = false;
    await _prepareHighlight(config);
    await _tapKey('config-section-nav-highlight-media');
    await _settle(const Duration(milliseconds: 350));
    if (getPath(store.data, 'highlight.media.subtitle_enabled') != false ||
        jsonEncode(store.data['subtitle']) != subtitleBefore ||
        api.putCount != 0) {
      throw StateError('打开高光 sidecar 文案不应改写 subtitle_enabled 或字幕域');
    }
  }
}

/// 仅实现真实页面会触达的内存 API。任何漏覆写的网络方法都会被 super 的
/// clientFactory 在发起请求前拦截。
class _MemoryAdminApi extends AdminApi {
  _MemoryAdminApi()
    : super(
        'memory://subtitle-acceptance',
        'isolated-session',
        clientFactory: () {
          throw StateError('字幕验收隔离：禁止 HTTP 请求');
        },
      );

  Map<String, dynamic> current = <String, dynamic>{};
  Map<int, Map<String, dynamic>> history = <int, Map<String, dynamic>>{};
  int currentVersion = 0;
  int getCount = 0;
  int putCount = 0;
  int conflictCount = 0;
  int? lastBaseVersion;
  int? lastRollback;
  Map<String, dynamic>? lastPutPayload;
  final List<ParamLockEntry> locks = <ParamLockEntry>[];
  final Map<int, Map<String, dynamic>> lockSnapshots =
      <int, Map<String, dynamic>>{};

  void reset(
    Map<String, dynamic> config, {
    Map<int, Map<String, dynamic>>? history,
    int version = 1,
  }) {
    current = _deepCopy(config);
    currentVersion = version;
    this.history = <int, Map<String, dynamic>>{
      for (final entry in (history ?? <int, Map<String, dynamic>>{
            version: config,
          }).entries)
        entry.key: _deepCopy(entry.value),
    };
    getCount = 0;
    putCount = 0;
    conflictCount = 0;
    lastBaseVersion = null;
    lastRollback = null;
    lastPutPayload = null;
    locks.clear();
    lockSnapshots.clear();
  }

  void advanceRemote(Map<String, dynamic> next) {
    current = _deepCopy(next);
    currentVersion++;
    history[currentVersion] = _deepCopy(current);
  }

  @override
  Future<Session> login(String username, String password) async =>
      const Session('isolated-session', 'subtitle-acceptance', 'admin');

  @override
  Future<Session> renew() async =>
      const Session('isolated-session', 'subtitle-acceptance', 'admin');

  @override
  Future<({String username, String role})> me() async =>
      (username: 'subtitle-acceptance', role: 'admin');

  @override
  Future<void> logout({bool revoke = true}) async {}

  @override
  Future<CardPage> cards(
    CardFilter filter, {
    String cursor = '',
    int limit = 50,
  }) async => const CardPage(<AdminCard>[], '');

  @override
  Future<Map<String, dynamic>> resourceUsage() async => <String, dynamic>{
    'cpu_usage': 0.0,
    'gpu_usage': 0.0,
    'mem_usage': 0.0,
  };

  @override
  Future<ParamsSnapshot> params() async {
    getCount++;
    return ParamsSnapshot(currentVersion, jsonEncode(current));
  }

  @override
  Future<int> putParams(
    Map<String, dynamic> payload, {
    required int baseVersion,
  }) async {
    putCount++;
    lastBaseVersion = baseVersion;
    lastPutPayload = _deepCopy(payload);
    if (baseVersion != currentVersion) {
      conflictCount++;
      throw ApiException(
        409,
        'CONFLICT',
        '验收内存远端已推进到 v$currentVersion',
        conflictSnapshot: ParamsSnapshot(currentVersion, jsonEncode(current)),
      );
    }
    current = _deepCopy(payload);
    currentVersion++;
    history[currentVersion] = _deepCopy(current);
    return currentVersion;
  }

  @override
  Future<List<ParamHistEntry>> paramsHistory() async {
    final versions = history.keys.toList()..sort((a, b) => b.compareTo(a));
    return <ParamHistEntry>[
      for (final version in versions)
        ParamHistEntry(
          version,
          1759651200 + version * 86400,
          version == 1 ? 'legacy-admin' : 'subtitle-acceptance',
        ),
    ];
  }

  @override
  Future<ParamHistDetail> paramsHistoryDetail(int version) async {
    final payload = history[version];
    if (payload == null) {
      throw const ApiException(404, 'NOT_FOUND', '内存历史版本不存在');
    }
    return ParamHistDetail(
      version,
      1759651200 + version * 86400,
      version == 1 ? 'legacy-admin' : 'subtitle-acceptance',
      _deepCopy(payload),
    );
  }

  @override
  Future<int> rollbackParams(int version) async {
    lastRollback = version;
    final payload = history[version];
    if (payload == null) {
      throw const ApiException(404, 'NOT_FOUND', '内存历史版本不存在');
    }
    current = _deepCopy(payload);
    currentVersion++;
    history[currentVersion] = _deepCopy(current);
    return currentVersion;
  }

  @override
  Future<List<ParamLockEntry>> paramLocks() async => List<ParamLockEntry>.of(locks);

  @override
  Future<ParamLockEntry> createParamLock(
    int version,
    String maxClientVersion,
  ) async {
    final payload = history[version];
    if (payload == null) {
      throw const ApiException(404, 'NOT_FOUND', '内存历史版本不存在');
    }
    lockSnapshots[version] = _deepCopy(payload);
    final entry = ParamLockEntry(
      locks.length + 1,
      maxClientVersion,
      version,
      1759737600 + locks.length,
      'subtitle-acceptance',
    );
    locks.add(entry);
    return entry;
  }

  @override
  Future<ParamLockDetail> paramLockDetail(int id) async {
    final entry = locks.singleWhere((lock) => lock.id == id);
    return ParamLockDetail(
      entry.id,
      entry.maxClientVersion,
      entry.version,
      entry.createdAt,
      entry.actor,
      _deepCopy(lockSnapshots[entry.version]!),
    );
  }

  @override
  Future<void> deleteParamLock(int id) async {
    locks.removeWhere((lock) => lock.id == id);
  }
}
