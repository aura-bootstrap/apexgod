import 'dart:convert';

import 'package:fengshen_dev_client/modes/ai/engine_client.dart';
import 'package:fengshen_dev_client/modes/ai/widgets/generation_policy_card.dart';
import 'package:fengshen_dev_client/theme.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';

Map<String, dynamic> policyFixture({
  List<String>? resolutions,
  List<String>? ratios,
  List<String>? outputs,
  String defaultOutput = '720P',
}) =>
    {
      'version': 3,
      'resolutions': resolutions ?? ['480p', '1080p'],
      'resolution_credits': {'480p': 1, '1080p': 2},
      'duration_seconds': {'min': 4, 'max': 30, 'default': 8},
      'allowed_ratios': ratios ?? ['adaptive', '16:9'],
      'allowed_output_resolutions': outputs ?? ['original', '720P'],
      'default_output_resolution': defaultOutput,
      'ui': {'prompt_placeholder': '', 'auto_download': true},
      'provider': {
        'endpoint': 'http://127.0.0.1:9',
        'model': 'local-model',
        'api_key': '',
      },
    };

class _Recorder {
  final puts = <Map<String, dynamic>>[];
  late final EngineClient client = EngineClient(
    baseUrl: 'http://127.0.0.1:1',
    token: 'token',
    httpClient: MockClient((request) async {
      if (request.method == 'PUT') {
        final body = jsonDecode(request.body) as Map<String, dynamic>;
        puts.add(body);
        final config =
            Map<String, dynamic>.from(body['config'] as Map)..['version'] = 4;
        return http.Response(
            jsonEncode({'config': config, 'api_key_set': true}), 200);
      }
      return http.Response(
          jsonEncode({'config': fixture, 'api_key_set': true}), 200);
    }),
  );
  Map<String, dynamic> fixture = policyFixture();
}

Future<_Recorder> _pumpCard(
  WidgetTester t, {
  Map<String, dynamic>? fixture,
}) async {
  t.view.physicalSize = const Size(1400, 2600);
  t.view.devicePixelRatio = 1;
  addTearDown(t.view.resetPhysicalSize);
  addTearDown(t.view.resetDevicePixelRatio);
  final recorder = _Recorder();
  if (fixture != null) recorder.fixture = fixture;
  addTearDown(recorder.client.dispose);
  await t.pumpWidget(MaterialApp(
    theme: buildAppTheme(),
    home: Scaffold(
      body: SingleChildScrollView(child: GenerationPolicyCard(client: recorder.client)),
    ),
  ));
  await t.pumpAndSettle();
  return recorder;
}

Future<void> _dismissToast(WidgetTester t) async {
  await t.pump(const Duration(milliseconds: 2700));
  await t.pumpAndSettle();
}

void main() {
  testWidgets('读取本地策略渲染行式分辨率与开关', (t) async {
    await _pumpCard(t);
    expect(find.byKey(const Key('resolution-row-480p')), findsOneWidget);
    expect(find.byKey(const Key('resolution-row-1080p')), findsOneWidget);
    expect(
      t.widget<TextFormField>(find.byKey(const Key('credit-480p'))).controller!.text,
      '1',
    );
    expect(
      t.widget<TextFormField>(find.byKey(const Key('duration-min'))).controller!.text,
      '4',
    );
    expect(t.widget<CheckboxListTile>(find.byKey(const Key('ratio-adaptive'))).value, isTrue);
    expect(t.widget<CheckboxListTile>(find.byKey(const Key('ratio-21:9'))).value, isFalse);
    expect(t.widget<CheckboxListTile>(find.byKey(const Key('output-original'))).value, isTrue);
    expect(find.byKey(const Key('save-generation-policy')), findsOneWidget);
  });

  testWidgets('至少保留一种:分辨率/比例/成品末项移除被拦', (t) async {
    await _pumpCard(
      t,
      fixture: policyFixture(
        resolutions: ['480p'],
        ratios: ['16:9'],
        outputs: ['original'],
        defaultOutput: 'original',
      ),
    );
    await t.tap(find.byKey(const Key('remove-resolution-480p')));
    await t.pump();
    expect(find.text('至少保留一种生成分辨率'), findsOneWidget);
    expect(find.byKey(const Key('resolution-row-480p')), findsOneWidget);
    await _dismissToast(t);
    await t.tap(find.byKey(const Key('ratio-16:9')));
    await t.pump();
    expect(find.text('至少保留一种画面比例'), findsOneWidget);
    await _dismissToast(t);
    await t.ensureVisible(find.byKey(const Key('output-original')));
    await t.tap(find.byKey(const Key('output-original')));
    await t.pump();
    expect(find.text('至少保留一种成品分辨率'), findsOneWidget);
    await _dismissToast(t);
  });

  testWidgets('添加分辨率取首个未用项,四种齐全再添加被拦', (t) async {
    final recorder = await _pumpCard(t);
    await t.tap(find.byKey(const Key('add-resolution')));
    await t.pump();
    expect(find.byKey(const Key('resolution-row-768P')), findsOneWidget);
    await t.tap(find.byKey(const Key('save-generation-policy')));
    await t.pumpAndSettle();
    expect(recorder.puts.single['config']['resolutions'],
        ['480p', '1080p', '768P']);
    expect(find.textContaining('已保存为 v4'), findsOneWidget);
  });

  testWidgets('四种分辨率齐全时添加被拦', (t) async {
    await _pumpCard(
      t,
      fixture: policyFixture(resolutions: ['480p', '768P', '1080p', '2K']),
    );
    await t.tap(find.byKey(const Key('add-resolution')));
    await t.pump();
    expect(find.text('四种分辨率均已添加，请先移除一行'), findsOneWidget);
    await _dismissToast(t);
  });

  testWidgets('credit 仅接受自然数并随保存提交', (t) async {
    final recorder = await _pumpCard(t);
    await t.enterText(find.byKey(const Key('credit-480p')), '0');
    await t.pump();
    await t.enterText(find.byKey(const Key('credit-480p')), '3');
    await t.pump();
    await t.tap(find.byKey(const Key('save-generation-policy')));
    await t.pumpAndSettle();
    final credits =
        recorder.puts.single['config']['resolution_credits'] as Map;
    expect(credits['480p'], 3);
    expect(credits['1080p'], 2);
  });

  testWidgets('时长三键联动上下限,越界不写入', (t) async {
    final recorder = await _pumpCard(t);
    // min 上限=默认 8：9 越界不写，6 合法。
    await t.enterText(find.byKey(const Key('duration-min')), '9');
    await t.pump();
    await t.enterText(find.byKey(const Key('duration-min')), '6');
    await t.pump();
    // max 下限=默认 8：7 越界不写，20 合法。
    await t.enterText(find.byKey(const Key('duration-max')), '7');
    await t.pump();
    await t.enterText(find.byKey(const Key('duration-max')), '20');
    await t.pump();
    await t.tap(find.byKey(const Key('save-generation-policy')));
    await t.pumpAndSettle();
    expect(recorder.puts.single['config']['duration_seconds'],
        {'min': 6, 'max': 20, 'default': 8});
  });

  testWidgets('移除默认成品分辨率自动改首项', (t) async {
    final recorder = await _pumpCard(t);
    await t.ensureVisible(find.byKey(const Key('output-720P')));
    await t.tap(find.byKey(const Key('output-720P')));
    await t.pump();
    await t.tap(find.byKey(const Key('save-generation-policy')));
    await t.pumpAndSettle();
    final config = recorder.puts.single['config'] as Map;
    expect(config['allowed_output_resolutions'], ['original']);
    expect(config['default_output_resolution'], 'original');
  });

  testWidgets('保存整包 PUT 且空 api_key 保留原密钥', (t) async {
    final recorder = await _pumpCard(t);
    await t.tap(find.byKey(const Key('save-generation-policy')));
    await t.pumpAndSettle();
    final body = recorder.puts.single;
    expect(body['config'], recorder.fixture);
    expect((body['config']['provider'] as Map)['api_key'], '');
    expect(body.containsKey('api_key'), isFalse);
  });
}