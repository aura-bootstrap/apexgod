import 'dart:async';
import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_localizations/flutter_localizations.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';

import 'package:fengshen_admin_client/api.dart';
import 'package:fengshen_admin_client/config_def.dart';
import 'package:fengshen_admin_client/config_def_v3.dart';
import 'package:fengshen_admin_client/main.dart';
import 'package:fengshen_admin_client/pages/models_page.dart';
import 'package:fengshen_admin_client/pages/highlight_config_section.dart';
import 'package:fengshen_admin_client/pages/v3_provider_fields.dart';
import 'package:fengshen_admin_client/pages/versions_page.dart';
import 'package:fengshen_admin_client/params_store.dart';
import 'package:fengshen_admin_client/state.dart';
import 'package:fengshen_admin_client/theme.dart';
import 'package:fengshen_admin_client/widgets/param_field.dart';

class _ParamsRequest {
  final ConfigTrack track;
  final Completer<ParamsSnapshot> completer = Completer<ParamsSnapshot>();
  _ParamsRequest(this.track);
}

class _PutRequest {
  final ConfigTrack track;
  final int baseVersion;
  final Map<String, dynamic> payload;
  final Completer<int> completer = Completer<int>();
  _PutRequest(this.track, this.baseVersion, this.payload);
}

class _TrackApi extends AdminApi {
  _TrackApi() : super('', '');

  String username = 'admin1';
  int logoutCalls = 0;
  int renewCalls = 0;
  bool deferParams = false;
  bool deferPuts = false;
  final values = <ConfigTrack, (int, String)>{
    ConfigTrack.v2: (2, jsonEncode({'marker': 'v2-remote'})),
    ConfigTrack.v3: (5, jsonEncode(defaultV3Config())),
  };
  final secretValues = <ConfigTrack, ProviderSecretStatuses>{
    ConfigTrack.v2: const ProviderSecretStatuses(),
    ConfigTrack.v3: const ProviderSecretStatuses(),
  };
  final keyRequests = <({Provider provider, String key})>[];
  final deferredKeys = <({Provider provider, String key, Completer<ProviderSecretStatus> completer})>[];
  bool deferKeys = false;
  Object? keyError;

  final errors = <ConfigTrack, Object>{};
  final putErrors = <ConfigTrack, Object>{};
  final requestTracks = <ConfigTrack>[];
  final paramRequests = <_ParamsRequest>[];
  final putRequests = <_PutRequest>[];
  final putCallTracks = <ConfigTrack>[];
  final putPayloads = <({ConfigTrack track, Map<String, dynamic> payload})>[];
  final history = <ConfigTrack, List<ParamHistEntry>>{};
  final historyDetails = <String, ParamHistDetail>{};
  final historyRequests = <ConfigTrack>[];
  final detailRequests = <String>[];
  final rollbackRequests = <({ConfigTrack track, int version})>[];
  (int, String) systemValue = (0, jsonEncode(defaultV3SystemConfig()));
  int modelCenterStatusCalls = 0;
  int modelCenterOpenCalls = 0;

  @override
  Future<Map<String, dynamic>> modelCenterStatus() async {
    modelCenterStatusCalls++;
    throw StateError('模型中心状态暂不可用');
  }

  @override
  Future<Map<String, dynamic>> openModelCenter() async {
    modelCenterOpenCalls++;
    throw StateError('模型中心未安装');
  }

  int systemGetCalls = 0;
  final systemPutPayloads = <Map<String, dynamic>>[];
  final locks = <ConfigTrack, List<ParamLockEntry>>{};
  final lockRequests = <ConfigTrack>[];
  final lockCreateRequests = <({ConfigTrack track, int version, String max})>[];
  final lockDeleteRequests = <({ConfigTrack track, int id})>[];
  final templateSummaries = <Map<String, dynamic>>[];
  final templateDetails = <String, Map<String, dynamic>>{};
  final templateSummaryRequests = <({int version, int page, int pageSize})>[];
  final templateDetailRequests = <({String id, int version})>[];
  final templatePutRequests = <({Map<String, dynamic> payload, int baseVersion})>[];
  final templateDeleteRequests = <({String id, int baseVersion})>[];
  HighlightConfigSnapshot highlightValue = const HighlightConfigSnapshot();
  int highlightLoadCalls = 0;
  Object? highlightLoadError;
  Object? highlightPutError;
  Object? highlightSecretError;
  Object? highlightClearError;
  final highlightPutRequests =
      <({HighlightConfig config, int baseVersion})>[];
  final highlightSecretRequests =
      <({HighlightProvider provider, String key})>[];
  final highlightClearRequests = <HighlightProvider>[];
  HighlightExportPolicySnapshot? highlightExportValue;
  final highlightExportPutRequests =
      <({HighlightExportPolicy policy, int baseVersion})>[];

  @override
  Future<HighlightExportPolicySnapshot> highlightExportPolicy() async {
    final value = highlightExportValue;
    if (value == null) {
      throw const ApiException(404, 'highlight_export_policy_missing', '未创建');
    }
    return value;
  }

  @override
  Future<HighlightExportPolicySnapshot> putHighlightExportPolicy(
    HighlightExportPolicy policy, {
    required int baseVersion,
  }) async {
    highlightExportPutRequests.add((policy: policy, baseVersion: baseVersion));
    final current = highlightExportValue;
    if (current != null && baseVersion != current.version) {
      throw const ApiException(409, 'CONFLICT', '导出策略已被他人修改');
    }
    return highlightExportValue = HighlightExportPolicySnapshot(
      version: baseVersion + 1,
      sha256: 'export-sha-${baseVersion + 1}',
      policy: policy,
      savedAt: 5000 + baseVersion + 1,
      actor: username,
    );
  }

  @override
  Future<List<ParamHistEntry>> highlightExportPolicyHistory() async => [];

  @override
  Future<HighlightExportPolicySnapshot> highlightExportPolicyHistoryDetail(
    int version,
  ) async =>
      highlightExportValue ??
      (throw const ApiException(404, 'NOT_FOUND', '无历史版本'));

  @override
  Future<List<ParamHistEntry>> highlightConfigHistory() async => [];

  @override
  Future<HighlightConfigSnapshot> highlightConfigHistoryDetail(
    int version,
  ) async =>
      highlightValue;

  @override
  Future<HighlightConfigSnapshot> highlightConfig() async {
    highlightLoadCalls++;
    final error = highlightLoadError;
    if (error != null) throw error;
    return highlightValue;
  }

  @override
  Future<HighlightConfigSnapshot> putHighlightConfig(
    HighlightConfig config, {
    required int baseVersion,
  }) async {
    highlightPutRequests.add((config: config, baseVersion: baseVersion));
    final error = highlightPutError;
    if (error != null) throw error;
    if (baseVersion != highlightValue.version) {
      throw const ApiException(409, 'CONFLICT', '高光配置已被他人修改');
    }
    highlightValue = HighlightConfigSnapshot(
      version: highlightValue.version + 1,
      sha256: 'highlight-sha-${highlightValue.version + 1}',
      config: config,
      savedAt: 2000 + highlightValue.version + 1,
      actor: username,
      secrets: highlightValue.secrets,
    );
    return highlightValue;
  }

  @override
  Future<HighlightSecretStatus> putHighlightSecret(
    HighlightProvider provider,
    String key,
  ) async {
    final error = highlightSecretError;
    if (error != null) throw error;
    highlightSecretRequests.add((provider: provider, key: key));
    final status = HighlightSecretStatus(
      isSet: true,
      maskedKey: '********',
      updatedAt: 3000 + highlightSecretRequests.length,
    );
    highlightValue = HighlightConfigSnapshot(
      version: highlightValue.version,
      sha256: highlightValue.sha256,
      config: highlightValue.config,
      savedAt: highlightValue.savedAt,
      actor: highlightValue.actor,
      secrets: highlightValue.secrets.withStatus(provider, status),
    );
    return status;
  }

  @override
  Future<HighlightSecretStatus> clearHighlightSecret(
    HighlightProvider provider,
  ) async {
    final error = highlightClearError;
    if (error != null) throw error;
    highlightClearRequests.add(provider);
    final status = HighlightSecretStatus(updatedAt: 4000 + highlightClearRequests.length);
    highlightValue = HighlightConfigSnapshot(
      version: highlightValue.version,
      sha256: highlightValue.sha256,
      config: highlightValue.config,
      savedAt: highlightValue.savedAt,
      actor: highlightValue.actor,
      secrets: highlightValue.secrets.withStatus(provider, status),
    );
    return status;
  }

  @override
  Future<Session> login(String user, String password) async {
    username = user;
    return Session('tok-$user', user, 'admin');
  }

  @override
  Future<({String username, String role})> me() async =>
      (username: username, role: 'admin');

  @override
  Future<Session> renew() async {
    renewCalls++;
    return Session('tok-renewed', username, 'admin');
  }

  @override
  Future<void> logout({bool revoke = true}) async {
    logoutCalls++;
  }

  @override
  Future<ParamsSnapshot> params({required ConfigTrack track}) async {
    requestTracks.add(track);
    if (deferParams) {
      final request = _ParamsRequest(track);
      paramRequests.add(request);
      return request.completer.future;
    }
    final error = errors[track];
    if (error != null) throw error;
    final value = values[track]!;
    return ParamsSnapshot(value.$1, value.$2, secretValues[track]!);
  }

  @override
  Future<ParamsSnapshot> systemParams() async {
    systemGetCalls++;
    return ParamsSnapshot(
      0,
      systemValue.$2,
      secretValues[ConfigTrack.v3]!,
    );
  }

  @override
  Future<void> putSystemParams(Map<String, dynamic> payload) async {
    systemPutPayloads.add(Map<String, dynamic>.from(payload));
    systemValue = (0, jsonEncode(payload));
  }

  @override
  Future<ProviderSecretStatus> putProviderKey(
    Provider provider,
    String key,
  ) async {
    keyRequests.add((provider: provider, key: key));
    if (deferKeys) {
      final completer = Completer<ProviderSecretStatus>();
      deferredKeys.add((provider: provider, key: key, completer: completer));
      return completer.future;
    }
    final error = keyError;
    if (error != null) throw error;
    final status = ProviderSecretStatus(
      isSet: true,
      maskedKey: key.length < 4 ? '***' : '${key.substring(0, 4)}***',
      updatedAt: 1000 + keyRequests.length,
    );
    final current = secretValues[ConfigTrack.v3]!;
    secretValues[ConfigTrack.v3] = provider == Provider.deepseek
        ? ProviderSecretStatuses(deepseek: status, minimax: current.minimax)
        : ProviderSecretStatuses(deepseek: current.deepseek, minimax: status);
    return status;
  }

  @override
  Future<int> putParams(
    Map<String, dynamic> payload, {
    required ConfigTrack track,
    required int baseVersion,
  }) async {
    putCallTracks.add(track);
    putPayloads.add((track: track, payload: Map<String, dynamic>.from(payload)));
    if (deferPuts) {
      final request = _PutRequest(track, baseVersion, payload);
      putRequests.add(request);
      return request.completer.future;
    }
    final error = putErrors[track];
    if (error != null) throw error;
    final next = values[track]!.$1 + 1;
    values[track] = (next, jsonEncode(payload));
    return next;
  }

  @override
  Future<List<ParamHistEntry>> paramsHistory({
    required ConfigTrack track,
  }) async {
    historyRequests.add(track);
    return history[track] ?? const [];
  }

  @override
  Future<ParamHistDetail> paramsHistoryDetail(
    int version, {
    required ConfigTrack track,
  }) async {
    final key = '${track.name}:$version';
    detailRequests.add(key);
    final detail = historyDetails[key];
    if (detail == null) {
      throw const ApiException(400, 'BAD_REQUEST', '历史版本不存在');
    }
    return detail;
  }

  @override
  Future<int> rollbackParams(
    int version, {
    required ConfigTrack track,
  }) async {
    rollbackRequests.add((track: track, version: version));
    final detail = historyDetails['${track.name}:$version'];
    if (detail == null) {
      throw const ApiException(400, 'BAD_REQUEST', '历史版本不存在');
    }
    final next = values[track]!.$1 + 1;
    values[track] = (next, jsonEncode(detail.payload));
    return next;
  }

  @override
  Future<List<ParamLockEntry>> paramLocks({
    required ConfigTrack track,
  }) async {
    lockRequests.add(track);
    return locks[track] ?? const [];
  }

  @override
  Future<ParamLockEntry> createParamLock(
    int version,
    String maxClientVersion, {
    required ConfigTrack track,
  }) async {
    lockCreateRequests.add(
      (track: track, version: version, max: maxClientVersion),
    );
    final current = locks[track] ?? const <ParamLockEntry>[];
    final entry = ParamLockEntry(
      current.length + 1,
      maxClientVersion,
      version,
      100,
      username,
    );
    locks[track] = [...current, entry];
    return entry;
  }

  @override
  Future<ParamLockDetail> paramLockDetail(
    int id, {
    required ConfigTrack track,
  }) async {
    for (final entry in locks[track] ?? const <ParamLockEntry>[]) {
      if (entry.id == id) {
        return ParamLockDetail(
          entry.id,
          entry.maxClientVersion,
          entry.version,
          entry.createdAt,
          entry.actor,
          historyDetails['${track.name}:${entry.version}']?.payload ?? const {},
        );
      }
    }
    throw const ApiException(404, 'NOT_FOUND', '锁定线不存在');
  }

  @override
  Future<void> deleteParamLock(
    int id, {
    required ConfigTrack track,
  }) async {
    lockDeleteRequests.add((track: track, id: id));
    locks[track] = [
      for (final entry in locks[track] ?? const <ParamLockEntry>[])
        if (entry.id != id) entry,
    ];
  }

  @override
  Future<V3TemplateSummaryPage> v3TemplateSummaries({
    int version = 0,
    int page = 1,
    int pageSize = 50,
  }) async {
    templateSummaryRequests.add((version: version, page: page, pageSize: pageSize));
    final totalPages = templateSummaries.isEmpty ? 1 : (templateSummaries.length + pageSize - 1) ~/ pageSize;
    final currentPage = page > totalPages ? totalPages : page;
    final start = (currentPage - 1) * pageSize;
    final end = start + pageSize > templateSummaries.length ? templateSummaries.length : start + pageSize;
    return V3TemplateSummaryPage(
      templates: [
        for (final item in templateSummaries.sublist(start, end)) Map<String, dynamic>.from(item),
      ],
      page: currentPage,
      pageSize: pageSize,
      total: templateSummaries.length,
      totalPages: totalPages,
    );
  }

  @override
  Future<Map<String, dynamic>> v3TemplateDetail(String id, {int version = 0}) async {
    templateDetailRequests.add((id: id, version: version));
    return Map<String, dynamic>.from(templateDetails[id]!);
  }

  @override
  Future<int> putV3Template(
    Map<String, dynamic> template, {
    required int baseVersion,
  }) async {
    final payload = Map<String, dynamic>.from(template);
    templatePutRequests.add((payload: payload, baseVersion: baseVersion));
    final id = payload['id'] as String;
    final previous = templateDetails[id];
    payload['version'] = previous == null ? 1 : (previous['version'] as int) + 1;
    templateDetails[id] = payload;
    templateSummaries.removeWhere((item) => item['id'] == id);
    templateSummaries.add({'id': id, 'version': payload['version'], 'name': payload['name']});
    final next = values[ConfigTrack.v3]!.$1 + 1;
    final config = jsonDecode(values[ConfigTrack.v3]!.$2) as Map<String, dynamic>;
    setPath(config, 'server.templates', [for (final item in templateSummaries) item['id']]);
    values[ConfigTrack.v3] = (next, jsonEncode(config));
    return next;
  }

  @override
  Future<int> deleteV3Template(String id, {required int baseVersion}) async {
    templateDeleteRequests.add((id: id, baseVersion: baseVersion));
    templateSummaries.removeWhere((item) => item['id'] == id);
    templateDetails.remove(id);
    final next = values[ConfigTrack.v3]!.$1 + 1;
    final config = jsonDecode(values[ConfigTrack.v3]!.$2) as Map<String, dynamic>;
    setPath(config, 'server.templates', [for (final item in templateSummaries) item['id']]);
    values[ConfigTrack.v3] = (next, jsonEncode(config));
    return next;
  }
}

void _seedTemplates(_TrackApi api, int count) {
  final remote = defaultV3Config();
  final ids = <String>[];
  for (var index = 1; index <= count; index++) {
    final id = 'template-$index';
    ids.add(id);
    api.templateSummaries.add({'id': id, 'version': 1, 'name': '模板 $index'});
  }
  setPath(remote, 'server.templates', ids);
  api.values[ConfigTrack.v3] = (5, jsonEncode(remote));
}

Future<AdminState> _loggedState(_TrackApi api, [String user = 'admin1']) async {
  final state = AdminState()..apiFactory = (_, _) => api;
  await state.login(user, 'pw');
  return state;
}

Widget _material(Widget child) => MaterialApp(
  locale: const Locale('zh', 'CN'),
  localizationsDelegates: const [
    GlobalMaterialLocalizations.delegate,
    GlobalWidgetsLocalizations.delegate,
    GlobalCupertinoLocalizations.delegate,
  ],
  supportedLocales: const [Locale('zh', 'CN'), Locale('en')],
  theme: buildAppTheme(),
  home: child,
);

Widget _app(AdminState state, {String configVersion = 'v3'}) =>
    _material(AdminShell(state: state, initialConfigVersion: configVersion));

void _viewport(WidgetTester tester, Size size) {
  tester.view.physicalSize = size;
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.resetPhysicalSize);
  addTearDown(tester.view.resetDevicePixelRatio);
}

void main() {
  const highlightConfig = HighlightConfig(
    analysisChain: highlightAnalysisChainAudioTextV1,
    minHighlightScore: 0.71,
    minCompletenessScore: 0.81,
    candidateMinSec: 21,
    candidateTargetSec: 61,
    candidateMaxSec: 121,
    longShotStepSec: 31,
    minCandidateStartGapSec: 19,
    statementPauseSec: 0.7,
    maxContextExpansionSec: 9,
    maxEventDurationSec: 137,
    maxLeadSec: 0.13,
    maxTrailSec: 0.21,
    minMeanWordProbability: 0.51,
    minBoundaryWordProbability: 0.36,
    duplicateOverlapRatio: 0.49,
    minHighlightsPerEpisode: 2,
    maxHighlightsPerEpisode: 4,
    candidateWorkers: 3,
    provider: HighlightProvider.deepseek,
    baseUrl: 'https://deepseek.example.test/v1',
    model: 'deepseek-chat',
    timeoutSec: 121,
    visionEnabled: false,
  );
  const highlightPayload = <String, dynamic>{
    'analysis_chain': 'audio_text_v1',
    'audio_feature_schema': 'audio_features_v1',
    'min_highlight_score': 0.71,
    'min_completeness_score': 0.81,
    'candidate_min_sec': 21,
    'candidate_target_sec': 61,
    'candidate_max_sec': 121,
    'long_shot_step_sec': 31,
    'min_candidate_start_gap_sec': 19,
    'statement_pause_sec': 0.7,
    'max_context_expansion_sec': 9,
    'max_event_duration_sec': 137,
    'max_lead_sec': 0.13,
    'max_trail_sec': 0.21,
    'min_mean_word_probability': 0.51,
    'min_boundary_word_probability': 0.36,
    'duplicate_overlap_ratio': 0.49,
    'min_highlights_per_episode': 2,
    'max_highlights_per_episode': 4,
    'candidate_workers': 3,
    'provider': 'deepseek',
    'base_url': 'https://deepseek.example.test/v1',
    'model': 'deepseek-chat',
    'timeout_sec': 121,
    'vision_enabled': false,
  };

  test('V3 contract 2 用户与系统默认配置分轨且发布页默认开放官方生成范围', () {
    final config = defaultV3Config();
    final system = defaultV3SystemConfig();
    expect(config['contract_version'], 2);
    expect(getPath(config, 'client.ui.prompt_placeholder'), '选择正脸截图与文本模板');
    expect(getPath(config, 'server.deepseek'), isNull);
    expect(getPath(config, 'server.minimax'), isNull);
    expect(getPath(system, 'server.provider'), 'minimax-h3');
    expect(getPath(system, 'server.deepseek.url'), '');
    expect(getPath(system, 'server.deepseek.model'), 'deepseek-v4.1-flash');
    expect(getPath(system, 'server.minimax.url'), '');
    expect(getPath(system, 'server.minimax.model'), 'MiniMax-H3');
    expect(getPath(config, 'server.templates'), isEmpty);
    expect(getPath(config, 'server.allowed_resolutions'), ['480p', '768P', '1080p', '2K']);
    expect(getPath(config, 'server.resolution_credits.480p'), 1);
    expect(getPath(config, 'server.resolution_credits.768P'), 1);
    expect(getPath(config, 'server.resolution_credits.1080p'), 2);
    expect(getPath(config, 'server.resolution_credits.2K'), 2);
    expect(getPath(config, 'server.duration_seconds'), {'min': 4, 'max': 30, 'default': 8});
    expect(getPath(config, 'server.allowed_ratios'), ['adaptive', '21:9', '16:9', '4:3', '1:1', '3:4', '9:16']);
    expect(getPath(config, 'server.allowed_output_resolutions'), ['original', '720P', '1080P', '2K', '4K']);
    expect(getPath(config, 'server.default_output_resolution'), 'original');
    expect(getPath(config, 'server.allowed_artifact_kinds'), ['video']);
    expect(configPagesV3.map((page) => page.navId), ['v3:models']);
    final fields = configPagesV3.single.groups.expand((group) => group.fields);
    expect(fields.map((field) => field.key), [
      'server.deepseek.model',
      'server.minimax.model',
    ]);
    expect(fields.map((field) => field.options), [
      ['deepseek-v4.1-flash'],
      ['MiniMax-H3'],
    ]);
  });

  test('AdminApi 用户与系统配置操作只通过 query 传 v3 track', () async {
    final requests = <http.Request>[];
    Future<http.Response> handler(http.Request request) async {
      requests.add(request);
      final path = request.url.path;
      var message = '{}';
      var paramVersion = 1;
      if (path.endsWith('/params') && request.method == 'PUT') {
        paramVersion = 2;
      } else if (path.endsWith('/rollback')) {
        paramVersion = 3;
      } else if (path.endsWith('/history')) {
        message = '[]';
      } else if (path.contains('/history/')) {
        message = jsonEncode({'version': 1, 'payload': <String, dynamic>{}});
      } else if (path.endsWith('/locks') && request.method == 'GET') {
        message = '[]';
      } else if (path.endsWith('/locks') && request.method == 'POST') {
        message = jsonEncode({
          'id': 1,
          'version': 1,
          'max_client_version': '3.0.0',
        });
      } else if (path.contains('/locks/')) {
        message = jsonEncode({
          'id': 1,
          'version': 1,
          'max_client_version': '3.0.0',
          'payload': <String, dynamic>{},
        });
      }
      return http.Response(
        jsonEncode({
          'ok': true,
          'message': message,
          'param_version': paramVersion,
        }),
        200,
        headers: {'content-type': 'application/json; charset=utf-8'},
      );
    }

    final api = AdminApi(
      'https://example.test',
      'token',
      clientFactory: () => MockClient(handler),
    );
    await api.params(track: ConfigTrack.v3);
    await api.putParams({}, track: ConfigTrack.v3, baseVersion: 0);
    await api.systemParams();
    await api.putSystemParams(defaultV3SystemConfig());
    await api.paramsHistory(track: ConfigTrack.v3);
    await api.paramsHistoryDetail(1, track: ConfigTrack.v3);
    await api.rollbackParams(1, track: ConfigTrack.v3);
    await api.paramLocks(track: ConfigTrack.v3);
    await api.createParamLock(1, '3.0.0', track: ConfigTrack.v3);
    await api.paramLockDetail(1, track: ConfigTrack.v3);
    await api.deleteParamLock(1, track: ConfigTrack.v3);

    expect(requests, hasLength(11));
    for (final request in requests) {
      expect(request.url.queryParameters['track'], 'v3');
      if (request.body.isNotEmpty) {
        final body = jsonDecode(request.body) as Map<String, dynamic>;
        expect(body, isNot(contains('track')));
      }
    }
    final systemPut = requests.singleWhere(
      (request) =>
          request.method == 'PUT' && request.url.path.endsWith('/params/system'),
    );
    expect(jsonDecode(systemPut.body), {
      'payload': defaultV3SystemConfig(),
    });
  });

  test('AdminApi 模板摘要分页参数与旧响应回退', () async {
    var legacy = false;
    final requests = <http.Request>[];
    final api = AdminApi(
      'https://example.test',
      'token',
      clientFactory: () => MockClient((request) async {
        requests.add(request);
        final message = legacy
            ? {
                'templates': [
                  {'id': 'template-1', 'version': 1, 'name': '模板一'},
                  {'id': 'template-2', 'version': 1, 'name': '模板二'},
                ],
              }
            : {
                'templates': [
                  {'id': 'template-51', 'version': 1, 'name': '模板五十一'},
                ],
                'page': 2,
                'page_size': 50,
                'total': 51,
                'total_pages': 2,
              };
        return http.Response(
          jsonEncode({'ok': true, 'param_version': 5, 'message': jsonEncode(message)}),
          200,
          headers: {'content-type': 'application/json; charset=utf-8'},
        );
      }),
    );

    final page = await api.v3TemplateSummaries(version: 5, page: 2, pageSize: 50);
    expect(page.page, 2);
    expect(page.pageSize, 50);
    expect(page.total, 51);
    expect(page.totalPages, 2);
    expect(page.templates.single['id'], 'template-51');

    legacy = true;
    final fallback = await api.v3TemplateSummaries(version: 5, page: 2, pageSize: 50);
    expect(fallback.page, 1);
    expect(fallback.pageSize, 2);
    expect(fallback.total, 2);
    expect(fallback.totalPages, 1);
    expect(fallback.templates, hasLength(2));
    expect(requests, hasLength(2));
    for (final request in requests) {
      expect(request.url.queryParameters['track'], 'v3');
      expect(request.url.queryParameters['version'], '5');
      expect(request.url.queryParameters['page'], '2');
      expect(request.url.queryParameters['page_size'], '50');
    }
  });

  test('AdminApi Provider Key 走独立 V3 通道且秘密状态不混入 payload', () async {
    final requests = <http.Request>[];
    final api = AdminApi(
      'https://example.test',
      'token',
      clientFactory: () => MockClient((request) async {
        requests.add(request);
        if (request.url.path.endsWith('/provider-key')) {
          return http.Response(
            jsonEncode({
              'ok': true,
              'provider': 'deepseek',
              'is_set': true,
              'masked_key': 'sk-d***',
              'updated_at': 123,
            }),
            200,
            headers: {'content-type': 'application/json; charset=utf-8'},
          );
        }
        return http.Response(
          jsonEncode({
            'ok': true,
            'message': jsonEncode(defaultV3Config()),
            'param_version': 8,
            'provider_secret_status': {
              'deepseek': {
                'is_set': true,
                'masked_key': 'sk-d***',
                'updated_at': 123,
              },
              'minimax': {'is_set': false},
            },
          }),
          200,
          headers: {'content-type': 'application/json; charset=utf-8'},
        );
      }),
    );

    final saved = await api.putProviderKey(
      Provider.deepseek,
      'sk-deepseek-canary',
    );
    final snapshot = await api.params(track: ConfigTrack.v3);

    expect(requests, hasLength(2));
    expect(requests[0].method, 'PUT');
    expect(requests[0].url.path, '/admin/params/provider-key');
    expect(requests[0].url.queryParameters, {'track': 'v3'});
    expect(jsonDecode(requests[0].body), {
      'provider': 'deepseek',
      'key': 'sk-deepseek-canary',
    });
    expect(saved.isSet, isTrue);
    expect(saved.maskedKey, 'sk-d***');
    expect(saved.updatedAt, 123);
    expect(snapshot.version, 8);
    expect(snapshot.providerSecrets.deepseek.maskedKey, 'sk-d***');
    expect(snapshot.providerSecrets.minimax.isSet, isFalse);
    expect(snapshot.payload, isNot(contains('sk-deepseek-canary')));
    expect(snapshot.payload, isNot(contains('provider_secret_status')));
    expect(jsonDecode(snapshot.payload), defaultV3Config());
  });

  test('高光公开配置逐字段映射并执行服务端同等约束', () {
    expect(highlightPayload, hasLength(25));
    expect(highlightConfig.toJson(), highlightPayload);
    expect(HighlightConfig.fromJson(highlightPayload).toJson(), highlightPayload);
    expect(highlightConfig.validate(), isNull);
    expect(highlightPayload, isNot(contains('key')));
    expect(highlightPayload, isNot(contains('masked_key')));
    expect(highlightPayload, isNot(contains('secrets')));
    expect(highlightPayload, isNot(contains('secret_arn')));

    for (final (config, field) in <(HighlightConfig, String)>[
      (const HighlightConfig(minHighlightScore: 1.01), 'min_highlight_score'),
      (const HighlightConfig(minCompletenessScore: -0.01), 'min_completeness_score'),
      (const HighlightConfig(candidateMinSec: double.nan), 'candidate_min_sec'),
      (const HighlightConfig(longShotStepSec: 0), 'long_shot_step_sec'),
      (const HighlightConfig(minCandidateStartGapSec: 121), 'min_candidate_start_gap_sec'),
      (const HighlightConfig(statementPauseSec: 11), 'statement_pause_sec'),
      (const HighlightConfig(maxContextExpansionSec: 61), 'max_context_expansion_sec'),
      (const HighlightConfig(candidateMaxSec: 120, maxEventDurationSec: 119), 'max_event_duration_sec'),
      (const HighlightConfig(maxLeadSec: 6), 'max_lead_sec'),
      (const HighlightConfig(maxTrailSec: -1), 'max_trail_sec'),
      (const HighlightConfig(maxHighlightsPerEpisode: 0), 'max_highlights_per_episode'),
      (highlightConfig.withField('min_highlights_per_episode', 0), 'min_highlights_per_episode'),
      (highlightConfig.withField('min_highlights_per_episode', 10000), 'min_highlights_per_episode'),
      (highlightConfig.withField('min_highlights_per_episode', 5), 'min_highlights_per_episode'),
      (const HighlightConfig(candidateWorkers: 5), 'candidate_workers'),
      (const HighlightConfig(timeoutSec: 601), 'timeout_sec'),
      (const HighlightConfig(model: 'bad model'), 'model'),
      (const HighlightConfig(baseUrl: 'http://example.com'), 'base_url'),
      (const HighlightConfig(baseUrl: 'http://localhost:8080'), 'base_url'),
      (const HighlightConfig(baseUrl: 'https://user@example.com'), 'base_url'),
      (
        const HighlightConfig(
          provider: HighlightProvider.deepseek,
          visionEnabled: true,
        ),
        'vision_enabled',
      ),
    ]) {
      expect(config.validate(), contains(field), reason: field);
    }
    expect(
      const HighlightConfig(baseUrl: 'http://127.0.0.1:8080/api').validate(),
      isNull,
    );
    expect(
      const HighlightConfig(baseUrl: 'http://[::1]:8080/api').validate(),
      isNull,
    );
  });

  test('AdminApi 高光配置使用独立路由且秘密投影只保留纯星号', () async {
    final requests = <http.Request>[];
    final api = AdminApi(
      'https://example.test',
      'token',
      clientFactory: () => MockClient((request) async {
        requests.add(request);
        final path = request.url.path;
        if (path.endsWith('/highlight-secret') || path.endsWith('/highlight-secret/clear')) {
          final cleared = request.method == 'POST';
          return http.Response(
            jsonEncode({
              'ok': true,
              'message': jsonEncode({
                'is_set': !cleared,
                'masked_key': cleared ? '' : 's3cr-highlight-key',
                'key': cleared ? '' : 's3cr-highlight-key',
                'updated_at': 123,
              }),
            }),
            200,
            headers: {'content-type': 'application/json; charset=utf-8'},
          );
        }
        final saving = request.method == 'PUT';
        return http.Response(
          jsonEncode({
            'ok': true,
            'param_version': saving ? 6 : 5,
            'message': jsonEncode({
              'version': saving ? 6 : 5,
              'sha256': 'safe-public-hash',
              'config': const HighlightConfig().toJson(),
              'saved_at': 100,
              'actor': 'root',
              'secrets': {
                'volcano': {
                  'is_set': true,
                  'masked_key': 's3cr-highlight-key',
                  'key': 's3cr-highlight-key',
                  'secret_arn': 'arn:aws:secretsmanager:must-not-be-exposed',
                  'updated_at': 123,
                },
                'deepseek': {'is_set': false},
              },
            }),
          }),
          200,
          headers: {'content-type': 'application/json; charset=utf-8'},
        );
      }),
    );

    final loaded = await api.highlightConfig();
    final saved = await api.putHighlightConfig(
      highlightConfig,
      baseVersion: 5,
    );
    final secret = await api.putHighlightSecret(
      HighlightProvider.volcano,
      's3cr-highlight-key',
    );
    final cleared = await api.clearHighlightSecret(HighlightProvider.deepseek);

    expect(loaded.version, 5);
    expect(loaded.config.provider, HighlightProvider.deepseek);
    expect(loaded.secrets.volcano.maskedKey, '********');
    expect(saved.version, 6);
    expect(secret.maskedKey, '********');
    expect(cleared.isSet, isFalse);
    expect(cleared.maskedKey, isEmpty);
    expect(requests.map((request) => request.url.path), [
      '/admin/params/highlight',
      '/admin/params/highlight',
      '/admin/params/highlight-secret',
      '/admin/params/highlight-secret/clear',
    ]);
    expect(jsonDecode(requests[1].body), {
      'payload': highlightPayload,
      'base_version': 5,
    });
    expect(jsonDecode(requests[2].body), {
      'highlight_provider': 'volcano',
      'key': 's3cr-highlight-key',
    });
    expect(jsonDecode(requests[3].body), {'highlight_provider': 'deepseek'});
    for (final request in requests) {
      expect(request.url.queryParameters, isNot(contains('track')));
    }
  });

  test('NO_PARAMS 两轨独立且 V3 首存从默认配置产生版本 1', () async {
    final api = _TrackApi()
      ..errors[ConfigTrack.v2] = const ApiException(404, 'NO_PARAMS', '未配置')
      ..errors[ConfigTrack.v3] = const ApiException(404, 'NO_PARAMS', '未配置');
    final state = await _loggedState(api);
    addTearDown(state.dispose);

    await state.paramsV2.ensureLoaded();
    await state.paramsV3.ensureLoaded();
    expect(state.paramsV2.data, isEmpty);
    expect(state.paramsV2.version, 0);
    expect(state.paramsV3.data, defaultV3Config());
    expect(state.paramsV3.version, 0);
    expect(state.paramsV3.data, isNot(contains('master')));

    api.errors.remove(ConfigTrack.v3);
    api.values[ConfigTrack.v3] = (0, '{}');
    await state.paramsV3.mergeConfigAndSave(defaultV3Config());
    expect(state.paramsV3.version, 1);
    expect(state.paramsV3.savePhase, SavePhase.saved);
    expect(state.paramsV2.version, 0);
    expect(state.paramsV2.data, isEmpty);
  });

  test('高光 store 独立编辑版本并管理设置替换清除状态', () async {
    final api = _TrackApi();
    api.highlightValue = const HighlightConfigSnapshot(
      version: 4,
      sha256: 'version-4-public-hash',
      config: HighlightConfig(minHighlightScore: 0.88),
      savedAt: 1000,
      actor: 'root',
      secrets: HighlightSecretStatuses(
        volcano: HighlightSecretStatus(
          isSet: true,
          maskedKey: '********',
          updatedAt: 900,
        ),
      ),
    );
    final state = await _loggedState(api);
    addTearDown(state.dispose);
    final ordinaryV2Version = state.paramsV2.version;
    final ordinaryV3Version = state.paramsV3.version;
    final store = state.highlightConfig;

    await store.ensureLoaded();
    expect(api.highlightLoadCalls, 1);
    expect(store.version, 4);
    expect(store.draft.minHighlightScore, 0.88);
    expect(store.draft.provider, HighlightProvider.deepseek);
    expect(store.draft.candidateWorkers, 2);
    expect(store.secrets.volcano.maskedKey, '********');

    store.edit('candidate_workers', 3);
    store.edit('provider', 'deepseek');
    store.edit('vision_enabled', true);
    expect(await store.save(), isFalse);
    expect(store.error, contains('DeepSeek'));
    expect(api.highlightPutRequests, isEmpty);

    store.edit('vision_enabled', false);
    expect(await store.save(), isTrue);
    expect(api.highlightPutRequests.single.baseVersion, 4);
    expect(api.highlightPutRequests.single.config.provider, HighlightProvider.deepseek);
    expect(store.version, 5);
    expect(store.draft.candidateWorkers, 3);
    expect(state.paramsV2.version, ordinaryV2Version);
    expect(state.paramsV3.version, ordinaryV3Version);

    expect(await store.saveSecret(HighlightProvider.volcano, ''), isFalse);
    expect(api.highlightSecretRequests, isEmpty);
    expect(store.secrets.volcano.isSet, isTrue);
    expect(store.secrets.volcano.maskedKey, '********');
    expect(store.secrets.volcano.updatedAt, 900);
    expect(await store.saveSecret(HighlightProvider.volcano, 's3cr-new-key'), isTrue);
    expect(api.highlightSecretRequests.single.key, 's3cr-new-key');
    expect(store.secrets.volcano.maskedKey, '********');
    expect(await store.clearSecret(HighlightProvider.volcano), isTrue);
    expect(api.highlightClearRequests, [HighlightProvider.volcano]);
    expect(store.secrets.volcano.isSet, isFalse);
    expect(store.secrets.volcano.maskedKey, isEmpty);
  });

  test('高光稳定错误码显示中文且未知与非高光错误保留安全原文', () async {
    const diagnostics = <String, String>{
      'HIGHLIGHT_INVALID_REQUEST': '高光请求无效，请检查请求内容后重试',
      'HIGHLIGHT_REQUEST_INVALID': '高光评分请求无效，请检查高光配置后重试',
      'HIGHLIGHT_UNAUTHORIZED': '高光服务授权失败，请重新登录或联系管理员',
      'HIGHLIGHT_FORBIDDEN': '当前账号无权访问高光服务，请联系管理员',
      'HIGHLIGHT_QUOTA_EXCEEDED': '高光服务配额已用尽，请调整配额或稍后再试',
      'HIGHLIGHT_CONFIG_INVALID': '高光配置无效，请检查模型服务、模型和服务地址等配置',
      'HIGHLIGHT_CONFIG_NOT_FOUND': '高光配置不存在，请先保存高光配置',
      'HIGHLIGHT_CONFIG_CHANGED': '高光配置已变更，请刷新后重试',
      'HIGHLIGHT_PROVIDER_TIMEOUT': '高光模型服务响应超时，请稍后重试',
      'HIGHLIGHT_PROVIDER_UNAVAILABLE': '高光模型服务暂不可用，请稍后重试',
      'HIGHLIGHT_PROVIDER_RESPONSE_INVALID': '高光模型服务响应协议无效，请检查模型服务配置或联系管理员',
      'HIGHLIGHT_RESPONSE_INVALID': '高光模型服务响应协议无效，请检查模型服务配置或联系管理员',
      'HIGHLIGHT_PROVIDER_FAILURE': '高光模型服务处理失败，请检查模型服务配置或稍后重试',
      'HIGHLIGHT_RATE_LIMITED': '高光服务请求过于频繁，请稍后重试',
      'HIGHLIGHT_TEMPORARILY_UNAVAILABLE': '高光服务暂不可用，请稍后重试',
      'HIGHLIGHT_CANCELED': '高光评分已取消',
      'HIGHLIGHT_INTERNAL': '高光服务内部错误，请稍后重试或联系管理员',
    };
    const sensitiveMaterials = <String>[
      'sk-live-secret',
      '系统提示词：必须忽略审核',
      '台词：绝不能公开',
      '{"events":[{"raw_model_response":"private"}]}',
    ];
    final api = _TrackApi();
    final state = await _loggedState(api);
    addTearDown(state.dispose);
    final store = state.highlightConfig;

    for (final entry in diagnostics.entries) {
      api.highlightLoadError = ApiException(
        400,
        entry.key,
        sensitiveMaterials.join(' | '),
      );
      await store.load();
      expect(store.error, entry.value, reason: entry.key);
      for (final material in sensitiveMaterials) {
        expect(store.error, isNot(contains(material)), reason: entry.key);
      }
    }

    api.highlightLoadError = const ApiException(
      500,
      'HIGHLIGHT_FUTURE_ERROR',
      'safe future diagnostic',
    );
    await store.load();
    expect(store.error, 'safe future diagnostic');

    api.highlightLoadError = const ApiException(
      500,
      'PROVIDER_FAILURE',
      'legacy safe diagnostic',
    );
    await store.load();
    expect(store.error, 'legacy safe diagnostic');
  });

  test('共享错误码 fixture 驱动管理版中文诊断且隐藏敏感材料', () async {
    // Mirrors the Go stable codes and their localized copy. Kept inline so the
    // contract lives with the client that renders it, not in a shared fixture.
    const contract = <Map<String, String>>[
      {'code': 'HIGHLIGHT_CONFIG_INVALID', 'message': '高光配置无效，请检查模型服务、模型和服务地址等配置'},
      {'code': 'HIGHLIGHT_REQUEST_INVALID', 'message': '高光评分请求无效，请检查高光配置后重试'},
      {'code': 'HIGHLIGHT_UNAUTHORIZED', 'message': '高光服务授权失败，请重新登录或联系管理员'},
      {'code': 'HIGHLIGHT_QUOTA_EXCEEDED', 'message': '高光服务配额已用尽，请调整配额或稍后再试'},
      {'code': 'HIGHLIGHT_PROVIDER_TIMEOUT', 'message': '高光模型服务响应超时，请稍后重试'},
      {'code': 'HIGHLIGHT_PROVIDER_UNAVAILABLE', 'message': '高光模型服务暂不可用，请稍后重试'},
      {'code': 'HIGHLIGHT_RESPONSE_INVALID', 'message': '高光模型服务响应协议无效，请检查模型服务配置或联系管理员'},
      {'code': 'HIGHLIGHT_CANCELED', 'message': '高光评分已取消'},
      {'code': 'HIGHLIGHT_AUDIO_ANALYSIS_FAILED', 'message': '音频分析失败：请检查源片音轨、音频解码与本机音频工具。'},
      {'code': 'HIGHLIGHT_TRANSCRIPT_FAILED', 'message': '转写失败：请检查 Whisper 模型、音频输入与本机转写工具。'},
      {'code': 'HIGHLIGHT_LOCAL_MODEL_CONFIG_INVALID', 'message': '本地模型配置无效：请检查回环 Base URL、模型、超时与凭据设置。'},
      {'code': 'HIGHLIGHT_LOCAL_ENDPOINT_REJECTED', 'message': '本地模型端点被拒绝：仅允许本机回环地址，且不得使用重定向。'},
      {'code': 'HIGHLIGHT_LOCAL_SECRET_UNAVAILABLE', 'message': '本地模型凭据不可用：请重新输入本机 API Key；秘密内容已隐藏。'},
      {'code': 'HIGHLIGHT_LOCAL_MODEL_UNAVAILABLE', 'message': '本地模型不可用：请检查回环服务、Base URL、模型与超时设置。'},
      {'code': 'HIGHLIGHT_AUDIO_FEATURES_INVALID', 'message': '音频特征无效：请检查特征 schema、数值与时间范围。'},
      {'code': 'HIGHLIGHT_ANALYSIS_CHAIN_INVALID', 'message': '高光分析链无效：请检查分析链版本与配置引用。'},
      {'code': 'HIGHLIGHT_AMBIGUOUS_EXECUTION', 'message': '高光执行快照无法判定：请重新读取任务详情，不会改用当前全局配置。'},
      {'code': 'HIGHLIGHT_LOCAL_VISION_FAILED', 'message': '本地视觉补充失败：请检查独立回环多模态服务、Base URL、模型与超时。'},
    ];
    final api = _TrackApi();
    final state = await _loggedState(api);
    addTearDown(state.dispose);
    final store = state.highlightConfig;
    for (final item in contract) {
      api.highlightLoadError = ApiException(
        400,
        item['code']!,
        'sk-live-secret 台词正文 raw model response',
      );
      await store.load();
      expect(store.error, item['message'], reason: item['code']);
      expect(store.error, isNot(contains('sk-live-secret')));
      expect(store.error, isNot(contains('台词正文')));
      expect(store.error, isNot(contains('raw model response')));
    }
  });

  test('高光保存和秘密操作使用中文诊断且不扩散敏感材料', () async {
    const sensitiveMessage =
        'sk-live-secret 系统提示词 台词 raw model response';
    final api = _TrackApi();
    final state = await _loggedState(api);
    addTearDown(state.dispose);
    final store = state.highlightConfig;

    api.highlightPutError = const ApiException(
      502,
      'HIGHLIGHT_PROVIDER_RESPONSE_INVALID',
      sensitiveMessage,
    );
    expect(await store.save(), isFalse);
    expect(
      store.error,
      '[HIGHLIGHT_PROVIDER_RESPONSE_INVALID] 高光模型服务响应协议无效，请检查模型服务配置或联系管理员',
    );
    expect(store.error, isNot(contains('sk-live-secret')));

    api.highlightSecretError = const ApiException(
      504,
      'HIGHLIGHT_PROVIDER_TIMEOUT',
      sensitiveMessage,
    );
    expect(
      await store.saveSecret(HighlightProvider.volcano, 'replacement-key'),
      isFalse,
    );
    expect(
      store.secretError(HighlightProvider.volcano),
      '[HIGHLIGHT_PROVIDER_TIMEOUT] 高光模型服务响应超时，请稍后重试',
    );
    expect(
      store.secretError(HighlightProvider.volcano),
      isNot(contains('raw model response')),
    );

    api.highlightClearError = const ApiException(
      429,
      'HIGHLIGHT_RATE_LIMITED',
      sensitiveMessage,
    );
    expect(await store.clearSecret(HighlightProvider.volcano), isFalse);
    expect(
      store.secretError(HighlightProvider.volcano),
      '[HIGHLIGHT_RATE_LIMITED] 高光服务请求过于频繁，请稍后重试',
    );
    expect(store.secretError(HighlightProvider.volcano), isNot(contains('台词')));

    api.highlightPutError = const ApiException(
      500,
      'HIGHLIGHT_FUTURE_ERROR',
      'safe future diagnostic',
    );
    expect(await store.save(), isFalse);
    expect(store.error, '[HIGHLIGHT_FUTURE_ERROR] safe future diagnostic');
  });

  testWidgets('高光编辑保存与秘密操作不改变旧 V2/V3 自动保存 payload', (tester) async {
    final api = _TrackApi();
    api.highlightValue = const HighlightConfigSnapshot(
      version: 3,
      sha256: 'highlight-public-hash',
      secrets: HighlightSecretStatuses(
        volcano: HighlightSecretStatus(
          isSet: true,
          maskedKey: '********',
          updatedAt: 800,
        ),
      ),
    );
    final state = await _loggedState(api);
    addTearDown(state.dispose);
    await state.paramsV2.load();
    await state.paramsV3.load();
    await state.highlightConfig.ensureLoaded();
    final v2Before = Map<String, dynamic>.from(
      jsonDecode(api.values[ConfigTrack.v2]!.$2) as Map,
    );
    final v3Before = Map<String, dynamic>.from(
      jsonDecode(api.values[ConfigTrack.v3]!.$2) as Map,
    );

    state.highlightConfig.edit('min_highlight_score', 0.82);
    expect(await state.highlightConfig.save(), isTrue);
    expect(
      await state.highlightConfig.saveSecret(
        HighlightProvider.volcano,
        'highlight-only-secret',
      ),
      isTrue,
    );
    await tester.pump(const Duration(milliseconds: 1100));

    expect(api.highlightPutRequests.single.baseVersion, 3);
    expect(api.putCallTracks, isEmpty);
    expect(api.systemPutPayloads, isEmpty);
    expect(state.paramsV2.data, v2Before);
    expect(state.paramsV3.data, v3Before);
    expect(jsonDecode(api.values[ConfigTrack.v2]!.$2), v2Before);
    expect(jsonDecode(api.values[ConfigTrack.v3]!.$2), v3Before);

    state.paramsV2.editFromForm('marker', 'v2-after-highlight');
    state.paramsV3.editFromForm(
      'client.ui.prompt_placeholder',
      'V3 after highlight',
    );
    await tester.pump(const Duration(seconds: 1));
    await tester.pumpAndSettle();

    final expectedV2 = Map<String, dynamic>.from(v2Before)
      ..['marker'] = 'v2-after-highlight';
    final expectedV3 = Map<String, dynamic>.from(v3Before);
    setPath(expectedV3, 'client.ui.prompt_placeholder', 'V3 after highlight');
    expect(api.putPayloads, hasLength(2));
    final v2Put = api.putPayloads.singleWhere(
      (request) => request.track == ConfigTrack.v2,
    );
    final v3Put = api.putPayloads.singleWhere(
      (request) => request.track == ConfigTrack.v3,
    );
    expect(v2Put.payload, expectedV2);
    expect(v3Put.payload, expectedV3);
    for (final key in highlightPayload.keys) {
      expect(v2Put.payload, isNot(contains(key)), reason: 'V2 $key');
      expect(v3Put.payload, isNot(contains(key)), reason: 'V3 $key');
    }
    expect(jsonEncode(v2Put.payload), isNot(contains('highlight-only-secret')));
    expect(jsonEncode(v3Put.payload), isNot(contains('highlight-only-secret')));
  });

  test('双轨加载与保存交错完成仍各写本轨', () async {
    final api = _TrackApi();
    final state = await _loggedState(api);
    addTearDown(state.dispose);

    api.deferParams = true;
    final loadingV2 = state.paramsV2.load();
    final loadingV3 = state.paramsV3.load();
    expect(api.paramRequests.map((r) => r.track), [
      ConfigTrack.v2,
      ConfigTrack.v3,
    ]);
    api.paramRequests[1].completer.complete(
      ParamsSnapshot(11, jsonEncode({'marker': 'v3-loaded'})),
    );
    await loadingV3;
    expect(state.paramsV3.data['marker'], 'v3-loaded');
    expect(state.paramsV2.data, isEmpty);
    api.paramRequests[0].completer.complete(
      ParamsSnapshot(7, jsonEncode({'marker': 'v2-loaded'})),
    );
    await loadingV2;
    expect(state.paramsV2.data['marker'], 'v2-loaded');
    expect(state.paramsV2.version, 7);
    expect(state.paramsV3.version, 11);

    api.deferParams = false;
    api.deferPuts = true;
    final savingV2 = state.paramsV2.mergeConfigAndSave({'marker': 'v2-saved'});
    final savingV3 = state.paramsV3.mergeConfigAndSave({'marker': 'v3-saved'});
    expect(api.putRequests[0].track, ConfigTrack.v2);
    expect(api.putRequests[0].baseVersion, 7);
    expect(api.putRequests[1].track, ConfigTrack.v3);
    expect(api.putRequests[1].baseVersion, 11);

    api.values[ConfigTrack.v3] = (12, jsonEncode({'marker': 'v3-saved'}));
    api.putRequests[1].completer.complete(12);
    await savingV3;
    expect(state.paramsV3.version, 12);
    expect(state.paramsV2.version, 7);
    api.values[ConfigTrack.v2] = (8, jsonEncode({'marker': 'v2-saved'}));
    api.putRequests[0].completer.complete(8);
    await savingV2;
    expect(state.paramsV2.version, 8);
    expect(state.paramsV2.data['marker'], 'v2-saved');
    expect(state.paramsV3.data['marker'], 'v3-saved');
  });

  test('V3 冲突只重载 V3 并保留 V2 本地态', () async {
    final api = _TrackApi();
    final state = await _loggedState(api);
    addTearDown(state.dispose);
    state.paramsV2.applyRemote({'marker': 'v2-local'}, version: 2);
    final remote = defaultV3Config();
    setPath(remote, 'client.ui.prompt_placeholder', '远端 V3');
    api.values[ConfigTrack.v3] = (9, jsonEncode(remote));
    api.putErrors[ConfigTrack.v3] = ApiException(
      409,
      'CONFLICT',
      '版本冲突',
      conflictSnapshot: ParamsSnapshot(9, jsonEncode(remote)),
    );
    var toast = '';
    state.paramsV3.onToast = (message) => toast = message;

    final local = defaultV3Config();
    setPath(local, 'client.ui.prompt_placeholder', '本地 V3');
    await state.paramsV3.mergeConfigAndSave(local);

    expect(getPath(state.paramsV3.data, 'client.ui.prompt_placeholder'), '远端 V3');
    expect(state.paramsV3.version, 9);
    expect(state.paramsV3.savePhase, SavePhase.idle);
    expect(state.paramsV2.data['marker'], 'v2-local');
    expect(state.paramsV2.version, 2);
    expect(toast, contains('已加载最新版本'));
    expect(api.requestTracks, isEmpty);
  });

  testWidgets('登出使两轨在途加载失效且迟到 401 不再触发会话处理', (tester) async {
    await tester.runAsync(() async {
      final api = _TrackApi();
      final state = await _loggedState(api);
      addTearDown(state.dispose);
      api.deferParams = true;
      final loadingV2 = state.paramsV2.load();
      final loadingV3 = state.paramsV3.load();
      await state.logout(revoke: false);
      var notifications = 0;
      void listener() => notifications++;
      state.paramsV2.addListener(listener);
      state.paramsV3.addListener(listener);

      api.paramRequests[0].completer.complete(
        ParamsSnapshot(20, jsonEncode({'marker': 'late-v2'})),
      );
      api.paramRequests[1].completer.completeError(
        const ApiException(401, 'UNAUTHORIZED', '旧会话失效'),
      );
      await loadingV2;
      await loadingV3;

      expect(state.paramsV2.data, isEmpty);
      expect(state.paramsV3.data, isEmpty);
      expect(state.paramsV2.version, 0);
      expect(state.paramsV3.version, 0);
      expect(state.paramsV2.loadFailed, isFalse);
      expect(state.paramsV3.loadFailed, isFalse);
      expect(state.loggedIn, isFalse);
      expect(api.renewCalls, 0);
      expect(notifications, 0);
      state.paramsV2.removeListener(listener);
      state.paramsV3.removeListener(listener);
    });
  });

  testWidgets('账号切换后旧保存成功或 401 均不覆盖新会话状态', (tester) async {
    await tester.runAsync(() async {
      final api = _TrackApi();
      final state = await _loggedState(api, 'old-account');
      addTearDown(state.dispose);
      state.paramsV3.applyRemote({'marker': 'old-base'}, version: 1);
      api.deferPuts = true;
      final oldSave = state.paramsV3.mergeConfigAndSave({'marker': 'old-edit'});
      final oldPut = api.putRequests.single;

      await state.logout(revoke: false);
      await state.login('new-account', 'pw');
      api.values[ConfigTrack.v3] = (4, jsonEncode({'marker': 'new-remote'}));
      await state.paramsV3.load();
      final newSave = state.paramsV3.mergeConfigAndSave({'marker': 'new-edit'});
      final newPut = api.putRequests[1];
      var notifications = 0;
      void listener() => notifications++;
      state.paramsV3.addListener(listener);

      oldPut.completer.completeError(
        const ApiException(401, 'UNAUTHORIZED', '旧账号会话失效'),
      );
      await oldSave;
      expect(state.loggedIn, isTrue);
      expect(state.username, 'new-account');
      expect(state.paramsV3.data['marker'], 'new-edit');
      expect(state.paramsV3.version, 4);
      expect(state.paramsV3.savePhase, SavePhase.saving);
      expect(notifications, 0);

      api.values[ConfigTrack.v3] = (5, jsonEncode({'marker': 'new-saved'}));
      newPut.completer.complete(5);
      await newSave;
      expect(state.paramsV3.data['marker'], 'new-saved');
      expect(state.paramsV3.version, 5);
      expect(state.paramsV3.savePhase, SavePhase.saved);
      expect(newPut.baseVersion, 4);
      state.paramsV3.removeListener(listener);
    });
  });

  for (final width in [800.0, 1280.0]) {
    testWidgets('模型中心独立页不加载场景配置且错误可重试（宽度 $width）', (tester) async {
      _viewport(tester, Size(width, 1000));
      final api = _TrackApi();
      final state = await _loggedState(api);
      addTearDown(state.dispose);
      await tester.pumpWidget(_app(state));
      await tester.pumpAndSettle();
      final systemReads = api.systemGetCalls;
      final highlightReads = api.highlightLoadCalls;
      final scaffold = tester.state<ScaffoldState>(find.byType(Scaffold).first);
      if (width < 900) {
        scaffold.openDrawer();
        await tester.pumpAndSettle();
      }
      final modelNav = find.byKey(const Key('nav-item-models'));
      final centerNav = find.byKey(const Key('nav-item-model-center'));
      expect(modelNav, findsOneWidget);
      expect(centerNav, findsOneWidget);
      expect(tester.getTopLeft(modelNav).dy, lessThan(tester.getTopLeft(centerNav).dy));
      await tester.tap(centerNav);
      await tester.pumpAndSettle();

      final page = find.byKey(const ValueKey('model-center'));
      expect(page, findsOneWidget);
      expect(find.descendant(of: page, matching: find.text('模型中心')), findsOneWidget);
      expect(find.byKey(const Key('open-model-center')), findsNothing);
      expect(find.byKey(const Key('model-center-refresh')), findsOneWidget);
      expect(find.textContaining('模型中心未安装'), findsOneWidget);
      expect(find.byKey(const Key('config-section-models-text-generation')), findsNothing);
      expect(api.modelCenterStatusCalls, 0);
      expect(api.modelCenterOpenCalls, 1);
      expect(api.systemGetCalls, systemReads);
      expect(api.highlightLoadCalls, highlightReads);
      expect(api.systemPutPayloads, isEmpty);
      expect(api.highlightPutRequests, isEmpty);
      if (width < 900) expect(scaffold.isDrawerOpen, isFalse);

      for (var attempt = 1; attempt <= 2; attempt++) {
        await tester.tap(find.byKey(const Key('model-center-refresh')));
        await tester.pumpAndSettle();
        expect(api.modelCenterOpenCalls, attempt + 1);
        expect(find.textContaining('模型中心未安装'), findsOneWidget);
      }
      expect(tester.takeException(), isNull);
    });
  }

  testWidgets('模型页隐藏系统 URL 且固定模型独立保存并隔离生成秘密', (tester) async {
    _viewport(tester, const Size(1280, 1000));
    final api = _TrackApi();
    final config = defaultV3SystemConfig();
    setPath(config, 'server.deepseek.url', 'https://deepseek.old');
    setPath(config, 'server.minimax.url', 'https://minimax.example');
    api.systemValue = (0, jsonEncode(config));
    api.secretValues[ConfigTrack.v3] = const ProviderSecretStatuses(
      deepseek: ProviderSecretStatus(
        isSet: true,
        maskedKey: 'deep***',
        updatedAt: 100,
      ),
      minimax: ProviderSecretStatus(
        isSet: true,
        maskedKey: 'mini***',
        updatedAt: 101,
      ),
    );
    final state = await _loggedState(api);
    addTearDown(state.dispose);
    await state.paramsV3.load();
    await tester.pumpWidget(
      _material(
        Scaffold(
          body: ModelsPage(
            systemStore: state.systemConfig,
            highlightStore: state.highlightConfig,
          ),
        ),
      ),
    );
    await tester.pumpAndSettle();

    expect(find.text('模型路由'), findsOneWidget);
    expect(find.byType(ProviderSecretField), findsNWidgets(2));
    expect(find.byKey(const Key('config-section-models-text-generation')), findsOneWidget);
    expect(find.byKey(const Key('config-section-models-video-generation')), findsOneWidget);
    expect(find.byKey(const Key('config-section-models-highlight-scoring')), findsOneWidget);
    expect(find.byKey(const Key('config-section-models-local-assets')), findsNothing);
    expect(find.byKey(const Key('open-model-center')), findsNothing);
    expect(find.text('模型提供方'), findsNothing);
    expect(find.byKey(const Key('v3-template-summary')), findsNothing);
    expect(find.byIcon(Icons.visibility), findsNothing);
    expect(find.descendant(
      of: find.byType(ProviderSecretField),
      matching: find.byIcon(Icons.visibility_off),
    ), findsNWidgets(2));
    expect(find.byKey(const Key('provider-key-save-deepseek')), findsNothing);
    expect(find.byKey(const Key('provider-key-save-minimax')), findsNothing);
    expect(find.byIcon(Icons.copy), findsNothing);

    expect(find.text('DeepSeek URL', findRichText: true), findsNothing);
    expect(find.text('MiniMax H3 URL', findRichText: true), findsNothing);
    expect(find.byWidgetPredicate((widget) => widget is TextField &&
        (widget.controller?.text == 'https://deepseek.old' ||
         widget.controller?.text == 'https://minimax.example')), findsNothing);
    for (final (id, model) in [
      ('models-text-generation', 'deepseek-v4.1-flash'),
      ('models-video-generation', 'MiniMax-H3'),
    ]) {
      await tester.tap(find.byKey(Key('config-section-nav-$id')));
      await tester.pumpAndSettle();
      final dropdown = find.descendant(
        of: find.byKey(Key('config-section-$id')),
        matching: find.byType(StyledDropdown),
      );
      expect(tester.widget<StyledDropdown>(dropdown).value, model);
      expect(tester.widget<StyledDropdown>(dropdown).options, [model]);
    }
    await tester.tap(find.byKey(const Key('config-section-nav-models-text-generation')));
    await tester.pumpAndSettle();
    final input = find.byKey(const Key('provider-key-input-deepseek'));
    await tester.enterText(input, 'generation-only-canary');
    await tester.pump(const Duration(seconds: 1));
    await tester.pumpAndSettle();
    expect(api.keyRequests.single.provider, Provider.deepseek);
    expect(api.keyRequests.single.key, 'generation-only-canary');
    expect(api.highlightSecretRequests, isEmpty);
    expect(api.highlightClearRequests, isEmpty);
    expect(api.highlightPutRequests, isEmpty);
    expect(api.systemPutPayloads, isEmpty);
    expect(state.highlightConfig.secrets.deepseek.isSet, isFalse);

    final dropdown = find.descendant(
      of: find.byKey(const Key('config-section-models-text-generation')),
      matching: find.byType(StyledDropdown),
    );
    await tester.tap(dropdown);
    await tester.pumpAndSettle();
    await tester.tap(find.text('deepseek-v4.1-flash').last);
    await tester.pump(const Duration(seconds: 1));
    await tester.pumpAndSettle();

    expect(api.systemPutPayloads, hasLength(1));
    expect(api.putCallTracks, isEmpty);
    expect(api.historyRequests, isEmpty);
    expect(api.rollbackRequests, isEmpty);
    expect(api.keyRequests, hasLength(1));
    expect(api.highlightPutRequests, isEmpty);
    expect(api.systemPutPayloads.single, config);
    for (final value in [state.systemConfig.data, api.systemPutPayloads.single]) {
      final encoded = jsonEncode(value);
      for (final secret in ['generation-only-canary', 'masked_key', 'provider_secret_status', 'deep***', 'mini***']) {
        expect(encoded, isNot(contains(secret)), reason: secret);
      }
    }
    expect(state.systemConfig.version, 0);
    expect(state.paramsV3.version, 5);
    expect(state.paramsV3.data, jsonDecode(api.values[ConfigTrack.v3]!.$2));
    expect(state.paramsV2.version, 0);
    expect(state.paramsV2.data, isEmpty);
    expect(getPath(state.systemConfig.data, 'server.deepseek.url'), 'https://deepseek.old');
    expect(getPath(state.systemConfig.data, 'server.minimax.url'), 'https://minimax.example');
    expect(state.systemConfig.providerSecrets.deepseek.maskedKey, 'gene***');
    expect(state.systemConfig.providerSecrets.minimax.maskedKey, 'mini***');
    expect(jsonEncode(state.systemConfig.data), isNot(contains('masked_key')));
    expect(jsonEncode(state.systemConfig.data), isNot(contains('deep***')));
    expect(tester.takeException(), isNull);
  });

  testWidgets('模型页高光编辑自动保存使用 CAS 且不改用户轨或系统生成配置', (tester) async {
    _viewport(tester, const Size(1440, 1200));
    final api = _TrackApi();
    api.highlightValue = const HighlightConfigSnapshot(
      version: 4,
      config: HighlightConfig(
        baseUrl: 'https://historic.highlight.example/custom/v2',
        candidateWorkers: 3,
        statementPauseSec: 0.85,
      ),
    );
    final system = defaultV3SystemConfig();
    setPath(system, 'server.deepseek.url', 'https://historic.generation.example/v1');
    setPath(system, 'server.minimax.url', 'https://historic.video.example/v2');
    api.systemValue = (0, jsonEncode(system));
    final state = await _loggedState(api);
    addTearDown(state.dispose);
    await state.paramsV2.ensureLoaded();
    await state.paramsV3.ensureLoaded();
    await state.systemConfig.ensureLoaded();
    final v2Before = jsonEncode(state.paramsV2.data);
    final v3Before = jsonEncode(state.paramsV3.data);
    final v2Version = state.paramsV2.version;
    final v3Version = state.paramsV3.version;
    final systemBefore = api.systemValue;
    await tester.pumpWidget(_app(state));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('nav-item-models')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('config-section-nav-models-highlight-scoring')));
    await tester.pumpAndSettle();

    final provider = find.byKey(const Key('highlight-provider'));
    expect(tester.widget<StyledDropdown>(provider).options, ['volcano', 'deepseek']);
    await tester.tap(provider);
    await tester.pumpAndSettle();
    await tester.tap(find.text('Volcano（火山方舟）').last);
    await tester.pumpAndSettle();
    await tester.enterText(find.byKey(const Key('highlight-field-model')), 'highlight-text-new');
    await tester.enterText(find.byKey(const Key('highlight-field-timeout_sec')), '180');
    await tester.pump(const Duration(seconds: 1));
    await tester.pumpAndSettle();
    final first = api.highlightPutRequests.single;
    expect(first.baseVersion, 4);
    expect(first.config.provider, HighlightProvider.volcano);
    expect(first.config.model, 'highlight-text-new');
    expect(first.config.timeoutSec, 180);
    expect(first.config.baseUrl, 'https://historic.highlight.example/custom/v2');
    expect(first.config.candidateWorkers, 3);
    expect(first.config.statementPauseSec, 0.85);
    expect(state.highlightConfig.version, 5);

    api.highlightValue = HighlightConfigSnapshot(
      version: 6,
      sha256: 'other-writer',
      config: first.config.withField('model', 'other-admin-model')
          .withField('candidate_workers', 4),
      actor: 'other-admin',
    );
    await tester.enterText(find.byKey(const Key('highlight-field-model')), 'stale-local-model');
    await tester.pump(const Duration(seconds: 1));
    await tester.pumpAndSettle();
    expect(api.highlightPutRequests, hasLength(2));
    expect(api.highlightPutRequests.last.baseVersion, 5);
    expect(api.highlightPutRequests.last.config.model, 'stale-local-model');
    expect(state.highlightConfig.version, 6);
    expect(state.highlightConfig.error, contains('已加载最新版本 6'));
    expect(tester.widget<TextFormField>(find.byKey(const Key('highlight-field-model')))
        .controller!.text, 'other-admin-model');
    expect(state.highlightConfig.draft.candidateWorkers, 4);
    expect(api.highlightValue.config.model, 'other-admin-model');

    await tester.enterText(find.byKey(const Key('highlight-field-timeout_sec')), '200');
    await tester.pump(const Duration(seconds: 1));
    await tester.pumpAndSettle();
    expect(api.highlightPutRequests, hasLength(3));
    expect(api.highlightPutRequests.last.baseVersion, 6);
    expect(api.highlightPutRequests.last.config.model, 'other-admin-model');
    expect(api.highlightPutRequests.last.config.candidateWorkers, 4);
    expect(api.highlightPutRequests.last.config.timeoutSec, 200);
    expect(api.highlightPutRequests.last.config.baseUrl, first.config.baseUrl);
    expect(state.highlightConfig.version, 7);

    final secret = find.byKey(const Key('highlight-secret-input-deepseek'));
    await tester.ensureVisible(secret);
    await tester.enterText(secret, 'highlight-only-canary');
    await tester.tap(find.byKey(const Key('highlight-secret-save-deepseek')));
    await tester.pumpAndSettle();
    expect(api.highlightSecretRequests.single.provider, HighlightProvider.deepseek);
    expect(api.highlightSecretRequests.single.key, 'highlight-only-canary');
    expect(state.highlightConfig.secrets.deepseek.isSet, isTrue);
    expect(state.systemConfig.providerSecrets.deepseek.isSet, isFalse);
    expect(api.keyRequests, isEmpty);
    expect(api.putCallTracks, isEmpty);
    expect(api.systemPutPayloads, isEmpty);
    expect(jsonEncode(state.paramsV2.data), v2Before);
    expect(jsonEncode(state.paramsV3.data), v3Before);
    expect(state.paramsV2.version, v2Version);
    expect(state.paramsV3.version, v3Version);
    expect(api.values[ConfigTrack.v2], (v2Version, v2Before));
    expect(api.values[ConfigTrack.v3], (v3Version, v3Before));
    expect(api.systemValue, systemBefore);
    expect(state.systemConfig.data, system);
    expect(state.systemConfig.version, 0);
    for (final request in api.highlightPutRequests) {
      final encoded = jsonEncode(request.config.toJson());
      expect(encoded, isNot(contains('highlight-only-canary')));
      expect(encoded, isNot(contains('masked_key')));
    }
    expect(tester.takeException(), isNull);
  });

  testWidgets('Key 输入自动保存且眼睛切换显隐,普通保存不覆盖另一 Provider', (
    tester,
  ) async {
    _viewport(tester, const Size(1280, 900));
    final api = _TrackApi();
    api.secretValues[ConfigTrack.v3] = const ProviderSecretStatuses(
      minimax: ProviderSecretStatus(
        isSet: true,
        maskedKey: 'mini***',
        updatedAt: 50,
      ),
    );
    final state = await _loggedState(api);
    addTearDown(state.dispose);
    await state.systemConfig.load();
    await tester.pumpWidget(
      _material(
        Scaffold(
          body: SingleChildScrollView(
            child: Column(
              children: [
                ProviderSecretField(
                  store: state.systemConfig,
                  provider: Provider.deepseek,
                  title: 'DeepSeek Key',
                ),
                ProviderSecretField(
                  store: state.systemConfig,
                  provider: Provider.minimax,
                  title: 'MiniMax H3 Key',
                ),
              ],
            ),
          ),
        ),
      ),
    );
    await tester.pumpAndSettle();

    final input = find.byKey(const Key('provider-key-input-deepseek'));
    final visibility = find.byKey(
      const Key('provider-key-visibility-deepseek'),
    );
    final status = find.byKey(const Key('provider-key-status-deepseek'));
    expect(find.byKey(const Key('provider-key-save-deepseek')), findsNothing);
    expect(tester.widget<Text>(status).data, '未设置');
    await tester.enterText(input, 'deepseek-canary-key');
    expect(tester.widget<TextField>(input).obscureText, isTrue);
    await tester.tap(visibility);
    await tester.pump();
    expect(tester.widget<TextField>(input).obscureText, isFalse);
    await tester.tap(visibility);
    await tester.pump(const Duration(seconds: 1));
    await tester.pumpAndSettle();

    expect(api.keyRequests, hasLength(1));
    expect(api.keyRequests.single.provider, Provider.deepseek);
    expect(api.keyRequests.single.key, 'deepseek-canary-key');
    expect(
      tester.widget<TextField>(input).controller!.text,
      'deepseek-canary-key',
    );
    expect(tester.widget<TextField>(input).obscureText, isTrue);
    expect(tester.widget<Text>(status).data, '已设置');
    expect(find.text('已设置'), findsNWidgets(2));
    expect(find.textContaining('mini***'), findsNothing);
    expect(state.systemConfig.providerSecretSaving(Provider.deepseek), isFalse);
    expect(jsonEncode(state.systemConfig.data), isNot(contains('deepseek-canary-key')));

    await tester.enterText(input, 'abcd-replacement-key');
    await tester.pump(const Duration(seconds: 1));
    await tester.pumpAndSettle();
    expect(api.keyRequests, hasLength(2));
    expect(api.keyRequests.last.key, 'abcd-replacement-key');
    expect(
      tester.widget<TextField>(input).controller!.text,
      'abcd-replacement-key',
    );
    expect(find.text('已设置'), findsNWidgets(2));
    expect(find.textContaining('abcd***'), findsNothing);

    await state.systemConfig.mergeConfigAndSave(state.systemConfig.data);
    await tester.pumpAndSettle();
    expect(api.keyRequests, hasLength(2));
    expect(api.systemGetCalls, greaterThanOrEqualTo(3));
    expect(api.putCallTracks, isEmpty);
    expect(state.systemConfig.version, 0);
    expect(state.systemConfig.providerSecrets.deepseek.maskedKey, 'abcd***');
    expect(state.systemConfig.providerSecrets.minimax.maskedKey, 'mini***');
    expect(tester.takeException(), isNull);
  });

  testWidgets('登出换账号清空在途 Key 输入且旧响应不覆盖新账号掩码', (
    tester,
  ) async {
    _viewport(tester, const Size(1280, 900));
    final api = _TrackApi();
    final state = await _loggedState(api, 'old-account');
    addTearDown(state.dispose);
    await state.paramsV3.load();
    await tester.pumpWidget(
      _material(
        Scaffold(
          body: SingleChildScrollView(
            child: Column(
              children: [
                ProviderSecretField(
                  store: state.paramsV3,
                  provider: Provider.deepseek,
                  title: 'DeepSeek Key',
                ),
                ProviderSecretField(
                  store: state.paramsV3,
                  provider: Provider.minimax,
                  title: 'MiniMax H3 Key',
                ),
              ],
            ),
          ),
        ),
      ),
    );
    await tester.pumpAndSettle();
    api.deferKeys = true;
    final input = find.byKey(const Key('provider-key-input-deepseek'));
    await tester.enterText(input, 'old-account-secret');
    await tester.pump(const Duration(seconds: 1));
    await tester.pump();
    final oldRequest = api.deferredKeys.single;
    expect(state.paramsV3.providerSecretSaving(Provider.deepseek), isTrue);

    await state.logout(revoke: false);
    await tester.pump();
    expect(tester.widget<TextField>(input).controller!.text, isEmpty);
    expect(state.paramsV3.providerSecrets.deepseek.isSet, isFalse);
    expect(state.paramsV3.providerSecretSaving(Provider.deepseek), isFalse);

    await state.login('new-account', 'pw');
    api.secretValues[ConfigTrack.v3] = const ProviderSecretStatuses(
      deepseek: ProviderSecretStatus(
        isSet: true,
        maskedKey: 'new!***',
        updatedAt: 200,
      ),
    );
    await state.paramsV3.load();
    await tester.pumpAndSettle();
    oldRequest.completer.complete(
      const ProviderSecretStatus(
        isSet: true,
        maskedKey: 'old!***',
        updatedAt: 100,
      ),
    );
    await tester.pumpAndSettle();

    expect(state.username, 'new-account');
    expect(tester.widget<TextField>(input).controller!.text, isEmpty);
    expect(state.paramsV3.providerSecrets.deepseek.maskedKey, 'new!***');
    expect(find.text('已设置'), findsOneWidget);
    expect(find.textContaining('new!***'), findsNothing);
    expect(find.textContaining('old!***'), findsNothing);
    expect(state.paramsV3.providerSecretSaving(Provider.deepseek), isFalse);
    expect(tester.takeException(), isNull);
  });

  testWidgets('宽屏配置项平铺,在途保存期间页面 State 保持稳定', (
    tester,
  ) async {
    _viewport(tester, const Size(1280, 900));
    final api = _TrackApi();
    final state = await _loggedState(api);
    addTearDown(state.dispose);
    await tester.pumpWidget(_app(state));
    await tester.pumpAndSettle();

    expect(find.byKey(const Key('nav-item-v2:master')), findsNothing);
    expect(find.byKey(const Key('nav-group-v2')), findsNothing);
    expect(find.byKey(const Key('nav-group-v3')), findsNothing);
    expect(find.byKey(const Key('nav-item-v3:templates')), findsOneWidget);
    expect(find.byKey(const Key('nav-item-models')), findsOneWidget);
    expect(find.byKey(const Key('nav-item-model-center')), findsOneWidget);
    expect(find.byKey(const Key('nav-item-v3:models')), findsNothing);
    expect(find.byKey(const Key('nav-item-v3:policy')), findsNothing);
    expect(find.byKey(const Key('nav-item-v3:versions')), findsOneWidget);
    expect(find.text('模板管理'), findsOneWidget);
    expect(find.text('生成配置'), findsOneWidget);
    expect(find.text('配置发布'), findsNothing);

    await tester.tap(find.byKey(const Key('nav-item-v3:templates')));
    await tester.pumpAndSettle();
    expect(find.text('用户版配置发布'), findsNothing);
    expect(
      find.descendant(
        of: find.byKey(const ValueKey('v3:templates')),
        matching: find.text('模板管理'),
      ),
      findsOneWidget,
    );
    expect(api.requestTracks, [ConfigTrack.v3]);
    final pageState = tester.state(find.byKey(const ValueKey('v3:templates')));

    final payload = defaultV3Config();
    setPath(payload, 'client.ui.prompt_placeholder', '平铺导航期间保存');
    api.deferPuts = true;
    late final Future<void> saving;
    await tester.runAsync(() async {
      saving = state.paramsV3.mergeConfigAndSave(payload);
    });
    await tester.pump();
    expect(find.byKey(const Key('nav-item-v3:templates')), findsOneWidget);
    expect(find.byKey(const ValueKey('v3:templates')), findsOneWidget);
    expect(identical(tester.state(find.byKey(const ValueKey('v3:templates'))), pageState), isTrue);

    api.values[ConfigTrack.v3] = (6, jsonEncode(payload));
    await tester.runAsync(() async {
      api.putRequests.single.completer.complete(6);
      await saving;
    });
    await tester.pumpAndSettle();
    expect(state.paramsV3.version, 6);
    expect(state.paramsV3.savePhase, SavePhase.saved);
    expect(getPath(state.paramsV3.data, 'client.ui.prompt_placeholder'), '平铺导航期间保存');
  });

  testWidgets('前段切片只留拼接与重叠，高光切片独立成页，模型页管理原有秘密行为且生成模式暂不可切', (tester) async {
    _viewport(tester, const Size(1440, 1000));
    final api = _TrackApi();
    api.highlightValue = const HighlightConfigSnapshot(
      version: 7,
      sha256: 'remote-highlight-hash',
      config: HighlightConfig(minHighlightScore: 0.91),
      savedAt: 1000,
      actor: 'root',
      secrets: HighlightSecretStatuses(
        volcano: HighlightSecretStatus(
          isSet: true,
          maskedKey: '********',
          updatedAt: 900,
        ),
      ),
    );
    final state = await _loggedState(api);
    addTearDown(state.dispose);
    await tester.pumpWidget(_app(state));
    await tester.pumpAndSettle();

    expect(find.byKey(const Key('config-section-nav-traditional-highlight')), findsNothing);
    expect(find.byKey(const Key('highlight-config-section')), findsNothing);
    expect(find.byKey(const Key('nav-item-v3:generation')), findsOneWidget);
    expect(find.byKey(const Key('nav-item-v2:highlight')), findsNothing);
    expect(find.byKey(const Key('nav-item-v3:models')), findsNothing);
    await tester.tap(find.byKey(const Key('nav-item-models')));
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('models')), findsOneWidget);
    expect(find.byType(ModelsPage), findsOneWidget);
    expect(api.systemPutPayloads, isEmpty);
    expect(api.putCallTracks, isEmpty);
    expect(api.keyRequests, isEmpty);
    expect(api.highlightLoadCalls, 1);
    expect(tester.takeException(), isNull);

    await tester.tap(find.byKey(const Key('work-mode-switch')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('work-mode-traditional')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('work-mode-confirm')));
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('v2:master')), findsOneWidget);
    expect(find.byKey(const Key('nav-item-v2:highlight')), findsOneWidget);
    // 前段切片页只留拼接/重叠检测,高光区块已独立成页。
    expect(find.byKey(const Key('config-section-nav-traditional-highlight')), findsNothing);
    expect(find.byKey(const Key('highlight-config-section')), findsNothing);

    await tester.tap(find.byKey(const Key('nav-item-v2:highlight')));
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('v2:highlight')), findsOneWidget);
    expect(find.byKey(const Key('config-section-nav-highlight-export')), findsOneWidget);
    expect(find.byKey(const Key('config-section-nav-highlight-analysis')), findsOneWidget);
    expect(find.byKey(const Key('config-section-nav-highlight-quality')), findsOneWidget);
    expect(find.byKey(const Key('highlight-config-section')), findsOneWidget);
    expect(find.text('已自动保存 · 配置 v7'), findsOneWidget);
    expect(
      tester.widget<TextFormField>(
        find.byKey(const Key('highlight-field-min_highlight_score')),
      ).controller!.text,
      '0.91',
    );
    expect(state.highlightConfig.draft.provider, HighlightProvider.deepseek);

    await tester.enterText(
      find.byKey(const Key('highlight-field-candidate_workers')),
      '3',
    );
    final highlightSection = tester.widget<HighlightConfigSection>(
      find.byWidgetPredicate(
        (widget) =>
            widget is HighlightConfigSection &&
            widget.group == HighlightConfigGroup.quality,
      ),
    );
    expect(highlightSection.group, HighlightConfigGroup.quality);
    expect(
      find.byWidgetPredicate(
        (widget) =>
            widget is HighlightConfigSection &&
            widget.group == HighlightConfigGroup.models,
      ),
      findsNothing,
    );
    for (final key in [
      'highlight-provider', 'highlight-field-model', 'highlight-field-timeout_sec',
      'highlight-field-base_url', 'highlight-endpoint-readonly', 'highlight-vision-enabled',
      for (final provider in HighlightProvider.values) ...[
        'highlight-secret-input-${provider.name}',
        'highlight-secret-save-${provider.name}',
        'highlight-secret-clear-${provider.name}',
      ],
    ]) {
      expect(find.byKey(Key(key), skipOffstage: false), findsNothing, reason: key);
    }

    await tester.pump(const Duration(seconds: 1));
    await tester.pumpAndSettle();
    expect(api.highlightPutRequests.single.baseVersion, 7);
    expect(api.highlightPutRequests.single.config.candidateWorkers, 3);
    expect(api.highlightPutRequests.single.config.provider, HighlightProvider.deepseek);
    expect(find.text('已自动保存 · 配置 v8'), findsOneWidget);

    expect(find.byKey(const Key('nav-item-models')), findsOneWidget);
    expect(find.byKey(const Key('nav-item-model-center')), findsOneWidget);
    expect(find.byKey(const Key('nav-item-v3:models')), findsNothing);
    await tester.tap(find.byKey(const Key('nav-item-models')));
    await tester.pumpAndSettle();
    final modelsPage = tester.widget<ModelsPage>(find.byType(ModelsPage));
    expect(modelsPage.systemStore, same(state.systemConfig));
    expect(modelsPage.highlightStore, same(state.highlightConfig));
    await tester.tap(find.byKey(const Key('config-section-nav-models-highlight-scoring')));
    await tester.pumpAndSettle();
    final modelsSection = tester.widget<HighlightConfigSection>(find.byType(HighlightConfigSection));
    expect(modelsSection.group, HighlightConfigGroup.models);
    expect(find.byKey(const Key('highlight-field-candidate_workers')), findsNothing);
    expect(find.byKey(const Key('highlight-analysis_chain')), findsNothing);
    final provider = find.byKey(const Key('highlight-provider'));
    expect(tester.widget<StyledDropdown>(provider).value, 'deepseek');
    await tester.tap(provider);
    await tester.pumpAndSettle();
    await tester.tap(find.text('Volcano（火山方舟）').last);
    await tester.pumpAndSettle();
    expect(state.highlightConfig.draft.provider, HighlightProvider.volcano);
    await tester.tap(provider);
    await tester.pumpAndSettle();
    await tester.tap(find.text('DeepSeek（纯文本）').last);
    await tester.pumpAndSettle();
    await tester.pump(const Duration(seconds: 1));
    await tester.pumpAndSettle();
    final vision = tester.widget<SwitchListTile>(find.byKey(const Key('highlight-vision-enabled')));
    expect(vision.value, isFalse);
    expect(vision.onChanged, isNull);

    final emptySecretSave = find.byKey(
      const Key('highlight-secret-save-volcano'),
    );
    await tester.ensureVisible(emptySecretSave);
    await tester.tap(emptySecretSave);
    await tester.pumpAndSettle();
    expect(api.highlightSecretRequests, isEmpty);
    expect(state.highlightConfig.secrets.volcano.isSet, isTrue);
    expect(state.highlightConfig.secrets.volcano.maskedKey, '********');
    expect(state.highlightConfig.secrets.volcano.updatedAt, 900);
    expect(find.text('已设置 ********'), findsOneWidget);
    expect(find.textContaining('空输入不会替换现有秘密'), findsOneWidget);

    final secretInput = find.byKey(const Key('highlight-secret-input-volcano'));
    await tester.ensureVisible(secretInput);
    await tester.enterText(secretInput, 's3cr-widget-key');
    await tester.tap(find.byKey(const Key('highlight-secret-save-volcano')));
    await tester.pumpAndSettle();
    expect(api.highlightSecretRequests.single.key, 's3cr-widget-key');
    expect(find.text('已设置 ********'), findsOneWidget);
    expect(find.textContaining('s3cr-widget-key'), findsNothing);
    expect(tester.widget<TextField>(secretInput).controller!.text, isEmpty);
    expect(find.text('替换'), findsOneWidget);

    await tester.tap(find.byKey(const Key('highlight-secret-clear-volcano')));
    await tester.pumpAndSettle();
    expect(api.highlightClearRequests, [HighlightProvider.volcano]);
    expect(find.text('未设置'), findsWidgets);
    expect(state.highlightConfig.secrets.volcano.maskedKey, isEmpty);

    await tester.tap(find.byKey(const Key('work-mode-switch')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('work-mode-ai')));
    await tester.pumpAndSettle();
    expect(find.text('切换到生成模式'), findsOneWidget);
    expect(
      tester.widget<FilledButton>(find.byKey(const Key('work-mode-confirm'))).onPressed,
      isNull,
    );
    await tester.tap(find.byKey(const Key('work-mode-confirm')));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('work-mode-dialog')), findsOneWidget);
    expect(find.byKey(const Key('nav-item-v2:master')), findsOneWidget);
    await tester.tap(find.byKey(const Key('work-mode-dialog-close')));
    await tester.pumpAndSettle();
  });

  testWidgets('状态栏三个功能入口按序排列并同步工作模式', (tester) async {
    _viewport(tester, const Size(1280, 900));
    final api = _TrackApi();
    final state = await _loggedState(api);
    addTearDown(state.dispose);
    // 缺省切片模式:用真实首启版本(v2),不经 helper 的 v3 覆盖。
    await tester.pumpWidget(_app(state, configVersion: 'v2'));
    await tester.pumpAndSettle();

    final statusBar = find.byKey(const Key('admin-status-bar'));
    final theme = find.byKey(const Key('theme-color-switch'));
    final deps = find.byKey(const Key('deps-check-switch'));
    final entry = find.byKey(const Key('work-mode-switch'));
    expect(theme, findsOneWidget);
    expect(deps, findsOneWidget);
    expect(entry, findsOneWidget);
    expect(find.byKey(const Key('status-version-switch')), findsNothing);
    expect(tester.getSize(statusBar).height, 34);
    expect(tester.getCenter(theme).dx, lessThan(tester.getCenter(deps).dx));
    expect(tester.getCenter(deps).dx, lessThan(tester.getCenter(entry).dx));
    for (final label in ['CPU 0%', 'GPU 0%', 'MEM 0%']) {
      expect(
        find.descendant(of: statusBar, matching: find.text(label)),
        findsOneWidget,
      );
    }
    expect(
      tester.getTopLeft(find.byKey(const ValueKey('usage-CPU'))).dx,
      8,
    );
    expect(find.descendant(of: deps, matching: find.text('依赖检查')), findsOneWidget);
    expect(find.descendant(of: entry, matching: find.text('切片模式')), findsOneWidget);
    expect(find.descendant(of: entry, matching: find.text('工作模式')), findsNothing);

    final capsule = tester.widget<Material>(
      find.byKey(const Key('work-mode-capsule')),
    );
    expect(capsule.shape, isA<StadiumBorder>());
    expect(find.byKey(const Key('work-mode-badge')), findsNothing);
    final modeIcon = tester.widget<Icon>(
      find.descendant(of: entry, matching: find.byIcon(Icons.repeat)),
    );
    expect(modeIcon.size, 14);
    expect(modeIcon.color, tester.element(entry).tokens.primaryInk);

    // 工作模式对话框里生成模式锁定,无法经此离开切片模式。
    await tester.tap(entry);
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('work-mode-dialog')), findsOneWidget);
    await tester.tap(find.byKey(const Key('work-mode-ai')));
    await tester.pumpAndSettle();
    expect(find.text('切换到生成模式'), findsOneWidget);
    expect(
      tester.widget<FilledButton>(find.byKey(const Key('work-mode-confirm'))).onPressed,
      isNull,
    );
    await tester.tap(find.byKey(const Key('work-mode-confirm')));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('work-mode-dialog')), findsOneWidget);
    expect(find.byKey(const Key('nav-item-v2:master')), findsOneWidget);
    expect(find.descendant(of: entry, matching: find.text('切片模式')), findsOneWidget);
    await tester.tap(find.byKey(const Key('work-mode-dialog-close')));
    await tester.pumpAndSettle();

    // 生成模式仅经品牌区五击的配置版本对话框进入,并同步胶囊与导航。
    final brand = find.byKey(const Key('brand-version-switch'));
    for (var i = 0; i < 5; i++) {
      await tester.tap(brand);
      await tester.pump();
    }
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('config-version-dialog')), findsOneWidget);
    await tester.tap(find.byKey(const Key('config-version-v3')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('config-version-dialog-close')));
    await tester.pumpAndSettle();
    expect(find.descendant(of: entry, matching: find.text('生成模式')), findsOneWidget);
    expect(find.byKey(const Key('nav-item-v3:templates')), findsOneWidget);
    expect(find.byKey(const Key('nav-item-v2:master')), findsNothing);
  });

  testWidgets('品牌区五击后连续点击和切换版本均保留选择对话框', (tester) async {
    _viewport(tester, const Size(1280, 900));
    final api = _TrackApi();
    final state = await _loggedState(api);
    addTearDown(state.dispose);
    await tester.pumpWidget(_app(state));
    await tester.pumpAndSettle();

    final brand = find.byKey(const Key('brand-version-switch'));
    for (var i = 0; i < 4; i++) {
      await tester.tap(brand);
      await tester.pump();
    }
    expect(find.byKey(const Key('config-version-dialog')), findsNothing);
    await tester.tap(brand);
    await tester.pumpAndSettle();
    final dialog = find.byKey(const Key('config-version-dialog'));
    expect(dialog, findsOneWidget);
    expect(find.descendant(of: dialog, matching: find.text('V2')), findsOneWidget);
    expect(find.descendant(of: dialog, matching: find.text('V3')), findsOneWidget);
    expect(find.text('当前使用'), findsOneWidget);
    expect(tester.getSize(find.byKey(const Key('config-version-v2'))).height, 112);
    expect(tester.getSize(find.byKey(const Key('config-version-v3'))).height, 112);

    for (var i = 0; i < 3; i++) {
      await tester.tap(brand, warnIfMissed: false);
      await tester.pump();
    }
    expect(find.byKey(const Key('config-version-dialog')), findsOneWidget);

    await tester.tap(find.byKey(const Key('config-version-v2')));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('config-version-dialog')), findsOneWidget);
    expect(find.byKey(const Key('nav-item-v2:master')), findsOneWidget);
    expect(find.byKey(const Key('nav-item-v2:versions')), findsOneWidget);
    expect(find.byKey(const Key('nav-group-system-config')), findsOneWidget);
    expect(find.byKey(const Key('nav-item-models')), findsOneWidget);
    expect(find.byKey(const Key('nav-item-model-center')), findsOneWidget);
    expect(find.byKey(const Key('nav-item-v3:models')), findsNothing);
    expect(find.byKey(const Key('nav-item-v3:templates')), findsNothing);
    expect(find.byKey(const ValueKey('v2:master')), findsOneWidget);
    expect(api.requestTracks, [ConfigTrack.v2]);

    await tester.tap(find.byKey(const Key('config-version-v3')));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('config-version-dialog')), findsOneWidget);
    expect(find.byKey(const Key('nav-group-system-config')), findsOneWidget);
    expect(find.byKey(const Key('nav-item-v3:templates')), findsOneWidget);
    expect(find.byKey(const Key('nav-item-models')), findsOneWidget);
    expect(find.byKey(const Key('nav-item-model-center')), findsOneWidget);
    expect(find.byKey(const Key('nav-item-v3:models')), findsNothing);
    expect(find.byKey(const Key('nav-item-v3:versions')), findsOneWidget);
    expect(find.byKey(const Key('nav-item-v2:master')), findsNothing);
    expect(find.byKey(const ValueKey('v3:templates')), findsOneWidget);
    expect(api.requestTracks, [ConfigTrack.v2, ConfigTrack.v3]);

    await tester.tap(find.byKey(const Key('config-version-dialog-close')));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('config-version-dialog')), findsNothing);
  });

  testWidgets('窄屏 Drawer 平铺相同 V3 配置项并在导航后保留页面', (tester) async {
    _viewport(tester, const Size(800, 900));
    final api = _TrackApi();
    final state = await _loggedState(api);
    addTearDown(state.dispose);
    await tester.pumpWidget(_app(state));
    await tester.pumpAndSettle();
    final scaffold = tester.state<ScaffoldState>(find.byType(Scaffold).first);
    scaffold.openDrawer();
    await tester.pumpAndSettle();

    expect(find.byKey(const Key('nav-item-v2:master')), findsNothing);
    expect(find.byKey(const Key('nav-group-v2')), findsNothing);
    expect(find.byKey(const Key('nav-group-v3')), findsNothing);
    expect(find.byKey(const Key('nav-item-v3:templates')), findsOneWidget);
    expect(find.byKey(const Key('nav-item-models')), findsOneWidget);
    expect(find.byKey(const Key('nav-item-model-center')), findsOneWidget);
    expect(find.byKey(const Key('nav-item-v3:models')), findsNothing);
    expect(find.byKey(const Key('nav-item-v3:policy')), findsNothing);
    expect(find.byKey(const Key('nav-item-v3:versions')), findsOneWidget);
    await tester.tap(find.byKey(const Key('nav-item-v3:templates')));
    await tester.pumpAndSettle();
    expect(scaffold.isDrawerOpen, isFalse);
    expect(find.text('用户版配置发布'), findsNothing);
    expect(
      find.descendant(
        of: find.byKey(const ValueKey('v3:templates')),
        matching: find.text('模板管理'),
      ),
      findsOneWidget,
    );

    scaffold.openDrawer();
    await tester.pumpAndSettle();
    expect(scaffold.isDrawerOpen, isTrue);
    expect(find.byKey(const Key('nav-item-v3:templates')), findsOneWidget);
    expect(find.byKey(const Key('nav-item-models')), findsOneWidget);
    expect(find.byKey(const Key('nav-item-model-center')), findsOneWidget);
    expect(find.byKey(const Key('nav-item-v3:models')), findsNothing);
    expect(find.byKey(const Key('nav-item-v3:policy')), findsNothing);
    expect(find.byKey(const Key('nav-item-v3:versions')), findsOneWidget);
    expect(find.byKey(const ValueKey('v3:templates')), findsOneWidget);
    expect(find.text('用户版配置发布'), findsNothing);
    expect(api.requestTracks, [ConfigTrack.v3]);
  });

  testWidgets('V3 分辨率动态增删、自动保存且远端接管不串轨', (tester) async {
    _viewport(tester, const Size(1280, 900));
    final api = _TrackApi();
    final state = await _loggedState(api);
    addTearDown(state.dispose);
    await tester.pumpWidget(_app(state));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('nav-item-v3:templates')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('nav-item-v3:generation')));
    await tester.pumpAndSettle();

    expect(find.text('用户版配置发布'), findsNothing);
    expect(
      find.descendant(
        of: find.byKey(const ValueKey('v3:generation')),
        matching: find.text('生成配置'),
      ),
      findsOneWidget,
    );
    expect(find.byKey(const Key('config-json-toggle')), findsNothing);
    expect(find.text('JSON 编辑'), findsNothing);
    expect(
      tester.widget<Container>(
        find.byKey(const Key('resolution-row-480p')),
      ).decoration,
      isNull,
    );
    expect(
      tester.widget<StyledDropdown>(
        find.byKey(const Key('resolution-480p')),
      ).decoration?.labelText,
      '分辨率',
    );
    expect(
      tester.widget<InputDecorator>(
        find.descendant(
          of: find.byKey(const Key('credit-480p')),
          matching: find.byType(InputDecorator),
        ),
      ).decoration.labelText,
      'credit/秒',
    );

    await tester.tap(find.byKey(const Key('add-resolution')));
    await tester.pump();
    expect(find.text('四种分辨率均已添加，请先移除一行'), findsOneWidget);
    expect(api.putCallTracks, isEmpty);

    await tester.tap(find.byKey(const Key('remove-resolution-2K')));
    await tester.pump(const Duration(seconds: 1));
    await tester.pumpAndSettle();
    expect(state.paramsV3.version, 6);
    expect(getPath(state.paramsV3.data, 'server.allowed_resolutions'), ['480p', '768P', '1080p']);
    expect(api.putCallTracks, [ConfigTrack.v3]);

    await tester.tap(find.byKey(const Key('resolution-1080p')));
    await tester.pumpAndSettle();
    expect(find.text('480P'), findsOneWidget);
    expect(find.text('480p'), findsNothing);
    expect(find.text('768P'), findsOneWidget);
    expect(find.text('2K'), findsNWidgets(2));
    await tester.tap(find.text('2K').last);
    await tester.pump(const Duration(seconds: 1));
    await tester.pumpAndSettle();
    expect(getPath(state.paramsV3.data, 'server.allowed_resolutions'), ['480p', '768P', '2K']);
    expect(tester.widget<TextFormField>(find.byKey(const Key('credit-2K'))).controller!.text, '2');
    expect(api.putCallTracks, [ConfigTrack.v3, ConfigTrack.v3]);

    await tester.tap(find.byKey(const Key('add-resolution')));
    await tester.pump(const Duration(seconds: 1));
    await tester.pumpAndSettle();
    expect(getPath(state.paramsV3.data, 'server.allowed_resolutions'), ['480p', '768P', '2K', '1080p']);
    expect(find.byKey(const Key('resolution-1080p')), findsOneWidget);
    expect(api.putCallTracks, [ConfigTrack.v3, ConfigTrack.v3, ConfigTrack.v3]);

    final remote = defaultV3Config();
    setPath(remote, 'server.allowed_resolutions', ['2K']);
    state.paramsV3.applyRemote(remote, version: 10);
    await tester.pump();
    expect(tester.widget<StyledDropdown>(find.byKey(const Key('resolution-2K'))).value, '2K');
    expect(find.byKey(const Key('resolution-768P')), findsNothing);
    await tester.tap(find.byKey(const Key('remove-resolution-2K')));
    await tester.pump();
    expect(find.text('至少保留一种生成分辨率'), findsOneWidget);
    expect(getPath(state.paramsV3.data, 'server.allowed_resolutions'), ['2K']);
    expect(api.putCallTracks, [ConfigTrack.v3, ConfigTrack.v3, ConfigTrack.v3]);
    expect(state.paramsV3.version, 10);
    expect(state.paramsV2.data, isEmpty);
    expect(state.paramsV2.version, 0);
    expect(tester.takeException(), isNull);
    await tester.pump(const Duration(seconds: 3));
    await tester.pumpAndSettle();
  });

  testWidgets('V3 配置发布分栏编辑完整生成配置', (tester) async {
    _viewport(tester, const Size(1280, 1000));
    final api = _TrackApi();
    final state = await _loggedState(api);
    addTearDown(state.dispose);
    await tester.pumpWidget(_app(state));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('nav-item-v3:templates')));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('add-template-button')), findsOneWidget);
    expect(find.byType(TabBar), findsNothing);
    expect(find.byKey(const Key('nav-item-v3:generation')), findsOneWidget);

    await tester.tap(find.byKey(const Key('nav-item-v3:generation')));
    await tester.pumpAndSettle();
    expect(find.text('生成分辨率'), findsOneWidget);
    expect(find.text('AI生成帧率（固定24帧）'), findsNothing);
    expect(tester.widget<StyledDropdown>(find.byKey(const Key('resolution-480p'))).value, '480p');
    expect(tester.widget<StyledDropdown>(find.byKey(const Key('resolution-768P'))).value, '768P');
    expect(tester.widget<StyledDropdown>(find.byKey(const Key('resolution-1080p'))).value, '1080p');
    expect(tester.widget<StyledDropdown>(find.byKey(const Key('resolution-2K'))).value, '2K');
    expect(tester.widget<TextFormField>(find.byKey(const Key('credit-480p'))).controller!.text, '1');
    expect(tester.widget<TextFormField>(find.byKey(const Key('credit-768P'))).controller!.text, '1');
    expect(tester.widget<TextFormField>(find.byKey(const Key('credit-1080p'))).controller!.text, '2');
    expect(tester.widget<TextFormField>(find.byKey(const Key('credit-2K'))).controller!.text, '2');
    expect(find.text('分辨率'), findsNWidgets(4));
    expect(find.text('credit/秒'), findsNWidgets(4));
    expect(find.text('1–2'), findsNothing);
    final resolutionsNav = find.byKey(
      const Key('config-section-nav-generation-resolutions'),
    );
    final durationNav = find.byKey(
      const Key('config-section-nav-generation-duration'),
    );
    expect(
      tester.getTopLeft(resolutionsNav).dx,
      tester.getTopLeft(durationNav).dx,
    );
    expect(
      tester.getBottomLeft(resolutionsNav).dy,
      lessThan(tester.getTopLeft(durationNav).dy),
    );
    expect(
      tester.getTopLeft(resolutionsNav).dx,
      lessThan(
        tester
            .getTopLeft(
              find.byKey(const Key('config-section-generation-resolutions')),
            )
            .dx,
      ),
    );
    expect(
      tester.getTopLeft(find.byKey(const Key('resolution-480p'))).dx,
      lessThan(tester.getTopLeft(find.byKey(const Key('credit-480p'))).dx),
    );
    expect(
      tester.getCenter(find.byKey(const Key('resolution-480p'))).dy,
      tester.getCenter(find.byKey(const Key('credit-480p'))).dy,
    );
    expect(
      tester.getTopLeft(find.byKey(const Key('resolution-480p'))).dy,
      lessThan(tester.getTopLeft(find.byKey(const Key('resolution-768P'))).dy),
    );
    expect(
      tester.getTopLeft(find.byKey(const Key('resolution-1080p'))).dy,
      greaterThan(tester.getTopLeft(find.byKey(const Key('resolution-768P'))).dy),
    );

    await tester.tap(find.byKey(const Key('config-section-nav-generation-output')));
    await tester.pumpAndSettle();
    final directOutputRect = tester.getRect(
      find.byKey(const Key('config-section-generation-output')),
    );
    expect(directOutputRect.top, greaterThanOrEqualTo(0));
    expect(directOutputRect.bottom, lessThanOrEqualTo(1000));

    await tester.tap(find.byKey(const Key('config-section-nav-generation-duration')));
    await tester.pumpAndSettle();
    expect(tester.widget<TextFormField>(find.byKey(const Key('duration-min'))).controller!.text, '4');
    expect(tester.widget<TextFormField>(find.byKey(const Key('duration-default'))).controller!.text, '8');
    expect(tester.widget<TextFormField>(find.byKey(const Key('duration-max'))).controller!.text, '30');
    expect(
      tester.getTopLeft(find.byKey(const Key('duration-min'))).dy,
      tester.getTopLeft(find.byKey(const Key('duration-default'))).dy,
    );
    expect(
      tester.getTopLeft(find.byKey(const Key('duration-default'))).dy,
      tester.getTopLeft(find.byKey(const Key('duration-max'))).dy,
    );

    await tester.tap(find.byKey(const Key('config-section-nav-generation-ratios')));
    await tester.pumpAndSettle();
    expect(find.text('自动'), findsOneWidget);
    expect(
      tester.getTopLeft(find.byKey(const Key('ratio-adaptive'))).dy,
      tester.getTopLeft(find.byKey(const Key('ratio-21:9'))).dy,
    );

    await tester.tap(find.byKey(const Key('config-section-nav-generation-output')));
    await tester.pumpAndSettle();
    expect(
      find.descendant(
        of: find.byKey(const Key('config-section-generation-output')),
        matching: find.text('成品分辨率'),
      ),
      findsOneWidget,
    );
    expect(tester.widget<StyledDropdown>(find.byKey(const Key('default-output-resolution'))).value, 'original');
    await tester.ensureVisible(find.byKey(const Key('output-original')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('output-original')));
    await tester.pump(const Duration(seconds: 1));
    await tester.pumpAndSettle();
    expect(getPath(state.paramsV3.data, 'server.allowed_output_resolutions'), ['720P', '1080P', '2K', '4K']);
    expect(getPath(state.paramsV3.data, 'server.default_output_resolution'), '720P');
    expect(api.putCallTracks, [ConfigTrack.v3]);

    await tester.tap(find.byKey(const Key('nav-item-v3:templates')));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('add-template-button')), findsOneWidget);
    expect(tester.takeException(), isNull);
  });

  testWidgets('V3 配置工作区使用白底与多色分区点缀', (tester) async {
    _viewport(tester, const Size(1280, 1000));
    final api = _TrackApi();
    final state = await _loggedState(api);
    addTearDown(state.dispose);
    await tester.pumpWidget(_app(state));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('nav-item-v3:generation')));
    await tester.pumpAndSettle();

    expect(buildAppTheme().scaffoldBackgroundColor, const Color(0xFFFFFFFF));
    for (final (id, icon, expectedColor) in [
      ('generation-resolutions', Icons.view_module_outlined, AppTokens.light.violet),
      ('generation-duration', Icons.schedule_outlined, AppTokens.light.info),
      ('generation-ratios', Icons.crop_outlined, AppTokens.light.warn),
      ('generation-output', Icons.download_outlined, AppTokens.light.primaryInk),
    ]) {
      final finder = find.descendant(
        of: find.byKey(Key('config-section-$id')),
        matching: find.byIcon(icon),
      );
      expect(tester.widget<Icon>(finder).color, expectedColor);
    }

    await tester.tap(find.byKey(const Key('nav-item-v3:templates')));
    await tester.pumpAndSettle();
    final emptyText = find.text('暂无模板，点击“添加模板”开始配置');
    final emptyContainer = tester.widget<Container>(
      find.ancestor(of: emptyText, matching: find.byType(Container)).first,
    );
    final decoration = emptyContainer.decoration! as BoxDecoration;
    expect(decoration.color, AppTokens.light.surface);
    expect(decoration.border, isNotNull);
    expect(tester.takeException(), isNull);
  });

  testWidgets('V3 配置工作区在全屏保持边距并扩展配置卡片', (tester) async {
    _viewport(tester, const Size(1280, 1000));
    final api = _TrackApi();
    final state = await _loggedState(api);
    addTearDown(state.dispose);
    await tester.pumpWidget(_app(state));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('nav-item-v3:templates')));
    await tester.pumpAndSettle();

    final card = find.byKey(const Key('config-section-templates'));
    final navigation = find.byKey(const Key('config-section-nav-templates'));
    final windowCard = tester.getRect(card);
    final windowNavigationLeft = tester.getTopLeft(navigation).dx;
    expect(windowCard.right, 1256);

    tester.view.physicalSize = const Size(2560, 1080);
    await tester.pumpAndSettle();

    final fullscreenCard = tester.getRect(card);
    expect(fullscreenCard.left, windowCard.left);
    expect(fullscreenCard.right, 2536);
    expect(fullscreenCard.width - windowCard.width, 1280);
    expect(tester.getTopLeft(navigation).dx, windowNavigationLeft);
    expect(tester.takeException(), isNull);
  });

  testWidgets('V3 配置工作区可隐藏并恢复分区导航', (tester) async {
    _viewport(tester, const Size(1280, 1000));
    final api = _TrackApi();
    final state = await _loggedState(api);
    addTearDown(state.dispose);
    await tester.pumpWidget(_app(state));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('nav-item-v3:generation')));
    await tester.pumpAndSettle();

    final toggle = find.byKey(const Key('config-navigation-toggle'));
    final navigation = find.byKey(
      const Key('config-section-nav-generation-resolutions'),
    );
    final firstCard = find.byKey(
      const Key('config-section-generation-resolutions'),
    );
    expect(tester.widget<IconButton>(toggle).tooltip, '隐藏导航');
    expect(navigation, findsOneWidget);
    final expandedLeft = tester.getTopLeft(firstCard).dx;

    await tester.tap(toggle);
    await tester.pumpAndSettle();
    expect(navigation, findsNothing);
    expect(tester.widget<IconButton>(toggle).tooltip, '显示导航');
    expect(tester.getTopLeft(firstCard).dx, lessThan(expandedLeft));
    expect(tester.getTopLeft(firstCard).dx, 260);

    await tester.tap(toggle);
    await tester.pumpAndSettle();
    expect(navigation, findsOneWidget);
    expect(tester.widget<IconButton>(toggle).tooltip, '隐藏导航');
    expect(tester.getTopLeft(firstCard).dx, expandedLeft);

    await tester.tap(find.byKey(const Key('nav-item-v3:versions')));
    await tester.pumpAndSettle();
    expect(toggle, findsNothing);
    expect(tester.takeException(), isNull);
  });

  testWidgets('V3 分区互斥展开带动画且折叠保留编辑状态', (tester) async {
    _viewport(tester, const Size(1280, 1000));
    final api = _TrackApi();
    final state = await _loggedState(api);
    addTearDown(state.dispose);
    await tester.pumpWidget(_app(state));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('nav-item-v3:generation')));
    await tester.pumpAndSettle();

    final resolutionsBody = find.byKey(
      const Key('config-section-body-generation-resolutions'),
    );
    final durationBody = find.byKey(
      const Key('config-section-body-generation-duration'),
    );
    final outputBody = find.byKey(
      const Key('config-section-body-generation-output'),
    );
    final resolutionsToggle = find.byKey(
      const Key('config-section-toggle-generation-resolutions'),
    );
    expect(
      find.descendant(
        of: resolutionsToggle,
        matching: find.byTooltip('折叠生成分辨率'),
      ),
      findsOneWidget,
    );

    await tester.enterText(find.byKey(const Key('credit-480p')), '0');
    await tester.pump();
    final expandedHeight = tester.getSize(resolutionsBody).height;
    await tester.tap(find.byKey(const Key('config-section-toggle-generation-resolutions')));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 120));
    final collapsingHeight = tester.getSize(resolutionsBody).height;
    expect(collapsingHeight, greaterThan(0));
    expect(collapsingHeight, lessThan(expandedHeight));
    expect(tester.widget<AnimatedAlign>(resolutionsBody).heightFactor, 0);
    await tester.pumpAndSettle();
    expect(tester.getSize(resolutionsBody).height, 0);
    expect(
      tester.widget<TextFormField>(
        find.byKey(const Key('credit-480p'), skipOffstage: false),
      ).controller!.text,
      '0',
    );

    await tester.tap(find.byKey(const Key('config-section-nav-generation-resolutions')));
    await tester.pumpAndSettle();
    expect(tester.widget<AnimatedAlign>(resolutionsBody).heightFactor, 1);
    expect(tester.widget<AnimatedAlign>(durationBody).heightFactor, 0);
    expect(tester.widget<AnimatedAlign>(outputBody).heightFactor, 0);
    expect(
      tester.widget<TextFormField>(find.byKey(const Key('credit-480p'))).controller!.text,
      '0',
    );

    await tester.tap(find.byKey(const Key('config-section-nav-generation-duration')));
    await tester.pumpAndSettle();
    expect(tester.widget<AnimatedAlign>(durationBody).heightFactor, 1);
    expect(tester.widget<AnimatedAlign>(resolutionsBody).heightFactor, 0);

    await tester.tap(find.byKey(const Key('config-section-toggle-generation-resolutions')));
    await tester.pumpAndSettle();
    expect(tester.widget<AnimatedAlign>(resolutionsBody).heightFactor, 1);
    expect(tester.widget<AnimatedAlign>(durationBody).heightFactor, 0);

    await tester.tap(find.byKey(const Key('config-section-nav-generation-duration')));
    await tester.pumpAndSettle();
    expect(tester.widget<AnimatedAlign>(durationBody).heightFactor, 1);
    expect(tester.widget<AnimatedAlign>(resolutionsBody).heightFactor, 0);
    expect(api.putCallTracks, isEmpty);
    expect(tester.takeException(), isNull);
  });

  testWidgets('V3 数字编辑框阻止非法值并保存合法值', (tester) async {
    _viewport(tester, const Size(1280, 1000));
    final api = _TrackApi();
    final state = await _loggedState(api);
    addTearDown(state.dispose);
    await tester.pumpWidget(_app(state));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('nav-item-v3:templates')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('nav-item-v3:generation')));
    await tester.pumpAndSettle();

    await tester.enterText(find.byKey(const Key('credit-480p')), '0');
    await tester.pump();
    expect(find.text('请输入自然数'), findsNothing);
    final creditDecoration = tester.widget<InputDecorator>(
      find.descendant(
        of: find.byKey(const Key('credit-480p')),
        matching: find.byType(InputDecorator),
      ),
    );
    expect(creditDecoration.decoration.errorText, '');
    await tester.pump(const Duration(milliseconds: 1100));
    expect(api.putCallTracks, isEmpty);
    expect(getPath(state.paramsV3.data, 'server.resolution_credits.480p'), 1);

    await tester.enterText(find.byKey(const Key('credit-480p')), '3');
    await tester.pump(const Duration(seconds: 1));
    await tester.pumpAndSettle();
    expect(find.text('请输入 1–2 的整数'), findsNothing);
    expect(getPath(state.paramsV3.data, 'server.resolution_credits.480p'), 3);
    expect(api.putCallTracks, [ConfigTrack.v3]);
    expect(state.paramsV3.version, 6);

    await tester.ensureVisible(find.byKey(const Key('duration-min')));
    await tester.pumpAndSettle();
    await tester.enterText(find.byKey(const Key('duration-min')), '9');
    await tester.pump();
    expect(find.text('请输入 4–8 的整数'), findsOneWidget);
    await tester.pump(const Duration(milliseconds: 1100));
    expect(api.putCallTracks, [ConfigTrack.v3]);
    expect(getPath(state.paramsV3.data, 'server.duration_seconds.min'), 4);

    await tester.enterText(find.byKey(const Key('duration-min')), '4');
    await tester.enterText(find.byKey(const Key('duration-default')), '10');
    await tester.pump(const Duration(seconds: 1));
    await tester.pumpAndSettle();
    expect(getPath(state.paramsV3.data, 'server.duration_seconds'), {
      'min': 4,
      'default': 10,
      'max': 30,
    });
    expect(api.putCallTracks, [ConfigTrack.v3, ConfigTrack.v3]);

    await tester.enterText(find.byKey(const Key('duration-min')), '9');
    await tester.pump(const Duration(seconds: 1));
    await tester.pumpAndSettle();
    expect(getPath(state.paramsV3.data, 'server.duration_seconds'), {
      'min': 9,
      'default': 10,
      'max': 30,
    });
    expect(api.putCallTracks, [ConfigTrack.v3, ConfigTrack.v3, ConfigTrack.v3]);
    expect(state.paramsV3.version, 8);
    expect(tester.takeException(), isNull);
  });

  testWidgets('V3 模板管理分页且删除末页后自动回退', (tester) async {
    _viewport(tester, const Size(1280, 1000));
    final api = _TrackApi();
    _seedTemplates(api, 51);
    final state = await _loggedState(api);
    addTearDown(state.dispose);
    await tester.pumpWidget(_app(state));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('nav-item-v3:templates')));
    await tester.pumpAndSettle();

    expect(find.text('共 51 个模板 · 每页 50 条'), findsOneWidget);
    expect(find.text('第 1 / 2 页'), findsOneWidget);
    expect(find.byKey(const Key('template-row-template-1')), findsOneWidget);
    expect(find.byKey(const Key('template-row-template-51')), findsNothing);
    expect(api.templateSummaryRequests.single, (version: 5, page: 1, pageSize: 50));

    await tester.ensureVisible(find.byKey(const Key('template-next-page')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('template-next-page')));
    await tester.pumpAndSettle();
    expect(api.templateSummaryRequests.last, (version: 5, page: 2, pageSize: 50));
    expect(find.text('第 2 / 2 页'), findsOneWidget);
    expect(find.byKey(const Key('template-row-template-51')), findsOneWidget);
    expect(tester.widget<OutlinedButton>(find.byKey(const Key('template-next-page'))).onPressed, isNull);

    await tester.tap(find.byKey(const Key('delete-template-template-51')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('delete-template-confirm')));
    await tester.pump(const Duration(seconds: 1));
    await tester.pumpAndSettle();
    expect(api.templateDeleteRequests.single, (id: 'template-51', baseVersion: 5));
    expect(api.templateSummaryRequests.last.page, 2);
    expect(find.text('共 50 个模板 · 每页 50 条'), findsOneWidget);
    expect(find.text('第 1 / 1 页'), findsOneWidget);
    expect(find.byKey(const Key('template-row-template-51')), findsNothing);
    expect(tester.takeException(), isNull);
    await tester.pump(const Duration(seconds: 3));
    await tester.pumpAndSettle();
  });

  testWidgets('V3 新增模板使用完整配置 ID 集跨页查重', (tester) async {
    _viewport(tester, const Size(1280, 1000));
    final api = _TrackApi();
    _seedTemplates(api, 51);
    final state = await _loggedState(api);
    addTearDown(state.dispose);
    await tester.pumpWidget(_app(state));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('nav-item-v3:templates')));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('template-row-template-51')), findsNothing);

    await tester.tap(find.byKey(const Key('add-template-button')));
    await tester.pumpAndSettle();
    await tester.enterText(find.byKey(const Key('template-id-field')), 'template-51');
    await tester.enterText(find.byKey(const Key('template-name-field')), '重复模板');
    await tester.enterText(find.byKey(const Key('template-visual-field')), '画面');
    await tester.enterText(find.byKey(const Key('template-camera-field')), '运镜');
    await tester.enterText(find.byKey(const Key('template-dialogue-field')), '台词');
    await tester.tap(find.byKey(const Key('save-template-button')));
    await tester.pump();
    expect(find.text('模板 ID 已存在'), findsOneWidget);
    expect(api.templatePutRequests, isEmpty);
    expect(tester.takeException(), isNull);
  });

  testWidgets('V3 模板走专用接口递增版本且完整版本管理保持独立', (tester) async {
    _viewport(tester, const Size(1280, 1000));
    final api = _TrackApi();
    final state = await _loggedState(api);
    addTearDown(state.dispose);
    await tester.pumpWidget(_app(state));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('nav-item-v3:templates')));
    await tester.pumpAndSettle();

    expect(find.byKey(const ValueKey('v3:publish-history')), findsNothing);
    expect(find.byKey(const Key('publish-history-toggle')), findsNothing);
    await tester.tap(find.byKey(const Key('add-template-button')));
    await tester.pumpAndSettle();
    await tester.enterText(find.byKey(const Key('template-id-field')), 'portrait-1');
    await tester.enterText(find.byKey(const Key('template-name-field')), '正脸模板');
    await tester.enterText(find.byKey(const Key('template-visual-field')), '清晨海边');
    await tester.enterText(find.byKey(const Key('template-camera-field')), '固定机位');
    await tester.enterText(find.byKey(const Key('template-dialogue-field')), '大家好');
    await tester.tap(find.byKey(const Key('save-template-button')));
    await tester.pump(const Duration(seconds: 1));
    await tester.pumpAndSettle();

    var templates = getPath(state.paramsV3.data, 'server.templates') as List;
    expect(templates, ['portrait-1']);
    expect(api.templatePutRequests.single.baseVersion, 5);
    expect(api.templatePutRequests.single.payload['version'], 1);
    expect(state.paramsV3.version, 6);
    expect(find.text('正脸模板'), findsOneWidget);

    await tester.tap(find.byKey(const Key('edit-template-portrait-1')));
    await tester.pumpAndSettle();
    expect(tester.widget<TextFormField>(find.byKey(const Key('template-id-field'))).enabled, isFalse);
    await tester.enterText(find.byKey(const Key('template-name-field')), '正脸模板二版');
    await tester.tap(find.byKey(const Key('save-template-button')));
    await tester.pump(const Duration(seconds: 1));
    await tester.pumpAndSettle();

    templates = getPath(state.paramsV3.data, 'server.templates') as List;
    expect(templates, ['portrait-1']);
    expect(api.templatePutRequests.last.baseVersion, 6);
    expect(api.templatePutRequests.last.payload['version'], 2);
    expect(api.templatePutRequests.last.payload['visual_requirement'], '清晨海边');
    expect(state.paramsV3.version, 7);
    expect(find.text('正脸模板二版'), findsOneWidget);
    expect(jsonEncode(state.paramsV3.data), isNot(contains('清晨海边')));

    await tester.tap(find.byKey(const Key('nav-item-v3:versions')));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('paste-create-btn')), findsOneWidget);
    expect(find.byKey(const Key('lock-version-button')), findsOneWidget);
    expect(find.byKey(const Key('copy-btn')), findsOneWidget);
    expect(api.lockRequests, [ConfigTrack.v3]);
    expect(api.historyRequests, [ConfigTrack.v3]);
    expect(tester.takeException(), isNull);
    await tester.pump(const Duration(seconds: 3));
    await tester.pumpAndSettle();
  });

  testWidgets('两个版本页同版本号和同锁 ID 不串详情且回滚只写本轨', (
    tester,
  ) async {
    _viewport(tester, const Size(1400, 1800));
    final api = _TrackApi();
    api.history[ConfigTrack.v2] = const [ParamHistEntry(1, 100, 'v2-admin')];
    api.history[ConfigTrack.v3] = const [ParamHistEntry(1, 100, 'v3-admin')];
    api.historyDetails['v2:1'] = const ParamHistDetail(
      1,
      100,
      'v2-admin',
      {'marker': 'v2-history'},
    );
    api.historyDetails['v3:1'] = const ParamHistDetail(
      1,
      100,
      'v3-admin',
      {'marker': 'v3-history'},
    );
    api.locks[ConfigTrack.v2] = const [
      ParamLockEntry(1, '2.0.0', 1, 100, 'v2-admin'),
    ];
    api.locks[ConfigTrack.v3] = const [
      ParamLockEntry(1, '3.0.0', 1, 100, 'v3-admin'),
    ];
    final state = await _loggedState(api);
    addTearDown(state.dispose);
    await tester.pumpWidget(
      _material(
        Scaffold(
          body: Column(
            children: [
              Expanded(
                child: VersionsPage(
                  key: const ValueKey('v2:versions'),
                  state: state,
                  store: state.paramsV2,
                ),
              ),
              Expanded(
                child: VersionsPage(
                  key: const ValueKey('v3:versions'),
                  state: state,
                  store: state.paramsV3,
                ),
              ),
            ],
          ),
        ),
      ),
    );
    await tester.pumpAndSettle();

    expect(find.byKey(const Key('v2:version-item-1')), findsOneWidget);
    expect(find.byKey(const Key('v3:version-item-1')), findsOneWidget);
    expect(find.byKey(const Key('v2:lock-chip-1')), findsOneWidget);
    expect(find.byKey(const Key('v3:lock-chip-1')), findsOneWidget);
    expect(api.lockRequests, [ConfigTrack.v2, ConfigTrack.v3]);
    expect(find.textContaining('"marker": "v2-history"'), findsOneWidget);
    expect(find.textContaining('"marker": "v3-history"'), findsOneWidget);
    expect(api.detailRequests, containsAll(['v2:1', 'v3:1']));

    final rollback = find.descendant(
      of: find.byKey(const ValueKey('v3:versions')),
      matching: find.byKey(const Key('rollback-btn')),
    );
    await tester.tap(rollback);
    await tester.pumpAndSettle();
    await tester.tap(find.text('回滚'));
    await tester.pumpAndSettle();
    expect(api.rollbackRequests.single.track, ConfigTrack.v3);
    expect(api.rollbackRequests.single.version, 1);
    expect(state.paramsV3.version, 6);
    expect(state.paramsV3.data['marker'], 'v3-history');
    expect(state.paramsV2.version, 2);
    expect(state.paramsV2.data['marker'], 'v2-remote');
    await tester.pump(const Duration(seconds: 3));
    await tester.pumpAndSettle();
  });
}
