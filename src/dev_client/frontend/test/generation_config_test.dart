import 'dart:async';
import 'dart:convert';

import 'package:fengshen_dev_client/modes/ai/engine_client.dart';
import 'package:fengshen_dev_client/modes/ai/widgets/generation_config_sections.dart';
import 'package:fengshen_dev_client/modes/ai/widgets/generation_config_store.dart';
import 'package:fengshen_dev_client/theme.dart';
import 'package:fengshen_dev_client/widgets/config_workspace.dart';
import 'package:fengshen_dev_client/widgets/save_state_text.dart';
import 'package:fengshen_dev_client/widgets/top_toast.dart';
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

class _Fake {
  final puts = <Map<String, dynamic>>[];
  Map<String, dynamic> fixture = policyFixture();
  int putStatus = 200;
  int getStatus = 200;
  late final EngineClient client = EngineClient(
    baseUrl: 'http://127.0.0.1:1',
    token: 'token',
    httpClient: MockClient((request) async {
      if (request.method == 'PUT') {
        if (putStatus != 200) {
          return http.Response(jsonEncode({'error': 'disk full'}), putStatus);
        }
        final body = jsonDecode(request.body) as Map<String, dynamic>;
        puts.add(body);
        fixture = Map<String, dynamic>.from(body['config'] as Map)
          ..['version'] = (fixture['version'] as num? ?? 0).toInt() + 1;
        return http.Response(
            jsonEncode({'config': fixture, 'api_key_set': true}), 200);
      }
      if (getStatus != 200) {
        return http.Response(jsonEncode({'error': 'offline'}), getStatus);
      }
      return http.Response(
          jsonEncode({'config': fixture, 'api_key_set': true}), 200);
    }),
  );
}

class _Workspace extends StatefulWidget {
  final GenerationConfigStore store;
  const _Workspace({required this.store});

  @override
  State<_Workspace> createState() => _WorkspaceState();
}

class _WorkspaceState extends State<_Workspace> {
  @override
  void initState() {
    super.initState();
    widget.store.onErrorToast = (msg) {
      if (mounted) TopToast.show(context, msg, error: true);
    };
  }

  @override
  Widget build(BuildContext context) {
    final store = widget.store;
    return ListenableBuilder(
      listenable: store,
      builder: (context, _) => ConfigWorkspace(
        icon: Icons.tune,
        title: '生成配置',
        sectionLabel: '用户配置',
        subtitle: '生成允许范围自动保存为新版本',
        trailing: SaveStateText(phase: store.savePhase, onBanner: true),
        errorMessage: store.bannerError,
        loading: store.loading && !store.loaded,
        sections: buildGenerationSections(store),
      ),
    );
  }
}

Future<_Fake> _pump(
  WidgetTester t, {
  Map<String, dynamic>? fixture,
  int getStatus = 200,
}) async {
  t.view.physicalSize = const Size(1400, 2600);
  t.view.devicePixelRatio = 1;
  addTearDown(t.view.resetPhysicalSize);
  addTearDown(t.view.resetDevicePixelRatio);
  final fake = _Fake();
  if (fixture != null) fake.fixture = fixture;
  fake.getStatus = getStatus;
  addTearDown(fake.client.dispose);
  final store = GenerationConfigStore(fake.client);
  addTearDown(store.dispose);
  unawaited(store.ensureLoaded());
  await t.pumpWidget(MaterialApp(
    theme: buildAppTheme(),
    home: Scaffold(body: _Workspace(store: store)),
  ));
  await t.pumpAndSettle();
  return fake;
}

Future<void> _flushSave(WidgetTester t) async {
  await t.pump(const Duration(seconds: 1));
  await t.pumpAndSettle();
}

Future<void> _dismissToast(WidgetTester t) async {
  await t.pump(const Duration(milliseconds: 2700));
  await t.pumpAndSettle();
}

void main() {
  testWidgets('读取本地策略渲染行式分辨率与开关,无显式保存按钮', (t) async {
    final fake = await _pump(t);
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
    expect(find.byKey(const Key('save-generation-policy')), findsNothing);
    expect(fake.puts, isEmpty);
  });

  testWidgets('至少保留一种:分辨率/比例/成品末项移除被拦', (t) async {
    final fake = await _pump(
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
    expect(fake.puts, isEmpty);
  });

  testWidgets('添加分辨率取首个未用项并自动保存', (t) async {
    final fake = await _pump(t);
    await t.tap(find.byKey(const Key('add-resolution')));
    await t.pump();
    expect(find.byKey(const Key('resolution-row-768P')), findsOneWidget);
    await _flushSave(t);
    expect(fake.puts.single['config']['resolutions'], ['480p', '1080p', '768P']);
    expect(fake.fixture['version'], 4);
  });

  testWidgets('四种分辨率齐全时添加被拦', (t) async {
    final fake = await _pump(
      t,
      fixture: policyFixture(resolutions: ['480p', '768P', '1080p', '2K']),
    );
    await t.tap(find.byKey(const Key('add-resolution')));
    await t.pump();
    expect(find.text('四种分辨率均已添加，请先移除一行'), findsOneWidget);
    await _dismissToast(t);
    expect(fake.puts, isEmpty);
  });

  testWidgets('credit 仅接受自然数并自动保存', (t) async {
    final fake = await _pump(t);
    await t.enterText(find.byKey(const Key('credit-480p')), '0');
    await t.pump();
    await t.enterText(find.byKey(const Key('credit-480p')), '3');
    await t.pump();
    await _flushSave(t);
    final credits = fake.puts.single['config']['resolution_credits'] as Map;
    expect(credits['480p'], 3);
    expect(credits['1080p'], 2);
  });

  testWidgets('时长三键联动上下限,越界不写入', (t) async {
    final fake = await _pump(t);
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
    await _flushSave(t);
    expect(fake.puts.single['config']['duration_seconds'],
        {'min': 6, 'max': 20, 'default': 8});
  });

  testWidgets('移除默认成品分辨率自动改首项', (t) async {
    final fake = await _pump(t);
    await t.ensureVisible(find.byKey(const Key('output-720P')));
    await t.tap(find.byKey(const Key('output-720P')));
    await t.pump();
    await _flushSave(t);
    final config = fake.puts.single['config'] as Map;
    expect(config['allowed_output_resolutions'], ['original']);
    expect(config['default_output_resolution'], 'original');
  });

  testWidgets('自动保存整包 PUT 且 provider/ui 域原样保留', (t) async {
    final fake = await _pump(t);
    final before = fake.fixture;
    await t.tap(find.byKey(const Key('ratio-21:9')));
    await t.pump();
    await _flushSave(t);
    final body = fake.puts.single;
    final config = body['config'] as Map;
    expect(config['allowed_ratios'], ['adaptive', '21:9', '16:9']);
    expect(config['provider'], before['provider']);
    expect((config['provider'] as Map)['api_key'], '');
    expect(config['ui'], before['ui']);
    expect(body.containsKey('api_key'), isFalse);
  });

  testWidgets('保存失败横幅提示,重试后成功', (t) async {
    final fake = await _pump(t);
    fake.putStatus = 500;
    await t.enterText(find.byKey(const Key('credit-480p')), '3');
    await _flushSave(t);
    expect(find.text('● 保存失败'), findsOneWidget);
    // 横幅与 TopToast 各一份错误文案。
    expect(find.textContaining('生成配置保存失败'), findsNWidgets(2));
    await _dismissToast(t);
    fake.putStatus = 200;
    await t.enterText(find.byKey(const Key('credit-480p')), '4');
    await _flushSave(t);
    expect(find.text('● 保存失败'), findsNothing);
    expect((fake.puts.last['config'] as Map)['resolution_credits']['480p'], 4);
  });

  testWidgets('加载失败禁存:编辑不触发 PUT', (t) async {
    final fake = await _pump(t, getStatus: 500);
    await _dismissToast(t);
    expect(find.textContaining('禁止自动保存'), findsOneWidget);
    await t.tap(find.byKey(const Key('ratio-21:9')));
    await t.pump();
    await _flushSave(t);
    expect(fake.puts, isEmpty);
  });
}