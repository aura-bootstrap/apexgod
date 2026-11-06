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
  bool vision = true,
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
    expect(key.controller!.text, '••••••••••••');
    expect(key.obscureText, isTrue);
    expect(find.textContaining('密钥已保存'), findsOneWidget);
    await tester.tap(find.byKey(const Key('highlight-key-visibility')));
    await tester.pump();
    key = tester.widget(find.byKey(const Key('highlight-api-key')));
    expect(key.obscureText, isFalse);
    expect(key.controller!.text, '••••••••••••');
    expect(key.controller!.text, isNot(contains('secret')));

    await tester.tap(find.byKey(const Key('save-highlight-config')));
    await tester.pumpAndSettle();
    expect(puts.single['api_key'], '');
    expect(puts.single['config']['version'], 1);
    expect(puts.single['config'].toString(), isNot(contains('api_key')));
    expect(find.textContaining('高光配置已保存为 v2'), findsOneWidget);
    key = tester.widget(find.byKey(const Key('highlight-api-key')));
    expect(key.controller!.text, '••••••••••••');
    expect(key.obscureText, isTrue);
  });

  testWidgets('DeepSeek 文本模型开视觉时展示保存拒绝且不推进版本', (tester) async {
    final mock = MockClient((request) async {
      if (request.method == 'PUT') {
        final body = jsonDecode(request.body) as Map<String, dynamic>;
        final config = body['config'] as Map<String, dynamic>;
        final scoring = config['scoring'] as Map<String, dynamic>;
        expect(scoring['provider'], 'deepseek');
        expect(scoring['model'], 'deepseek-chat');
        expect(scoring['vision_enabled'], isTrue);
        return response(
            {'error': 'scoring.vision_enabled: DeepSeek 文本模型不支持视觉输入'}, 422);
      }
      return response({
        'config': configJson(),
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
    await tester.tap(find.byKey(const Key('save-highlight-config')));
    await tester.pumpAndSettle();
    expect(
      find.text('高光配置保存失败：HTTP 422: scoring.vision_enabled: DeepSeek 文本模型不支持视觉输入'),
      findsOneWidget,
    );
    expect(find.textContaining('配置 v1'), findsOneWidget);
    expect(find.textContaining('高光配置已保存'), findsNothing);
  });
}
