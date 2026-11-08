import 'dart:convert';
import 'package:fengshen_dev_client/modes/ai/engine_client.dart';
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
      await t.tap(find.byKey(const Key('save-highlight-config')));
      await t.pumpAndSettle();
      expect(puts, isEmpty);
      expect(find.text('Whisper CLI 与模型路径须同时填写'), findsOneWidget);
      await t.enterText(find.byKey(const Key('highlight-whisper-model-path')), r'W:\model.bin');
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
}
