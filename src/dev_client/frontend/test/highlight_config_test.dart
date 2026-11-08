import 'dart:convert';

import 'package:fengshen_dev_client/modes/ai/engine_client.dart';
import 'package:fengshen_dev_client/modes/ai/widgets/highlight_config_card.dart';
import 'package:fengshen_dev_client/theme.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';

Map<String, dynamic> configJson({
  int version = 1,
  String provider = 'volcano',
  String baseUrl = 'https://ark.cn-beijing.volces.com/api/v3',
  String model = 'endpoint-1',
  bool vision = false,
}) =>
    {
      'version': version,
      'local': {
        'subtitle_enabled': true,
        'whisper_threads': 4,
        'scene_threshold': 0.3,
      },
      'analysis': {'candidate_workers': 2},
      'scoring': {
        'provider': provider,
        'base_url': baseUrl,
        'model': model,
        'timeout_sec': 120,
        'vision_enabled': vision,
      },
      'secret_revision': 'revision-$version',
      'analysis_chain': 'audio_text_v1',
      'audio_feature_schema': 'audio_features_v1',
      'prompt_version': 'audio_text_prompt_v1',
      'model_execution': provider == 'local' ? 'local' : 'cloud',
      'score_route': provider == 'local' ? 'loopback' : 'direct',
    };

http.Response response(Object body, [int status = 200]) => http.Response.bytes(
      utf8.encode(jsonEncode(body)),
      status,
      headers: {'content-type': 'application/json; charset=utf-8'},
    );

void main() {
  Future<void> pumpCard(WidgetTester tester, EngineClient client) async {
    tester.view.physicalSize = const Size(1200, 1000);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.resetPhysicalSize);
    addTearDown(tester.view.resetDevicePixelRatio);
    await tester.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(
        body: SingleChildScrollView(child: HighlightConfigCard(client: client)),
      ),
    ));
    await tester.pumpAndSettle();
  }

  testWidgets('高光配置密钥只显示掩码,空 Key 保存保留旧修订', (tester) async {
    final puts = <Map<String, dynamic>>[];
    var version = 1;
    final mock = MockClient((request) async {
      if (request.method == 'PUT') {
        final body = jsonDecode(request.body) as Map<String, dynamic>;
        puts.add(body);
        version++;
      }
      return response({
        'config': configJson(version: version),
        'api_key': '',
        'api_key_set': true,
      });
    });
    final client = EngineClient(
      httpClient: mock,
      baseUrl: 'http://127.0.0.1:34567',
      token: 'token',
    );
    addTearDown(client.dispose);
    await pumpCard(tester, client);

    TextField key = tester.widget(find.byKey(const Key('highlight-api-key')));
    expect(key.controller!.text, '************');
    expect(key.obscureText, isTrue);
    expect(find.textContaining('密钥已保存'), findsOneWidget);
    IconButton visibility =
        tester.widget(find.byKey(const Key('highlight-key-visibility')));
    expect(visibility.onPressed, isNull, reason: '已保存秘密不能用眼睛揭示');

    await tester.enterText(
        find.byKey(const Key('highlight-api-key')), 'current-input-secret');
    await tester.pump();
    await tester.tap(find.byKey(const Key('highlight-key-visibility')));
    await tester.pump();
    key = tester.widget(find.byKey(const Key('highlight-api-key')));
    expect(key.obscureText, isFalse);
    expect(key.controller!.text, 'current-input-secret');
    await tester.enterText(
        find.byKey(const Key('highlight-api-key')), '************');
    await tester.pump();

    await tester.tap(find.byKey(const Key('save-highlight-config')));
    await tester.pumpAndSettle();
    expect(puts.single['api_key'], '');
    expect(puts.single['config']['version'], 1);
    expect(puts.single['config'].toString(), isNot(contains('api_key')));
    expect(find.textContaining('高光配置已保存为 v2'), findsOneWidget);
    key = tester.widget(find.byKey(const Key('highlight-api-key')));
    expect(key.controller!.text, '************');
    expect(key.obscureText, isTrue);
  });

  testWidgets('DeepSeek 云端保存错误分类脱敏且不推进版本', (tester) async {
    final mock = MockClient((request) async {
      if (request.method == 'PUT') {
        final body = jsonDecode(request.body) as Map<String, dynamic>;
        final config = body['config'] as Map<String, dynamic>;
        final scoring = config['scoring'] as Map<String, dynamic>;
        expect(scoring['provider'], 'deepseek');
        expect(scoring['model'], 'deepseek-chat');
        expect(scoring['vision_enabled'], isFalse);
        return response(
            {'error': 'DeepSeek provider rejected sk-secret 绝密台词'}, 422);
      }
      return response({
        'config': configJson(),
        'api_key': '',
        'api_key_set': true,
      });
    });
    final client = EngineClient(
      httpClient: mock,
      baseUrl: 'http://127.0.0.1:34567',
      token: 'token',
    );
    addTearDown(client.dispose);
    await pumpCard(tester, client);

    await tester.tap(find.byKey(const Key('highlight-provider')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('DeepSeek').last);
    await tester.pumpAndSettle();
    expect(
      tester.widget<TextField>(find.byKey(const Key('highlight-base-url'))).controller!.text,
      'https://api.deepseek.com/v1',
    );
    expect(
      tester.widget<TextField>(find.byKey(const Key('highlight-model'))).controller!.text,
      'deepseek-chat',
    );
    await tester.enterText(
        find.byKey(const Key('highlight-api-key')), 'deepseek-current-secret');
    await tester.tap(find.byKey(const Key('save-highlight-config')));
    await tester.pumpAndSettle();
    expect(
      find.text('高光配置保存失败：云端模型失败：请检查 Provider、Base URL、模型、超时与服务状态。'),
      findsOneWidget,
    );
    expect(find.textContaining('sk-secret'), findsNothing);
    expect(find.textContaining('绝密台词'), findsNothing);
    expect(find.textContaining('配置 v1'), findsOneWidget);
    expect(find.textContaining('高光配置已保存'), findsNothing);
  });

  testWidgets('全新配置默认本地,空模型/非法回环/超时门禁通过后才保存', (tester) async {
    var stored = configJson(
      version: 0,
      provider: 'local',
      baseUrl: 'http://127.0.0.1:11434/v1',
      model: '',
      vision: false,
    );
    final puts = <Map<String, dynamic>>[];
    final mock = MockClient((request) async {
      if (request.method == 'PUT') {
        final body = jsonDecode(request.body) as Map<String, dynamic>;
        puts.add(body);
        stored = (body['config'] as Map).cast<String, dynamic>();
        stored['version'] = 1;
      }
      return response({
        'config': stored,
        'api_key': '',
        'api_key_set': false,
      });
    });
    final client = EngineClient(
      httpClient: mock,
      baseUrl: 'http://127.0.0.1:34567',
      token: 'token',
    );
    addTearDown(client.dispose);
    await pumpCard(tester, client);

    expect(find.text('本地模型（回环）'), findsOneWidget);
    expect(find.byKey(const Key('highlight-provider')), findsNothing);
    expect(
      tester.widget<TextField>(find.byKey(const Key('highlight-base-url'))).controller!.text,
      'http://127.0.0.1:11434/v1',
    );
    expect(
      tester.widget<TextField>(find.byKey(const Key('highlight-model'))).controller!.text,
      isEmpty,
    );
    expect(tester.widget<SwitchListTile>(
        find.byKey(const Key('highlight-local-vision-enabled'))).value, isFalse);
    expect(find.byKey(const Key('highlight-vision')), findsNothing);
    expect(tester.widget<Text>(find.byKey(const Key('highlight-config-sha256'))).data,
        contains(RegExp(r'[0-9a-f]{64}')));

    Future<void> save() async {
      await tester.ensureVisible(find.byKey(const Key('save-highlight-config')));
      await tester.tap(find.byKey(const Key('save-highlight-config')));
      await tester.pumpAndSettle();
    }

    await save();
    expect(find.textContaining('模型不能为空'), findsOneWidget);
    expect(puts, isEmpty);
    await tester.enterText(find.byKey(const Key('highlight-model')), 'qwen2.5:7b');
    await tester.enterText(
        find.byKey(const Key('highlight-base-url')), 'http://192.168.1.8:11434/v1');
    await save();
    expect(find.textContaining('仅允许 localhost、127.0.0.1 或 ::1'), findsOneWidget);
    expect(puts, isEmpty);
    await tester.enterText(
        find.byKey(const Key('highlight-base-url')), 'http://127.0.0.1:11434/v1');
    await tester.enterText(find.byKey(const Key('highlight-timeout')), '601');
    await save();
    expect(find.text('超时须为 1..600 秒'), findsOneWidget);
    expect(puts, isEmpty);

    await tester.enterText(find.byKey(const Key('highlight-timeout')), '120');
    await save();
    expect(puts, hasLength(1));
    final sent = puts.single['config'] as Map<String, dynamic>;
    expect(sent['model_execution'], 'local');
    expect(sent['score_route'], 'loopback');
    expect(sent['scoring']['provider'], 'local');
    expect(sent['scoring']['model'], 'qwen2.5:7b');
    expect(sent['scoring']['vision_enabled'], isFalse);
    expect(sent.containsKey('local_vision'), isFalse);
    expect(puts.single['api_key'], '', reason: '本地空 Key 合法且省略密钥修订');
    expect(find.textContaining('高光配置已保存为 v1'), findsOneWidget);
  });

  testWidgets('本地 Whisper 路径成对校验并随完整配置保存回显', (tester) async {
    var stored = configJson(
      provider: 'local',
      baseUrl: 'http://127.0.0.1:11434/v1',
      model: 'qwen2.5:7b',
    );
    final puts = <Map<String, dynamic>>[];
    final mock = MockClient((request) async {
      if (request.method == 'PUT') {
        final body = jsonDecode(request.body) as Map<String, dynamic>;
        puts.add(body);
        stored = (body['config'] as Map).cast<String, dynamic>();
      }
      return response({'config': stored, 'api_key': '', 'api_key_set': false});
    });
    final client = EngineClient(
      httpClient: mock,
      baseUrl: 'http://127.0.0.1:34567',
      token: 'token',
    );
    addTearDown(client.dispose);
    await pumpCard(tester, client);

    await tester.enterText(
      find.byKey(const Key('highlight-whisper-cli-path')),
      r'W:\tools\whisper-cli.exe',
    );
    await tester.ensureVisible(find.byKey(const Key('save-highlight-config')));
    await tester.tap(find.byKey(const Key('save-highlight-config')));
    await tester.pumpAndSettle();
    expect(find.text('Whisper CLI 与模型路径须同时填写'), findsOneWidget);
    expect(puts, isEmpty);

    await tester.enterText(
      find.byKey(const Key('highlight-whisper-model-path')),
      r'W:\models\ggml-small.bin',
    );
    await tester.enterText(
      find.byKey(const Key('highlight-vad-model-path')),
      r'W:\models\ggml-silero.bin',
    );
    await tester.ensureVisible(find.byKey(const Key('save-highlight-config')));
    await tester.tap(find.byKey(const Key('save-highlight-config')));
    await tester.pumpAndSettle();
    expect(puts, hasLength(1));
    final sent = puts.single['config'] as Map<String, dynamic>;
    expect(sent['model_execution'], 'local');
    expect(sent['local']['whisper_cli_path'], r'W:\tools\whisper-cli.exe');
    expect(sent['local']['whisper_model_path'], r'W:\models\ggml-small.bin');
    expect(sent['local']['vad_model_path'], r'W:\models\ggml-silero.bin');
    expect(sent['local']['whisper_threads'], 4);
    expect(
      tester.widget<TextField>(find.byKey(const Key('highlight-whisper-cli-path'))).controller!.text,
      r'W:\tools\whisper-cli.exe',
    );
  });

  testWidgets('云端评分也显示并保存本机 Whisper 路径', (tester) async {
    var stored = configJson();
    final puts = <Map<String, dynamic>>[];
    final mock = MockClient((request) async {
      if (request.method == 'PUT') {
        final body = jsonDecode(request.body) as Map<String, dynamic>;
        puts.add(body);
        stored = (body['config'] as Map).cast<String, dynamic>();
      }
      return response({'config': stored, 'api_key': '', 'api_key_set': true});
    });
    final client = EngineClient(
      httpClient: mock,
      baseUrl: 'http://127.0.0.1:34567',
      token: 'token',
    );
    addTearDown(client.dispose);
    await pumpCard(tester, client);

    expect(find.byKey(const Key('highlight-whisper-cli-path')), findsOneWidget);
    await tester.enterText(
      find.byKey(const Key('highlight-whisper-cli-path')),
      r'W:\tools\whisper-cli.exe',
    );
    await tester.enterText(
      find.byKey(const Key('highlight-whisper-model-path')),
      r'W:\models\ggml-small.bin',
    );
    await tester.ensureVisible(find.byKey(const Key('save-highlight-config')));
    await tester.tap(find.byKey(const Key('save-highlight-config')));
    await tester.pumpAndSettle();
    expect(puts, hasLength(1));
    final sent = puts.single['config'] as Map<String, dynamic>;
    expect(sent['model_execution'], 'cloud');
    expect(sent['local']['whisper_cli_path'], r'W:\tools\whisper-cli.exe');
    expect(sent['local']['whisper_model_path'], r'W:\models\ggml-small.bin');
  });

  testWidgets('本地/云端互斥切换,云端显式直连且换 Provider 不沿用旧 Key', (tester) async {
    final stored = configJson(
      provider: 'local',
      baseUrl: 'http://127.0.0.1:11434/v1',
      model: 'qwen2.5:7b',
      vision: false,
    );
    final puts = <Map<String, dynamic>>[];
    final mock = MockClient((request) async {
      if (request.method == 'PUT') {
        final body = jsonDecode(request.body) as Map<String, dynamic>;
        puts.add(body);
        return response({
          'config': body['config'],
          'api_key': '',
          'api_key_set': true,
        });
      }
      return response({'config': stored, 'api_key': '', 'api_key_set': false});
    });
    final client = EngineClient(
      httpClient: mock,
      baseUrl: 'http://127.0.0.1:34567',
      token: 'token',
    );
    addTearDown(client.dispose);
    await pumpCard(tester, client);

    await tester.tap(find.byKey(const Key('highlight-execution')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('开发云端（Provider 直连）').last);
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('highlight-provider')), findsOneWidget);
    expect(find.byKey(const Key('highlight-vision')), findsNothing);
    expect(tester.widget<TextField>(
        find.byKey(const Key('highlight-model'))).controller!.text, isEmpty);
    expect(tester.widget<TextField>(
        find.byKey(const Key('highlight-api-key'))).controller!.text, isEmpty);
    await tester.enterText(find.byKey(const Key('highlight-model')), 'endpoint-cloud');
    await tester.ensureVisible(find.byKey(const Key('save-highlight-config')));
    await tester.tap(find.byKey(const Key('save-highlight-config')));
    await tester.pumpAndSettle();
    expect(find.textContaining('云端 Provider 直连需要 API Key'), findsOneWidget);
    expect(puts, isEmpty);

    await tester.enterText(find.byKey(const Key('highlight-api-key')), 'cloud-new-secret');
    await tester.ensureVisible(find.byKey(const Key('save-highlight-config')));
    await tester.tap(find.byKey(const Key('save-highlight-config')));
    await tester.pumpAndSettle();
    final sent = puts.single['config'] as Map<String, dynamic>;
    expect(sent['model_execution'], 'cloud');
    expect(sent['score_route'], 'direct');
    expect(sent['scoring']['provider'], 'volcano');
    expect(sent['scoring']['model'], 'endpoint-cloud');
    expect(sent['scoring']['vision_enabled'], isFalse);
    expect(sent['secret_revision'], isEmpty);
    expect(puts.single['api_key'], 'cloud-new-secret');
  });

  testWidgets('配置版本/api_key_set/权威哈希保存后及重开页面一致', (tester) async {
    var stored = configJson(
      version: 5,
      provider: 'local',
      baseUrl: 'http://127.0.0.1:11434/v1',
      model: 'qwen2.5:7b',
      vision: false,
    );
    var hash = 'c' * 64;
    var gets = 0;
    final mock = MockClient((request) async {
      if (request.method == 'GET') gets++;
      if (request.method == 'PUT') {
        final body = jsonDecode(request.body) as Map<String, dynamic>;
        stored = (body['config'] as Map).cast<String, dynamic>();
        stored['version'] = 6;
        hash = 'd' * 64;
      }
      return response({
        'config': stored,
        'api_key': '',
        'api_key_set': true,
        'config_sha256': hash,
      });
    });
    final client = EngineClient(
      httpClient: mock,
      baseUrl: 'http://127.0.0.1:34567',
      token: 'token',
    );
    addTearDown(client.dispose);
    await pumpCard(tester, client);
    expect(find.textContaining('配置 v5'), findsOneWidget);
    expect(find.textContaining('api_key_set=true'), findsOneWidget);
    expect(find.text('公开配置 SHA-256：${'c' * 64}'), findsOneWidget);

    await tester.ensureVisible(find.byKey(const Key('save-highlight-config')));
    await tester.tap(find.byKey(const Key('save-highlight-config')));
    await tester.pumpAndSettle();
    expect(find.textContaining('配置 v6'), findsOneWidget);
    expect(find.text('公开配置 SHA-256：${'d' * 64}'), findsOneWidget);

    await tester.pumpWidget(const SizedBox());
    await tester.pump();
    await pumpCard(tester, client);
    expect(gets, 2);
    expect(find.textContaining('配置 v6'), findsOneWidget);
    expect(find.textContaining('api_key_set=true'), findsOneWidget);
    expect(find.text('公开配置 SHA-256：${'d' * 64}'), findsOneWidget);
    final key = tester.widget<TextField>(find.byKey(const Key('highlight-api-key')));
    expect(key.controller!.text, '************');
    expect(key.obscureText, isTrue);
  });

  testWidgets('旧视觉配置必须显式修订,修订不会自动改本地', (tester) async {
    final legacy = configJson(vision: true);
    for (final key in [
      'analysis_chain',
      'audio_feature_schema',
      'prompt_version',
      'model_execution',
      'score_route',
    ]) {
      legacy.remove(key);
    }
    final puts = <Map<String, dynamic>>[];
    final mock = MockClient((request) async {
      if (request.method == 'PUT') {
        final body = jsonDecode(request.body) as Map<String, dynamic>;
        puts.add(body);
        return response({
          'config': body['config'],
          'api_key': '',
          'api_key_set': true,
        });
      }
      return response({'config': legacy, 'api_key': '', 'api_key_set': true});
    });
    final client = EngineClient(
      httpClient: mock,
      baseUrl: 'http://127.0.0.1:34567',
      token: 'token',
    );
    addTearDown(client.dispose);
    await pumpCard(tester, client);

    expect(find.textContaining('旧 Contact Sheet 视觉配置'), findsOneWidget);
    await tester.ensureVisible(find.byKey(const Key('save-highlight-config')));
    await tester.tap(find.byKey(const Key('save-highlight-config')));
    await tester.pumpAndSettle();
    expect(find.textContaining('请先点击“修订为音频文本链”'), findsOneWidget);
    expect(puts, isEmpty);

    await tester.ensureVisible(find.byKey(const Key('highlight-revise-legacy')));
    await tester.tap(find.byKey(const Key('highlight-revise-legacy')));
    await tester.pumpAndSettle();
    expect(find.textContaining('仍保持云端 Provider 直连'), findsOneWidget);
    expect(find.text('开发云端（Provider 直连）'), findsOneWidget);
    await tester.ensureVisible(find.byKey(const Key('save-highlight-config')));
    await tester.tap(find.byKey(const Key('save-highlight-config')));
    await tester.pumpAndSettle();
    final sent = puts.single['config'] as Map<String, dynamic>;
    expect(sent['analysis_chain'], 'audio_text_v1');
    expect(sent['model_execution'], 'cloud');
    expect(sent['score_route'], 'direct');
    expect(sent['scoring']['provider'], 'volcano');
    expect(sent['scoring']['vision_enabled'], isFalse);
  });

  testWidgets('本地视觉拒绝非回环且当前引擎不伪造持久化成功', (tester) async {
    final stored = configJson(
      provider: 'local',
      baseUrl: 'http://127.0.0.1:11434/v1',
      model: 'qwen2.5:7b',
      vision: false,
    );
    var putCount = 0;
    final mock = MockClient((request) async {
      if (request.method == 'PUT') putCount++;
      return response({'config': stored, 'api_key': '', 'api_key_set': false});
    });
    final client = EngineClient(
      httpClient: mock,
      baseUrl: 'http://127.0.0.1:34567',
      token: 'token',
    );
    addTearDown(client.dispose);
    await pumpCard(tester, client);

    await tester.ensureVisible(find.byKey(const Key('highlight-local-vision-enabled')));
    await tester.tap(find.byKey(const Key('highlight-local-vision-enabled')));
    await tester.pumpAndSettle();
    await tester.enterText(find.byKey(const Key('highlight-local-vision-model')), 'llava:latest');
    await tester.enterText(find.byKey(const Key('highlight-local-vision-base-url')),
        'https://example.com/v1');
    await tester.ensureVisible(find.byKey(const Key('save-highlight-config')));
    await tester.tap(find.byKey(const Key('save-highlight-config')));
    await tester.pumpAndSettle();
    expect(find.textContaining('本地视觉 Base URL 仅允许'), findsOneWidget);
    expect(putCount, 0);

    await tester.enterText(find.byKey(const Key('highlight-local-vision-base-url')),
        'http://[::1]:11434/v1');
    await tester.ensureVisible(find.byKey(const Key('save-highlight-config')));
    await tester.tap(find.byKey(const Key('save-highlight-config')));
    await tester.pumpAndSettle();
    expect(find.textContaining('当前引擎尚未提供本地视觉持久化字段'), findsOneWidget);
    expect(find.textContaining('高光配置已保存'), findsNothing);
    expect(putCount, 0);
  });

  testWidgets('未来引擎显式支持时本地视觉公开字段和独立 Key 才提交', (tester) async {
    final stored = configJson(
      provider: 'local',
      baseUrl: 'http://127.0.0.1:11434/v1',
      model: 'qwen2.5:7b',
      vision: false,
    );
    stored['local_vision'] = {
      'enabled': true,
      'base_url': 'http://localhost:11434/v1',
      'model': 'llava:latest',
      'timeout_sec': 90,
      'secret_revision': 'vision-r1',
    };
    Map<String, dynamic>? put;
    final mock = MockClient((request) async {
      if (request.method == 'PUT') {
        put = jsonDecode(request.body) as Map<String, dynamic>;
        return response({
          'config': put!['config'],
          'api_key': '',
          'api_key_set': false,
          'local_vision_api_key_set': true,
        });
      }
      return response({
        'config': stored,
        'api_key': '',
        'api_key_set': false,
        'local_vision_api_key_set': true,
      });
    });
    final client = EngineClient(
      httpClient: mock,
      baseUrl: 'http://127.0.0.1:34567',
      token: 'token',
    );
    addTearDown(client.dispose);
    await pumpCard(tester, client);

    final key = tester.widget<TextField>(
        find.byKey(const Key('highlight-local-vision-api-key')));
    expect(key.controller!.text, '************');
    expect(key.obscureText, isTrue);
    await tester.enterText(find.byKey(const Key('highlight-local-vision-api-key')),
        'current-vision-secret');
    await tester.ensureVisible(find.byKey(const Key('save-highlight-config')));
    await tester.tap(find.byKey(const Key('save-highlight-config')));
    await tester.pumpAndSettle();
    expect(put, isNotNull);
    expect(put!['config']['local_vision']['enabled'], isTrue);
    expect(put!['local_vision_api_key'], 'current-vision-secret');
    expect(put!['config'].toString(), isNot(contains('current-vision-secret')));
    expect(find.textContaining('高光配置已保存'), findsOneWidget);
  });

  testWidgets('本地视觉与独立 Key 切换云端后全部清除', (tester) async {
    final stored = configJson(
      provider: 'local',
      baseUrl: 'http://127.0.0.1:11434/v1',
      model: 'qwen2.5:7b',
      vision: false,
    );
    stored['local_vision'] = {
      'enabled': true,
      'base_url': 'http://localhost:11434/v1',
      'model': 'llava:latest',
      'timeout_sec': 90,
      'secret_revision': 'vision-r1',
    };
    Map<String, dynamic>? put;
    final mock = MockClient((request) async {
      if (request.method == 'PUT') {
        put = jsonDecode(request.body) as Map<String, dynamic>;
        return response({
          'config': put!['config'],
          'api_key': '',
          'api_key_set': true,
          'local_vision_api_key_set': false,
        });
      }
      return response({
        'config': stored,
        'api_key': '',
        'api_key_set': false,
        'local_vision_api_key_set': true,
      });
    });
    final client = EngineClient(
      httpClient: mock,
      baseUrl: 'http://127.0.0.1:34567',
      token: 'token',
    );
    addTearDown(client.dispose);
    await pumpCard(tester, client);

    await tester.enterText(find.byKey(const Key('highlight-local-vision-api-key')),
        'current-vision-secret');
    await tester.tap(find.byKey(const Key('highlight-execution')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('开发云端（Provider 直连）').last);
    await tester.pumpAndSettle();
    await tester.enterText(find.byKey(const Key('highlight-model')), 'endpoint-cloud');
    await tester.enterText(find.byKey(const Key('highlight-api-key')), 'cloud-secret');
    await tester.ensureVisible(find.byKey(const Key('save-highlight-config')));
    await tester.tap(find.byKey(const Key('save-highlight-config')));
    await tester.pumpAndSettle();

    expect(put, isNotNull);
    expect(put!['config']['model_execution'], 'cloud');
    expect(put!['config']['score_route'], 'direct');
    expect(put!['config']['local_vision']['enabled'], isFalse);
    expect(put!['config']['local_vision']['secret_revision'], isEmpty);
    expect(put!['local_vision_api_key'], isEmpty);
    expect(put!['api_key'], 'cloud-secret');
    expect(put.toString(), isNot(contains('current-vision-secret')));
  });
}
