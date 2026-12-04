import 'dart:async';
import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';

import 'package:fengshen_admin_client/api.dart';
import 'package:fengshen_admin_client/config_def.dart';
import 'package:fengshen_admin_client/highlight_params.dart';
import 'package:fengshen_admin_client/pages/highlight_config_page.dart';
import 'package:fengshen_admin_client/pages/highlight_config_section.dart';
import 'package:fengshen_admin_client/params_store.dart';
import 'package:fengshen_admin_client/state.dart';
import 'package:fengshen_admin_client/theme.dart';

import 'highlight_domain_fixture.dart';

/// 高光已并入统一 params：这里只桩统一 params 路由，不再有高光专用读写。
class HighlightParamsApi extends AdminApi {
  HighlightParamsApi() : super('', '');

  (int, String) value = (0, '{}');
  Completer<ParamsSnapshot>? nextLoad;
  Object? putError;
  int loadCalls = 0;
  final putRequests =
      <({Map<String, dynamic> payload, int baseVersion})>[];

  @override
  Future<ParamsSnapshot> params() async {
    loadCalls++;
    final pending = nextLoad;
    if (pending != null) {
      nextLoad = null;
      return pending.future;
    }
    return ParamsSnapshot(value.$1, value.$2);
  }

  @override
  Future<int> putParams(
    Map<String, dynamic> payload, {
    required int baseVersion,
  }) async {
    putRequests.add((
      payload: jsonDecode(jsonEncode(payload)) as Map<String, dynamic>,
      baseVersion: baseVersion,
    ));
    final error = putError;
    if (error != null) throw error;
    final next = value.$1 + 1;
    value = (next, jsonEncode(payload));
    return next;
  }

  @override
  Future<Map<String, dynamic>> modelCenterStatus() async =>
      {'health_state': 'ready'};

  @override
  Future<Session> login(String user, String password) async =>
      Session('token', user, 'admin');

  @override
  Future<({String username, String role})> me() async =>
      (username: 'admin', role: 'admin');

  @override
  Future<void> logout({bool revoke = true}) async {}
}

Future<AdminState> highlightLoggedState(AdminApi api) async {
  final state = AdminState()..apiFactory = (_, _) => api;
  await state.login('admin', 'pw');
  return state;
}

Future<void> _pumpSection(WidgetTester tester, ConfigStore store) async {
  tester.view.physicalSize = const Size(1440, 1200);
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.resetPhysicalSize);
  addTearDown(tester.view.resetDevicePixelRatio);
  await tester.pumpWidget(
    MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(
        body: SingleChildScrollView(
          child: Column(
            children: [
              for (final group in HighlightConfigGroup.values)
                HighlightConfigSection(store: store, group: group),
            ],
          ),
        ),
      ),
    ),
  );
}

Finder _box(String key) => find.descendant(
      of: find.byKey(Key('highlight-field-$key')),
      matching: find.byType(TextField),
    );

String _fieldText(WidgetTester tester, String key) =>
    tester.widget<TextField>(_box(key)).controller!.text;

bool _fieldEnabled(WidgetTester tester, String key) => !tester
    .widget<IgnorePointer>(find
        .descendant(
          of: find.byKey(Key('highlight-field-$key')),
          matching: find.byType(IgnorePointer),
        )
        .first)
    .ignoring;

Switch _scoringSwitch(WidgetTester tester) => tester.widget<Switch>(
    find.byKey(const Key('highlight-field-scoring_selection_disabled')));

Switch _subtitleSwitch(WidgetTester tester) => tester.widget<Switch>(
    find.byKey(const Key('highlight-field-subtitle_enabled')));

Object? _savedAnalysis(Map<String, dynamic> payload, String key) =>
    getPath(payload, highlightAnalysisPath(key));

void main() {
  testWidgets('首帧即投影统一 JSON，远端接管同步全部音频控制器', (tester) async {
    final api = HighlightParamsApi();
    final firstLoad = Completer<ParamsSnapshot>();
    api.nextLoad = firstLoad;
    final state = await highlightLoggedState(api);
    addTearDown(state.dispose);
    await _pumpSection(tester, state.paramsV2);
    await tester.pump();

    // 分析链与 schema 走内置，界面不再提供身份控件。
    expect(find.byKey(const Key('highlight-analysis_chain')), findsNothing);
    expect(find.byKey(const Key('highlight-audio_feature_schema')), findsNothing);
    for (final key in highlightAnalysisDefaults.keys) {
      expect(_fieldText(tester, key), '${highlightAnalysisDefaults[key]}',
          reason: key);
      expect(_fieldEnabled(tester, key), isTrue, reason: key);
    }
    final minimumPosition = tester.getTopLeft(
      find.byKey(const Key('highlight-field-min_highlights_per_episode')),
    );
    final maximumPosition = tester.getTopLeft(
      find.byKey(const Key('highlight-field-max_highlights_per_episode')),
    );
    expect(
      minimumPosition.dy < maximumPosition.dy ||
          (minimumPosition.dy == maximumPosition.dy &&
              minimumPosition.dx < maximumPosition.dx),
      isTrue,
      reason: '每集最少高光数必须位于每集最多高光数之前',
    );

    firstLoad.complete(ParamsSnapshot(
      5,
      jsonEncode({
        'marker': 'traditional-untouched',
        'highlight': highlightDomainFixture(overrides: {
          'candidate_min_sec': 23.0,
          'candidate_target_sec': 63.0,
          'candidate_max_sec': 123.0,
          'long_shot_step_sec': 27.0,
          'statement_pause_sec': 0.75,
          'max_context_expansion_sec': 11.0,
          'min_candidate_start_gap_sec': 17.0,
          'max_event_duration_sec': 139.0,
          'min_highlights_per_episode': 2,
          'max_highlights_per_episode': 6,
          'max_candidates_per_episode': 9,
          'candidate_workers': 3,
          'stream_window_sec': 40.0,
          'stream_step_sec': 3.0,
          'stream_stable_rounds': 4,
          'stream_timestamp_tolerance_sec': 0.0,
          'stream_finalize_delay_sec': 0.0,
          'vad_enter_offset_db': 0.0,
          'vad_exit_offset_db': 0.0,
          'pitch_min_hz': 80.0,
          'overlap_min_consecutive_frames': 4,
        }),
      }),
    ));
    await tester.pumpAndSettle();
    expect(state.paramsV2.version, 5);
    expect(_fieldText(tester, 'long_shot_step_sec'), '27');
    expect(_fieldText(tester, 'statement_pause_sec'), '0.75');
    expect(_fieldText(tester, 'candidate_workers'), '3');
    expect(_fieldText(tester, 'stream_timestamp_tolerance_sec'), '0.0');
    final remote = state.paramsV2.data;
    for (final key in highlightAnalysisDefaults.keys) {
      // 滑杆按 _fmtNum 归一化整数回显(63.0→'63'),按数值比对而非原文。
      expect(num.tryParse(_fieldText(tester, key)),
          highlightAnalysisValue(remote, key),
          reason: key);
    }

    api.value = (
      6,
      jsonEncode({
        'marker': 'traditional-untouched',
        'highlight': highlightDomainFixture(overrides: {
          'candidate_target_sec': 66.0,
          'candidate_max_sec': 120.0,
          'statement_pause_sec': 0.95,
          'candidate_workers': 4,
        }),
      }),
    );
    await state.paramsV2.load();
    await tester.pumpAndSettle();
    expect(_fieldText(tester, 'statement_pause_sec'), '0.95');
    expect(_fieldText(tester, 'candidate_workers'), '4');
    expect(find.textContaining('本地视觉'), findsNothing);
    expect(tester.takeException(), isNull);
  });

  testWidgets('流式参数恒显，零值可保存且非法值由服务端拒绝', (tester) async {
    final api = HighlightParamsApi();
    api.value = (
      3,
      jsonEncode({'highlight': highlightDomainFixture()}),
    );
    final state = await highlightLoggedState(api);
    addTearDown(state.dispose);
    await _pumpSection(tester, state.paramsV2);
    await tester.pumpAndSettle();

    expect(find.byKey(const Key('highlight-analysis_chain')), findsNothing);
    expect(find.byKey(const Key('highlight-stream-only-hidden')), findsNothing);
    for (final key in highlightExtendedConfigKeys) {
      expect(_fieldEnabled(tester, key), isTrue, reason: key);
    }
    expect(_fieldEnabled(tester, 'candidate_workers'), isTrue);
    expect(_fieldEnabled(tester, 'min_highlights_per_episode'), isTrue);

    await tester.enterText(_box('max_candidates_per_episode'), '0');
    await tester.enterText(_box('stream_timestamp_tolerance_sec'), '0');
    await tester.enterText(_box('vad_min_speech_duration_sec'), '0');
    await tester.pump(const Duration(seconds: 1));
    await tester.pumpAndSettle();
    expect(api.putRequests, hasLength(1));
    expect(api.putRequests.single.baseVersion, 3);
    final zeros = api.putRequests.single.payload;
    // 界面不编辑身份字段，但 payload 必须继续携带它们(协议与 ConfigRef 哈希依赖)。
    expect(getPath(zeros, highlightChainPath),
        highlightAnalysisChainAudioTextStreamV1);
    expect(getPath(zeros, highlightSchemaPath), highlightAudioFeatureSchemaV1);
    expect(_savedAnalysis(zeros, 'max_candidates_per_episode'), 0);
    expect(_savedAnalysis(zeros, 'stream_timestamp_tolerance_sec'), 0.0);
    expect(_savedAnalysis(zeros, 'vad_min_speech_duration_sec'), 0.0);
    expect(state.paramsV2.savePhase, SavePhase.saved);

    // 客户端不做范围裁决：原样提交，服务端拒绝后横幅报错且保留输入。
    api.putError = const ApiException(
      400,
      'BAD_REQUEST',
      'stream_window_sec 须在 5..120 之间',
    );
    await tester.enterText(_box('stream_window_sec'), '4');
    await tester.pump(const Duration(seconds: 1));
    await tester.pumpAndSettle();
    expect(api.putRequests, hasLength(2));
    expect(_savedAnalysis(api.putRequests.last.payload, 'stream_window_sec'), 4.0);
    expect(state.paramsV2.savePhase, SavePhase.failed);
    expect(state.paramsV2.bannerError, contains('stream_window_sec'));
    expect(_fieldText(tester, 'stream_window_sec'), '4');

    api.putError = null;
    await tester.enterText(_box('stream_window_sec'), '30');
    await tester.pump(const Duration(seconds: 1));
    await tester.pumpAndSettle();
    expect(api.putRequests, hasLength(3));
    final saved = api.putRequests.last.payload;
    expect(_savedAnalysis(saved, 'stream_window_sec'), 30.0);
    expect(_savedAnalysis(saved, 'max_candidates_per_episode'), 0);
    expect(state.paramsV2.savePhase, SavePhase.saved);
    expect(state.paramsV2.bannerError, isEmpty);
    expect(tester.takeException(), isNull);
  });

  testWidgets('legacy 域只读，显式新建音频文本版本仍走统一自动保存', (tester) async {
    final api = HighlightParamsApi();
    api.value = (
      7,
      jsonEncode({
        'marker': 'legacy-master',
        ...retiredModelFieldsPayload(legacyHighlightDomainFixture()),
      }),
    );
    final state = await highlightLoggedState(api);
    addTearDown(state.dispose);
    await _pumpSection(tester, state.paramsV2);
    await tester.pumpAndSettle();

    expect(find.byKey(const Key('highlight-analysis_chain')), findsNothing);
    expect(find.byKey(const Key('highlight-audio_feature_schema')), findsNothing);
    expect(_fieldEnabled(tester, 'candidate_workers'), isFalse);
    expect(_fieldEnabled(tester, 'min_highlights_per_episode'), isFalse);
    expect(_scoringSwitch(tester).onChanged, isNull);
    expect(highlightIsLegacy(state.paramsV2.data), isTrue);
    expect(find.byKey(const Key('highlight-legacy-readonly')), findsOneWidget);
    expect(find.byKey(const Key('highlight-config-save')), findsNothing);

    await tester.ensureVisible(find.byKey(const Key('highlight-start-audio-text')));
    await tester.tap(find.byKey(const Key('highlight-start-audio-text')));
    await tester.pumpAndSettle();
    expect(api.putRequests, isEmpty);
    expect(state.paramsV2.version, 7);
    expect(highlightIsLegacy(state.paramsV2.data), isFalse);
    expect(_fieldEnabled(tester, 'candidate_workers'), isTrue);
    expect(_scoringSwitch(tester).onChanged, isNotNull);
    // 历史模型直连字段在远端态接管时即摘掉,迁移只写链标识与 schema。
    expect(
      (state.paramsV2.data['highlight'] as Map).containsKey('scoring'),
      isFalse,
    );
    expect(
      getPath(state.paramsV2.data, 'dedup.stem_separation.device'),
      isNull,
    );

    await tester.pump(const Duration(seconds: 1));
    await tester.pumpAndSettle();
    expect(api.putRequests, hasLength(1));
    expect(api.putRequests.single.baseVersion, 7);
    final payload = api.putRequests.single.payload;
    expect(payload['marker'], 'legacy-master');
    expect(getPath(payload, highlightChainPath),
        highlightAnalysisChainAudioTextStreamV1);
    expect(getPath(payload, highlightSchemaPath), highlightAudioFeatureSchemaV1);
    expect((payload['highlight'] as Map).containsKey('scoring'), isFalse);
    expect(
      getPath(payload, 'dedup.stem_separation.device'),
      isNull,
    );
    expect(state.paramsV2.version, 8);
    expect(tester.takeException(), isNull);
  });

  testWidgets('fake Billing 统一保存完整 JSON、历史不可变且其余传统参数不变', (tester) async {
    final billing = _FakeBilling();
    final api = AdminApi(
      'https://fake-billing.test',
      '',
      clientFactory: () => MockClient(billing.handle),
    );
    final state = await highlightLoggedState(api);
    addTearDown(state.dispose);
    await state.paramsV2.load();
    final otherBefore = {
      for (final entry in state.paramsV2.data.entries)
        if (entry.key != 'highlight') entry.key: _copy(entry.value),
    };
    await _pumpSection(tester, state.paramsV2);
    await tester.pumpAndSettle();

    for (final entry in {
      'statement_pause_sec': '0.85',
      'long_shot_step_sec': '25',
      'max_context_expansion_sec': '12',
      'max_event_duration_sec': '140',
      'min_candidate_start_gap_sec': '18',
      'max_highlights_per_episode': '5',
      'candidate_workers': '4',
      'stream_timestamp_tolerance_sec': '0',
    }.entries) {
      await tester.enterText(_box(entry.key), entry.value);
    }
    await tester.pump(const Duration(seconds: 1));
    await tester.pumpAndSettle();

    expect(billing.puts, hasLength(1));
    expect(billing.puts.single.baseVersion, 3);
    final firstPayload = billing.puts.single.payload;
    final highlight = firstPayload['highlight'] as Map<String, dynamic>;
    expect(highlight.containsKey('analysis'), isFalse);
    final analysis = <String, dynamic>{};
    for (final group in const ['quality', 'window', 'stream', 'local_audio']) {
      final fields = highlight[group];
      expect(fields, isA<Map<String, dynamic>>(), reason: group);
      analysis.addAll(fields as Map<String, dynamic>);
    }
    expect(analysis, hasLength(highlightAnalysisDefaults.length));
    for (final key in highlightAnalysisDefaults.keys) {
      expect(analysis, contains(key), reason: key);
    }
    expect(analysis['statement_pause_sec'], 0.85);
    expect(analysis['long_shot_step_sec'], 25.0);
    expect(analysis['max_event_duration_sec'], 140.0);
    expect(analysis['min_candidate_start_gap_sec'], 18.0);
    expect(analysis['max_highlights_per_episode'], 5);
    expect(analysis['candidate_workers'], 4);
    expect(analysis['stream_timestamp_tolerance_sec'], 0.0);
    expect(firstPayload['highlight']['analysis_chain'],
        highlightAnalysisChainAudioTextStreamV1);
    expect(firstPayload['highlight']['audio_feature_schema'],
        highlightAudioFeatureSchemaV1);
    expect((firstPayload['highlight'] as Map).containsKey('scoring'), isFalse);
    expect(firstPayload['highlight']['media'], highlightMediaDefaults);
    expect(firstPayload['highlight']['export'], {
      'schema': 1,
      'export_duration_seconds': {'min': 3, 'max': 60, 'default': 60},
    });
    for (final entry in otherBefore.entries) {
      expect(firstPayload[entry.key], entry.value, reason: entry.key);
    }
    final firstEncoded = jsonEncode(firstPayload);
    for (final forbidden in [
      'local_vision',
      'contact_sheet',
      'api_key',
      'secret_arn',
      'masked_key',
      '"scoring"',
      '"device"',
    ]) {
      expect(firstEncoded, isNot(contains(forbidden)), reason: forbidden);
    }

    final firstHistory = await api.paramsHistory();
    expect(firstHistory.map((entry) => entry.version), [4]);
    final firstDetail = await api.paramsHistoryDetail(4);
    expect(firstDetail.version, 4);
    expect(firstDetail.payload, firstPayload);

    await tester.enterText(_box('statement_pause_sec'), '0.95');
    await tester.pump(const Duration(seconds: 1));
    await tester.pumpAndSettle();
    expect(billing.puts, hasLength(2));
    expect(billing.puts.last.baseVersion, 4);

    final history = await api.paramsHistory();
    expect(history.map((entry) => entry.version), [5, 4]);
    final secondDetail = await api.paramsHistoryDetail(5);
    final unchangedFirst = await api.paramsHistoryDetail(4);
    expect(
      getPath(secondDetail.payload, highlightAnalysisPath('statement_pause_sec')),
      0.95,
    );
    expect(unchangedFirst.payload, firstPayload);
    expect(state.paramsV2.version, 5);
    expect(state.paramsV2.savePhase, SavePhase.saved);
    // 高光不再有专用路由:全部读写都落在统一 params 与模型中心盘点上。
    for (final path in billing.paths) {
      expect(
        path,
        anyOf(
          '/admin/login',
          '/admin/params',
          '/admin/params/full',
          '/admin/params/history',
          startsWith('/admin/params/history/'),
          '/api/model-center/status',
        ),
        reason: path,
      );
    }
    expect(billing.tracks, isEmpty);
    expect(tester.takeException(), isNull);
  });

  testWidgets('已存批处理档：无分析链卡，流式分组与每集最多候选数恒显', (tester) async {
    final api = HighlightParamsApi();
    api.value = (
      2,
      jsonEncode({
        // 历史批处理档：界面不再提供换链入口，收敛由服务端保存路径承担。
        'highlight': highlightDomainFixture(chain: 'audio_text_v1'),
      }),
    );
    final state = await highlightLoggedState(api);
    addTearDown(state.dispose);
    await state.paramsV2.ensureLoaded();
    tester.view.physicalSize = const Size(1440, 1200);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.resetPhysicalSize);
    addTearDown(tester.view.resetDevicePixelRatio);
    await tester.pumpWidget(
      MaterialApp(
        theme: buildAppTheme(),
        home: Scaffold(body: HighlightConfigPage(store: state.paramsV2)),
      ),
    );
    await tester.pumpAndSettle();

    expect(
      find.byKey(const Key('config-section-nav-highlight-analysis')),
      findsNothing,
    );
    expect(find.byKey(const Key('highlight-analysis_chain')), findsNothing);
    expect(find.byKey(const Key('highlight-stream-only-hidden')), findsNothing);
    for (final id in [
      'highlight-stream',
      'highlight-local-audio',
      'highlight-quality',
      'highlight-media',
    ]) {
      expect(
        find.byKey(Key('config-section-nav-$id')),
        findsOneWidget,
        reason: id,
      );
    }
    expect(
      find.byKey(const Key('highlight-field-max_candidates_per_episode')),
      findsOneWidget,
    );
    expect(
      find.byKey(const Key('highlight-field-stream_window_sec')),
      findsOneWidget,
    );

    // 编辑普通指标仍照常保存，且身份字段原样随 payload 上行。
    await tester.enterText(_box('min_highlight_score'), '0.65');
    await tester.pump(const Duration(seconds: 1));
    await tester.pumpAndSettle();
    expect(api.putRequests, hasLength(1));
    final payload = api.putRequests.single.payload;
    expect(getPath(payload, highlightChainPath), 'audio_text_v1');
    expect(getPath(payload, highlightSchemaPath), highlightAudioFeatureSchemaV1);
    expect(tester.takeException(), isNull);
  });

  test('12.1 新配置默认原生流式,模型直连字段一律拒绝下发', () async {
    // 空 params 回退即原生流式链：新配置默认档与服务端夹具一致。
    expect(highlightChainOf(<String, dynamic>{}),
        highlightAnalysisChainAudioTextStreamV1);
    final freshParams = <String, dynamic>{'highlight': highlightDomainFixture()};
    expect(highlightIsLegacy(freshParams), isFalse);
    expect(highlightDomainFixture().containsKey('scoring'), isFalse);

    final billing = _FakeBilling();
    final api = AdminApi(
      'https://fake-billing.test',
      '',
      clientFactory: () => MockClient(billing.handle),
    );
    final state = await highlightLoggedState(api);
    addTearDown(state.dispose);
    await state.paramsV2.load();
    final baseVersion = state.paramsV2.version;

    // 本地视觉字段不进管理端 params 域：域根白名单直接拒绝。
    final withLocalVision = _copy(state.paramsV2.data);
    (withLocalVision['highlight'] as Map<String, dynamic>)['local_vision'] = {
      'enabled': true,
    };
    await expectLater(
      api.putParams(withLocalVision, baseVersion: baseVersion),
      throwsA(isA<ApiException>()
          .having((e) => e.status, 'status', 400)
          .having((e) => e.message, 'message', contains('local_vision'))),
    );

    // scoring 整子域已下线:显式提交即被域根白名单拒绝,版本号不前进。
    final withScoring = _copy(state.paramsV2.data);
    (withScoring['highlight'] as Map<String, dynamic>)['scoring'] = {
      'provider': 'volcano',
      'vision_enabled': true,
    };
    await expectLater(
      api.putParams(withScoring, baseVersion: baseVersion),
      throwsA(isA<ApiException>()
          .having((e) => e.status, 'status', 400)
          .having((e) => e.message, 'message', contains('scoring'))),
    );

    // 分离设备改由中心绑定决定,显式提交同样拒绝。
    final withDevice = _copy(state.paramsV2.data);
    setPath(withDevice, 'dedup.stem_separation.device', 'cuda');
    await expectLater(
      api.putParams(withDevice, baseVersion: baseVersion),
      throwsA(isA<ApiException>()
          .having((e) => e.status, 'status', 400)
          .having((e) => e.message, 'message', contains('device'))),
    );
    expect(billing.version, baseVersion);
    expect(state.paramsV2.version, baseVersion);

    // 默认档自身（无任何模型直连字段）合法可保存。
    final savedVersion = await api.putParams(_copy(state.paramsV2.data),
        baseVersion: baseVersion);
    expect(savedVersion, baseVersion + 1);
    expect(billing.version, baseVersion + 1);
  });

  testWidgets('媒体与字幕：旧 JSON 缺项取默认，编辑写精确路径且显式值保留', (tester) async {
    final api = HighlightParamsApi();
    final oldDomain = highlightDomainFixture()..remove('media');
    api.value = (4, jsonEncode({'highlight': oldDomain}));
    final state = await highlightLoggedState(api);
    addTearDown(state.dispose);
    await _pumpSection(tester, state.paramsV2);
    await tester.pumpAndSettle();

    expect(highlightAnalysisPath('subtitle_enabled'),
        'highlight.media.subtitle_enabled');
    expect(highlightAnalysisPath('scene_threshold'),
        'highlight.media.scene_threshold');
    expect(
      find.textContaining('优先读取同名字幕文件', findRichText: true),
      findsOneWidget,
    );
    expect(
      find.textContaining('同名的 SRT/VTT sidecar', findRichText: true),
      findsOneWidget,
    );
    expect(
      find.textContaining('不控制成片是否生成或烧录新字幕', findRichText: true),
      findsOneWidget,
    );
    expect(
      find.textContaining('控制高光成片是否生成字幕', findRichText: true),
      findsNothing,
    );
    expect(_subtitleSwitch(tester).value, isTrue);
    expect(_fieldText(tester, 'scene_threshold'), '0.3');
    final sceneDef = highlightFieldDefs['scene_threshold']!;
    expect((sceneDef.sliderMin, sceneDef.sliderMax), (0.05, 0.95));
    expect((sceneDef.hardMin, sceneDef.hardMax), (0.05, 0.95));

    await tester.ensureVisible(find.byKey(
        const Key('highlight-field-subtitle_enabled')));
    await tester.tap(find.byKey(const Key('highlight-field-subtitle_enabled')));
    await tester.enterText(_box('scene_threshold'), '0.65');
    await tester.pump(const Duration(seconds: 1));
    await tester.pumpAndSettle();
    expect(api.putRequests, hasLength(1));
    final saved = api.putRequests.single.payload;
    expect(getPath(saved, 'highlight.media.subtitle_enabled'), isFalse);
    expect(getPath(saved, 'highlight.media.scene_threshold'), 0.65);
    expect(getPath(saved, 'highlight.local.subtitle_enabled'), isNull);
    expect(getPath(saved, 'highlight.local.scene_threshold'), isNull);

    api.value = (
      6,
      jsonEncode({
        'highlight': highlightDomainFixture(overrides: {
          'subtitle_enabled': false,
          'scene_threshold': 0.4,
        }),
      }),
    );
    await state.paramsV2.load();
    await tester.pumpAndSettle();
    expect(_subtitleSwitch(tester).value, isFalse);
    expect(_fieldText(tester, 'scene_threshold'), '0.4');
    expect(tester.takeException(), isNull);
  });

  testWidgets('评分选择开关：缺项即关闭，开启随统一自动保存下发', (tester) async {
    const switchKey = Key('highlight-field-scoring_selection_disabled');
    final api = HighlightParamsApi();
    api.value = (
      4,
      jsonEncode({'highlight': highlightDomainFixture()}),
    );
    final state = await highlightLoggedState(api);
    addTearDown(state.dispose);
    await _pumpSection(tester, state.paramsV2);
    await tester.pumpAndSettle();

    // 服务端关闭态省略该键：界面回显关闭，且不在 41 项分析指标默认表内。
    expect(highlightAnalysisDefaults.containsKey('scoring_selection_disabled'),
        isFalse);
    expect(
      getPath(state.paramsV2.data,
          highlightAnalysisPath('scoring_selection_disabled')),
      isNull,
    );
    expect(_scoringSwitch(tester).value, isFalse);
    expect(_scoringSwitch(tester).onChanged, isNotNull);
    expect(find.text('已关闭'), findsOneWidget);

    await tester.ensureVisible(find.byKey(switchKey));
    await tester.tap(find.byKey(switchKey));
    await tester.pump(const Duration(seconds: 1));
    await tester.pumpAndSettle();
    expect(_scoringSwitch(tester).value, isTrue);
    expect(find.text('已开启'), findsNWidgets(2));
    expect(api.putRequests, hasLength(1));
    expect(api.putRequests.single.baseVersion, 4);
    expect(
      _savedAnalysis(api.putRequests.single.payload, 'scoring_selection_disabled'),
      isTrue,
    );
    // 开关不得污染其余分析指标，身份字段仍原样上行。
    expect(
      _savedAnalysis(api.putRequests.single.payload, 'candidate_workers'),
      highlightAnalysisDefaults['candidate_workers'],
    );
    expect(getPath(api.putRequests.single.payload, highlightChainPath),
        highlightAnalysisChainAudioTextStreamV1);
    expect(state.paramsV2.savePhase, SavePhase.saved);

    // 远端接管回读 true 后开关跟着亮。
    api.value = (
      6,
      jsonEncode({
        'highlight': highlightDomainFixture(
            overrides: {'scoring_selection_disabled': true}),
      }),
    );
    await state.paramsV2.load();
    await tester.pumpAndSettle();
    expect(_scoringSwitch(tester).value, isTrue);

    // 再关一次：客户端显式提交 false，由服务端 omitempty 决定不上 wire。
    await tester.ensureVisible(find.byKey(switchKey));
    await tester.tap(find.byKey(switchKey));
    await tester.pump(const Duration(seconds: 1));
    await tester.pumpAndSettle();
    expect(_scoringSwitch(tester).value, isFalse);
    expect(api.putRequests, hasLength(2));
    expect(
      _savedAnalysis(api.putRequests.last.payload, 'scoring_selection_disabled'),
      isFalse,
    );
    expect(tester.takeException(), isNull);
  });
}

/// 只实现统一 params 路由的 fake Billing：CAS + 高光域严格校验 + 不可变历史。
class _FakeBilling {
  int version = 3;
  Map<String, dynamic> current = {
    'master': {
      'marker': 'ordinary-master-unchanged',
      'nested': {'value': 7},
      'bad_frame_avoidance': {'avoid_bad_frames': true},
    },
    'highlight': highlightDomainFixture(),
  };
  final history = <int, Map<String, dynamic>>{};
  final puts = <({int baseVersion, Map<String, dynamic> payload})>[];
  final paths = <String>[];
  final tracks = <String>[];

  Future<http.Response> handle(http.Request request) async {
    final path = request.url.path;
    paths.add(path);
    final track = request.url.queryParameters['track'] ?? '';
    if (track.isNotEmpty) tracks.add(track);
    if (path == '/admin/login' && request.method == 'POST') {
      return _ok({'token': 'fake-session', 'username': 'admin', 'role': 'admin'});
    }
    if (path == '/api/model-center/status' && request.method == 'GET') {
      return http.Response(
        jsonEncode({'health_state': 'ready'}),
        200,
        headers: {'content-type': 'application/json; charset=utf-8'},
      );
    }
    if (path == '/admin/params' && request.method == 'GET') {
      return _ok(current, version: version);
    }
    if ((path == '/admin/params' || path == '/admin/params/full') &&
        request.method == 'PUT') {
      final body = jsonDecode(request.body) as Map<String, dynamic>;
      final payload = _copy(body['payload'] as Map<String, dynamic>);
      final baseVersion = (body['base_version'] as num).toInt();
      puts.add((baseVersion: baseVersion, payload: payload));
      if (baseVersion != version) {
        return _error(409, 'CONFLICT', '参数已被他人修改');
      }
      final validation = _validateHighlight(payload['highlight']);
      if (validation != null) return _error(400, 'BAD_REQUEST', validation);
      final stem = getPath(payload, 'dedup.stem_separation');
      if (stem is Map && stem.containsKey('device')) {
        return _error(400, 'BAD_REQUEST',
            'dedup.stem_separation.device 已下线:分离设备由模型中心绑定决定');
      }
      version++;
      current = _copy(payload);
      history[version] = _copy(payload);
      return _ok(current, version: version);
    }
    if (path == '/admin/params/history' && request.method == 'GET') {
      final versions = history.keys.toList()..sort((a, b) => b.compareTo(a));
      return _ok([
        for (final v in versions)
          {'version': v, 'saved_at': 1000 + v, 'actor': 'admin'},
      ]);
    }
    if (path.startsWith('/admin/params/history/') && request.method == 'GET') {
      final v = int.tryParse(path.split('/').last) ?? 0;
      final payload = history[v];
      if (payload == null) {
        return _error(404, 'NOT_FOUND', '版本不存在');
      }
      return _ok({
        'version': v,
        'saved_at': 1000 + v,
        'actor': 'admin',
        'payload': payload,
      });
    }
    return _error(404, 'NOT_FOUND', '未实现的 fake 路由 $path');
  }

  /// 服务端同等约束的抽验：域根白名单、字段归属、范围与端点冻结。
  String? _validateHighlight(Object? raw) {
    if (raw is! Map<String, dynamic>) return 'highlight 须为 JSON 对象';
    final domain = _copy(raw);
    const retired = {
      'provider',
      'base_url',
      'model',
      'timeout_sec',
      'vision_enabled',
    };
    for (final key in domain.keys) {
      if (!const {
        'analysis_chain',
        'audio_feature_schema',
        'export',
        'quality',
        'window',
        'stream',
        'local_audio',
        'media',
      }.contains(key)) {
        return 'highlight 域含未知字段 $key';
      }
    }
    final analysis = <String, Object?>{};
    for (final group in const ['quality', 'window', 'stream', 'local_audio']) {
      final fields = domain[group];
      if (fields == null) continue;
      if (fields is! Map<String, dynamic>) return 'highlight.$group 须为对象';
      for (final entry in fields.entries) {
        if (retired.contains(entry.key)) {
          return 'highlight.$group 含已下线的模型直连字段 ${entry.key}';
        }
        if (entry.key == 'scoring_selection_disabled') {
          if (entry.value is! bool) return 'scoring_selection_disabled 须为布尔';
        } else if (!highlightAnalysisDefaults.containsKey(entry.key)) {
          return 'highlight.$group 含未知字段 ${entry.key}';
        }
        analysis[entry.key] = entry.value;
      }
    }
    final media = domain['media'];
    if (media != null) {
      if (media is! Map<String, dynamic>) return 'highlight.media 须为对象';
      for (final entry in media.entries) {
        if (!highlightMediaDefaults.containsKey(entry.key)) {
          return 'highlight.media 含未知字段 ${entry.key}';
        }
      }
      final subtitle = media['subtitle_enabled'];
      if (subtitle != null && subtitle is! bool) {
        return 'subtitle_enabled 须为布尔';
      }
      final scene = media['scene_threshold'];
      if (scene != null && (scene is! num || scene < 0.05 || scene > 0.95)) {
        return 'scene_threshold 须在 0.05..0.95 之间';
      }
    }
    final workers = analysis['candidate_workers'];
    if (workers is! int || workers < 1 || workers > 4) {
      return 'candidate_workers 须为 1..4 的整数';
    }
    final window = analysis['stream_window_sec'];
    if (window is! num || window < 5 || window > 120) {
      return 'stream_window_sec 须在 5..120 之间';
    }
    final export = domain['export'];
    if (export is! Map<String, dynamic>) return 'highlight.export 须为对象';
    final duration = export['export_duration_seconds'];
    if (duration is! Map<String, dynamic>) return 'export_duration_seconds 须为对象';
    final min = duration['min'];
    final max = duration['max'];
    final fallback = duration['default'];
    if (min is! int || max is! int || fallback is! int) {
      return '成片时长须为整数秒';
    }
    if (min < 3 || max > 900 || min > max || fallback < min || fallback > max) {
      return '成片时长须满足 3 <= min <= default <= max <= 900';
    }
    return null;
  }
}

Map<String, dynamic> _copy(Map<String, dynamic> value) =>
    (jsonDecode(jsonEncode(value)) as Map).cast<String, dynamic>();

http.Response _ok(Object message, {int version = 0}) => http.Response(
      jsonEncode({
        'ok': true,
        'message': jsonEncode(message),
        'param_version': version,
      }),
      200,
      headers: {'content-type': 'application/json; charset=utf-8'},
    );

http.Response _error(int status, String code, String message) => http.Response(
      jsonEncode({'ok': false, 'code': code, 'message': message}),
      status,
      headers: {'content-type': 'application/json; charset=utf-8'},
    );