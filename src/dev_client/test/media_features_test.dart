import 'dart:convert';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_dev_client/modes/traditional/app_state.dart';
import 'package:fengshen_dev_client/modes/traditional/engine_client.dart';
import 'package:fengshen_dev_client/modes/traditional/models.dart';
import 'package:fengshen_dev_client/modes/traditional/pages/config_page.dart';
import 'package:fengshen_dev_client/theme.dart';
import 'package:fengshen_dev_client/modes/traditional/widgets/param_field.dart';

class _NoNetworkClient extends EngineClient {
  @override
  Future<int?> putConfig(Map<String, dynamic> config, {int? baseVersion}) async =>
      null;
  @override
  Future<List<String>> fonts() async => [];
}


class _DraftClient extends _NoNetworkClient {
  Map<String, dynamic> saved = {};

  @override
  Future<int?> putConfig(Map<String, dynamic> config, {int? baseVersion}) async {
    saved = jsonDecode(jsonEncode(config)) as Map<String, dynamic>;
    return null;
  }

  @override
  Future<Map<String, dynamic>> getConfig() async =>
      jsonDecode(jsonEncode(saved)) as Map<String, dynamic>;
}

void main() {

  testWidgets('display matrix toggle autosaves both states and survives reload', (t) async {
    final client = _DraftClient();
    final state = AppState(client);
    addTearDown(state.dispose);
    state.config = {'dedup': {'display_matrix': {'zero_key_values': false}}};
    final group = configPages.singleWhere((p) => p.navId == 'dedup')
        .groups.singleWhere((g) => g.title == '显示矩阵');
    await t.pumpWidget(MaterialApp(theme: buildAppTheme(), home: Scaffold(
      body: AnimatedBuilder(animation: state, builder: (context, _) =>
        ConfigPageView(state: state, page: ConfigPage('dedup', '去重', '', [group]))),
    )));
    expect(find.text('矩阵关键值设置为0', findRichText: true), findsOneWidget);
    expect(t.widget<Switch>(find.byType(Switch)).value, isFalse);
    for (final enabled in [true, false]) {
      await t.tap(find.byType(Switch));
      await t.pump(const Duration(seconds: 1));
      await t.pump();
      expect(state.savePhase, SavePhase.saved);
      expect(getPath(client.saved, 'dedup.display_matrix.zero_key_values'), enabled);
      state.config = await client.getConfig();
      state.notifyListeners();
      await t.pump();
      expect(t.widget<Switch>(find.byType(Switch)).value, enabled);
    }
    expect(t.takeException(), isNull);
  });

  testWidgets('bundled modes replace folder picker and autosave both selections', (t) async {
    final client = _DraftClient();
    final state = AppState(client);
    addTearDown(state.dispose);
    state.config = {'overlay': {'template_fusion': {'enabled': false, 'mode': 'mode1', 'skip_seconds': 5, 'opacity': .5}}};
    final group = configPages.singleWhere((p) => p.navId == 'overlay').groups.first;
    expect(group.fields.map((f) => f.key), isNot(contains('overlay.template_fusion.directory')));
    await t.pumpWidget(MaterialApp(theme: buildAppTheme(), home: Scaffold(
      body: AnimatedBuilder(animation: state, builder: (context, _) =>
        ConfigPageView(state: state, page: ConfigPage('overlay', '色带', '', [group]))),
    )));
    expect(find.text('浏览'), findsNothing);
    expect(find.text('模板文件夹 (MOV / CSJ)'), findsNothing);
    expect(find.text('模式一'), findsOneWidget);
    await t.tap(find.byType(Switch));
    await t.pump(const Duration(seconds: 1));
    await t.pump();
    expect(state.savePhase, SavePhase.saved);
    for (final pair in [('模式二', 'mode2'), ('模式一', 'mode1')]) {
      await t.tap(find.byType(DropdownField));
      await t.pumpAndSettle();
      await t.tap(find.text(pair.$1).last);
      await t.pumpAndSettle();
      await t.pump(const Duration(seconds: 1));
      await t.pump();
      expect(getPath(client.saved, 'overlay.template_fusion.mode'), pair.$2);
      expect(state.savePhase, SavePhase.saved);
    }
    expect(t.takeException(), isNull);
  });

  for (final feature in [
    (toggle: 'master.bookends.intro_enabled', path: 'master.bookends.intro_path', label: '片头视频', nav: 'master'),
    (toggle: 'master.bookends.outro_enabled', path: 'master.bookends.outro_path', label: '片尾视频', nav: 'master'),
  ]) {
    testWidgets('${feature.label}: enable, autosave, cancel picker, then select', (t) async {
      final client = _DraftClient();
      final state = AppState(client);
      addTearDown(state.dispose);
      state.config = {
        'master': {'bookends': {'intro_enabled': false, 'intro_path': '', 'outro_enabled': false, 'outro_path': ''}},
        'overlay': {'template_fusion': {'enabled': false, 'mode': 'mode1', 'skip_seconds': 5, 'opacity': .5}},
      };
      final group = configPages.singleWhere((p) => p.navId == feature.nav)
          .groups.singleWhere((g) => g.fields.any((f) => f.key == feature.toggle));
      final page = ConfigPage('media', '视频处理', '', [group]);
      await t.pumpWidget(MaterialApp(theme: buildAppTheme(), home: Scaffold(
        body: AnimatedBuilder(animation: state, builder: (context, _) =>
            ConfigPageView(state: state, page: page)),
      )));
      final prompt = '请选择${feature.nav == 'overlay' ? ' ' : ''}${feature.label}，开始生成前需补齐。';
      expect(find.text(prompt), findsNothing);
      final index = feature.path.contains('outro') ? 1 : 0;
      await t.tap(find.byType(Switch).at(index));
      await t.pump();
      expect(find.text(prompt), findsOneWidget);
      await t.pump(const Duration(seconds: 1));
      await t.pump();
      expect(state.savePhase, SavePhase.saved);
      expect(getPath(client.saved, feature.toggle), isTrue);
      expect(getPath(client.saved, feature.path), '');

      const channel = MethodChannel('plugins.flutter.io/file_selector');
      t.binding.defaultBinaryMessenger.setMockMethodCallHandler(channel, (_) async => null);
      addTearDown(() => t.binding.defaultBinaryMessenger.setMockMethodCallHandler(channel, null));
      await t.tap(find.text('浏览').at(index));
      await t.pump();
      expect(find.text(prompt), findsOneWidget);
      expect(state.savePhase, SavePhase.saved);

      const selected = r'E:\sandbox\媒体';
      t.binding.defaultBinaryMessenger.setMockMethodCallHandler(channel, (call) async =>
          call.method == 'getDirectoryPath' ? selected : ['$selected.mp4']);
      await t.tap(find.text('浏览').at(index));
      await t.pump();
      expect(find.text(prompt), findsNothing);
      await t.pump(const Duration(seconds: 1));
      await t.pump();
      expect(state.savePhase, SavePhase.saved);
      expect(getPath(client.saved, feature.path), feature.nav == 'overlay' ? selected : '$selected.mp4');
      expect(t.takeException(), isNull);
    });
  }

  test('bookends independent switches and fusion settings are gated', () {
    final cfg = <String, dynamic>{};
    expect(fieldDisabled(cfg, 'master.bookends.intro_path'), isTrue);
    expect(fieldDisabled(cfg, 'master.bookends.outro_path'), isTrue);
    expect(fieldDisabled(cfg, 'overlay.template_fusion.enabled'), isFalse);
    expect(fieldDisabled(cfg, 'overlay.template_fusion.mode'), isTrue);
    setPath(cfg, 'master.bookends.intro_enabled', true);
    expect(fieldDisabled(cfg, 'master.bookends.intro_path'), isFalse);
    expect(fieldDisabled(cfg, 'master.bookends.outro_path'), isTrue);
    setPath(cfg, 'master.bookends.outro_enabled', true);
    setPath(cfg, 'overlay.template_fusion.enabled', true);
    expect(fieldDisabled(cfg, 'master.bookends.outro_path'), isFalse);
    expect(fieldDisabled(cfg, 'overlay.template_fusion.mode'), isFalse);
    expect(fieldDisabled(cfg, 'overlay.template_fusion.skip_seconds'), isFalse);
    expect(fieldDisabled(cfg, 'overlay.template_fusion.opacity'), isFalse);
  });

  test('full preserves the complete timeline and only window exposes micro cuts', () {
    final master = configPages.singleWhere((p) => p.navId == 'master');
    final fields = master.groups.expand((g) => g.fields).toList();
    expect(fields.map((f) => f.key), contains('master.cropping.max_head_trim_sec'));
    expect(fields.singleWhere((f) => f.key == 'master.cropping.mode').optionLabels['full'], '不裁剪 (full)');
    final cfg = <String, dynamic>{};
    for (final mode in ['full', 'shuffle', 'window']) {
      setPath(cfg, 'master.cropping.mode', mode);
      expect(fieldDisabled(cfg, 'master.cropping.micro_segment_count'), mode != 'window');
    }
  });

  testWidgets('video path control reports selected path and survives rebuild', (t) async {
    const def = FieldDef('master.bookends.intro_path', '片头视频', FieldKind.path);
    String path = '';
    late StateSetter refresh;
    await t.pumpWidget(MaterialApp(theme: buildAppTheme(), home: Scaffold(
      body: StatefulBuilder(builder: (context, setState) {
        refresh = setState;
        return buildFieldControl(def: def, value: path,
          onChanged: (key, value) { expect(key, def.key); path = value as String; },
          onBrowse: () => refresh(() => path = r'E:\片头 素材\intro.mp4'));
      }),
    )));
    await t.tap(find.text('浏览'));
    await t.pump();
    expect(find.text(r'E:\片头 素材\intro.mp4'), findsOneWidget);
    await t.enterText(find.byType(TextField), r'E:\another.mov');
    expect(path, r'E:\another.mov');
  });

  testWidgets('bounded integer controls clamp writes to 1–64', (t) async {
    const def = FieldDef('concurrency.task_scheduling.worker_count', '任务并发数',
        FieldKind.integer, hardMin: 1, hardMax: 64);
    Object? emitted;
    await t.pumpWidget(MaterialApp(theme: buildAppTheme(), home: Scaffold(
      body: buildFieldControl(def: def, value: 1,
          onChanged: (_, value) => emitted = value),
    )));
    await t.enterText(find.byType(TextField), '65');
    expect(emitted, 64);
    await t.enterText(find.byType(TextField), '0');
    expect(emitted, 1);
    await t.enterText(find.byType(TextField), '12');
    expect(emitted, 12);
    expect(t.takeException(), isNull);
  });

  testWidgets('numeric chips write Go-compatible integer arrays', (t) async {
    for (final item in [
      (key: 'dedup.encoding_variation.crf_candidates', initial: [26], tap: '27', want: [26, 27]),
      (key: 'dedup.audio_adjustment.eq_bands', initial: [80], tap: '250', want: [80, 250]),
    ]) {
      Object? emitted;
      await t.pumpWidget(MaterialApp(theme: buildAppTheme(), home: Scaffold(
        body: buildFieldControl(
          def: FieldDef(item.key, item.key, FieldKind.chips,
              options: item.key.endsWith('crf_candidates')
                  ? ['26', '27', '28']
                  : ['80', '250', '800']),
          value: item.initial,
          onChanged: (key, value) {
            expect(key, item.key);
            emitted = value;
          },
        ),
      )));
      await t.tap(find.text(item.tap));
      await t.pump();
      expect(emitted, item.want);
      expect((emitted as List).every((value) => value is int), isTrue);
    }
    expect(t.takeException(), isNull);
  });

  testWidgets('master bookends and fusion groups render toggles and preserve selected paths', (t) async {
    t.view.physicalSize = const Size(1100, 1000);
    t.view.devicePixelRatio = 1;
    addTearDown(t.view.resetPhysicalSize);
    addTearDown(t.view.resetDevicePixelRatio);
    final state = AppState(_NoNetworkClient());

    state.config = {
      'master': {'bookends': {'intro_enabled': true, 'intro_path': r'E:\intro.mp4', 'outro_enabled': true, 'outro_path': r'E:\outro.mov'}},
      'overlay': {'template_fusion': {'enabled': true, 'mode': 'mode1', 'skip_seconds': 5, 'opacity': .5}},
    };
    final bookends = configPages.singleWhere((p) => p.navId == 'master').groups.singleWhere((g) => g.title == '片头片尾拼接');
    final fusion = configPages.singleWhere((p) => p.navId == 'overlay').groups.first;
    await t.pumpWidget(MaterialApp(theme: buildAppTheme(), home: Scaffold(
      body: ConfigPageView(state: state, page: ConfigPage('media', '视频处理', '', [bookends, fusion])),
    )));
    await t.pumpAndSettle();
    expect(find.text(r'E:\intro.mp4'), findsOneWidget);
    expect(find.text(r'E:\outro.mov'), findsOneWidget);
    expect(find.text('模式一'), findsOneWidget);
    expect(find.byType(Switch), findsNWidgets(3));
    expect(find.text('浏览'), findsNWidgets(2));
    final calls = <MethodCall>[];
    const channel = MethodChannel('plugins.flutter.io/file_selector');
    t.binding.defaultBinaryMessenger.setMockMethodCallHandler(channel, (call) async {
      calls.add(call);
      return [calls.length == 1 ? r'E:\新片头.mp4' : r'E:\新片尾.mov'];
    });
    addTearDown(() => t.binding.defaultBinaryMessenger.setMockMethodCallHandler(channel, null));
    for (var i = 0; i < 2; i++) {
      await t.tap(find.text('浏览').at(i));
      await t.pump();
    }
    expect(calls.map((c) => c.method), ['openFile', 'openFile']);
    expect((calls.first.arguments as Map)['multiple'], isFalse);
    final types = (calls.first.arguments as Map)['acceptedTypeGroups'] as List;
    expect((types.single as Map)['extensions'], containsAll(['mp4', 'mov']));
    expect(getPath(state.config, 'master.bookends.intro_path'), r'E:\新片头.mp4');
    expect(getPath(state.config, 'master.bookends.outro_path'), r'E:\新片尾.mov');
    expect(getPath(state.config, 'overlay.template_fusion.mode'), 'mode1');
    t.binding.defaultBinaryMessenger.setMockMethodCallHandler(channel, (_) async => null);
    await t.tap(find.text('浏览').first);
    await t.pump();
    expect(getPath(state.config, 'master.bookends.intro_path'), r'E:\新片头.mp4');
    expect(t.takeException(), isNull);
    state.dispose();
  });
}
