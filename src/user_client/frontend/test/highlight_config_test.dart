import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';

import 'package:fengshen_user_client/modes/traditional/engine_client.dart';
import 'package:fengshen_user_client/modes/traditional/models.dart';
import 'package:fengshen_user_client/modes/traditional/widgets/highlight_config_card.dart';
import 'package:fengshen_user_client/theme.dart';

void main() {
  test('全新配置默认内置原生流式链，toJson 仍携带身份字段', () {
    final fresh = HighlightConfig.fromJson(const {'version': 0});
    expect(fresh.analysisChain, highlightAudioTextStreamChain);
    expect(fresh.audioFeatureSchema, highlightAudioFeatureSchema);
    final wire = fresh.toJson();
    expect(wire['analysis_chain'], highlightAudioTextStreamChain);
    expect(wire['audio_feature_schema'], highlightAudioFeatureSchema);
    // 已存旧档缺链仍按 legacy 解码，不被静默迁移(保旧 Ref 哈希)。
    final stored = HighlightConfig.fromJson(const {'version': 3});
    expect(stored.analysisChain, isEmpty);
    expect(stored.isLegacy, isTrue);
  });
  for (final cloud in [false, true]) {
    testWidgets('${cloud ? '云端' : '本地'}隐藏接入且 Whisper 保存保留历史与秘密引用', (t) async {
      t.view.physicalSize = const Size(1400, 1200);
      t.view.devicePixelRatio = 1;
      addTearDown(t.view.resetPhysicalSize);
      addTearDown(t.view.resetDevicePixelRatio);
      final original = HighlightConfig(
        version: 4,
        local: const {'subtitle_enabled': true, 'whisper_threads': 4},
        analysis: const {'candidate_workers': 2},
        scoring: HighlightScoringConfig(
          provider: cloud ? 'volcano' : 'local',
          baseUrl: cloud ? 'https://historic.invalid/v1' : 'invalid-historical-url',
          model: cloud ? 'cloud-model' : '',
          timeoutSec: cloud ? 90 : 0,
        ),
        modelExecution: cloud ? 'cloud' : 'local',
        scoreRoute: cloud ? 'highlight_api' : 'loopback',
        secretRevision: 'text-r4',
        localVision: const HighlightLocalVisionConfig(
          enabled: true, baseUrl: 'invalid-vision-url', model: '',
          timeoutSec: 0, secretRevision: 'vision-r2',
        ),
        localVisionSupported: true,
      );
      var stored = original.toJson();
      final puts = <Map<String, dynamic>>[];
      final client = EngineClient(httpClient: MockClient((request) async {
        expect(request.url.path, '/api/highlight-config');
        expect(request.headers['X-Fengshen-Token'], 'token');
        if (request.method == 'PUT') {
          final body = jsonDecode(request.body) as Map<String, dynamic>;
          puts.add(body);
          stored = (body['config'] as Map).cast<String, dynamic>();
          stored['version'] = 5;
        }
        return http.Response(jsonEncode({
          'config': stored, 'api_key_set': true, 'local_vision_api_key_set': true,
        }), 200);
      }));
      client.attach('http://127.0.0.1:1', 'token');
      addTearDown(client.dispose);
      await t.pumpWidget(MaterialApp(
        theme: buildAppTheme(),
        home: Scaffold(body: ListView(children: [HighlightConfigCard(client: client)])),
      ));
      await t.pumpAndSettle();
      for (final key in [
        'highlight-execution', 'highlight-base-url', 'highlight-model',
        'highlight-timeout', 'highlight-api-key', 'highlight-local-vision-enabled',
        'highlight-local-vision-base-url', 'highlight-local-vision-model',
        'highlight-local-vision-timeout', 'highlight-local-vision-api-key',
        'highlight-provider', 'highlight-new-cloud', 'highlight-key-visibility',
        'highlight-cloud-base-url', 'highlight-cloud-model',
        'highlight-cloud-timeout', 'highlight-cloud-readonly-note',
      ]) {
        expect(find.byKey(Key(key)), findsNothing, reason: key);
      }
      expect(puts, isEmpty);
      expect(stored, original.toJson());
      expect(find.textContaining(original.scoring.baseUrl), findsNothing);
      expect(find.textContaining('cloud-model'), findsNothing);
      if (!cloud) {
        expect(find.textContaining('本版本暂停接入'), findsOneWidget);
      }
      await t.enterText(find.byKey(const Key('highlight-whisper-cli-path')), r'W:\whisper.exe');
      await t.pump(const Duration(seconds: 1));
      await t.pumpAndSettle();
      expect(puts, isEmpty);
      expect(find.text('Whisper CLI 与模型路径须同时填写'), findsOneWidget);
      await t.enterText(find.byKey(const Key('highlight-whisper-model-path')), r'W:\model.bin');
      await t.pump(const Duration(seconds: 1));
      await t.pumpAndSettle();
      expect(puts, hasLength(1));
      final saved = puts.single['config'] as Map;
      for (final key in ['scoring', 'model_execution', 'score_route', 'secret_revision', 'local_vision', 'analysis']) {
        expect(saved[key], original.toJson()[key], reason: key);
      }
      expect(saved['local']['whisper_threads'], 4);
      expect(saved['local']['whisper_cli_path'], r'W:\whisper.exe');
      expect(puts.single['api_key'], '');
      expect(puts.single['local_vision_api_key'], '');
      expect(find.byKey(const Key('highlight-config-error')), findsNothing);
    });
  }

  testWidgets('高光成片子集已移出卡片(并入剪辑页 FieldDef 本地覆盖域)', (t) async {
    t.view.physicalSize = const Size(1400, 1200);
    t.view.devicePixelRatio = 1;
    addTearDown(t.view.resetPhysicalSize);
    addTearDown(t.view.resetDevicePixelRatio);
    final original = HighlightConfig(
      version: 4,
      local: const {'subtitle_enabled': true, 'whisper_threads': 4},
      analysis: const {
        'candidate_workers': 2,
        'min_highlights_per_episode': 1,
        'max_highlights_per_episode': 3,
      },
      scoring: const HighlightScoringConfig(provider: 'local', model: 'qwen2.5:7b'),
      modelExecution: 'local',
      scoreRoute: 'loopback',
    );
    final stored = original.toJson();
    final puts = <Map<String, dynamic>>[];
    final client = EngineClient(httpClient: MockClient((request) async {
      if (request.method == 'PUT') {
        final body = jsonDecode(request.body) as Map<String, dynamic>;
        puts.add(body);
      }
      return http.Response(jsonEncode({'config': stored, 'api_key_set': true}), 200);
    }));
    client.attach('http://127.0.0.1:1', 'token');
    addTearDown(client.dispose);
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: ListView(children: [HighlightConfigCard(client: client)])),
    ));
    await t.pumpAndSettle();
    // 时长/每集保底/评分开关不再由卡片编辑(改由配置页 FieldDef 分组管理)。
    for (final key in [
      'highlight-duration-min', 'highlight-duration-max',
      'highlight-min-per-episode', 'highlight-scoring-selection',
    ]) {
      expect(find.byKey(Key(key)), findsNothing, reason: key);
    }
    expect(find.textContaining('高光成片（本地覆盖）'), findsNothing);
    // Whisper 路径仍可编辑;仅提交 local 分组,analysis/export 字节不动。
    await t.enterText(find.byKey(const Key('highlight-whisper-cli-path')), r'W:\whisper.exe');
    await t.enterText(find.byKey(const Key('highlight-whisper-model-path')), r'W:\model.bin');
    await t.pump(const Duration(seconds: 1));
    await t.pumpAndSettle();
    expect(puts, hasLength(1));
    final saved = puts.single['config'] as Map;
    expect(saved['analysis'], original.toJson()['analysis']);
    expect(saved.containsKey('export'), isFalse);
    expect(saved['local']['whisper_cli_path'], r'W:\whisper.exe');
  });

  test('历史解码与回环验证仍可用于旧快照，不改变默认路由', () {
    final fresh = HighlightConfig.fromJson(const {'version': 0, 'scoring': {}});
    expect(fresh.modelExecution, 'local');
    expect(fresh.scoring.model, isEmpty);
    final old = HighlightConfig.fromJson(const {
      'version': 4, 'scoring': {'provider': 'volcano', 'vision_enabled': true},
    });
    expect(old.modelExecution, 'cloud');
    expect(old.isLegacy, isTrue);
    expect(validateHighlightLoopbackUrl('http://[::1]:11434/v1'), isNull);
    expect(validateHighlightLoopbackUrl('https://example.com/v1'), isNotNull);
    expect(validateHighlightModel(''), isNotNull);
  });
}
