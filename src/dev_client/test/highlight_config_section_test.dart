import 'dart:convert';
import 'dart:io';

import 'package:fengshen_dev_client/modes/ai/app_state.dart';
import 'package:fengshen_dev_client/modes/ai/engine_client.dart';
import 'package:fengshen_dev_client/modes/ai/models.dart';
import 'package:fengshen_dev_client/modes/ai/pages/highlight_config_page.dart';
import 'package:fengshen_dev_client/modes/ai/widgets/highlight_config_section.dart';
import 'package:fengshen_dev_client/modes/traditional/widgets/param_field.dart';
import 'package:fengshen_dev_client/theme.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';

class _Fake {
  final puts = <Map<String, dynamic>>[];
  late Map<String, dynamic> config;
  // 保存回读模拟:版本前进 + 服务端规范化值,驱动滑杆版本键重建回同步。
  int bumpVersion = 0;
  double? resyncScore;
  late final EngineClient client;

  _Fake(Map<String, dynamic> initial) {
    config = jsonDecode(jsonEncode(initial)) as Map<String, dynamic>;
    client = EngineClient(
        baseUrl: 'http://127.0.0.1:1',
        token: 'token',
        httpClient: MockClient((request) async {
          if (request.url.path == '/api/model-center/status') {
            return http.Response(jsonEncode({'health_state': 'ready'}), 200);
          }
          if (request.method == 'PUT') {
            final body = jsonDecode(request.body) as Map<String, dynamic>;
            puts.add(body);
            config = (body['config'] as Map).cast<String, dynamic>();
            if (bumpVersion > 0) {
              config['version'] = (config['version'] as num).toInt() + bumpVersion;
            }
            if (resyncScore != null) {
              (config['quality'] as Map)['min_highlight_score'] = resyncScore;
            }
          }
          return http.Response(
              jsonEncode({'config': config, 'api_key_set': true}), 200);
        }));
  }
}

Future<_Fake> _pumpPage(
  WidgetTester t, {
  String chain = highlightAudioTextStreamChain,
  Map<String, dynamic> quality = const {},
  Map<String, dynamic>? media,
}) async {
  t.view.physicalSize = const Size(1400, 3200);
  t.view.devicePixelRatio = 1;
  addTearDown(t.view.resetPhysicalSize);
  addTearDown(t.view.resetDevicePixelRatio);
  final fake = _Fake({
    'version': 1,
    'analysis_chain': chain,
    'audio_feature_schema': 'audio_features_v1',
    'prompt_version': 'audio_text_prompt_v1',
    'quality': quality,
    if (media != null) 'media': media,
  });
  final state = AppState(fake.client, enablePolling: false);
  addTearDown(state.dispose);
  addTearDown(fake.client.dispose);
  await t.pumpWidget(MaterialApp(
    theme: buildAppTheme(),
    home: Scaffold(body: HighlightConfigPage(state: state)),
  ));
  await t.pumpAndSettle();
  return fake;
}

Finder _sliderBox(String key) => find.descendant(
      of: find.byKey(Key('highlight-field-$key')),
      matching: find.byType(TextField),
    );

String fieldText(WidgetTester t, String key) =>
    t.widget<TextField>(_sliderBox(key)).controller!.text;

bool fieldDisabled(WidgetTester t, String key) => t
    .widget<IgnorePointer>(find
        .descendant(
          of: find.byKey(Key('highlight-field-$key')),
          matching: find.byType(IgnorePointer),
        )
        .first)
    .ignoring;

Finder _exportBox(String edge) =>
    find.byKey(ValueKey('range-highlight-export-$edge'));

String exportText(WidgetTester t, String edge) =>
    t.widget<TextField>(_exportBox(edge)).controller!.text;

bool exportDisabled(WidgetTester t) => t
    .widget<IgnorePointer>(find
        .ancestor(
          of: _exportBox('min'),
          matching: find.byType(IgnorePointer),
        )
        .first)
    .ignoring;

Future<void> editField(WidgetTester t, String key, String text) async {
  final finder = _sliderBox(key);
  await t.ensureVisible(finder);
  await t.enterText(finder, text);
  await t.pump();
}

Future<void> editExport(WidgetTester t, String edge, String text) async {
  final finder = _exportBox(edge);
  await t.ensureVisible(finder);
  await t.enterText(finder, text);
  await t.pump();
}

Future<void> _flushSave(WidgetTester t) async {
  await t.pump(const Duration(seconds: 1));
  await t.pumpAndSettle();
}

void main() {
  testWidgets('已存批处理档仍恒显流式区块与每集最多候选数,导出默认 3/60', (t) async {
    await _pumpPage(t, chain: highlightAudioTextChain);
    expect(find.byKey(const Key('highlight-analysis_chain')), findsNothing);
    expect(find.byKey(const Key('highlight-audio_feature_schema')), findsNothing);
    expect(find.byKey(const Key('highlight-field-min_highlight_score')),
        findsOneWidget);
    expect(find.byKey(const Key('highlight-field-duplicate_overlap_ratio')),
        findsOneWidget);
    expect(find.byKey(const Key('highlight-field-max_candidates_per_episode')),
        findsOneWidget);
    expect(find.byKey(const Key('highlight-field-stream_window_sec')),
        findsOneWidget);
    expect(find.byKey(const Key('highlight-field-pitch_min_hz')), findsOneWidget);
    expect(exportText(t, 'min'), '3');
    expect(exportText(t, 'max'), '60');
  });

  testWidgets('流式链显示全部 39 个滑杆数值字段 + 1 个时长区间', (t) async {
    await _pumpPage(t, chain: highlightAudioTextStreamChain);
    expect(find.byKey(const Key('highlight-field-max_candidates_per_episode')),
        findsOneWidget);
    expect(find.byKey(const Key('highlight-field-stream_finalize_delay_sec')),
        findsOneWidget);
    expect(find.byKey(const Key('highlight-field-overlap_min_confidence')),
        findsOneWidget);
    expect(find.byType(SliderNumberField), findsNWidgets(39));
    expect(find.byType(RangeField), findsOneWidget);
    expect(find.byType(TextFormField), findsNothing);
  });

  testWidgets('legacy 链数值与导出禁用,只读提示保留', (t) async {
    await _pumpPage(t, chain: highlightLegacyChain);
    expect(find.byKey(const Key('highlight-legacy-readonly')), findsOneWidget);
    expect(fieldDisabled(t, 'min_highlight_score'), isTrue);
    expect(exportDisabled(t), isTrue);
    expect(find.byKey(const Key('highlight-analysis_chain')), findsNothing);
    expect(find.byKey(const Key('highlight-field-stream_window_sec')),
        findsOneWidget);
  });

  testWidgets('数值编辑自动保存写回 quality,整数项取整、超程钳到极限', (t) async {
    final fake = await _pumpPage(t);
    await editField(t, 'min_highlight_score', '0.75');
    await _flushSave(t);
    expect(fake.puts.single['config']['quality']['min_highlight_score'], 0.75);
    await editField(t, 'candidate_workers', '3');
    await _flushSave(t);
    expect(fake.puts.last['config']['quality']['candidate_workers'], 3);
    expect(fake.puts.last['config']['quality']['candidate_workers'], isA<int>());
    // 候选并发硬上限 4:输入 9 钳到 4 后取整写回。
    await editField(t, 'candidate_workers', '9');
    await _flushSave(t);
    expect(fake.puts.last['config']['quality']['candidate_workers'], 4);
  });

  testWidgets('媒体缺项回显默认值，字幕与场景阈值自动保存到 media', (t) async {
    final fake = await _pumpPage(t);
    const subtitleKey = Key('highlight-field-subtitle_enabled');
    Switch subtitleSwitch() => t.widget<Switch>(find.byKey(subtitleKey));
    expect(subtitleSwitch().value, isTrue);
    expect(
        find.byWidgetPredicate((w) =>
            w is RichText && w.text.toPlainText().contains('优先使用同名字幕')),
        findsOneWidget);
    expect(
        find.byWidgetPredicate((w) =>
            w is RichText && w.text.toPlainText().contains('同名的 SRT/VTT sidecar')),
        findsOneWidget);
    expect(
        find.byWidgetPredicate((w) =>
            w is RichText &&
            w.text.toPlainText().contains('不控制成片是否生成或烧录新字幕')),
        findsOneWidget);
    expect(find.text('启用字幕'), findsNothing);
    expect(find.text('控制高光成片是否生成字幕。'), findsNothing);
    expect(fieldText(t, 'scene_threshold'), '0.3');
    expect(highlightGroupOf['subtitle_enabled'], 'media');
    expect(highlightGroupOf['scene_threshold'], 'media');

    await t.ensureVisible(find.byKey(subtitleKey));
    await t.tap(find.byKey(subtitleKey));
    await editField(t, 'scene_threshold', '0.65');
    await _flushSave(t);
    final config = fake.puts.single['config'];
    expect(config['media'], {
      'subtitle_enabled': false,
      'scene_threshold': 0.65,
    });
    expect(config.containsKey('analysis'), isFalse);
  });

  testWidgets('媒体显式 false 与边界阈值不被默认值覆盖', (t) async {
    await _pumpPage(t, media: {
      'subtitle_enabled': false,
      'scene_threshold': 0.05,
    });
    final subtitle = t.widget<Switch>(
        find.byKey(const Key('highlight-field-subtitle_enabled')));
    expect(subtitle.value, isFalse);
    expect(fieldText(t, 'scene_threshold'), '0.05');
    final def = highlightFieldDefs['scene_threshold']!;
    expect((def.sliderMin, def.sliderMax), (0.05, 0.95));
    expect((def.hardMin, def.hardMax), (0.05, 0.95));
  });

  testWidgets('成片时长编辑联动 default=max,硬限位 3–900', (t) async {
    final fake = await _pumpPage(t);
    await editExport(t, 'min', '5');
    await _flushSave(t);
    expect(fake.puts.last['config']['export'], {
      'export_duration_seconds': {'min': 5, 'max': 60, 'default': 60},
    });
    await editExport(t, 'max', '30');
    await _flushSave(t);
    expect(fake.puts.last['config']['export'], {
      'export_duration_seconds': {'min': 5, 'max': 30, 'default': 30},
    });
    // 超硬限位输入钳回 3–900(管理版同口径)。
    await editExport(t, 'max', '901');
    await _flushSave(t);
    expect(
        fake.puts.last['config']['export']['export_duration_seconds']['max'], 900);
    await editExport(t, 'min', '0');
    await _flushSave(t);
    expect(
        fake.puts.last['config']['export']['export_duration_seconds']['min'], 3);
  });

  testWidgets('保存回读(版本前进)重同步滑杆,自编辑期间不回冲光标', (t) async {
    final fake = await _pumpPage(t);
    fake.bumpVersion = 1;
    fake.resyncScore = 0.9;
    await editField(t, 'min_highlight_score', '0.');
    expect(fieldText(t, 'min_highlight_score'), '0.');
    await _flushSave(t);
    expect(fieldText(t, 'min_highlight_score'), '0.9');
  });

  test('traditional/ai 高光配置面双副本同步(除 import 段逐字节一致)', () {
    const copies = [
      'widgets/highlight_config_store.dart',
      'widgets/highlight_config_section.dart',
      'widgets/highlight_export_section.dart',
      'pages/highlight_config_page.dart',
    ];
    String body(String path) => File(path)
        .readAsLinesSync()
        .where((line) => !line.startsWith('import '))
        .join('\n');
    for (final rel in copies) {
      final traditional = 'lib/modes/traditional/$rel';
      final ai = 'lib/modes/ai/$rel';
      if (rel.startsWith('pages/') || rel.contains('_store')) {
        expect(File(traditional).readAsBytesSync(),
            File(ai).readAsBytesSync(), reason: '$rel 双副本漂移');
      } else {
        expect(body(traditional), body(ai), reason: '$rel 双副本漂移');
      }
    }
  });
}