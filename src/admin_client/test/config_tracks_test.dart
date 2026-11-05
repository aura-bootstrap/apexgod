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
import 'package:fengshen_admin_client/pages/config_form_page.dart';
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
  final history = <ConfigTrack, List<ParamHistEntry>>{};
  final historyDetails = <String, ParamHistDetail>{};
  final historyRequests = <ConfigTrack>[];
  final detailRequests = <String>[];
  final rollbackRequests = <({ConfigTrack track, int version})>[];
  (int, String) systemValue = (0, jsonEncode(defaultV3SystemConfig()));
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

Widget _app(AdminState state) => _material(AdminShell(state: state));

void _viewport(WidgetTester tester, Size size) {
  tester.view.physicalSize = size;
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.resetPhysicalSize);
  addTearDown(tester.view.resetDevicePixelRatio);
}

void main() {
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

  testWidgets('系统模型 URL 独立保存且不推进用户版本或回写秘密状态', (tester) async {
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
          body: ConfigFormPage(
            store: state.systemConfig,
            page: configPagesV3.singleWhere((p) => p.navId == 'v3:models'),
            disabledRule: v3FieldDisabled,
          ),
        ),
      ),
    );
    await tester.pumpAndSettle();

    expect(find.byType(ProviderSecretField), findsNWidgets(2));
    expect(find.text('文本模型'), findsNWidgets(2));
    expect(find.text('视频模型'), findsNWidgets(2));
    expect(find.text('模型提供方'), findsNothing);
    expect(find.byKey(const Key('v3-template-summary')), findsNothing);
    expect(find.byIcon(Icons.visibility), findsNothing);
    expect(find.byIcon(Icons.visibility_off), findsNWidgets(2));
    expect(find.byKey(const Key('provider-key-save-deepseek')), findsNothing);
    expect(find.byKey(const Key('provider-key-save-minimax')), findsNothing);
    expect(find.byIcon(Icons.copy), findsNothing);

    for (final labels in [
      ['DeepSeek URL', 'DeepSeek Key', 'DeepSeek 固定模型'],
      ['MiniMax H3 URL', 'MiniMax H3 Key', 'MiniMax 固定模型'],
    ]) {
      final positions = [
        for (final label in labels)
          tester.getTopLeft(find.text(label, findRichText: true)),
      ];
      expect(positions[0].dy, lessThan(positions[1].dy));
      expect(positions[1].dy, lessThan(positions[2].dy));
      expect(positions[0].dx, positions[1].dx);
      expect(positions[1].dx, positions[2].dx);
    }

    final urlField = find.byWidgetPredicate(
      (widget) =>
          widget is TextField &&
          widget.controller?.text == 'https://deepseek.old',
    );
    expect(urlField, findsOneWidget);
    await tester.enterText(urlField, 'https://deepseek.new');
    await tester.pump(const Duration(milliseconds: 900));
    expect(api.systemPutPayloads, isEmpty);
    expect(api.putCallTracks, isEmpty);
    expect(api.keyRequests, isEmpty);
    await tester.pump(const Duration(milliseconds: 200));
    await tester.pumpAndSettle();

    expect(api.systemPutPayloads, hasLength(1));
    expect(api.putCallTracks, isEmpty);
    expect(api.historyRequests, isEmpty);
    expect(api.rollbackRequests, isEmpty);
    expect(api.keyRequests, isEmpty);
    expect(state.systemConfig.version, 0);
    expect(state.paramsV3.version, 5);
    expect(getPath(state.systemConfig.data, 'server.deepseek.url'), 'https://deepseek.new');
    expect(getPath(state.systemConfig.data, 'server.minimax.url'), 'https://minimax.example');
    expect(state.systemConfig.providerSecrets.deepseek.maskedKey, 'deep***');
    expect(state.systemConfig.providerSecrets.minimax.maskedKey, 'mini***');
    expect(jsonEncode(state.systemConfig.data), isNot(contains('masked_key')));
    expect(jsonEncode(state.systemConfig.data), isNot(contains('deep***')));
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
    expect(find.byKey(const Key('nav-item-v3:models')), findsOneWidget);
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

  testWidgets('状态栏三个功能入口按序排列并同步工作模式', (tester) async {
    _viewport(tester, const Size(1280, 900));
    final api = _TrackApi();
    final state = await _loggedState(api);
    addTearDown(state.dispose);
    await tester.pumpWidget(_app(state));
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
      tester.getTopLeft(find.ancestor(
        of: find.text('CPU 0%'),
        matching: find.byType(Container),
      ).first).dx,
      8,
    );
    expect(find.descendant(of: deps, matching: find.text('依赖检查')), findsOneWidget);
    expect(find.descendant(of: entry, matching: find.text('生成模式')), findsOneWidget);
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

    await tester.tap(entry);
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('work-mode-dialog')), findsOneWidget);
    await tester.tap(find.byKey(const Key('work-mode-traditional')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('work-mode-confirm')));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('work-mode-dialog')), findsNothing);
    expect(find.byKey(const Key('nav-item-v2:master')), findsOneWidget);
    expect(find.descendant(of: entry, matching: find.text('切片模式')), findsOneWidget);

    await tester.tap(entry);
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('work-mode-ai')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('work-mode-confirm')));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('nav-item-v3:templates')), findsOneWidget);
    expect(find.descendant(of: entry, matching: find.text('生成模式')), findsOneWidget);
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
    expect(find.byKey(const Key('nav-group-system-config')), findsNothing);
    expect(find.byKey(const Key('nav-item-v3:models')), findsNothing);
    expect(find.byKey(const Key('nav-item-v3:templates')), findsNothing);
    expect(find.byKey(const ValueKey('v2:master')), findsOneWidget);
    expect(api.requestTracks, [ConfigTrack.v2]);

    await tester.tap(find.byKey(const Key('config-version-v3')));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('config-version-dialog')), findsOneWidget);
    expect(find.byKey(const Key('nav-group-system-config')), findsOneWidget);
    expect(find.byKey(const Key('nav-item-v3:templates')), findsOneWidget);
    expect(find.byKey(const Key('nav-item-v3:models')), findsOneWidget);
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
    expect(find.byKey(const Key('nav-item-v3:models')), findsOneWidget);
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
    expect(find.byKey(const Key('nav-item-v3:models')), findsOneWidget);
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
    expect(windowCard.right, 1252);

    tester.view.physicalSize = const Size(2560, 1080);
    await tester.pumpAndSettle();

    final fullscreenCard = tester.getRect(card);
    expect(fullscreenCard.left, windowCard.left);
    expect(fullscreenCard.right, 2532);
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
    expect(tester.getTopLeft(firstCard).dx, 264);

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
