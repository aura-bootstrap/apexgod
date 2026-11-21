import 'dart:convert';
import 'package:fengshen_dev_client/modes/ai/app_state.dart';
import 'package:fengshen_dev_client/modes/ai/engine_client.dart';
import 'package:fengshen_dev_client/modes/ai/models.dart';
import 'package:fengshen_dev_client/modes/ai/pages/highlight_config_page.dart';
import 'package:fengshen_dev_client/theme.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';

/// 已下线的模型直连控件键：读取历史档时一个都不许复活。
const _retiredKeys = <String>[
  'highlight-execution',
  'highlight-base-url',
  'highlight-local-vision-enabled',
  'highlight-local-vision-model',
  'highlight-local-vision-base-url',
  'highlight-local-vision-api-key',
  'highlight-local-vision-timeout',
  'highlight-provider',
  'highlight-endpoint-readonly',
  'highlight-model',
  'highlight-timeout',
  'highlight-api-key',
  'highlight-key-visibility',
  'highlight-new-cloud',
  'highlight-vision',
  'highlight-whisper-cli-path',
  'highlight-whisper-model-path',
  'highlight-analysis_chain',
];

class _Fake {
  final puts = <Map<String, dynamic>>[];
  late Map<String, dynamic> config;
  int putStatus = 200;
  int getStatus = 200;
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
            if (putStatus != 200) {
              return http.Response(jsonEncode({'error': '拒绝'}), putStatus);
            }
            config = (body['config'] as Map).cast<String, dynamic>();
          }
          if (getStatus != 200) {
            return http.Response(jsonEncode({'error': '不可用'}), getStatus);
          }
          return http.Response(
              jsonEncode({'config': config, 'api_key_set': true}), 200);
        }));
  }
}

Future<void> _pump(WidgetTester t, _Fake fake, {double height = 3200}) async {
  t.view.physicalSize = Size(1400, height);
  t.view.devicePixelRatio = 1;
  addTearDown(t.view.resetPhysicalSize);
  addTearDown(t.view.resetDevicePixelRatio);
  final state = AppState(fake.client, enablePolling: false);
  addTearDown(state.dispose);
  addTearDown(fake.client.dispose);
  await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: HighlightConfigPage(state: state))));
  await t.pumpAndSettle();
}

Future<void> _editScore(WidgetTester t, String text) async {
  final field = find.descendant(
      of: find.byKey(const Key('highlight-field-min_highlight_score')),
      matching: find.byType(TextField));
  await t.ensureVisible(field);
  await t.enterText(field, text);
  await t.pump();
}

/// 防抖 1s 到期 + 在途 PUT 收尾。
Future<void> _flushSave(WidgetTester t) async {
  await t.pump(const Duration(seconds: 1));
  await t.pumpAndSettle();
}

Future<void> _dismissToast(WidgetTester t) async {
  await t.pump(const Duration(milliseconds: 2700));
  await t.pumpAndSettle();
}

/// 断代删除前的历史整包：直连/云端身份、评分端点与独立视觉接入都还在。
Map<String, dynamic> _historic({
  required bool local,
  int version = 4,
  String chain = 'audio_text_stream_v1',
  bool vision = false,
}) =>
    {
      'version': version,
      'model_execution': local ? 'local' : 'cloud',
      'score_route': local ? 'loopback' : 'direct',
      'analysis_chain': chain,
      'audio_feature_schema': 'audio_features_v1',
      'prompt_version': 'audio_text_prompt_v1',
      'local': {'subtitle_enabled': true, 'scene_threshold': 0.3},
      'quality': {'candidate_workers': 2},
      'scoring': {
        'provider': local ? 'local' : 'volcano',
        'base_url': 'historic-endpoint',
        'model': local ? '' : 'endpoint-1',
        'timeout_sec': local ? 0 : 120,
        'vision_enabled': vision,
      },
      'secret_revision': 'text-r$version',
      'local_vision': {
        'enabled': true,
        'base_url': 'invalid-vision',
        'model': '',
        'timeout_sec': 0,
        'secret_revision': 'vision-r2',
      },
    };

void main() {
  for (final local in [true, false]) {
    testWidgets('历史${local ? '本地' : '云端'}直连档只读保留,编辑自动保存时模型字段一律不再落地',
        (t) async {
      final original = _historic(local: local, vision: !local);
      final fake = _Fake(original);
      await _pump(t, fake);
      for (final key in _retiredKeys) {
        expect(find.byKey(Key(key)), findsNothing, reason: key);
      }
      // 读取不写回：历史档原样留在引擎侧，界面不静默迁移。
      expect(fake.puts, isEmpty);
      expect(fake.config, original);
      for (final secret in ['historic-endpoint', 'endpoint-1', 'invalid-vision']) {
        expect(find.textContaining(secret), findsNothing, reason: secret);
      }
      expect(find.byKey(const Key('highlight-start-audio-text')), findsNothing);
      expect(find.byKey(const Key('highlight-legacy-readonly')), findsNothing);

      await _editScore(t, '0.75');
      await _flushSave(t);
      final body = fake.puts.single;
      final saved = body['config'] as Map;
      expect(saved['model_execution'], 'center');
      expect(saved['score_route'], 'center');
      expect(saved.containsKey('scoring'), isFalse);
      expect(saved.containsKey('local_vision'), isFalse);
      expect(saved['analysis_chain'], 'audio_text_stream_v1');
      expect(saved['local'], original['local']);
      expect((saved['quality'] as Map)['candidate_workers'], 2);
      expect((saved['quality'] as Map)['min_highlight_score'], 0.75);
      expect(saved['secret_revision'], 'text-r4');
      expect(body['api_key'], '');
      expect(find.text('● 保存失败'), findsNothing);
    });
  }

  testWidgets('已存批处理档经显式修订翻到内置流式链并补齐流式指标,修订即自动保存', (t) async {
    final fake = _Fake(_historic(local: true, chain: 'audio_text_v1'));
    await _pump(t, fake);
    expect(fake.puts, isEmpty);

    // 界面已无换链下拉，修订按钮是批处理档唯一出路。
    final revise = find.byKey(const Key('highlight-start-audio-text'));
    expect(revise, findsOneWidget);
    expect(find.byKey(const Key('highlight-legacy-readonly')), findsNothing);
    await t.ensureVisible(revise);
    await t.tap(revise);
    await t.pump();
    await _flushSave(t);
    expect(find.byKey(const Key('highlight-start-audio-text')), findsNothing);

    final saved = fake.puts.single['config'] as Map;
    expect(saved['analysis_chain'], 'audio_text_stream_v1');
    expect(saved['audio_feature_schema'], 'audio_features_v1');
    expect(saved['model_execution'], 'center');
    expect(saved.containsKey('scoring'), isFalse);
    expect((saved['quality'] as Map)['candidate_workers'], 2);
    for (final key in highlightExtendedConfigKeys) {
      final group = highlightGroupOf[key]!;
      expect((saved[group] as Map)[key], highlightAnalysisDefault(key),
          reason: key);
    }
    expect(saved['media'], highlightMediaDefaults);
    expect(find.text('● 保存失败'), findsNothing);
  });

  testWidgets('历史 Contact Sheet 档只读展示,修订前指标与开关全部禁用', (t) async {
    final fake = _Fake(_historic(
        local: true, version: 3, chain: 'legacy_contact_sheet_v1'));
    await _pump(t, fake);
    expect(find.byKey(const Key('highlight-legacy-readonly')), findsOneWidget);
    expect(fake.puts, isEmpty);

    const switchKey = Key('highlight-field-scoring_selection_disabled');
    const subtitleKey = Key('highlight-field-subtitle_enabled');
    expect(t.widget<Switch>(find.byKey(switchKey)).onChanged, isNull);
    expect(t.widget<Switch>(find.byKey(subtitleKey)).onChanged, isNull);
    final guard = find
        .descendant(
            of: find.byKey(const Key('highlight-field-candidate_workers')),
            matching: find.byType(IgnorePointer))
        .first;
    expect(t.widget<IgnorePointer>(guard).ignoring, isTrue);

    final revise = find.byKey(const Key('highlight-start-audio-text'));
    await t.ensureVisible(revise);
    await t.tap(revise);
    await t.pump();
    await _flushSave(t);
    expect(find.byKey(const Key('highlight-legacy-readonly')), findsNothing);
    expect(t.widget<Switch>(find.byKey(switchKey)).onChanged, isNotNull);
    expect(t.widget<Switch>(find.byKey(subtitleKey)).onChanged, isNotNull);
    expect(t.widget<IgnorePointer>(guard).ignoring, isFalse);
    expect(fake.puts.single['config']['analysis_chain'], 'audio_text_stream_v1');
  });

  testWidgets('评分选择开关随高光配置自动保存，其余分析指标不受污染', (t) async {
    final fake = _Fake({
      'version': 2,
      'analysis_chain': 'audio_text_stream_v1',
      'audio_feature_schema': 'audio_features_v1',
      'prompt_version': 'audio_text_prompt_v1',
      'local': {'subtitle_enabled': true},
      'quality': {'candidate_workers': 2},
      'secret_revision': 'text-r2',
    });
    await _pump(t, fake);

    const switchKey = Key('highlight-field-scoring_selection_disabled');
    Switch scoringSwitch() => t.widget<Switch>(find.byKey(switchKey));
    // 缺项即关闭，且不在分析指标默认表内。
    expect(highlightQualityDefaults.containsKey('scoring_selection_disabled'),
        isFalse);
    expect(scoringSwitch().value, isFalse);
    expect(scoringSwitch().onChanged, isNotNull);

    await t.ensureVisible(find.byKey(switchKey));
    await t.tap(find.byKey(switchKey));
    await t.pump();
    expect(scoringSwitch().value, isTrue);
    expect(find.text('已开启'), findsNWidgets(2));

    await _flushSave(t);
    final quality =
        (fake.puts.single['config']['quality'] as Map).cast<String, dynamic>();
    expect(quality['scoring_selection_disabled'], isTrue);
    expect(quality['candidate_workers'], 2);
    expect(find.text('● 保存失败'), findsNothing);
  });

  testWidgets('保存失败页头可见,再次编辑自动重试成功后复位', (t) async {
    final fake = _Fake(_historic(local: true));
    await _pump(t, fake);
    fake.putStatus = 500;
    await _editScore(t, '0.7');
    await _flushSave(t);
    expect(find.text('● 保存失败'), findsOneWidget);
    // 页头横幅与 TopToast 各展示一份完整错误。
    expect(find.textContaining('高光配置保存失败'), findsNWidgets(2));
    await _dismissToast(t);

    fake.putStatus = 200;
    await _editScore(t, '0.8');
    await _flushSave(t);
    expect(find.text('● 保存失败'), findsNothing);
    expect((fake.puts.last['config']['quality'] as Map)['min_highlight_score'],
        0.8);
  });

  testWidgets('加载失败禁存保护:编辑不触发 PUT,页头横幅完整展示', (t) async {
    final fake = _Fake(_historic(local: true));
    fake.getStatus = 500;
    await _pump(t, fake);
    await _dismissToast(t);
    expect(find.textContaining('禁止自动保存'), findsOneWidget);

    await _editScore(t, '0.7');
    await _flushSave(t);
    expect(fake.puts, isEmpty);
  });

  test('快速模式直接写回 quality,显式 false 原样保留', () {
    const off = HighlightConfig(quality: {'candidate_workers': 2});
    expect(off.toJson()['quality'], {'candidate_workers': 2});
    final on = off.copyWith(quality: {
      'candidate_workers': 2,
      'scoring_selection_disabled': true,
    });
    expect((on.toJson()['quality'] as Map)['scoring_selection_disabled'], isTrue);
    final explicitOff = off.copyWith(quality: {
      'candidate_workers': 2,
      'scoring_selection_disabled': false,
    });
    expect(
        (explicitOff.toJson()['quality'] as Map)['scoring_selection_disabled'],
        isFalse);
  });
}