import 'dart:convert';
import 'package:fengshen_dev_client/modes/ai/engine_client.dart';
import 'package:fengshen_dev_client/modes/ai/models.dart';
import 'package:fengshen_dev_client/modes/ai/widgets/highlight_config_card.dart';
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
  addTearDown(fake.client.dispose);
  await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(
          body: SingleChildScrollView(
              child: HighlightConfigCard(client: fake.client)))));
  await t.pumpAndSettle();
}

Future<void> _save(WidgetTester t) async {
  final save = find.byKey(const Key('save-highlight-config'));
  await t.ensureVisible(save);
  await t.tap(save);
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
      'analysis': {'candidate_workers': 2},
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
    testWidgets('历史${local ? '本地' : '云端'}直连档只读保留,模型字段一律不再落地', (t) async {
      final original = _historic(local: local);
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
      expect(find.byKey(const Key('highlight-revise-legacy')), findsNothing);
      expect(find.byKey(const Key('highlight-legacy-readonly')), findsNothing);

      await _save(t);
      final body = fake.puts.single;
      final saved = body['config'] as Map;
      expect(saved['model_execution'], 'center');
      expect(saved['score_route'], 'center');
      expect(saved.containsKey('scoring'), isFalse);
      expect(saved.containsKey('local_vision'), isFalse);
      expect(saved['analysis_chain'], 'audio_text_stream_v1');
      expect(saved['local'], original['local']);
      expect((saved['analysis'] as Map)['candidate_workers'], 2);
      expect(saved['secret_revision'], 'text-r4');
      expect(body['api_key'], '');
      expect(find.byKey(const Key('highlight-config-error')), findsNothing);
    });
  }

  testWidgets('已存批处理档经显式修订翻到内置流式链并补齐流式指标', (t) async {
    final fake = _Fake(_historic(local: true, chain: 'audio_text_v1'));
    await _pump(t, fake);

    // 界面已无换链下拉，修订按钮是批处理档唯一出路。
    final revise = find.byKey(const Key('highlight-revise-legacy'));
    expect(revise, findsOneWidget);
    await t.ensureVisible(revise);
    await t.tap(revise);
    await t.pumpAndSettle();
    expect(find.byKey(const Key('highlight-revise-legacy')), findsNothing);

    await _save(t);
    final saved = fake.puts.single['config'] as Map;
    expect(saved['analysis_chain'], 'audio_text_stream_v1');
    expect(saved['audio_feature_schema'], 'audio_features_v1');
    expect(saved['model_execution'], 'center');
    expect(saved.containsKey('scoring'), isFalse);
    final analysis = (saved['analysis'] as Map).cast<String, dynamic>();
    expect(analysis['candidate_workers'], 2);
    for (final key in highlightExtendedConfigKeys) {
      expect(analysis[key], highlightAnalysisDefaults[key], reason: key);
    }
    expect(find.byKey(const Key('highlight-config-error')), findsNothing);
  });

  testWidgets('历史 Contact Sheet 档只读展示,修订前指标与开关全部禁用', (t) async {
    final fake = _Fake(_historic(
        local: true, version: 3, chain: 'legacy_contact_sheet_v1'));
    await _pump(t, fake);
    expect(find.byKey(const Key('highlight-legacy-readonly')), findsOneWidget);
    expect(fake.puts, isEmpty);

    const switchKey = Key('highlight-field-scoring_selection_disabled');
    expect(t.widget<Switch>(find.byKey(switchKey)).onChanged, isNull);
    final guard = find
        .descendant(
            of: find.byKey(const Key('highlight-field-candidate_workers')),
            matching: find.byType(IgnorePointer))
        .first;
    expect(t.widget<IgnorePointer>(guard).ignoring, isTrue);

    final revise = find.byKey(const Key('highlight-revise-legacy'));
    await t.ensureVisible(revise);
    await t.tap(revise);
    await t.pumpAndSettle();
    expect(find.byKey(const Key('highlight-legacy-readonly')), findsNothing);
    expect(t.widget<Switch>(find.byKey(switchKey)).onChanged, isNotNull);
    expect(t.widget<IgnorePointer>(guard).ignoring, isFalse);
  });

  testWidgets('历史云端流式档不再触发修订,执行身份恒为中心', (t) async {
    final fake = _Fake(_historic(local: false, version: 6, vision: true));
    await _pump(t, fake);
    // 链已是内置流式：身份收敛后云端路由与视觉旗标都不再是修订理由。
    expect(find.byKey(const Key('highlight-revise-legacy')), findsNothing);
    expect(find.byKey(const Key('highlight-vision')), findsNothing);

    await _save(t);
    final saved = fake.puts.single['config'] as Map;
    expect(saved['model_execution'], 'center');
    expect(saved['score_route'], 'center');
    expect(saved['analysis_chain'], 'audio_text_stream_v1');
    expect(saved.containsKey('scoring'), isFalse);
    expect(saved['secret_revision'], 'text-r6');
    expect(find.byKey(const Key('highlight-config-error')), findsNothing);
  });

  testWidgets('评分选择开关随高光配置保存，其余分析指标不受污染', (t) async {
    final fake = _Fake({
      'version': 2,
      'analysis_chain': 'audio_text_stream_v1',
      'audio_feature_schema': 'audio_features_v1',
      'prompt_version': 'audio_text_prompt_v1',
      'local': {'subtitle_enabled': true},
      'analysis': {'candidate_workers': 2},
      'secret_revision': 'text-r2',
    });
    await _pump(t, fake);

    const switchKey = Key('highlight-field-scoring_selection_disabled');
    Switch scoringSwitch() => t.widget<Switch>(find.byKey(switchKey));
    // 缺项即关闭，且不在分析指标默认表内。
    expect(highlightAnalysisDefaults.containsKey('scoring_selection_disabled'),
        isFalse);
    expect(scoringSwitch().value, isFalse);
    expect(scoringSwitch().onChanged, isNotNull);

    await t.ensureVisible(find.byKey(switchKey));
    await t.tap(find.byKey(switchKey));
    await t.pumpAndSettle();
    expect(scoringSwitch().value, isTrue);
    expect(find.text('已开启'), findsOneWidget);

    await _save(t);
    final analysis =
        (fake.puts.single['config']['analysis'] as Map).cast<String, dynamic>();
    expect(analysis['scoring_selection_disabled'], isTrue);
    expect(analysis['candidate_workers'], 2);
    expect(find.byKey(const Key('highlight-config-error')), findsNothing);
  });

  test('评分选择开关只在开启时进入公开 canonical 投影', () {
    const off = HighlightConfig(analysis: {'candidate_workers': 2});
    expect(off.publicReferenceJson()['analysis'],
        isNot(contains('scoring_selection_disabled')));
    final on = off.copyWith(analysis: {
      'candidate_workers': 2,
      'scoring_selection_disabled': true,
    });
    expect(
      (on.publicReferenceJson()['analysis'] as Map)['scoring_selection_disabled'],
      isTrue,
    );
    expect(on.publicSHA256, isNot(off.publicSHA256));
    // 显式 false 与缺项等价：都不进投影，旧配置哈希不变。
    final explicitOff = off.copyWith(analysis: {
      'candidate_workers': 2,
      'scoring_selection_disabled': false,
    });
    expect(explicitOff.publicSHA256, off.publicSHA256);
  });
}