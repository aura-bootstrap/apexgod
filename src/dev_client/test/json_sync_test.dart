import 'dart:convert';
import 'dart:io';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_dev_client/modes/traditional/app_shell.dart';
import 'package:fengshen_dev_client/work_mode.dart';
import 'package:fengshen_dev_client/modes/traditional/app_state.dart';
import 'package:fengshen_dev_client/modes/traditional/engine_client.dart';
import 'package:fengshen_dev_client/modes/traditional/models.dart';
import 'package:fengshen_dev_client/modes/traditional/pages/config_page.dart';
import 'package:fengshen_dev_client/modes/traditional/widgets/param_field.dart';
import 'package:fengshen_dev_client/theme.dart';

/// 假引擎:内存 config + putConfig 记录(config-zone-dual-view T9)。
class _FakeClient extends EngineClient {
  _FakeClient() : super();

  Map<String, dynamic> cfg = {
    'master': {
      'assembly': {'target_duration_sec': 900, 'minimum_overlap_sec': 1},
      'overlap_detection': {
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
    'subtitle': jsonDecode(jsonEncode(subtitleDefaults)),
  };
  int putCalls = 0;
  Map<String, dynamic>? lastPut;
  Object? putError;

  @override
  Future<List<String>> fonts() async =>
      const [defaultSubtitleFontFile, 'TaskFont.otf'];

  @override
  Future<Map<String, dynamic>> getConfig() async => cfg;

  @override
  Future<int?> putConfig(Map<String, dynamic> c, {int? baseVersion}) async {
    putCalls++;
    final e = putError;
    if (e != null) throw e;
    lastPut = c;
    cfg = jsonDecode(jsonEncode(c)) as Map<String, dynamic>;
    return null;
  }
}

AppState _stateWith(_FakeClient c) {
  final st = AppState(c);
  st.config = jsonDecode(jsonEncode(c.cfg)) as Map<String, dynamic>;
  return st;
}

/// 假引擎:磁盘=完整六域;PUT 语义=深合并(只覆盖显式提交键),GET 返回磁盘态——
/// 与真引擎一致,用于验证「保存后回读补全」。
class _MergingClient extends EngineClient {
  final Map<String, dynamic> disk = {
    'master': {
      'assembly': {'target_duration_sec': 900, 'minimum_overlap_sec': 1},
      'overlap_detection': {
        'window_sec': 120,
        'sample_fps': 2,
        'hash_size': 8,
        'max_hamming_distance': 10,
      },
      'cropping': {'mode': 'full'},
    },
    'dedup': <String, dynamic>{},
    'overlay': <String, dynamic>{},
    'encoding': <String, dynamic>{},
    'spec': <String, dynamic>{},
    'concurrency': <String, dynamic>{},
    'subtitle': jsonDecode(jsonEncode(subtitleDefaults)),
  };
  int putCalls = 0;

  @override
  Future<Map<String, dynamic>> getConfig() async =>
      jsonDecode(jsonEncode(disk)) as Map<String, dynamic>;

  @override
  Future<int?> putConfig(Map<String, dynamic> c, {int? baseVersion}) async {
    putCalls++;
    _mergeInto(disk, c);
    return null;
  }
}

void _mergeInto(Map<String, dynamic> base, Map<String, dynamic> patch) {
  patch.forEach((k, v) {
    final cur = base[k];
    if (v is Map && cur is Map) {
      _mergeInto(cur.cast<String, dynamic>(), v.cast<String, dynamic>());
    } else {
      base[k] = v;
    }
  });
}

/// 大视口 + CJK 字体(同 zz_ui_shots 惯例):默认 800x600 + Ahem 字体下
/// 侧栏 8 项与品牌头会假性溢出。
Future<ThemeData> _uiTheme(WidgetTester t) async {
  t.view.physicalSize = const Size(1440, 900);
  t.view.devicePixelRatio = 1.0;
  addTearDown(t.view.resetPhysicalSize);
  const candidates = [
    'C:/Windows/Fonts/simhei.ttf',
    'C:/Windows/Fonts/simkai.ttf',
    'C:/Windows/Fonts/simsun.ttc',
  ];
  for (final p in candidates) {
    final f = File(p);
    if (!f.existsSync()) continue;
    final bytes = f.readAsBytesSync();
    final loader = FontLoader('CJK')
      ..addFont(Future.value(ByteData.view(bytes.buffer)));
    try {
      await loader.load();
      break;
    } catch (_) {
      continue;
    }
  }
  final base = buildAppTheme();
  return base.copyWith(
    textTheme: base.textTheme.apply(fontFamily: 'CJK'),
    primaryTextTheme: base.primaryTextTheme.apply(fontFamily: 'CJK'),
  );
}

Widget _app(AppState st, Widget Function() buildPage, ThemeData theme) =>
    MaterialApp(
      theme: theme,
      // 同生产端 Root:AnimatedBuilder 监听 state,notify 才能驱动壳/页重建;
      // page 每次新建实例(否则同实例被 Flutter 跳过重建)
      home: AnimatedBuilder(
        animation: st,
        builder: (context, _) => AppShell(
          state: st,
          currentNav: 'master',
          onNav: (_) {},
          workMode: WorkMode.traditional,
          onSwitchWorkMode: (_) async => null,
          child: buildPage(),
        ),
      ),
    );

Finder _targetDurationField() => find.byWidgetPredicate((widget) =>
    widget is TextFieldWidget &&
    widget.def.key == 'master.assembly.target_duration_sec');

void main() {
  testWidgets('旧配置缺 subtitle 时表单显示默认值且不迁移原始数据', (t) async {
    final c = _FakeClient();
    c.cfg = <String, dynamic>{
      'subtitle': <String, dynamic>{
        'text': <String, dynamic>{'rewrite': false},
      },
    };
    final st = _stateWith(c);
    final page = configPages.singleWhere((page) => page.navId == 'subtitle');
    await t.pumpWidget(
      _app(st, () => ConfigPageView(state: st, page: page), await _uiTheme(t)),
    );
    await t.pump();
    await t.pump();
    expect(find.text('保留原字幕 (off)'), findsOneWidget);
    expect(find.text('0.58'), findsNothing);
    expect(find.text('底部检测带起点', findRichText: true), findsNothing);
    expect(
      find.byWidgetPredicate(
        (widget) =>
            widget is BoolField &&
            widget.def.key == 'subtitle.text.rewrite' &&
            !widget.value,
      ),
      findsOneWidget,
    );
    expect(getPath(st.config, 'subtitle.processing.mode'), isNull);
    expect(getPath(st.config, 'subtitle.detection.band_start'), isNull);
    expect(getPath(st.config, 'subtitle.text.rewrite'), isFalse);
  });

  testWidgets('表单编辑:configPrettyJson 投影跟随 + 防抖 1s 自动保存 + 状态栏自动保存态', (t) async {
    final theme = await _uiTheme(t);
    final c = _FakeClient();
    final st = _stateWith(c);
    final page = configPages.firstWhere((p) => p.navId == 'master');
    await t.pumpWidget(
        _app(st, () => ConfigPageView(state: st, page: page), theme));
    await t.pump();
    // 初始投影 pretty(config)
    expect(st.configPrettyJson, contains('\n    "master": {'));
    expect(st.configPrettyJson, contains('\n            "target_duration_sec": 900'));

    // 表单侧改动(等价控件 onChanged)→ JSON 投影跟随(lastOrigin=form)
    st.editConfig('master.assembly.target_duration_sec', 1200);
    await t.pump();
    expect(st.configPrettyJson, contains('"target_duration_sec": 1200'));

    // 防抖:中途不发,1s 到点自动保存(FR-8/C-1)
    await t.pump(const Duration(milliseconds: 500));
    expect(c.putCalls, 0);
    await t.pump(const Duration(milliseconds: 700));
    await t.pump();
    await t.pump();
    expect(c.putCalls, 1);
    expect(getPath(c.lastPut!, 'master.assembly.target_duration_sec'), 1200);
    expect(find.text('已自动保存'), findsNothing); // saved 不播报(自动保存是默认行为)
  });

  testWidgets('字幕五叶表单与 JSON 同树:显式 false/none/0 经自动保存原样保留', (t) async {
    final theme = await _uiTheme(t);
    final c = _FakeClient();
    ((c.cfg['subtitle'] as Map<String, dynamic>)['output']
        as Map<String, dynamic>)['crf'] = 0;
    final st = _stateWith(c);
    addTearDown(st.dispose);
    st.editConfig('subtitle.processing.mode', 'remaster');
    final page = configPages.singleWhere((p) => p.navId == 'subtitle');
    await t.pumpWidget(_app(st, () => ConfigPageView(state: st, page: page), theme));
    await t.pump();

    BoolField flag(String key) => t.widget(find.byWidgetPredicate(
        (widget) => widget is BoolField && widget.def.key == key));
    DropdownField dropdown(String key) => t.widget(find.byWidgetPredicate(
        (widget) => widget is DropdownField && widget.def.key == key));

    dropdown('subtitle.text.conversion').onChanged('none');
    flag('subtitle.text.rewrite').onChanged(false);
    flag('subtitle.style.override_font').onChanged(false);
    dropdown('subtitle.style.font_file').onChanged('TaskFont.otf');
    await t.pump();
    expect(getPath(st.config, 'subtitle.text.conversion'), 'none');
    expect(getPath(st.config, 'subtitle.text.rewrite'), isFalse);
    expect(getPath(st.config, 'subtitle.style.override_font'), isFalse);
    expect(getPath(st.config, 'subtitle.style.font_file'), 'TaskFont.otf');
    expect(getPath(st.config, 'subtitle.style.font_size'), 0);
    expect(getPath(st.config, 'subtitle.output.crf'), 0);
    expect(st.configPrettyJson, contains('"conversion": "none"'));
    expect(st.configPrettyJson, contains('"rewrite": false'));
    expect(st.configPrettyJson, contains('"override_font": false'));
    expect(st.configPrettyJson, contains('"font_file": "TaskFont.otf"'));
    expect(st.configPrettyJson, contains('"font_size": 0'));
    expect(st.configPrettyJson, contains('"crf": 0'));
    expect(st.jsonError, isEmpty);

    await t.pump(const Duration(milliseconds: 1200));
    await t.pump();
    await t.pump();
    expect(c.putCalls, 1);
    expect(getPath(c.lastPut!, 'subtitle.text.conversion'), 'none');
    expect(getPath(c.lastPut!, 'subtitle.text.rewrite'), isFalse);
    expect(getPath(c.lastPut!, 'subtitle.style.override_font'), isFalse);
    expect(getPath(c.lastPut!, 'subtitle.style.font_file'), 'TaskFont.otf');
    expect(getPath(c.lastPut!, 'subtitle.style.font_size'), 0);
    expect(getPath(c.lastPut!, 'subtitle.output.crf'), 0);
    expect(getPath(c.lastPut!, 'subtitle.processing.mode'), 'remaster');
    expect(getPath(c.lastPut!, 'subtitle.mode'), isNull);
    expect(c.lastPut!['subtitle'], isA<Map<String, dynamic>>());
  });

  testWidgets('JSON → 表单:setConfigJson 合法值反映到表单控件', (t) async {
    final theme = await _uiTheme(t);
    final c = _FakeClient();
    final st = _stateWith(c);
    final page = configPages.firstWhere((p) => p.navId == 'master');
    await t.pumpWidget(
        _app(st, () => ConfigPageView(state: st, page: page), theme));
    await t.pump();
    expect(
      find.descendant(of: _targetDurationField(), matching: find.text('900')),
      findsOneWidget,
    ); // decimal 控件回显当前值

    // 合法 JSON → 整体替换 → 表单控件同步;六项并发配置无损保存
    st.setConfigJson(
        '{"master":{"assembly":{"target_duration_sec":66,"minimum_overlap_sec":1},"overlap_detection":{"window_sec":120,"sample_fps":2,"hash_size":8,"max_hamming_distance":10}},"dedup":{},"overlay":{},"encoding":{},"spec":{},"concurrency":{"task_scheduling":{"worker_count":2,"versions_per_task":3},"ffmpeg_threads":{"decoder_threads":4,"filter_threads":5,"complex_filter_threads":6,"encoder_threads":7}}}');
    await t.pump();
    expect(
      find.descendant(of: _targetDurationField(), matching: find.text('66')),
      findsOneWidget,
    );
    expect(getPath(st.config, 'master.assembly.target_duration_sec'), 66);
    expect(getPath(st.config, 'concurrency.task_scheduling.worker_count'), 2);
    expect(getPath(st.config, 'concurrency.ffmpeg_threads.encoder_threads'), 7);
    expect(st.config, isNot(contains('workers')));

    await t.pump(const Duration(milliseconds: 1200)); // 放完防抖保存
    await t.pump();
    await t.pump();
    expect(c.putCalls, 1);
    expect(getPath(c.lastPut!, 'concurrency.task_scheduling.versions_per_task'), 3);
    expect(getPath(c.lastPut!, 'concurrency.ffmpeg_threads.complex_filter_threads'), 6);
    expect(c.lastPut!, isNot(contains('workers')));
  });

  test('JSON 写回:非法 JSON 置 jsonError 不写回;合法整体替换', () async {
    final c = _FakeClient();
    final st = _stateWith(c);

    // 非法 JSON:错误提示,data 不变、不触发保存(FR-4)
    st.setConfigJson('{broken');
    expect(st.jsonError, contains('JSON 语法错误'));
    expect(getPath(st.config, 'master.assembly.target_duration_sec'), 900);
    await Future<void>.delayed(const Duration(milliseconds: 1200));
    expect(c.putCalls, 0);

    // 修正 → 错误清空,data 整体替换
    st.setConfigJson(
        '{"master":{"assembly":{"target_duration_sec":77}},"dedup":{},"overlay":{},"encoding":{},"spec":{},"concurrency":{}}');
    expect(st.jsonError, isEmpty);
    expect(getPath(st.config, 'master.assembly.target_duration_sec'), 77);
    await Future<void>.delayed(const Duration(milliseconds: 1200));
    expect(c.putCalls, 1);
    expect(getPath(c.lastPut!, 'master.assembly.target_duration_sec'), 77);
    st.dispose();
  });

  test('AppState 状态机:校验失败(422)→ failed 不落盘;防抖连发合并为一发', () async {
    final c = _FakeClient();
    final st = _stateWith(c);

    // 校验失败:引擎 422 → 相位 failed + saveError 呈现问题串 + 未落盘(C-4)
    c.putError = ConfigValidationException(
        [const FieldIssue('master.assembly.target_duration_sec', '必须大于 0')]);
    st.editConfig('master.assembly.target_duration_sec', -1);
    await Future<void>.delayed(const Duration(milliseconds: 1200));
    expect(st.savePhase, SavePhase.failed);
    expect(st.saveError, contains('必须大于 0'));
    expect(getPath(c.cfg, 'master.assembly.target_duration_sec'), 900); // 引擎未落盘

    // 恢复:清错后编辑 → 自动保存成功
    c.putError = null;
    st.editConfig('master.assembly.target_duration_sec', 800);
    await Future<void>.delayed(const Duration(milliseconds: 1200));
    expect(st.savePhase, SavePhase.saved);
    expect(getPath(c.cfg, 'master.assembly.target_duration_sec'), 800);

    // 防抖合并:连续快改只发一发保存(C-1)
    final before = c.putCalls;
    for (var i = 0; i < 5; i++) {
      st.editConfig('master.assembly.target_duration_sec', 100 + i);
      await Future<void>.delayed(const Duration(milliseconds: 300));
    }
    await Future<void>.delayed(const Duration(milliseconds: 1200));
    expect(c.putCalls, before + 1);
    expect(getPath(c.cfg, 'master.assembly.target_duration_sec'), 104);
    st.dispose();
  });

  test('保存后回读:残缺粘贴 → 引擎深合并补全的完整配置立即接管本地态', () async {
    final c = _MergingClient();
    final st = AppState(c);
    st.config = jsonDecode(jsonEncode(c.disk)) as Map<String, dynamic>;

    // 粘贴残缺:master 只给一个键——其余五域在场(通过六域校验)
    await st.mergeConfigAndSave({
      'master': {
        'assembly': {'target_duration_sec': 700},
      },
      'dedup': <String, dynamic>{},
      'overlay': <String, dynamic>{},
      'encoding': <String, dynamic>{},
      'spec': <String, dynamic>{},
      'concurrency': <String, dynamic>{},
    });

    expect(c.putCalls, 1);
    // 显式值生效,且引擎保留/补全的键在保存后立即回到本地态(无需重启/手动刷新)
    expect(getPath(st.config, 'master.assembly.target_duration_sec'), 700);
    expect(getPath(st.config, 'master.assembly.minimum_overlap_sec'), 1);
    expect(getPath(st.config, 'master.cropping.mode'), 'full');
    expect(getPath(st.config, 'master.overlap_detection.hash_size'), 8);
    st.dispose();
  });
}
