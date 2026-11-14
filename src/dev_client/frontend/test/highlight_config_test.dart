import 'dart:convert';
import 'package:fengshen_dev_client/modes/ai/engine_client.dart';
import 'package:fengshen_dev_client/modes/ai/models.dart';
import 'package:fengshen_dev_client/modes/ai/widgets/highlight_config_card.dart';
import 'package:fengshen_dev_client/theme.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';

void main() {
  for (final local in [true, false]) {
    testWidgets('${local ? '本地' : '云端'}隐藏接入与历史配置保留', (t) async {
      t.view.physicalSize = const Size(1400, 1600);
      t.view.devicePixelRatio = 1;
      addTearDown(t.view.resetPhysicalSize);
      addTearDown(t.view.resetDevicePixelRatio);
      var config = <String, dynamic>{
        'version': 4, 'model_execution': local ? 'local' : 'cloud',
        'score_route': local ? 'loopback' : 'direct',
        'analysis_chain': 'audio_text_v1', 'audio_feature_schema': 'audio_features_v1',
        'prompt_version': 'audio_text_prompt_v1',
        'local': {'whisper_threads': 4}, 'analysis': {'candidate_workers': 2},
        'scoring': {'provider': local ? 'local' : 'volcano',
          'base_url': 'historic-endpoint', 'model': local ? '' : 'endpoint-1',
          'timeout_sec': local ? 0 : 120, 'vision_enabled': false},
        'secret_revision': 'text-r4',
        'local_vision': {'enabled': true, 'base_url': 'invalid-vision',
          'model': '', 'timeout_sec': 0, 'secret_revision': 'vision-r2'},
      };
      final original = jsonDecode(jsonEncode(config)) as Map;
      final puts = <Map<String, dynamic>>[];
      final client = EngineClient(baseUrl: 'http://127.0.0.1:1', token: 'token',
        httpClient: MockClient((request) async {
          if (request.method == 'PUT') {
            final body = jsonDecode(request.body) as Map<String, dynamic>;
            puts.add(body);
            config = (body['config'] as Map).cast<String, dynamic>();
          }
          return http.Response(jsonEncode({'config': config,
            'api_key_set': true, 'local_vision_api_key_set': true}), 200);
        }));
      addTearDown(client.dispose);
      await t.pumpWidget(MaterialApp(theme: buildAppTheme(), home: Scaffold(
        body: SingleChildScrollView(child: HighlightConfigCard(client: client)))));
      await t.pumpAndSettle();
      for (final key in ['highlight-execution', 'highlight-base-url',
        'highlight-local-vision-enabled', 'highlight-local-vision-model',
        'highlight-local-vision-base-url', 'highlight-local-vision-api-key',
        'highlight-local-vision-timeout', 'highlight-provider',
        'highlight-endpoint-readonly', 'highlight-model', 'highlight-timeout',
        'highlight-api-key', 'highlight-key-visibility', 'highlight-new-cloud']) {
        expect(find.byKey(Key(key)), findsNothing, reason: key);
      }
      expect(puts, isEmpty);
      expect(config, original);
      expect(find.textContaining('historic-endpoint'), findsNothing);
      expect(find.textContaining('endpoint-1'), findsNothing);
      if (local) {
        expect(find.textContaining('本版本暂停接入'), findsOneWidget);
      }
      await t.enterText(find.byKey(const Key('highlight-whisper-cli-path')), r'W:\whisper.exe');
      await t.ensureVisible(find.byKey(const Key('save-highlight-config')));
      await t.tap(find.byKey(const Key('save-highlight-config')));
      await t.pumpAndSettle();
      expect(puts, isEmpty);
      expect(find.text('Whisper CLI 与模型路径须同时填写'), findsOneWidget);
      await t.enterText(find.byKey(const Key('highlight-whisper-model-path')), r'W:\model.bin');
      await t.ensureVisible(find.byKey(const Key('save-highlight-config')));
      await t.tap(find.byKey(const Key('save-highlight-config')));
      await t.pumpAndSettle();
      final saved = puts.single['config'] as Map;
      expect(saved['local_vision'], original['local_vision']);
      expect(saved['model_execution'], original['model_execution']);
      expect(saved['score_route'], original['score_route']);
      expect(saved['scoring']['base_url'], original['scoring']['base_url']);
      expect(saved['local']['whisper_threads'], 4);
      expect(puts.single['local_vision_api_key'], '');
      expect(saved['scoring'], original['scoring']);
      expect(saved['secret_revision'], 'text-r4');
      expect(puts.single['api_key'], '');
      expect(saved['local']['whisper_cli_path'], r'W:\whisper.exe');
      expect(saved['local']['whisper_model_path'], r'W:\model.bin');
      for (final key in original.keys.where((key) => key != 'local')) {
        expect(config[key], original[key], reason: 'store $key');
      }
      expect(find.byKey(const Key('highlight-config-error')), findsNothing);
    });
  }

  testWidgets('已存批处理档经显式修订翻到内置流式链并补齐流式指标', (t) async {
    t.view.physicalSize = const Size(1400, 3200);
    t.view.devicePixelRatio = 1;
    addTearDown(t.view.resetPhysicalSize);
    addTearDown(t.view.resetDevicePixelRatio);
    var config = <String, dynamic>{
      'version': 4, 'model_execution': 'local', 'score_route': 'loopback',
      'analysis_chain': 'audio_text_v1',
      'audio_feature_schema': 'audio_features_v1',
      'prompt_version': 'audio_text_prompt_v1',
      'local': {'whisper_threads': 4},
      'analysis': {'candidate_workers': 2},
      'scoring': {'provider': 'local', 'base_url': 'historic-endpoint',
        'model': '', 'timeout_sec': 120, 'vision_enabled': false},
      'secret_revision': 'text-r4',
    };
    final puts = <Map<String, dynamic>>[];
    final client = EngineClient(baseUrl: 'http://127.0.0.1:1', token: 'token',
      httpClient: MockClient((request) async {
        if (request.method == 'PUT') {
          final body = jsonDecode(request.body) as Map<String, dynamic>;
          puts.add(body);
          config = (body['config'] as Map).cast<String, dynamic>();
        }
        return http.Response(jsonEncode({'config': config,
          'api_key_set': true}), 200);
      }));
    addTearDown(client.dispose);
    await t.pumpWidget(MaterialApp(theme: buildAppTheme(), home: Scaffold(
      body: SingleChildScrollView(child: HighlightConfigCard(client: client)))));
    await t.pumpAndSettle();

    // 界面已无换链下拉，修订按钮是批处理档唯一出路。
    expect(find.byKey(const Key('highlight-analysis_chain')), findsNothing);
    final revise = find.byKey(const Key('highlight-revise-legacy'));
    expect(revise, findsOneWidget);
    await t.ensureVisible(revise);
    await t.tap(revise);
    await t.pumpAndSettle();
    expect(find.byKey(const Key('highlight-revise-legacy')), findsNothing);

    await t.enterText(find.byKey(const Key('highlight-whisper-cli-path')), r'W:\whisper.exe');
    await t.enterText(find.byKey(const Key('highlight-whisper-model-path')), r'W:\model.bin');
    final save = find.byKey(const Key('save-highlight-config'));
    await t.ensureVisible(save);
    await t.tap(save);
    await t.pumpAndSettle();
    final saved = puts.single['config'] as Map;
    expect(saved['analysis_chain'], 'audio_text_stream_v1');
    expect(saved['audio_feature_schema'], 'audio_features_v1');
    final analysis = (saved['analysis'] as Map).cast<String, dynamic>();
    expect(analysis['candidate_workers'], 2);
    for (final key in highlightExtendedConfigKeys) {
      expect(analysis[key], highlightAnalysisDefaults[key], reason: key);
    }
    expect(find.byKey(const Key('highlight-config-error')), findsNothing);
  });

  testWidgets('历史云端流式档经显式修订翻到内置本地执行身份', (t) async {
    t.view.physicalSize = const Size(1400, 3200);
    t.view.devicePixelRatio = 1;
    addTearDown(t.view.resetPhysicalSize);
    addTearDown(t.view.resetDevicePixelRatio);
    var config = <String, dynamic>{
      'version': 6, 'model_execution': 'cloud', 'score_route': 'direct',
      'analysis_chain': 'audio_text_stream_v1',
      'audio_feature_schema': 'audio_features_v1',
      'prompt_version': 'audio_text_prompt_v1',
      'local': {'whisper_threads': 4},
      'analysis': {'candidate_workers': 2},
      'scoring': {'provider': 'volcano', 'base_url': 'https://historic.invalid/v1',
        'model': 'ep-historic', 'timeout_sec': 120, 'vision_enabled': true},
      'secret_revision': 'cloud-r6',
    };
    final historicScoring = jsonDecode(jsonEncode(config['scoring']));
    final puts = <Map<String, dynamic>>[];
    final client = EngineClient(baseUrl: 'http://127.0.0.1:1', token: 'token',
      httpClient: MockClient((request) async {
        if (request.method == 'PUT') {
          final body = jsonDecode(request.body) as Map<String, dynamic>;
          puts.add(body);
          config = (body['config'] as Map).cast<String, dynamic>();
        }
        return http.Response(jsonEncode({'config': config,
          'api_key_set': true}), 200);
      }));
    addTearDown(client.dispose);
    await t.pumpWidget(MaterialApp(theme: buildAppTheme(), home: Scaffold(
      body: SingleChildScrollView(child: HighlightConfigCard(client: client)))));
    await t.pumpAndSettle();

    // 链已是内置流式,历史云端路由与视觉输入触发修订；视觉开关死链已移除。
    final revise = find.byKey(const Key('highlight-revise-legacy'));
    expect(revise, findsOneWidget);
    expect(find.byKey(const Key('highlight-vision')), findsNothing);
    await t.ensureVisible(revise);
    await t.tap(revise);
    await t.pumpAndSettle();
    expect(find.byKey(const Key('highlight-revise-legacy')), findsNothing);

    await t.enterText(find.byKey(const Key('highlight-whisper-cli-path')), r'W:\whisper.exe');
    await t.enterText(find.byKey(const Key('highlight-whisper-model-path')), r'W:\model.bin');
    final save = find.byKey(const Key('save-highlight-config'));
    await t.ensureVisible(save);
    await t.tap(save);
    await t.pumpAndSettle();
    final saved = puts.single['config'] as Map;
    expect(saved['model_execution'], 'local');
    expect(saved['score_route'], 'loopback');
    expect(saved['analysis_chain'], 'audio_text_stream_v1');
    // 端点身份由引擎保存时重置,请求保留历史端点;视觉输入经修订显式放弃。
    final savedScoring = (saved['scoring'] as Map).cast<String, dynamic>();
    expect(savedScoring['provider'], historicScoring['provider']);
    expect(savedScoring['base_url'], historicScoring['base_url']);
    expect(savedScoring['model'], historicScoring['model']);
    expect(savedScoring['timeout_sec'], historicScoring['timeout_sec']);
    expect(savedScoring['vision_enabled'], false);
    expect(saved['secret_revision'], 'cloud-r6');
    expect(find.byKey(const Key('highlight-config-error')), findsNothing);
  });

  testWidgets('评分选择开关随高光配置保存，其余分析指标不受污染', (t) async {
    t.view.physicalSize = const Size(1400, 3200);
    t.view.devicePixelRatio = 1;
    addTearDown(t.view.resetPhysicalSize);
    addTearDown(t.view.resetDevicePixelRatio);
    var config = <String, dynamic>{
      'version': 2, 'model_execution': 'local', 'score_route': 'loopback',
      'analysis_chain': 'audio_text_stream_v1',
      'audio_feature_schema': 'audio_features_v1',
      'prompt_version': 'audio_text_prompt_v1',
      'local': {'whisper_threads': 4},
      'analysis': {'candidate_workers': 2},
      'scoring': {'provider': 'local', 'base_url': '', 'model': '',
        'timeout_sec': 0, 'vision_enabled': false},
      'secret_revision': 'text-r2',
    };
    final puts = <Map<String, dynamic>>[];
    final client = EngineClient(baseUrl: 'http://127.0.0.1:1', token: 'token',
      httpClient: MockClient((request) async {
        if (request.method == 'PUT') {
          final body = jsonDecode(request.body) as Map<String, dynamic>;
          puts.add(body);
          config = (body['config'] as Map).cast<String, dynamic>();
        }
        return http.Response(jsonEncode({'config': config,
          'api_key_set': true}), 200);
      }));
    addTearDown(client.dispose);
    await t.pumpWidget(MaterialApp(theme: buildAppTheme(), home: Scaffold(
      body: SingleChildScrollView(child: HighlightConfigCard(client: client)))));
    await t.pumpAndSettle();

    const switchKey = Key('highlight-field-scoring_selection_disabled');
    Switch scoringSwitch() => t.widget<Switch>(find.byKey(switchKey));
    // 缺项即关闭，且不在 41 项分析指标默认表内。
    expect(highlightAnalysisDefaults.containsKey('scoring_selection_disabled'),
        isFalse);
    expect(scoringSwitch().value, isFalse);
    expect(scoringSwitch().onChanged, isNotNull);

    await t.ensureVisible(find.byKey(switchKey));
    await t.tap(find.byKey(switchKey));
    await t.pumpAndSettle();
    expect(scoringSwitch().value, isTrue);
    expect(find.text('已开启'), findsOneWidget);

    await t.enterText(find.byKey(const Key('highlight-whisper-cli-path')), r'W:\whisper.exe');
    await t.enterText(find.byKey(const Key('highlight-whisper-model-path')), r'W:\model.bin');
    final save = find.byKey(const Key('save-highlight-config'));
    await t.ensureVisible(save);
    await t.tap(save);
    await t.pumpAndSettle();
    final analysis =
        (puts.single['config']['analysis'] as Map).cast<String, dynamic>();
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
