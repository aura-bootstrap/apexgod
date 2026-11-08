import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';

import 'package:fengshen_user_client/modes/traditional/engine_client.dart';
import 'package:fengshen_user_client/modes/traditional/models.dart';
import 'package:fengshen_user_client/modes/traditional/widgets/highlight_config_card.dart';
import 'package:fengshen_user_client/theme.dart';

class _FakeHighlightClient extends EngineClient {
  _FakeHighlightClient(this.response);

  HighlightConfigResponse response;
  final List<HighlightConfig> saved = [];
  final List<String> submittedKeys = [];
  final List<String> submittedVisionKeys = [];
  int getCalls = 0;
  int cloudCalls = 0;
  HighlightConfigResponse? cloudResponse;
  Object? cloudError = const FormatException('云端服务器公开配置尚未下发');

  @override
  Future<HighlightConfigResponse> highlightConfig() async {
    getCalls++;
    return response;
  }

  @override
  Future<HighlightConfigResponse> highlightCloudConfig() async {
    cloudCalls++;
    final error = cloudError;
    if (error != null) throw error;
    final projection = cloudResponse;
    if (projection == null) throw StateError('云端公开配置为空');
    return projection;
  }

  @override
  Future<HighlightConfigResponse> putHighlightConfig(
    HighlightConfig config, {
    String apiKey = '',
    String localVisionApiKey = '',
  }) async {
    saved.add(config);
    String submittedSecret(String value) =>
        value.isEmpty || RegExp(r'^\*+$').hasMatch(value) ? '' : value;
    final secret = submittedSecret(apiKey);
    final visionSecret = submittedSecret(localVisionApiKey);
    submittedKeys.add(secret);
    submittedVisionKeys.add(visionSecret);
    final previous = response;
    final revision = secret.isNotEmpty ? 'rev-new' : config.secretRevision;
    final visionRevision = visionSecret.isNotEmpty
        ? 'vision-rev-new'
        : config.localVision.secretRevision;
    response = HighlightConfigResponse(
      config.copyWith(
        version: config.version + 1,
        secretRevision: config.isLocal ? revision : '',
        localVision: config.localVision.copyWith(secretRevision: visionRevision),
      ),
      config.isLocal &&
          (secret.isNotEmpty || (previous.apiKeySet && revision.isNotEmpty)),
      localVisionApiKeySet: config.isLocal &&
          (visionSecret.isNotEmpty ||
              (previous.localVisionApiKeySet && visionRevision.isNotEmpty)),
    );
    return response;
  }
}

HighlightConfigResponse _localResponse({
  int version = 3,
  bool apiKeySet = true,
  bool visionSupported = false,
}) =>
    HighlightConfigResponse(
      HighlightConfig(
        version: version,
        local: const {'subtitle_enabled': true, 'whisper_threads': 4},
        analysis: const {'candidate_target_sec': 60, 'candidate_workers': 2},
        scoring: const HighlightScoringConfig(model: 'qwen-test'),
        secretRevision: apiKeySet ? 'rev-a' : '',
        localVision: const HighlightLocalVisionConfig(),
        localVisionSupported: visionSupported,
      ),
      apiKeySet,
    );

HighlightConfigResponse _cloudResponse({bool legacy = false}) =>
    HighlightConfigResponse(
      HighlightConfig(
        version: 8,
        local: const {'subtitle_enabled': true},
        analysis: const {'candidate_target_sec': 45},
        scoring: HighlightScoringConfig(
          provider: 'volcano',
          baseUrl: 'https://cloud.invalid/v1',
          model: 'server-text-model',
          timeoutSec: 90,
          visionEnabled: legacy,
        ),
        analysisChain: legacy ? '' : highlightAudioTextChain,
        audioFeatureSchema: legacy ? '' : highlightAudioFeatureSchema,
        promptVersion: legacy ? '' : highlightAudioTextPrompt,
        modelExecution: 'cloud',
        scoreRoute: 'highlight_api',
      ),
      false,
    );

Future<void> _selectExecution(WidgetTester t, String label) async {
  await t.tap(find.byKey(const Key('highlight-execution')));
  await t.pumpAndSettle();
  await t.tap(find.text(label).last);
  await t.pump();
}

void main() {
  test('新配置默认本地回环，已有缺字段配置保留 legacy cloud', () {
    final fresh = HighlightConfig.fromJson(const {
      'version': 0,
      'scoring': {'base_url': highlightLocalBaseUrl},
    });
    expect(fresh.modelExecution, 'local');
    expect(fresh.scoreRoute, 'loopback');
    expect(fresh.scoring.baseUrl, highlightLocalBaseUrl);
    expect(fresh.scoring.model, isEmpty);
    expect(fresh.localVision.enabled, isFalse);
    expect(fresh.localVisionSupported, isFalse);

    final old = HighlightConfig.fromJson(const {
      'version': 4,
      'scoring': {
        'provider': 'volcano',
        'base_url': 'https://cloud.invalid/v1',
        'model': 'old-visual',
        'timeout_sec': 120,
        'vision_enabled': true,
      },
    });
    expect(old.modelExecution, 'cloud');
    expect(old.scoreRoute, 'highlight_api');
    expect(old.isLegacy, isTrue);
    expect(old.scoring.visionEnabled, isTrue);
  });

  test('回环与模型门禁拒绝非回环、凭据、query 和空模型', () {
    expect(validateHighlightLoopbackUrl('http://127.0.0.1:11434/v1'), isNull);
    expect(validateHighlightLoopbackUrl('http://[::1]:11434/v1'), isNull);
    expect(validateHighlightLoopbackUrl('https://example.com/v1'), contains('回环'));
    expect(validateHighlightLoopbackUrl('http://user:pw@127.0.0.1/v1'), contains('凭据'));
    expect(validateHighlightLoopbackUrl('http://127.0.0.1/v1?x=1'), contains('query'));
    expect(validateHighlightModel(''), contains('需显式填写'));
    expect(validateHighlightModel('qwen2.5:3b'), isNull);
    expect(validateHighlightModel('bad model'), contains('标识'));
  });

  test('fake HTTP：完整投影和 revision 独立保存，纯星号不提交秘密', () async {
    late Map<String, dynamic> body;
    final client = EngineClient(
      httpClient: MockClient((request) async {
        expect(request.url.path, '/api/highlight-config');
        expect(request.headers['X-Fengshen-Token'], 'fake-token');
        body = jsonDecode(request.body) as Map<String, dynamic>;
        final config = (body['config'] as Map).cast<String, dynamic>();
        config['version'] = 4;
        config['secret_revision'] = 'rev-a';
        return http.Response(
          jsonEncode({
            'config': config,
            'api_key': 'response-secret-must-be-ignored',
            'api_key_set': true,
          }),
          200,
          headers: {'content-type': 'application/json'},
        );
      }),
    );
    client.attach('http://127.0.0.1:1', 'fake-token');
    final response = await client.putHighlightConfig(
      _localResponse().config,
      apiKey: '************',
    );
    expect(body['api_key'], '');
    expect(body['config']['secret_revision'], 'rev-a');
    expect(body['config']['local'], {'subtitle_enabled': true, 'whisper_threads': 4});
    expect(body['config']['analysis']['candidate_workers'], 2);
    expect(body['config'].containsKey('api_key'), isFalse);
    expect(body.keys, {'config', 'api_key'});
    expect(response.apiKeySet, isTrue);
    expect(response.config.secretRevision, 'rev-a');
    await client.dispose();
  });

  testWidgets('全新 UI 默认本地预设且不自动保存；无云端投影时失败关闭', (t) async {
    final client = _FakeHighlightClient(
        const HighlightConfigResponse(HighlightConfig(), false));
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: ListView(children: [HighlightConfigCard(client: client)])),
    ));
    await t.pumpAndSettle();
    expect(t.widget<TextField>(find.byKey(const Key('highlight-base-url'))).controller!.text,
        highlightLocalBaseUrl);
    expect(t.widget<TextField>(find.byKey(const Key('highlight-model'))).controller!.text, isEmpty);
    expect(client.saved, isEmpty);
    await t.enterText(find.byKey(const Key('highlight-model')), 'qwen-fresh');
    await t.pump(const Duration(seconds: 1));
    await t.pumpAndSettle();
    expect(client.saved, hasLength(1));
    expect(client.submittedKeys.single, '');
    expect(client.response.apiKeySet, isFalse);
    client.saved.clear();
    client.submittedKeys.clear();
    await _selectExecution(t, '云端模型（Highlight API）');
    await t.pump(const Duration(seconds: 1));
    await t.pump();
    expect(client.saved, isEmpty);
    expect(client.cloudCalls, 1);
    expect(client.response.config.modelExecution, 'local');
    expect(find.byKey(const Key('highlight-api-key')), findsOneWidget);
    expect(find.textContaining('云端公开配置读取失败'), findsOneWidget);
  });

  testWidgets('本地显式切换云端先读取公开投影，保存后重载仍保留', (t) async {
    final client = _FakeHighlightClient(_localResponse());
    client.cloudResponse = _cloudResponse();
    client.cloudError = null;
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: ListView(children: [HighlightConfigCard(client: client)])),
    ));
    await t.pumpAndSettle();
    expect(client.getCalls, 1);
    expect(client.cloudCalls, 0);
    await _selectExecution(t, '云端模型（Highlight API）');
    await t.pump(const Duration(seconds: 1));
    await t.pumpAndSettle();
    expect(client.cloudCalls, 1);
    expect(client.saved, hasLength(1));
    expect(client.saved.single.modelExecution, 'cloud');
    expect(client.saved.single.scoreRoute, 'highlight_api');
    expect(client.saved.single.scoring.baseUrl, 'https://cloud.invalid/v1');
    expect(client.saved.single.scoring.model, 'server-text-model');
    expect(client.saved.single.secretRevision, isEmpty);
    expect(client.submittedKeys.single, '');
    expect(t.widget<TextField>(find.byKey(const Key('highlight-cloud-base-url'))).controller!.text,
        'https://cloud.invalid/v1');

    await t.pumpWidget(Container());
    await t.pump();
    final reloaded = _FakeHighlightClient(client.response);
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: ListView(children: [HighlightConfigCard(client: reloaded)])),
    ));
    await t.pumpAndSettle();
    expect(reloaded.response.config.modelExecution, 'cloud');
    expect(reloaded.cloudCalls, 0);
    expect(reloaded.saved, isEmpty);
    expect(t.widget<TextField>(find.byKey(const Key('highlight-cloud-model'))).controller!.text,
        'server-text-model');
  });

  testWidgets('默认本地、秘密纯星号、眼睛仅切换当前输入并防抖自动保存', (t) async {
    t.view.physicalSize = const Size(1400, 1000);
    t.view.devicePixelRatio = 1;
    addTearDown(t.view.resetPhysicalSize);
    addTearDown(t.view.resetDevicePixelRatio);
    final client = _FakeHighlightClient(_localResponse());
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: ListView(children: [HighlightConfigCard(client: client)])),
    ));
    await t.pumpAndSettle();
    expect(client.getCalls, 1);
    expect(t.widget<TextField>(find.byKey(const Key('highlight-base-url'))).controller!.text,
        highlightLocalBaseUrl);
    expect(t.widget<TextField>(find.byKey(const Key('highlight-api-key'))).controller!.text,
        '************');
    expect(t.widget<IconButton>(find.byKey(const Key('highlight-key-visibility'))).onPressed,
        isNull);
    expect(find.textContaining('api_key_set=true'), findsOneWidget);
    expect(find.textContaining('Contact Sheet'), findsNothing);

    await t.enterText(find.byKey(const Key('highlight-model')), 'qwen-new');
    await t.pump(const Duration(milliseconds: 900));
    expect(client.saved, isEmpty);
    await t.pump(const Duration(milliseconds: 150));
    await t.pumpAndSettle();
    expect(client.saved, hasLength(1));
    expect(client.saved.single.scoring.model, 'qwen-new');
    expect(client.saved.single.secretRevision, 'rev-a');
    expect(client.saved.single.analysis['candidate_workers'], 2);
    expect(client.submittedKeys.single, '');
    expect(find.textContaining('已自动保存为 v4'), findsOneWidget);

    await t.enterText(find.byKey(const Key('highlight-api-key')), 'new-local-secret');
    await t.pump();
    final visibility = find.byKey(const Key('highlight-key-visibility'));
    expect(t.widget<IconButton>(visibility).onPressed, isNotNull);
    expect(t.widget<TextField>(find.byKey(const Key('highlight-api-key'))).obscureText, isTrue);
    await t.tap(visibility);
    await t.pump();
    expect(t.widget<TextField>(find.byKey(const Key('highlight-api-key'))).obscureText, isFalse);
    expect(t.widget<TextField>(find.byKey(const Key('highlight-api-key'))).controller!.text,
        'new-local-secret');
    await t.pump(const Duration(seconds: 1));
    await t.pumpAndSettle();
    expect(client.submittedKeys.last, 'new-local-secret');
    expect(client.saved.last.toJson().containsKey('api_key'), isFalse);
    expect(t.widget<TextField>(find.byKey(const Key('highlight-api-key'))).controller!.text,
        '************');
    expect(t.widget<IconButton>(visibility).onPressed, isNull);
  });

  testWidgets('Whisper 路径成对校验并在本地和云端评分模式保存回显', (t) async {
    t.view.physicalSize = const Size(1400, 1200);
    t.view.devicePixelRatio = 1;
    addTearDown(t.view.resetPhysicalSize);
    addTearDown(t.view.resetDevicePixelRatio);
    final client = _FakeHighlightClient(_localResponse());
    client.cloudResponse = _cloudResponse();
    client.cloudError = null;
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: ListView(children: [HighlightConfigCard(client: client)])),
    ));
    await t.pumpAndSettle();

    await t.enterText(
      find.byKey(const Key('highlight-whisper-cli-path')),
      r'W:\tools\whisper-cli.exe',
    );
    await t.pump(const Duration(seconds: 1));
    await t.pump();
    expect(client.saved, isEmpty);
    expect(find.text('Whisper CLI 与模型路径须同时填写'), findsOneWidget);

    await t.enterText(
      find.byKey(const Key('highlight-whisper-model-path')),
      r'W:\models\ggml-small.bin',
    );
    await t.enterText(
      find.byKey(const Key('highlight-vad-model-path')),
      r'W:\models\ggml-silero.bin',
    );
    await t.pump(const Duration(seconds: 1));
    await t.pumpAndSettle();
    expect(client.saved, hasLength(1));
    expect(client.saved.single.modelExecution, 'local');
    expect(client.saved.single.local['whisper_cli_path'], r'W:\tools\whisper-cli.exe');
    expect(client.saved.single.local['whisper_model_path'], r'W:\models\ggml-small.bin');
    expect(client.saved.single.local['vad_model_path'], r'W:\models\ggml-silero.bin');

    await _selectExecution(t, '云端模型（Highlight API）');
    await t.pump(const Duration(seconds: 1));
    await t.pumpAndSettle();
    expect(client.saved, hasLength(2));
    expect(client.saved.last.modelExecution, 'cloud');
    expect(client.saved.last.local['whisper_cli_path'], r'W:\tools\whisper-cli.exe');
    expect(find.byKey(const Key('highlight-whisper-cli-path')), findsOneWidget);
    expect(
      t.widget<TextField>(find.byKey(const Key('highlight-whisper-model-path'))).controller!.text,
      r'W:\models\ggml-small.bin',
    );

    await t.enterText(
      find.byKey(const Key('highlight-vad-model-path')),
      r'W:\models\ggml-silero-cloud.bin',
    );
    await t.pump(const Duration(seconds: 1));
    await t.pumpAndSettle();
    expect(client.saved, hasLength(3));
    expect(client.saved.last.modelExecution, 'cloud');
    expect(client.saved.last.local['vad_model_path'], r'W:\models\ggml-silero-cloud.bin');
  });

  testWidgets('非法本地地址失败关闭且不发保存请求', (t) async {
    final client = _FakeHighlightClient(_localResponse(apiKeySet: false));
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: ListView(children: [HighlightConfigCard(client: client)])),
    ));
    await t.pumpAndSettle();
    await t.enterText(find.byKey(const Key('highlight-base-url')), 'https://example.com/v1');
    await t.pump(const Duration(seconds: 1));
    await t.pump();
    expect(client.saved, isEmpty);
    expect(find.textContaining('仅允许 localhost'), findsOneWidget);
  });

  testWidgets('已有 cloud 保持只读，本地局部编辑不覆盖云端投影', (t) async {
    final client = _FakeHighlightClient(_cloudResponse());
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: ListView(children: [HighlightConfigCard(client: client)])),
    ));
    await t.pumpAndSettle();
    expect(find.byKey(const Key('highlight-cloud-model')), findsOneWidget);
    expect(t.widget<TextField>(find.byKey(const Key('highlight-cloud-model'))).enabled, isFalse);
    expect(t.widget<TextField>(find.byKey(const Key('highlight-cloud-model'))).controller!.text,
        'server-text-model');
    expect(find.byKey(const Key('highlight-api-key')), findsNothing);
    expect(client.saved, isEmpty);

    await _selectExecution(t, '本地模型（回环）');
    await t.enterText(find.byKey(const Key('highlight-model')), 'local-draft-only');
    await t.pump(const Duration(milliseconds: 300));
    await _selectExecution(t, '云端模型（Highlight API）');
    await t.pump(const Duration(seconds: 1));
    await t.pumpAndSettle();
    expect(client.saved, hasLength(1));
    final cloud = client.saved.single;
    expect(cloud.modelExecution, 'cloud');
    expect(cloud.scoreRoute, 'highlight_api');
    expect(cloud.scoring.model, 'server-text-model');
    expect(cloud.scoring.baseUrl, 'https://cloud.invalid/v1');
    expect(cloud.secretRevision, isEmpty);
    expect(client.submittedKeys.single, '');
    expect(client.saved.single.toJson().containsKey('local_vision'), isFalse);
  });

  testWidgets('旧视觉配置要求显式修订且修订后仍为 cloud', (t) async {
    final client = _FakeHighlightClient(_cloudResponse(legacy: true));
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: ListView(children: [HighlightConfigCard(client: client)])),
    ));
    await t.pumpAndSettle();
    expect(find.byKey(const Key('highlight-legacy-warning')), findsOneWidget);
    expect(client.saved, isEmpty);
    await t.tap(find.byKey(const Key('highlight-revise-legacy')));
    await t.pump(const Duration(seconds: 1));
    await t.pumpAndSettle();
    expect(client.saved, hasLength(1));
    expect(client.saved.single.analysisChain, highlightAudioTextChain);
    expect(client.saved.single.modelExecution, 'cloud');
    expect(client.saved.single.scoreRoute, 'highlight_api');
    expect(client.saved.single.scoring.visionEnabled, isFalse);
  });

  testWidgets('本地视觉默认关闭；不支持时启用失败关闭且不回落云端', (t) async {
    t.view.physicalSize = const Size(1400, 1200);
    t.view.devicePixelRatio = 1;
    addTearDown(t.view.resetPhysicalSize);
    addTearDown(t.view.resetDevicePixelRatio);
    final client = _FakeHighlightClient(_localResponse());
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: ListView(children: [HighlightConfigCard(client: client)])),
    ));
    await t.pumpAndSettle();
    expect(t.widget<SwitchListTile>(find.byKey(const Key('highlight-local-vision-enabled'))).value,
        isFalse);
    expect(find.byKey(const Key('highlight-local-vision-model')), findsNothing);
    expect(find.textContaining('Contact Sheet'), findsNothing);
    await t.ensureVisible(find.byKey(const Key('highlight-local-vision-enabled')));
    await t.tap(find.byKey(const Key('highlight-local-vision-enabled')));
    await t.pump();
    await t.enterText(find.byKey(const Key('highlight-local-vision-model')), 'vision-local');
    await t.pump(const Duration(seconds: 1));
    await t.pump();
    expect(client.saved, isEmpty);
    expect(find.textContaining('不会改用云端视觉'), findsOneWidget);
    expect(client.response.config.modelExecution, 'local');
  });

  testWidgets('引擎支持时本地视觉独立配置与秘密随完整投影保存', (t) async {
    t.view.physicalSize = const Size(1400, 1200);
    t.view.devicePixelRatio = 1;
    addTearDown(t.view.resetPhysicalSize);
    addTearDown(t.view.resetDevicePixelRatio);
    final client = _FakeHighlightClient(_localResponse(visionSupported: true));
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: ListView(children: [HighlightConfigCard(client: client)])),
    ));
    await t.pumpAndSettle();
    await t.ensureVisible(find.byKey(const Key('highlight-local-vision-enabled')));
    await t.tap(find.byKey(const Key('highlight-local-vision-enabled')));
    await t.pump();
    await t.enterText(find.byKey(const Key('highlight-local-vision-model')), 'vision-local');
    await t.enterText(find.byKey(const Key('highlight-local-vision-api-key')), 'vision-secret');
    await t.pump(const Duration(seconds: 1));
    await t.pumpAndSettle();
    expect(client.saved, hasLength(1));
    final sent = client.saved.single;
    expect(sent.modelExecution, 'local');
    expect(sent.scoreRoute, 'loopback');
    expect(sent.localVision.enabled, isTrue);
    expect(sent.localVision.model, 'vision-local');
    expect(sent.localVision.baseUrl, highlightLocalBaseUrl);
    expect(client.submittedVisionKeys.single, 'vision-secret');
    expect(sent.toJson()['local_vision'].containsKey('api_key'), isFalse);
  });
}
