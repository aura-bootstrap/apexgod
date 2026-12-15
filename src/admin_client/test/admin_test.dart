import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:flutter/material.dart';
import 'package:flutter/gestures.dart';
import 'package:flutter/services.dart';
import 'package:flutter_localizations/flutter_localizations.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_admin_client/api.dart';
import 'package:fengshen_admin_client/config_def.dart';
import 'package:fengshen_admin_client/diff.dart';
import 'package:fengshen_admin_client/main.dart';
import 'package:fengshen_admin_client/pages/config_form_page.dart';
import 'package:fengshen_admin_client/pages/versions_page.dart';
import 'package:fengshen_admin_client/params_store.dart';
import 'package:fengshen_admin_client/state.dart';
import 'package:fengshen_admin_client/theme.dart';
import 'package:fengshen_admin_client/token_store.dart';
import 'package:fengshen_admin_client/util.dart';
import 'package:fengshen_admin_client/window_frame.dart';
import 'package:fengshen_admin_client/widgets/page_banner.dart';
import 'package:fengshen_admin_client/widgets/param_field.dart';

Map<String, dynamic> _sixDomainConfig({
  int targetDuration = 900,
  String? note,
  int cropMin = 600,
  int cropMax = 720,
  bool includeCroppingDetails = true,
  int workerCount = 1,
  int versionsPerTask = 1,
  int decoderThreads = 1,
  int filterThreads = 1,
  int complexFilterThreads = 1,
  int encoderThreads = 1,
  bool includeTaskMetadata = false,
}) {
  final master = <String, dynamic>{
    'assembly': {'target_duration_sec': targetDuration},
    if (includeCroppingDetails)
      'cropping': {
        'mode': 'shuffle',
        'window_duration_sec': {'min': cropMin, 'max': cropMax},
        'max_head_trim_sec': 1.5,
        'shuffle_segment_count': {'min': 6, 'max': 12},
      },
  };
  if (note != null) master['note'] = note;
  return {
    if (includeTaskMetadata) 'project': '传奇',
    if (includeTaskMetadata) 'src_dir': r'W:\x',
    'master': master,
    'dedup': <String, dynamic>{},
    'overlay': <String, dynamic>{},
    'encoding': <String, dynamic>{},
    'spec': <String, dynamic>{},
    'concurrency': {
      'task_scheduling': {
        'worker_count': workerCount,
        'versions_per_task': versionsPerTask,
      },
      'ffmpeg_threads': {
        'decoder_threads': decoderThreads,
        'filter_threads': filterThreads,
        'complex_filter_threads': complexFilterThreads,
        'encoder_threads': encoderThreads,
      },
    },
  };
}

String _sixDomainJson({
  int targetDuration = 900,
  String? note,
  int cropMin = 600,
  int cropMax = 720,
  bool includeCroppingDetails = true,
  int workerCount = 1,
  int versionsPerTask = 1,
  int decoderThreads = 1,
  int filterThreads = 1,
  int complexFilterThreads = 1,
  int encoderThreads = 1,
  bool includeTaskMetadata = false,
}) => jsonEncode(_sixDomainConfig(
  targetDuration: targetDuration,
  note: note,
  cropMin: cropMin,
  cropMax: cropMax,
  includeCroppingDetails: includeCroppingDetails,
  workerCount: workerCount,
  versionsPerTask: versionsPerTask,
  decoderThreads: decoderThreads,
  filterThreads: filterThreads,
  complexFilterThreads: complexFilterThreads,
  encoderThreads: encoderThreads,
  includeTaskMetadata: includeTaskMetadata,
));

Map<String, dynamic> _mutableSubtitleDefaults() =>
    (jsonDecode(jsonEncode(subtitleDefaults)) as Map).cast<String, dynamic>();

Map<String, dynamic> _configWithSubtitle({
  String mode = 'off',
  Map<String, dynamic>? subtitle,
}) {
  final config = _sixDomainConfig();
  config['subtitle'] = subtitle ?? _mutableSubtitleDefaults();
  if (subtitle == null && mode != 'off') {
    (config['subtitle'] as Map<String, dynamic>)['processing']['mode'] = mode;
  }
  return config;
}

Directory _repositoryRoot() {
  final starts = <Directory>[Directory.current.absolute];
  if (Platform.script.scheme == 'file') {
    starts.add(File.fromUri(Platform.script).parent.absolute);
  }
  for (final start in starts) {
    var current = start;
    for (var depth = 0; depth < 12; depth++) {
      if (File(
        '${current.path}/src/billing_server/internal/core/params_defaults.json',
      ).existsSync()) {
        return current;
      }
      if (current.parent.path == current.path) break;
      current = current.parent;
    }
  }
  throw StateError('无法从 ${Directory.current.path} 定位仓库根目录');
}

Map<String, Object?> _leafValues(Map<dynamic, dynamic> map, [String prefix = '']) {
  final result = <String, Object?>{};
  for (final entry in map.entries) {
    final path = prefix.isEmpty ? '${entry.key}' : '$prefix.${entry.key}';
    final value = entry.value;
    if (value is Map) {
      result.addAll(_leafValues(value, path));
    } else {
      result[path] = value;
    }
  }
  return result;
}

/// 简化版服务端补全:仅填充测试所需缺项(master.cropping.mode 默认 shuffle)。
void _fillMissingDefaults(Map<String, dynamic> m) {
  final master = m.putIfAbsent('master', () => <String, dynamic>{});
  if (master is Map<String, dynamic>) {
    final cropping = master.putIfAbsent('cropping', () => <String, dynamic>{});
    if (cropping is Map<String, dynamic>) {
      cropping.putIfAbsent('mode', () => 'shuffle');
    }
  }
}

/// 假管理 API:记录调用参数,可注入错误。会话/角色/账号/乐观锁全覆盖。
class _FakeApi extends AdminApi {
  _FakeApi() : super('', '');

  // ---- 会话 / 角色 ----
  String username = 'admin1';
  String role = 'admin';
  Object? loginError;
  Object? meError;
  int logoutCalls = 0;
  ({String current, String next})? lastChange;
  Object? changePasswordError;

  // ---- 账号管理(root)----
  List<AdminUser> users = [];
  Object? usersError;
  int listCount = 0;
  ({String user, String pass})? lastCreate;
  Object? createError;
  ({String user, String status, int version})? lastStatus;
  Object? statusError;
  ({String user, String pass, int version})? lastReset;
  Object? resetError;
  ({String user, int version})? lastDelete;
  Object? deleteError;

  // ---- 业务 ----
  Object? generateError;
  List<String> generated = ['AAAA-BBBB-CCCC-DDDD', 'EEEE-FFFF-0000-1111'];
  CardPage cardsPage = const CardPage([], '');
  final cardPages = <String, CardPage>{};
  final pendingCardPages = <Completer<CardPage>>[];
  final cardRequests = <({String cursor, int limit})>[];
  ({String key, String op, String reason})? lastOp;
  Map<String, String>? lastCardsQuery; // 由 cards() 的 filter 拼装结果
  List<AuditRow> auditRows = [];
  (int, String) paramsValue = (3, _sixDomainJson());
  Object? paramsError; // 注入 NO_PARAMS/500 等,模拟加载失败
  int? putBaseVersion;
  Map<String, dynamic>? lastPutPayload;
  int putResultVersion = 4;
  Object? putParamsError;
  // PUT 后服务端态回调(补全后的完整 payload + 新版本):设置后 putParams 同步刷新
  // paramsValue 并返回该版本,模拟服务端「保存即补全」。
  (int, String) Function(Map<String, dynamic> payload)? putCompletes;

  @override
  Future<Session> login(String u, String p) async {
    final e = loginError;
    if (e != null) throw e;
    return Session('tok-$u', username, role, loginRemember);
  }

  // ---- 状态栏整机资源占用 ----
  Map<String, dynamic> usageValue = {
    'cpu_usage': 13.0,
    'gpu_usage': 6.0,
    'mem_usage': 68.0,
  };

  @override
  Future<Map<String, dynamic>> resourceUsage() async => usageValue;

  // ---- 记住令牌换发(T8/T11)----
  String loginRemember = ''; // login 返回的记住令牌(空=不触发持久化,兼容既有测试)
  Object? renewError = const ApiException(401, 'UNAUTHORIZED', '无记住会话');
  int renewCalls = 0; // renew 被调次数(启动还原/在途自愈断言点)
  String renewToken = 'tok-renewed'; // 换发返回的新会话令牌
  String renewRemember = 'rtok-rotated'; // 换发返回的旋转后新记住令牌

  @override
  Future<Session> renew() async {
    renewCalls++;
    final e = renewError;
    if (e != null) throw e;
    return Session(renewToken, username, role, renewRemember);
  }

  @override
  Future<({String username, String role})> me() async {
    final e = meError;
    if (e != null) throw e;
    return (username: username, role: role);
  }

  @override
  Future<void> logout({bool revoke = true}) async {
    logoutCalls++;
  }

  @override
  Future<void> changePassword(String current, String next) async {
    final e = changePasswordError;
    if (e != null) throw e;
    lastChange = (current: current, next: next);
  }

  @override
  Future<List<AdminUser>> listUsers() async {
    listCount++;
    final e = usersError;
    if (e != null) throw e;
    return users;
  }

  @override
  Future<void> createUser(String u, String p) async {
    final e = createError;
    if (e != null) throw e;
    lastCreate = (user: u, pass: p);
  }

  @override
  Future<void> setUserStatus(String u, String s, int v) async {
    final e = statusError;
    if (e != null) throw e;
    lastStatus = (user: u, status: s, version: v);
  }

  @override
  Future<void> resetUserPassword(String u, String p, int v) async {
    final e = resetError;
    if (e != null) throw e;
    lastReset = (user: u, pass: p, version: v);
  }

  @override
  Future<void> deleteUser(String u, int v) async {
    final e = deleteError;
    if (e != null) throw e;
    lastDelete = (user: u, version: v);
  }

  @override
  Future<CardPage> cards(
    CardFilter f, {
    String cursor = '',
    int limit = 50,
  }) async {
    lastCardsQuery = f.toQuery();
    cardRequests.add((cursor: cursor, limit: limit));
    if (pendingCardPages.isNotEmpty) {
      return pendingCardPages.removeAt(0).future;
    }
    return cardPages[cursor] ?? cardsPage;
  }

  @override
  Future<List<String>> generate({
    required int count,
    required String batch,
    required int validDays,
    String note = '',
  }) async {
    final e = generateError;
    if (e != null) throw e;
    return generated;
  }

  @override
  Future<void> cardOp(String key, String op, String reason) async {
    lastOp = (key: key, op: op, reason: reason);
  }

  @override
  Future<ParamsSnapshot> params() async {
    final e = paramsError;
    if (e != null) throw e;
    return ParamsSnapshot(paramsValue.$1, paramsValue.$2);
  }

  @override
  Future<int> putParams(
    Map<String, dynamic> payload, {
    required int baseVersion,
  }) async {
    putBaseVersion = baseVersion;
    lastPutPayload = payload;
    final e = putParamsError;
    if (e != null) throw e;
    final c = putCompletes;
    if (c != null) {
      paramsValue = c(payload);
      return paramsValue.$1;
    }
    return putResultVersion;
  }

  // ---- 版本管理 ----
  List<ParamHistEntry> hist = const [];
  Map<int, ParamHistDetail> histDetails = const {};
  Object? histDetailError;
  final histDetailRequests = <int>[];
  Future<ParamHistDetail> Function(int)? histDetailHook; // 延迟/乱序响应模拟
  int rollbackResult = 0;
  Object? rollbackError;
  int? lastRollback;

  @override
  Future<List<ParamHistEntry>> paramsHistory() async => hist;

  @override
  Future<ParamHistDetail> paramsHistoryDetail(int version) async {
    histDetailRequests.add(version);
    final hook = histDetailHook;
    if (hook != null) return hook(version);
    final e = histDetailError;
    if (e != null) throw e;
    final d = histDetails[version];
    if (d == null) {
      throw const ApiException(400, 'BAD_REQUEST', '历史版本不存在');
    }
    return d;
  }

  @override
  Future<int> rollbackParams(int version) async {
    final e = rollbackError;
    if (e != null) throw e;
    lastRollback = version;
    final historical = histDetails[version];
    if (historical != null && rollbackResult > 0) {
      paramsValue = (rollbackResult, jsonEncode(historical.payload));
    }
    return rollbackResult;
  }

  // ---- 配置版本锁定线 ----
  List<ParamLockEntry> locks = [];
  ({int version, String max})? lastLockCreate;
  Map<String, dynamic>? lastLockPayload;
  Object? lockCreateError;
  int? lastLockDelete;
  Object? lockDeleteError;

  @override
  Future<List<ParamLockEntry>> paramLocks() async => locks;

  @override
  Future<ParamLockEntry> createParamLock(
    int version,
    String maxClientVersion,
  ) async {
    final e = lockCreateError;
    if (e != null) throw e;
    lastLockCreate = (version: version, max: maxClientVersion);
    lastLockPayload = histDetails[version]?.payload;
    final entry = ParamLockEntry(
      locks.length + 1,
      maxClientVersion,
      version,
      1759737600,
      username,
    );
    locks = [...locks, entry];
    return entry;
  }

  @override
  Future<void> deleteParamLock(int id) async {
    final e = lockDeleteError;
    if (e != null) throw e;
    lastLockDelete = id;
    locks = [for (final l in locks) if (l.id != id) l];
  }

  @override
  Future<List<AuditRow>> audit(String cardKey, {String account = ''}) async =>
      auditRows;

  // ---- 单卡详情(审计页明文改写用)----
  AdminCard? cardDetail; // null → 抛 NOT_FOUND,模拟卡记录拿不到

  @override
  Future<AdminCard> card(String key) async {
    final c = cardDetail;
    if (c == null) throw const ApiException(404, 'NOT_FOUND', '授权码不存在');
    return c;
  }
}

AdminState _stateWith(_FakeApi api) {
  final st = AdminState();
  st.apiFactory = (_, _) => api;
  return st;
}

Widget _app(AdminState st) => MaterialApp(
  locale: const Locale('zh', 'CN'),
  localizationsDelegates: const [
    GlobalMaterialLocalizations.delegate,
    GlobalWidgetsLocalizations.delegate,
    GlobalCupertinoLocalizations.delegate,
  ],
  supportedLocales: const [Locale('zh', 'CN'), Locale('en')],
  theme: buildAppTheme(),
  home: AnimatedBuilder(
    animation: st,
    builder: (context, _) => st.loggedIn
        ? AdminShell(state: st)
        : const SizedBox(),
  ),
);

Future<void> _openVersions(WidgetTester t) async {
  await t.ensureVisible(find.text('版本管理'));
  await t.pump();
  await t.tap(find.text('版本管理'));
  await t.pumpAndSettle();
}

/// 按 labelText 定位输入框(对话框/页面里同名类型多,用标签精确取)。
Finder _field(String label) => find.byWidgetPredicate(
  (w) => w is TextField && w.decoration?.labelText == label,
);

/// 宽屏(≥900)视口:走侧栏布局。
void _wide(WidgetTester t) {
  t.view.physicalSize = const Size(1280, 860);
  t.view.devicePixelRatio = 1.0;
  addTearDown(t.view.resetPhysicalSize);
}

AdminCard demoCard({
  String key = 'AAAA-BBBB-CCCC-DDDD',
  String status = 'bound',
  String machine = 'cda717b2e3f4a5b6c7d8e9f0',
  String deviceId = '',
  String note = '',
  int createdAt = 1756800000,
}) => AdminCard(
  pk: key,
  status: status,
  machineHash: machine,
  deviceId: deviceId,
  validDays: 365,
  batch: '2026-09',
  note: note,
  createdAt: createdAt,
  expiresAt: 1893456000,
);

void main() {
  setUp(() {
    clearAuth();
  });

  testWidgets('配置导航仅含当前 id,前段与普通配置项按原始 id 打开', (t) async {
    _wide(t);
    final api = _FakeApi();
    final st = _stateWith(api);
    await st.login('admin1', 'pw');
    await t.pumpWidget(_app(st));
    await t.pumpAndSettle();

    expect(find.byKey(const Key('nav-item-clip')), findsNothing);
    expect(find.byKey(const Key('nav-item-v2:clip')), findsNothing);
    expect(find.byKey(const Key('nav-item-v2:master')), findsOneWidget);
    expect(find.byKey(const Key('nav-item-v2:dedup')), findsOneWidget);

    await t.tap(find.byKey(const Key('nav-item-v2:master')));
    await t.pumpAndSettle();
    expect(find.byKey(const ValueKey('v2:master')), findsOneWidget);

    await t.tap(find.byKey(const Key('nav-item-v2:dedup')));
    await t.pumpAndSettle();
    expect(find.byKey(const ValueKey('v2:dedup')), findsOneWidget);
  });

  testWidgets('导航 id 失效时通用回落首项', (t) async {
    _wide(t);
    final api = _FakeApi()
      ..username = 'root'
      ..role = 'root';
    final st = _stateWith(api);
    await st.login('root', 'pw');
    await t.pumpWidget(_app(st));
    await t.pumpAndSettle();

    await t.tap(find.byKey(const Key('nav-item-users')));
    await t.pumpAndSettle();
    expect(find.text('账号管理'), findsNWidgets(2));

    // 角色收回 root 后,原 users id 不再存在;外壳应回落授权码而非保留失效页。
    api.role = 'admin';
    await st.resume();
    await t.pumpAndSettle();
    expect(find.byKey(const Key('nav-item-users')), findsNothing);
    expect(find.text('授权码'), findsNWidgets(2));
    expect(api.cardRequests, hasLength(2));
  });

  test('配置 Schema 审计:178 字段/规范层级同构/范围单键/插帧归时域处理', () {
    final fields = configPages
        .expand((page) => page.groups)
        .expand((group) => group.fields)
        .toList();
    expect(fields, hasLength(179));
    expect(configPages.map((page) => page.navId),
        ['master', 'subtitle', 'dedup', 'overlay', 'encoding', 'spec', 'concurrency']);
    final subtitleProcessing = configPages
        .singleWhere((page) => page.navId == 'subtitle')
        .groups
        .singleWhere((group) => group.title == '处理模式');
    expect(subtitleProcessing.fields.single.key, 'subtitle.processing.mode');
    final master = configPages.singleWhere((page) => page.navId == 'master');
    expect(master.groups.map((group) => group.title), [
      '拼接', '重叠检测', '裁剪', '镜头吸附', '帧缺陷避开', '片头片尾拼接', '段间转场',
    ]);
    expect(master.groups.map((group) => group.section),
        ['', '', '取段', '取段', '取段', '拼接', '拼接']);
    final migrated = master.groups.skip(2).expand((group) => group.fields).toList();
    expect(migrated, hasLength(19));
    expect(migrated.every((field) => field.key.startsWith('master.')), isTrue);
    for (final page in configPages) {
      for (final group in page.groups) {
        expect(group.fields, isNotEmpty, reason: '${page.navId}/${group.title} 空栏目');
        for (final field in group.fields) {
          final parts = field.key.split('.');
          expect(parts, hasLength(3), reason: '${field.key} 必须严格三级');
          expect(parts.first, page.navId, reason: '${field.key} 页面归属');
        }
        expect(group.fields.map((field) => field.key.split('.')[1]).toSet(),
            hasLength(1), reason: '${page.navId}/${group.title} 必须同一栏目对象');
      }
    }
    expect(fields.any((field) => field.key.endsWith('.min')), isFalse);
    expect(fields.any((field) => field.key.endsWith('.max')), isFalse);

    final dedup = configPages.singleWhere((page) => page.navId == 'dedup');
    final temporal = dedup.groups.singleWhere((group) => group.title == '时域处理');
    expect(temporal.fields.map((field) => field.key), containsAll([
      'dedup.temporal_processing.interpolation_probability',
      'dedup.temporal_processing.interpolation_mode',
      'dedup.temporal_processing.black_frame_ratio',
      'dedup.temporal_processing.drop_probability',
      'dedup.temporal_processing.drop_candidates_fps',
    ]));
    final geometry = dedup.groups.singleWhere((group) => group.title == '几何变换');
    expect(geometry.fields.map((field) => field.key), containsAll([
      'dedup.geometry_transform.drift_amplitude_px',
      'dedup.geometry_transform.drift_speed_px_per_sec',
      'dedup.geometry_transform.drift_path',
      'dedup.geometry_transform.zoom_keyframe_ratio',
      'dedup.geometry_transform.zoom_ease',
    ]));
    final softGlow = dedup.groups.singleWhere((group) => group.title == '分层柔光');
    expect(softGlow.fields.map((field) => field.key), [
      'dedup.soft_glow.probability',
      'dedup.soft_glow.blend_mode',
      'dedup.soft_glow.opacity',
      'dedup.soft_glow.implementation',
      'dedup.soft_glow.sigma',
    ]);
  });

  test('字幕静态契约:admin 声明与 billing/user/dev 默认路径和值一致', () {
    final root = _repositoryRoot();
    final adminLeaves = _leafValues({'subtitle': subtitleDefaults});
    final subtitleFields = configPages
        .singleWhere((page) => page.navId == 'subtitle')
        .groups
        .expand((group) => group.fields)
        .map((field) => field.key)
        .toSet();
    expect(subtitleFields, adminLeaves.keys.toSet());

    final billing = jsonDecode(File(
      '${root.path}/src/billing_server/internal/core/params_defaults.json',
    ).readAsStringSync()) as Map<String, dynamic>;
    expect(_leafValues({'subtitle': billing['subtitle']}), adminLeaves);

    // path: (Go 结构体, Go 字段, JSON 标签)。同时校验 user/dev 的 wire 路径。
    const goFields = {
      'subtitle.processing.mode': ('SubtitleProcessingCfg', 'Mode', 'mode'),
      'subtitle.detection.inpaint_mode': ('SubtitleDetectionCfg', 'InpaintMode', 'inpaint_mode'),
      'subtitle.detection.ocr_model': ('SubtitleDetectionCfg', 'OCRModel', 'ocr_model'),
      'subtitle.detection.band_start': ('SubtitleDetectionCfg', 'BandStart', 'band_start'),
      'subtitle.detection.scene_threshold': ('SubtitleDetectionCfg', 'SceneThreshold', 'scene_threshold'),
      'subtitle.detection.close_gap': ('SubtitleDetectionCfg', 'CloseGap', 'close_gap'),
      'subtitle.detection.edge_pad': ('SubtitleDetectionCfg', 'EdgePad', 'edge_pad'),
      'subtitle.detection.motion': ('SubtitleDetectionCfg', 'Motion', 'motion'),
      'subtitle.detection.alpha': ('SubtitleDetectionCfg', 'Alpha', 'alpha'),
      'subtitle.detection.grain': ('SubtitleDetectionCfg', 'Grain', 'grain'),
      'subtitle.text.conversion': ('SubtitleTextCfg', 'Conversion', 'conversion'),
      'subtitle.text.rewrite': ('SubtitleTextCfg', 'Rewrite', 'rewrite'),
      'subtitle.style.override_font': ('SubtitleStyleCfg', 'OverrideFont', 'override_font'),
      'subtitle.style.font_file': ('SubtitleStyleCfg', 'FontFile', 'font_file'),
      'subtitle.style.font_size': ('SubtitleStyleCfg', 'FontSize', 'font_size'),
      'subtitle.style.auto_fit_font_size': ('SubtitleStyleCfg', 'AutoFitFontSize', 'auto_fit_font_size'),
      'subtitle.style.max_lines': ('SubtitleStyleCfg', 'MaxLines', 'max_lines'),
      'subtitle.style.bottom_margin': ('SubtitleStyleCfg', 'BottomMargin', 'bottom_margin'),
      'subtitle.style.outline': ('SubtitleStyleCfg', 'Outline', 'outline'),
      'subtitle.style.shadow': ('SubtitleStyleCfg', 'Shadow', 'shadow'),
      'subtitle.output.write_srt': ('SubtitleOutputCfg', 'WriteSRT', 'write_srt'),
      'subtitle.output.write_ass': ('SubtitleOutputCfg', 'WriteASS', 'write_ass'),
      'subtitle.output.burn_in': ('SubtitleOutputCfg', 'BurnIn', 'burn_in'),
      'subtitle.output.verify': ('SubtitleOutputCfg', 'Verify', 'verify'),
      'subtitle.output.crf': ('SubtitleOutputCfg', 'CRF', 'crf'),
    };
    expect(goFields.keys.toSet(), adminLeaves.keys.toSet());

    for (final client in ['user', 'dev']) {
      final source = File(
        '${root.path}/src/engine/internal/$client/config/subtitle.go',
      ).readAsStringSync();
      for (final entry in goFields.entries) {
        final (structName, fieldName, tag) = entry.value;
        final struct = RegExp(
          'type $structName struct \\{([\\s\\S]*?)\\}',
        ).firstMatch(source);
        expect(struct, isNotNull, reason: '$client 缺少 $structName');
        expect(
          RegExp('$fieldName\\s+[^\\n]+`json:"$tag"`')
              .hasMatch(struct!.group(1)!),
          isTrue,
          reason: '$client ${entry.key} 的 Go/JSON 路径漂移',
        );
      }

      final start = source.indexOf('func DefaultSubtitle() SubtitleCfg {');
      final end = source.indexOf('// SubtitleOverlay', start);
      expect(start, greaterThanOrEqualTo(0));
      expect(end, greaterThan(start));
      final defaults = source.substring(start, end);
      for (final entry in goFields.entries) {
        final fieldName = entry.value.$2;
        final match = RegExp(
          '\\b$fieldName:\\s*("(?:[^"\\\\]|\\\\.)*"|true|false|-?\\d+(?:\\.\\d+)?)',
        ).firstMatch(defaults);
        final expected = adminLeaves[entry.key];
        Object? actual;
        if (match == null) {
          // Go 零值字段无需在 composite literal 中重复写出。
          expect(expected == false || expected == 0, isTrue,
              reason: '$client ${entry.key} 缺少非零默认值');
          actual = expected;
        } else {
          final token = match.group(1)!;
          if (token == 'true' || token == 'false') {
            actual = token == 'true';
          } else if (token.startsWith('"')) {
            actual = jsonDecode(token);
          } else {
            actual = num.parse(token);
          }
        }
        expect(actual, expected, reason: '$client ${entry.key} 默认值漂移');
      }
    }
  });

  test('字幕自动适配与手动字号置灰规则一致', () {
    final config = _configWithSubtitle(mode: 'remaster');
    expect(subtitleAutoFitEffective(config), isTrue);
    expect(fieldDisabled(config, 'subtitle.style.font_size'), isTrue);

    setPath(config, 'subtitle.style.auto_fit_font_size', false);
    setPath(config, 'subtitle.style.font_size', 48);
    expect(subtitleAutoFitEffective(config), isFalse);
    expect(fieldDisabled(config, 'subtitle.style.font_size'), isFalse);

    final legacy = _configWithSubtitle(mode: 'remaster');
    final style = legacy['subtitle']['style'] as Map<String, dynamic>;
    style.remove('auto_fit_font_size');
    style['font_size'] = 24;
    expect(subtitleAutoFitEffective(legacy), isFalse);
    style['font_size'] = 0;
    expect(subtitleAutoFitEffective(legacy), isTrue);
  });

  testWidgets('管理端字幕自动适配开关联动手动字号并保存', (t) async {
    t.view.physicalSize = const Size(1440, 1200);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    addTearDown(t.view.resetDevicePixelRatio);

    final api = _FakeApi();
    api.paramsValue = (1, jsonEncode(_configWithSubtitle(mode: 'remaster')));
    final st = _stateWith(api);
    addTearDown(st.dispose);
    await st.login('admin1', 'pw');
    final page = configPages.singleWhere((item) => item.navId == 'subtitle');
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(
        body: ConfigFormPage(
          store: st.paramsV2,
          page: page,
          disabledRule: fieldDisabled,
        ),
      ),
    ));
    await t.pumpAndSettle();

    await t.tap(find.byKey(const Key('config-section-nav-subtitle-3')));
    await t.pumpAndSettle();
    final autoField = find.byWidgetPredicate(
      (widget) =>
          widget is FieldShell &&
          widget.def.key == 'subtitle.style.auto_fit_font_size',
    );
    await t.ensureVisible(autoField);
    await t.pumpAndSettle();
    expect(getPath(st.paramsV2.data, 'subtitle.style.auto_fit_font_size'),
        isTrue);
    expect(fieldDisabled(st.paramsV2.data, 'subtitle.style.font_size'), isTrue);

    await t.tap(find.descendant(
      of: autoField,
      matching: find.byType(Switch),
    ));
    await t.pump();
    expect(getPath(st.paramsV2.data, 'subtitle.style.auto_fit_font_size'),
        isFalse);
    expect(getPath(st.paramsV2.data, 'subtitle.style.font_size'), 48);
    expect(fieldDisabled(st.paramsV2.data, 'subtitle.style.font_size'), isFalse);
    await t.pump(const Duration(seconds: 1));
    await t.pump();
    expect(getPath(api.lastPutPayload!, 'subtitle.style.auto_fit_font_size'),
        isFalse);
    expect(getPath(api.lastPutPayload!, 'subtitle.style.font_size'), 48);

    await t.tap(find.descendant(
      of: autoField,
      matching: find.byType(Switch),
    ));
    await t.pump();
    expect(getPath(st.paramsV2.data, 'subtitle.style.auto_fit_font_size'),
        isTrue);
    expect(getPath(st.paramsV2.data, 'subtitle.style.font_size'), 0);
    expect(fieldDisabled(st.paramsV2.data, 'subtitle.style.font_size'), isTrue);
    await t.pump(const Duration(seconds: 1));
    await t.pump();
    expect(getPath(api.lastPutPayload!, 'subtitle.style.auto_fit_font_size'),
        isTrue);
    expect(getPath(api.lastPutPayload!, 'subtitle.style.font_size'), 0);
  });

  testWidgets('旧配置缺 subtitle 时表单显示默认值且不迁移原始数据', (t) async {
    final mode = configPages
        .singleWhere((page) => page.navId == 'subtitle')
        .groups.singleWhere((group) => group.title == '处理模式')
        .fields.single;
    final detection = configPages
        .singleWhere((page) => page.navId == 'subtitle')
        .groups.singleWhere((group) => group.title == '检测与修复')
        .fields.singleWhere((field) => field.key == 'subtitle.detection.band_start');
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: Column(children: [
        buildFieldControl(def: mode, value: null, onChanged: (_, _) {}),
        buildFieldControl(def: detection, value: null, onChanged: (_, _) {}),
        buildFieldControl(
          def: configPages
              .singleWhere((page) => page.navId == 'subtitle')
              .groups.singleWhere((group) => group.title == '台词文本')
              .fields.last,
          value: false,
          onChanged: (_, _) {},
        ),
      ])),
    ));
    expect(find.text('保留原字幕 (off)'), findsOneWidget);
    expect(find.text('0.58'), findsOneWidget);
    expect(find.text('已关闭'), findsOneWidget);
  });

  test('字幕 JSON:非法 remaster 拒绝,未知扩展保留,旧 Schema 不迁移', () async {
    final api = _FakeApi();
    final st = _stateWith(api);
    addTearDown(st.dispose);
    await st.login('admin1', 'pw');
    final store = st.paramsV2;
    store.applyRemote({'marker': 'base'}, version: 1);

    final invalid = _configWithSubtitle(mode: 'remaster');
    (invalid['subtitle'] as Map<String, dynamic>)['output']['burn_in'] = false;
    store.editFromJsonText(jsonEncode(invalid));
    expect(store.data, {'marker': 'base'});
    expect(store.jsonError, contains('subtitle.output.burn_in'));
    await store.mergeConfigAndSave(invalid);
    expect(api.lastPutPayload, isNull);
    expect(store.data, {'marker': 'base'});

    final valid = _configWithSubtitle(mode: 'remove');
    final subtitle = valid['subtitle'] as Map<String, dynamic>;
    (subtitle['output'] as Map<String, dynamic>)['write_srt'] = false;
    valid['future_domain'] = {'token': 'keep'};
    store.editFromJsonText(jsonEncode(valid));
    expect(getPath(store.data, 'subtitle.output.write_srt'), isFalse);
    expect(getPath(store.data, 'future_domain.token'), 'keep');

    store.editFromForm('subtitle.detection.motion', false);
    expect(getPath(store.data, 'subtitle.detection.motion'), isFalse);
    expect(getPath(store.data, 'future_domain.token'), 'keep');

    store.applyRemote(_sixDomainConfig(), version: 2);
    expect(store.data.containsKey('subtitle'), isFalse);
    expect(store.prettyJson.contains('subtitle'), isFalse);
  });

  test('多字幕块显式 false/0 经 JSON 编辑与保存保持原值', () async {
    final api = _FakeApi();
    final st = _stateWith(api);
    addTearDown(st.dispose);
    await st.login('admin1', 'pw');
    final store = st.paramsV2;
    store.applyRemote({'marker': 'base'}, version: 1);
    final config = _configWithSubtitle(mode: 'remaster');
    final subtitle = config['subtitle'] as Map<String, dynamic>;
    (subtitle['text'] as Map<String, dynamic>)['conversion'] = 'none';
    (subtitle['text'] as Map<String, dynamic>)['rewrite'] = false;
    (subtitle['style'] as Map<String, dynamic>)['override_font'] = false;
    (subtitle['style'] as Map<String, dynamic>)['font_size'] = 0;
    (subtitle['detection'] as Map<String, dynamic>)['motion'] = false;
    (subtitle['output'] as Map<String, dynamic>)['verify'] = false;
    (subtitle['output'] as Map<String, dynamic>)['crf'] = 0;

    store.editFromJsonText(jsonEncode(config));
    expect(store.jsonError, isEmpty);
    await store.mergeConfigAndSave(store.data);
    expect(getPath(api.lastPutPayload!, 'subtitle.processing.mode'), 'remaster');
    expect(getPath(api.lastPutPayload!, 'subtitle.text.conversion'), 'none');
    expect(getPath(api.lastPutPayload!, 'subtitle.text.rewrite'), isFalse);
    expect(getPath(api.lastPutPayload!, 'subtitle.style.override_font'), isFalse);
    expect(getPath(api.lastPutPayload!, 'subtitle.style.font_size'), 0);
    expect(getPath(api.lastPutPayload!, 'subtitle.detection.motion'), isFalse);
    expect(getPath(api.lastPutPayload!, 'subtitle.output.verify'), isFalse);
    expect(getPath(api.lastPutPayload!, 'subtitle.output.crf'), 0);
    expect(getPath(api.lastPutPayload!, 'subtitle.mode'), isNull);
  });

  test('remaster 三项输出依赖分别拒绝且禁存', () async {
    final api = _FakeApi();
    final st = _stateWith(api);
    addTearDown(st.dispose);
    await st.login('admin1', 'pw');
    final store = st.paramsV2;
    store.applyRemote({'marker': 'base'}, version: 1);
    for (final key in const ['write_srt', 'write_ass', 'burn_in']) {
      final invalid = _configWithSubtitle(mode: 'remaster');
      (invalid['subtitle'] as Map<String, dynamic>)['output'][key] = false;
      store.editFromJsonText(jsonEncode(invalid));
      expect(store.jsonError, contains('subtitle.output.$key'));
      expect(store.data, {'marker': 'base'});
      await store.mergeConfigAndSave(invalid);
      expect(store.saveError, contains('subtitle.output.$key'));
    }
    expect(api.lastPutPayload, isNull);
  });

  test('秒级时间戳显示完整本地时间', () {
    final local = DateTime(2026, 9, 7, 12, 34, 56);
    final sec = local.millisecondsSinceEpoch ~/ 1000;
    expect(fmtTs(sec), '2026-09-07 12:34:56');
    expect(fmtTs(0), '-');
  });

  test('401 全局登出只做本地清除:不再发注定 401 的吊销请求', () async {
    final api = _FakeApi();
    final st = _stateWith(api);
    await st.login('admin1', 'pass');
    api.logoutCalls = 0;
    api.meError = const ApiException(401, 'UNAUTHORIZED', '会话已失效');
    await st.resume();
    expect(st.loggedIn, isFalse);
    expect(api.logoutCalls, 1); // 服务端已判死,再吊销纯属浪费
  });

  test('主动登出仍先吊销服务端会话', () async {
    final api = _FakeApi();
    final st = _stateWith(api);
    await st.login('admin1', 'pass');
    api.logoutCalls = 0;
    await st.logout();
    expect(api.logoutCalls, 1);
    expect(st.loggedIn, isFalse);
  });

  test('CardFilter 只拼非空项', () {
    expect(CardFilter().toQuery(), isEmpty);
    expect(
      CardFilter(
        status: 'bound',
        batch: 'b1',
        keyPrefix: 'AAAA',
        from: 100,
      ).toQuery(),
      {'status': 'bound', 'batch': 'b1', 'key_prefix': 'AAAA', 'from': '100'},
    );
  });

  test('AdminCard 解析 + 机器码分组 + 惰性过期', () {
    final c = AdminCard.fromJson({
      'pk': 'AAAA-BBBB-CCCC-DDDD',
      'status': 'bound',
      'machine_hash': '0123456789abcdef0123456789',
      'device_id': 'ab12ffffeeeeeeeeeeeeeeeeeeeecd34',
      'expires_at': 1, // 远古时间 → 已过期
    });
    expect(c.pk, 'AAAA-BBBB-CCCC-DDDD');
    // 优先稳定 device_id,取前 16 位分组明文
    expect(c.machineLabel, 'AB12-FFFF-EEEE-EEEE');
    // 历史卡无 device_id → 回退 machine_hash,同则分组
    expect(
      const AdminCard(
        pk: 'LEGACY',
        status: 'bound',
        machineHash: '0123456789abcdef0123456789',
      ).machineLabel,
      '0123-4567-89AB-CDEF',
    );
    // 短于 16 位按实际长度分组,不补零
    expect(
      const AdminCard(
        pk: 'SHORT',
        status: 'bound',
        machineHash: 'ab12cd34',
      ).machineLabel,
      'AB12-CD34',
    );
    expect(
      const AdminCard(pk: 'EMPTY', status: 'inactive').machineLabel,
      isEmpty,
    );
    expect(c.expired, isTrue);
    // 服务端 json 不含 param_key_enc/GSI 内部字段(fromJson 不读也不崩)
    expect(c.note, '');
  });

  // 时长从首次绑定起算:解绑回未激活但时长字段保留,跨过到期点的解绑卡徽标=已过期。
  test('statusLabel 解绑过期卡显示已过期', () {
    expect(statusLabel('inactive'), '未激活');
    expect(statusLabel('inactive', expired: true), '已过期');
    expect(statusLabel('bound', expired: true), '已过期');
    expect(statusLabel('bound'), '已激活');
    expect(statusLabel('banned'), '已封禁');
  });

  // design.md §3.3 真值表:groupMachine16 的行为必须与 Go 侧 core.MachineLabel
  // 及用户版引擎 hashMask 逐字节一致(三处显示同一串)。
  test('groupMachine16 真值表', () {
    const cases = <(String, String)>[
      ('1234567890ABCDEF1234567890ABCDEF1234567890ABCDEF1234567890ABCDEF',
          '1234-5678-90AB-CDEF'),
      ('22FD51223344556677889900AABBEE5D', '22FD-5122-3344-5566'),
      ('cda717b2e3f4a5b6c7d8e9f0', 'CDA7-17B2-E3F4-A5B6'),
      ('f70e111122223333444455556666392c', 'F70E-1111-2222-3333'),
      ('0123456789abcdef0123456789abcdef', '0123-4567-89AB-CDEF'),
      ('12345678', '1234-5678'),
      ('AB1', 'AB1'),
      ('', ''),
      ('  ab12cd34ef56  ', 'AB12-CD34-EF56'),
    ];
    for (final (input, want) in cases) {
      expect(groupMachine16(input), want, reason: 'groupMachine16($input)');
    }
  });

  test('AdminUser 解析 + 派生属性', () {
    final u = AdminUser.fromJson({
      'username': 'alice',
      'role': 'admin',
      'status': 'disabled',
      'version': 2,
      'created_at': 1756800000,
      'created_by': 'root',
    });
    expect(u.username, 'alice');
    expect(u.disabled, isTrue);
    expect(u.isRoot, isFalse);
    expect(u.version, 2);
    expect(u.createdBy, 'root');
    final r = AdminUser.fromJson({
      'username': 'root',
      'role': 'root',
      'status': 'active',
    });
    expect(r.isRoot, isTrue);
    expect(r.disabled, isFalse);
  });

  testWidgets('登录门禁:用户名+密码;凭据错误留登录页;成功 admin 见业务三段', (t) async {
    _wide(t);
    final api = _FakeApi();
    final st = _stateWith(api);
    await t.pumpWidget(AdminApp(state: st));
    await t.pumpAndSettle();
    // 未登录 → 登录页(用户名/密码;不再有服务地址框)
    expect(find.text('用户名'), findsOneWidget);
    expect(find.text('密码'), findsOneWidget);
    expect(find.text('服务地址'), findsNothing);
    expect(find.text('退出登录'), findsNothing);

    // 凭据错误(401)→ 友好提示且仍在登录页
    api.loginError = const ApiException(401, 'UNAUTHORIZED', 'invalid');
    await t.enterText(_field('用户名'), 'admin1');
    await t.enterText(_field('密码'), 'bad');
    await t.pumpAndSettle();
    await t.tap(find.text('登 录'));
    await t.pumpAndSettle();
    expect(find.text('用户名或密码错误'), findsOneWidget);
    expect(
      t.getTopLeft(find.text('用户名或密码错误')).dy,
      lessThan(t.getTopLeft(find.byType(Card)).dy),
    );
    expect(st.loggedIn, isFalse);
    await t.pump(const Duration(milliseconds: 2600));
    await t.pumpAndSettle();

    // 成功 → 主壳(admin 见业务 + 配置区 + 修改密码,不见账号管理)
    api.loginError = null;
    await t.tap(find.text('登 录'));
    await t.pumpAndSettle();
    expect(find.text('授权码'), findsWidgets);
    expect(find.text('前段'), findsOneWidget);
    expect(find.text('高光'), findsOneWidget);
    expect(find.text('剪辑'), findsNothing);
    expect(find.text('配置发布'), findsNothing);
    expect(find.text('审计'), findsOneWidget);
    expect(find.text('修改密码'), findsOneWidget);
    expect(find.text('账号管理'), findsNothing);
  });

  testWidgets('角色分流:root 拥有所有功能管理权(业务三段 + 账号管理 + 修改密码)', (t) async {
    _wide(t);
    final api = _FakeApi()
      ..username = 'root'
      ..role = 'root'
      ..users = [
        const AdminUser(
          username: 'root',
          role: 'root',
          status: 'active',
          version: 1,
        ),
        const AdminUser(
          username: 'alice',
          role: 'admin',
          status: 'active',
          version: 2,
        ),
      ];
    final st = _stateWith(api);
    await st.login('root', 'pw');
    await t.pumpWidget(_app(st));
    await t.pumpAndSettle();
    // root 导航 = 业务 + 账号管理 + 配置区 + 修改密码(默认落首项授权码页)
    expect(find.text('授权码'), findsWidgets); // 导航项 + 页标题
    expect(find.text('前段'), findsOneWidget);
    expect(find.text('高光'), findsOneWidget);
    expect(find.text('配置发布'), findsNothing);
    expect(find.text('审计'), findsOneWidget);
    expect(find.text('账号管理'), findsOneWidget);
    expect(find.text('修改密码'), findsOneWidget);
    // 点账号管理:root 自身行不可操作(避免自锁);alice 行有禁用/重置入口
    await t.tap(find.text('账号管理'));
    await t.pumpAndSettle();
    expect(find.text('本人·不可操作'), findsOneWidget);
    expect(find.text('禁用'), findsOneWidget);
  });

  testWidgets('窗口标题栏:完整产品名、版本类型和版本号', (t) async {
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: AdminWindowFrame(
        versionLabel: '$kAppEdition v$kAppVersion',
        child: const Scaffold(),
      ),
    ));
    expect(find.text('峰神引擎-挂载生成器'), findsOneWidget);
    expect(find.text('管理版 v$kAppVersion'), findsOneWidget);
    expect(t.takeException(), isNull);
  });

  testWidgets('状态栏接整机真值:CPU/GPU/MEM 文本与球泡色随每秒采样', (t) async {
    t.view.physicalSize = const Size(1440, 900);
    t.view.devicePixelRatio = 1;
    addTearDown(t.view.resetPhysicalSize);

    final api = _FakeApi();
    final st = _stateWith(api);
    await st.login('admin1', 'pw');
    await t.pumpWidget(_app(st));
    // initState 启动每秒采样:首帧后 _tickUsage 落值并 notifyListeners 重建。
    await t.pump();
    await t.pump();
    // 汞柱/球泡走 900ms 补间,推进到终值再断言颜色。
    await t.pump(const Duration(milliseconds: 900));
    await t.pump();

    expect(find.text('CPU 13%'), findsOneWidget);
    expect(find.text('GPU 6%'), findsOneWidget);
    expect(find.text('MEM 68%'), findsOneWidget);

    Color bulb(String prefix) =>
        (t.widget<Container>(find.byKey(ValueKey('usage-bulb-$prefix')).first)
                .decoration! as BoxDecoration)
            .color!;
    expect(bulb('CPU'), usageBadgeColor(13, AppTokens.light));
    expect(bulb('GPU'), usageBadgeColor(6, AppTokens.light));
    expect(bulb('MEM'), usageBadgeColor(68, AppTokens.light));
    expect(t.takeException(), isNull);

    st.stopUsagePolling();
    st.dispose();
  });

  testWidgets('窄屏 Drawer:同款品牌侧栏可打开、导航并自动收起', (t) async {
    t.view.physicalSize = const Size(800, 860);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final st = _stateWith(_FakeApi());
    await st.login('admin1', 'pw');
    await t.pumpWidget(_app(st));
    await t.pumpAndSettle();

    expect(find.byKey(const Key('admin-status-bar')), findsOneWidget);
    expect(t.getSize(find.byKey(const Key('admin-status-bar'))).height, 34);
    expect(find.text('v$kAppVersion'), findsNothing);

    final scaffold = t.state<ScaffoldState>(find.byType(Scaffold).first);
    scaffold.openDrawer();
    await t.pumpAndSettle();
    expect(scaffold.isDrawerOpen, isTrue);
    expect(t.widget<Drawer>(find.byType(Drawer)).width, 236);
    expect(find.text('挂载生成器'), findsOneWidget);
    final brandTitle = t.widget<Text>(find.text('挂载生成器'));
    expect(brandTitle.style?.fontSize, 20);
    expect(brandTitle.style?.fontWeight, FontWeight.w700);
    expect(brandTitle.style?.letterSpacing, 0.2);
    final brandMeta = t.widget<Text>(find.text('管理版 v$kAppVersion'));
    expect(brandMeta.style?.fontSize, 13);
    expect(brandMeta.style?.fontWeight, FontWeight.w400);
    expect(brandMeta.style?.letterSpacing, 0.2);
    expect(find.text('退出登录'), findsOneWidget);

    await t.tap(find.text('审计'));
    await t.pumpAndSettle();
    expect(scaffold.isDrawerOpen, isFalse);
    expect(find.text('审计'), findsWidgets);
  });

  testWidgets('授权码页:筛选拼装到 API + 行徽标 + 详情审计', (t) async {
    _wide(t);
    final api = _FakeApi()
      ..auditRows = const [
        // 旧「前8」形态 + machine=/device= 同值去重
        AuditRow(
          'system',
          'activate',
          '',
          'machine=cda717b2... device=cda717b2... degraded=true',
          1756800000,
        ),
        // 前 4 位不属于本卡 → 保留原文,不猜
        AuditRow('system', 'activate', '', 'machine=deadbeef...', 1756800001),
        // 线上曾部署过的分组打码形态 → 改写为分组明文
        AuditRow(
          'system',
          'verify',
          '',
          'machine=CDA7-****-****-A5B6 newform',
          1756800002,
        ),
        // 服务端新形态(分组明文)→ 原样透传,不二次改写
        AuditRow(
          'system',
          'verify',
          '',
          'machine=CDA7-17B2-E3F4-A5B6 plaintext',
          1756800005,
        ),
        // 旧「前4...后4」形态 → 改写为新形态
        AuditRow(
          'system',
          'migrate-device',
          '',
          'machine=CDA7...E9F0 legacy44',
          1756800003,
        ),
        // device= 同样纳入改写,且取 device_id 全长而非 machine_hash
        AuditRow('system', 'activate', '', 'device=F70E...392C devfield', 1756800004),
      ]
      ..cardsPage = CardPage([
        demoCard(deviceId: 'f70e111122223333444455556666392c', note: '渠道测试'),
        demoCard(key: 'WXYZ-0000-0000-0000', status: 'inactive'),
        demoCard(key: 'BBBB-1111-2222-3333', status: 'banned', machine: ''),
      ], '');
    final st = _stateWith(api);
    await st.login('admin1', 'pw');
    await t.pumpWidget(_app(st));
    await t.pumpAndSettle();

    // 表头与 50 条单页上限
    expect(find.text('批次'), findsWidgets);
    // 筛选框标签为机器码前缀(服务端前缀匹配),表头仍叫机器码。
    expect(find.text('机器码'), findsOneWidget);
    expect(find.text('机器码前缀'), findsOneWidget);
    expect(find.text('备注'), findsOneWidget);
    expect(find.text('渠道测试'), findsOneWidget);
    expect(find.text('创建时间'), findsOneWidget);
    expect(find.text(fmtTs(1756800000)), findsNWidgets(3));
    expect(api.cardRequests.single, (cursor: '', limit: 50));
    expect(find.text('上一页'), findsNothing);
    expect(find.text('下一页'), findsNothing);

    // 三行徽标
    expect(find.text('已激活'), findsOneWidget);
    expect(find.text('未激活'), findsOneWidget);
    expect(find.text('已封禁'), findsOneWidget);
    // 机器码与授权码同构:优先稳定 device_id、回退 machine_hash,取前 16 位分组明文。
    expect(find.text('F70E-1111-2222-3333'), findsOneWidget);
    expect(find.text('CDA7-17B2-E3F4-A5B6'), findsOneWidget);
    // 未分组裸串、旧省略号形态、小写全长前缀一律不得外显
    expect(find.text('CDA717B2E3F4A5B6'), findsNothing);
    expect(find.text('F70E…392C'), findsNothing);
    expect(find.text('CDA7…E9F0'), findsNothing);
    expect(find.text('未绑定'), findsNothing);
    expect(find.textContaining('cda717b2'), findsNothing);

    // 筛选:状态=已激活 + 前缀 → 查询(下拉为自绘 StyledDropdown)
    await t.tap(find.byType(StyledDropdown));
    await t.pumpAndSettle();
    await t.tap(find.text('已激活').last);
    await t.pumpAndSettle();
    await t.enterText(_field('授权码前缀'), 'AAAA');
    await t.tap(find.text('查询'));
    await t.pumpAndSettle();
    expect(api.lastCardsQuery, {'status': 'bound', 'key_prefix': 'AAAA'});

    // 详情抽屉:全字段 + 操作入口，机器码与列表显示同一稳定设备 ID。
    await t.tap(find.text('AAAA-BBBB-CCCC-DDDD').first);
    await t.pumpAndSettle();
    // 详情弹窗(方案13):左栏详情表,右栏生命周期与最近两条审计共用一根竖轨
    expect(find.text('操作'), findsNothing);
    expect(find.text('生命周期与最近审计'), findsOneWidget);
    expect(find.text('最近审计 · 最近 2 条'), findsOneWidget);
    expect(find.text('查看全部审计记录 →'), findsOneWidget);
    // 顶部四格指标
    expect(find.text('验证'), findsWidgets);
    expect(find.text('有效天数'), findsOneWidget);
    expect(find.text('机器码'), findsWidgets);
    expect(find.text('机器码前缀'), findsOneWidget);
    expect(find.text('F70E-1111-2222-3333'), findsNWidgets(2));
    // 生命周期里程碑与详情表同名字段各出现两次(表格行 + 里程碑标题);
    // 「激活」另有最近一条审计动作徽标,共三处
    expect(find.text('最近验证'), findsNWidgets(2));
    expect(find.text('激活'), findsNWidgets(3));
    // 只展示最近两条(ts 1756800005 / 1756800004),更早的行留在审计页
    expect(
      find.text('机器码=CDA7-17B2-E3F4-A5B6 plaintext'),
      findsOneWidget,
    );
    expect(find.text('设备码=F70E-1111-2222-3333 devfield'), findsOneWidget);
    expect(find.text('机器码=CDA7-17B2-E3F4-A5B6 降级采集'), findsNothing);
    expect(find.text('机器码=deadbeef...'), findsNothing);
    expect(find.textContaining('机器码=CDA7-17B2-E3F4-A5B6 newform'), findsNothing);
    expect(find.textContaining('机器码=CDA7-17B2-E3F4-A5B6 legacy44'), findsNothing);
    expect(find.textContaining('机器码=CDA7-****-****-A5B6'), findsNothing);
    expect(find.textContaining('机器码=cda717b2...'), findsNothing);
    expect(find.text('封禁'), findsOneWidget);
    // 指标标签「解绑」+ 操作按钮「解绑」
    expect(find.text('解绑'), findsNWidgets(2));

    // 跳转审计页:自动带入授权码查询,完整操作链回到该页查看
    await t.tap(find.text('查看全部审计记录 →'));
    await t.pumpAndSettle();
    expect(find.text('来自授权码详情'), findsOneWidget);
    expect(find.text('已自动查询'), findsOneWidget);
    expect(find.text('总记录'), findsOneWidget);
    expect(find.text('按时间倒序 · 共 1 页'), findsWidgets);
    expect(find.text('全部 6'), findsOneWidget);
  });

  testWidgets('审计页:表格化展示 + 历史打码行按卡记录改写为明文', (t) async {
    _wide(t);
    final api = _FakeApi()
      ..auditRows = const [
        // 线上曾部署的分组打码形态 → 改写为分组明文
        AuditRow('root', 'ban', '违规操作', 'machine=CDA7-****-****-A5B6', 1756800002),
        // 旧「前8」形态 + machine=/device= 同值去重 → 分组明文
        AuditRow(
          'system',
          'activate',
          '',
          'machine=cda717b2... device=cda717b2... degraded=true',
          1756800000,
        ),
        // 服务端新形态(分组明文)→ 原样透传
        AuditRow(
          'system',
          'verify',
          '',
          'machine=CDA7-17B2-E3F4-A5B6 plaintext',
          1756800005,
        ),
        // 同值 device 被 vm_hint 隔开 → 仍按值反查去重(不要求相邻)
        AuditRow(
          'system',
          'unban',
          '',
          'machine=CDA7-17B2-E3F4-A5B6 vm_hint=true device=CDA7-17B2-E3F4-A5B6',
          1756800006,
        ),
      ]
      ..cardDetail = demoCard(deviceId: 'f70e111122223333444455556666392c');
    final st = _stateWith(api);
    await st.login('admin1', 'pw');
    await t.pumpWidget(_app(st));
    await t.pumpAndSettle();

    await t.tap(find.text('审计'));
    await t.pumpAndSettle();
    await t.enterText(_field('授权码'), 'AAAA-BBBB-CCCC-DDDD');
    await t.tap(find.text('查询'));
    await t.pumpAndSettle();

    // 表头五列
    expect(find.text('时间'), findsOneWidget);
    expect(find.text('动作'), findsOneWidget);
    expect(find.text('操作者'), findsOneWidget);
    expect(find.text('原因'), findsOneWidget);
    expect(find.text('明细'), findsOneWidget);
    // 动作徽标中文化 + 操作者/原因分栏
    expect(find.text('封禁'), findsOneWidget);
    expect(find.text('激活'), findsOneWidget);
    expect(find.text('验证'), findsOneWidget);
    expect(find.text('root'), findsOneWidget);
    expect(find.text('违规操作'), findsOneWidget);
    // 分组打码形态 → 改写为分组明文(键中文化)
    expect(find.text('机器码=CDA7-17B2-E3F4-A5B6'), findsOneWidget);
    // 旧「前8」+ 同值去重 → 分组明文(标志译为中文短语)
    expect(
      find.text('机器码=CDA7-17B2-E3F4-A5B6 降级采集'),
      findsOneWidget,
    );
    // 新形态原样透传
    expect(
      find.text('机器码=CDA7-17B2-E3F4-A5B6 plaintext'),
      findsOneWidget,
    );
    // 同值 device 即使被标志隔开也不重复展示
    expect(
      find.text('机器码=CDA7-17B2-E3F4-A5B6 疑似虚拟机'),
      findsOneWidget,
    );
    expect(
      find.textContaining('设备码=CDA7-17B2-E3F4-A5B6'),
      findsNothing,
    );
    // 打码与旧 ASCII 形态一律不再出现
    expect(find.textContaining('****'), findsNothing);
    expect(find.textContaining('cda717b2...'), findsNothing);
  });

  testWidgets('审计页:分页按每页 10 条切页,筛选回到第一页', (t) async {
    _wide(t);
    final api = _FakeApi()
      ..auditRows = [
        for (var i = 0; i < 23; i++)
          AuditRow(
            'system',
            i.isEven ? 'verify' : 'activate',
            'row-$i',
            '',
            1756800000 + i,
          ),
      ];
    final st = _stateWith(api);
    await st.login('admin1', 'pw');
    await t.pumpWidget(_app(st));
    await t.pumpAndSettle();

    await t.tap(find.text('审计'));
    await t.pumpAndSettle();
    await t.enterText(_field('授权码'), 'AAAA-BBBB-CCCC-DDDD');
    await t.tap(find.text('查询'));
    await t.pumpAndSettle();

    // 倒序第一页:最新 10 条,最早 3 条落在第 3 页
    expect(find.text('第 1 / 3 页'), findsOneWidget);
    expect(find.text('row-22'), findsOneWidget);
    expect(find.text('row-2'), findsNothing);

    await t.ensureVisible(find.text('3'));
    await t.pumpAndSettle();
    await t.tap(find.text('3'));
    await t.pumpAndSettle();
    expect(find.text('第 3 / 3 页'), findsOneWidget);
    expect(find.text('row-2'), findsOneWidget);
    expect(find.text('row-22'), findsNothing);

    // 切换动作筛选后页码回到第一页,页数按筛选后的条数重算
    await t.ensureVisible(find.text('验证 12'));
    await t.pumpAndSettle();
    await t.tap(find.text('验证 12'));
    await t.pumpAndSettle();
    expect(find.text('按时间倒序 · 共 2 页'), findsOneWidget);
    expect(find.text('第 1 / 2 页'), findsOneWidget);
  });

  testWidgets('审计页:管理操作只数管理动作,激活/验证不计入', (t) async {
    _wide(t);
    final api = _FakeApi()
      ..auditRows = const [
        AuditRow('system', 'activate', '', 'machine=CDA7-****-****-A5B6', 1756800002),
        AuditRow('system', 'verify', '', '', 1756800003),
      ];
    final st = _stateWith(api);
    await st.login('admin1', 'pw');
    await t.pumpWidget(_app(st));
    await t.pumpAndSettle();

    await t.tap(find.text('审计'));
    await t.pumpAndSettle();
    await t.enterText(_field('授权码'), 'AAAA-BBBB-CCCC-DDDD');
    await t.tap(find.text('查询'));
    await t.pumpAndSettle();

    // 统计次数与明细同源:两次生命周期事件都不算管理操作
    expect(find.text('无管理动作'), findsOneWidget);
    expect(find.text('0 次'), findsOneWidget);
  });

  testWidgets('审计页:卡记录拿不到时审计行按原文展示不报错', (t) async {
    _wide(t);
    final api = _FakeApi()
      ..auditRows = const [
        AuditRow('root', 'ban', '', 'machine=CDA7-****-****-A5B6', 1756800002),
      ];
    // cardDetail 不注入 → card() 抛 NOT_FOUND
    final st = _stateWith(api);
    await st.login('admin1', 'pw');
    await t.pumpWidget(_app(st));
    await t.pumpAndSettle();

    await t.tap(find.text('审计'));
    await t.pumpAndSettle();
    await t.enterText(_field('授权码'), 'AAAA-BBBB-CCCC-DDDD');
    await t.tap(find.text('查询'));
    await t.pumpAndSettle();

    // 无卡记录:打码值保留原文不重算,键仍中文化
    expect(find.text('机器码=CDA7-****-****-A5B6'), findsOneWidget);
    expect(find.text('封禁'), findsOneWidget);
    expect(t.takeException(), isNull);
  });

  testWidgets('授权码页:默认按创建时间戳倒序排列', (t) async {
    _wide(t);
    final api = _FakeApi()
      ..cardsPage = CardPage([
        demoCard(key: 'OLDEST-0000-0000-0000', createdAt: 100),
        demoCard(key: 'NEWEST-0000-0000-0000', createdAt: 300),
        demoCard(key: 'MIDDLE-0000-0000-0000', createdAt: 200),
      ], '');
    final st = _stateWith(api);
    await st.login('admin1', 'pw');
    await t.pumpWidget(_app(st));
    await t.pumpAndSettle();

    final newestY = t.getTopLeft(find.text('NEWEST-0000-0000-0000')).dy;
    final middleY = t.getTopLeft(find.text('MIDDLE-0000-0000-0000')).dy;
    final oldestY = t.getTopLeft(find.text('OLDEST-0000-0000-0000')).dy;
    expect(newestY, lessThan(middleY));
    expect(middleY, lessThan(oldestY));
  });

  testWidgets('授权码筛选:前缀边界、控件顺序与状态时间组合校验', (t) async {
    _wide(t);
    final api = _FakeApi();
    final st = _stateWith(api);
    await st.login('admin1', 'pw');
    await t.pumpWidget(_app(st));
    await t.pumpAndSettle();

    final keyPrefixSize = t.getSize(_field('授权码前缀'));
    final machineSize = t.getSize(_field('机器码前缀'));
    expect(machineSize.width, keyPrefixSize.width);

    final batchPosition = t.getCenter(_field('批次'));
    final keyPrefixPosition = t.getCenter(_field('授权码前缀'));
    final machinePosition = t.getCenter(_field('机器码前缀'));
    final statusPosition = t.getCenter(find.byType(StyledDropdown));
    final fromPosition = t.getCenter(
      find.widgetWithText(OutlinedButton, '始于 不限'),
    );
    final toPosition = t.getCenter(
      find.widgetWithText(OutlinedButton, '止于 不限'),
    );
    expect(batchPosition.dy, keyPrefixPosition.dy);
    expect(keyPrefixPosition.dy, machinePosition.dy);
    expect(machinePosition.dy, statusPosition.dy);
    expect(statusPosition.dy, fromPosition.dy);
    expect(fromPosition.dy, toPosition.dy);
    expect(batchPosition.dx, lessThan(keyPrefixPosition.dx));
    expect(keyPrefixPosition.dx, lessThan(machinePosition.dx));
    expect(machinePosition.dx, lessThan(statusPosition.dx));
    expect(statusPosition.dx, lessThan(fromPosition.dx));
    expect(fromPosition.dx, lessThan(toPosition.dx));
    final queryPosition = t.getCenter(find.text('查询'));
    final resetPosition = t.getCenter(find.text('重置'));
    expect(queryPosition.dy, resetPosition.dy);
    expect(queryPosition.dx, lessThan(resetPosition.dx));
    expect(find.text('按批次、前缀、状态或时间筛选'), findsOneWidget);

    await t.enterText(_field('授权码前缀'), 'ABC');
    await t.tap(find.text('查询'));
    await t.pump();
    expect(api.cardRequests, hasLength(1));
    expect(
      t.widget<TextField>(_field('授权码前缀')).decoration?.errorText,
      '至少输入 4 位',
    );

    await t.enterText(_field('授权码前缀'), '');
    await t.enterText(_field('机器码前缀'), 'A-B C');
    await t.tap(find.text('查询'));
    await t.pump();
    expect(api.cardRequests, hasLength(1));
    expect(
      t.widget<TextField>(_field('机器码前缀')).decoration?.errorText,
      '至少输入 4 位',
    );

    await t.enterText(_field('机器码前缀'), 'A-B C-D');
    await t.tap(find.text('查询'));
    await t.pumpAndSettle();
    expect(api.cardRequests, hasLength(2));
    expect(api.lastCardsQuery, {'machine': 'A-B C-D'});

    await t.tap(find.text('重置'));
    await t.pumpAndSettle();
    expect(api.cardRequests, hasLength(3));
    expect(
      t.widget<TextField>(_field('授权码前缀')).decoration?.errorText,
      isNull,
    );
    expect(
      t.widget<TextField>(_field('机器码前缀')).decoration?.errorText,
      isNull,
    );

    await t.tap(find.byType(StyledDropdown));
    await t.pumpAndSettle();
    await t.tap(find.text('已激活').last);
    await t.pumpAndSettle();
    await t.tap(find.text('始于 不限'));
    await t.pumpAndSettle();
    await t.tap(find.text('确定'));
    await t.pumpAndSettle();
    await t.tap(find.text('查询'));
    await t.pump();
    expect(api.cardRequests, hasLength(3));
    expect(
      find.text('状态与时间不可单独组合查询，请添加授权码前缀、机器码前缀或批次'),
      findsOneWidget,
    );

    await t.enterText(_field('批次'), 'located');
    await t.tap(find.text('查询'));
    await t.pumpAndSettle();
    expect(api.cardRequests, hasLength(4));
    expect(api.lastCardsQuery?['status'], 'bound');
    expect(api.lastCardsQuery?['batch'], 'located');
    expect(api.lastCardsQuery, contains('from'));
    expect(find.textContaining('状态与时间不可单独组合查询'), findsNothing);
  });

  testWidgets('授权码筛选:完整条件提交并在重新查询时清空分页栈', (t) async {
    _wide(t);
    final api = _FakeApi()
      ..cardPages.addAll({
        '': CardPage([demoCard(key: 'PAGE-ONE-0000-0000')], 'cursor-2'),
        'cursor-2': CardPage([demoCard(key: 'PAGE-TWO-0000-0000')], ''),
      });
    final st = _stateWith(api);
    await st.login('admin1', 'pw');
    await t.pumpWidget(_app(st));
    await t.pumpAndSettle();

    await t.tap(find.text('下一页'));
    await t.pumpAndSettle();
    expect(find.text('第 2 页'), findsOneWidget);

    await t.enterText(_field('批次'), 'batch-1');
    await t.enterText(_field('授权码前缀'), 'AAAA');
    await t.enterText(_field('机器码前缀'), 'ABCD-1234');
    await t.tap(find.byType(StyledDropdown));
    await t.pumpAndSettle();
    await t.tap(find.text('已激活').last);
    await t.pumpAndSettle();
    await t.tap(find.text('始于 不限'));
    await t.pumpAndSettle();
    await t.tap(find.text('确定'));
    await t.pumpAndSettle();
    await t.tap(find.text('止于 不限'));
    await t.pumpAndSettle();
    await t.tap(find.text('确定'));
    await t.pumpAndSettle();
    await t.tap(find.text('查询'));
    await t.pumpAndSettle();

    expect(find.text('第 1 页'), findsOneWidget);
    expect(api.cardRequests.last, (cursor: '', limit: 50));
    expect(api.lastCardsQuery?['status'], 'bound');
    expect(api.lastCardsQuery?['batch'], 'batch-1');
    expect(api.lastCardsQuery?['key_prefix'], 'AAAA');
    expect(api.lastCardsQuery?['machine'], 'ABCD-1234');
    expect(api.lastCardsQuery, contains('from'));
    expect(api.lastCardsQuery, contains('to'));
  });

  testWidgets('授权码分页:加载中禁翻页', (t) async {
    _wide(t);
    final pending = Completer<CardPage>();
    final api = _FakeApi()
      ..cardsPage = CardPage([demoCard()], 'cursor-2');
    final st = _stateWith(api);
    await st.login('admin1', 'pw');
    await t.pumpWidget(_app(st));
    await t.pumpAndSettle();

    api.pendingCardPages.add(pending);
    await t.tap(find.text('刷新'));
    await t.pump();
    final next = t.widget<OutlinedButton>(
      find.ancestor(of: find.text('下一页'), matching: find.byType(OutlinedButton)),
    );
    expect(next.onPressed, isNull);
    expect(api.cardRequests, hasLength(2));

    pending.complete(CardPage([demoCard()], 'cursor-2'));
    await t.pumpAndSettle();
  });

  testWidgets('授权码查询:过期响应不覆盖后发结果', (t) async {
    _wide(t);
    final oldResponse = Completer<CardPage>();
    final newResponse = Completer<CardPage>();
    final api = _FakeApi();
    final st = _stateWith(api);
    await st.login('admin1', 'pw');
    await t.pumpWidget(_app(st));
    await t.pumpAndSettle();

    api.pendingCardPages.addAll([oldResponse, newResponse]);
    await t.enterText(_field('授权码前缀'), 'AAAA');
    await t.tap(find.text('查询'));
    await t.pump();
    await t.enterText(_field('授权码前缀'), 'BBBB');
    await t.tap(find.text('查询'));
    await t.pump();

    newResponse.complete(
      CardPage([demoCard(key: 'BBBB-NEW0-0000-0000')], ''),
    );
    await t.pumpAndSettle();
    expect(find.text('BBBB-NEW0-0000-0000'), findsOneWidget);

    oldResponse.complete(
      CardPage([demoCard(key: 'AAAA-OLD0-0000-0000')], ''),
    );
    await t.pumpAndSettle();
    expect(find.text('BBBB-NEW0-0000-0000'), findsOneWidget);
    expect(find.text('AAAA-OLD0-0000-0000'), findsNothing);
  });

  testWidgets('授权码分页:每页最多 50 条且可连续回退', (t) async {
    _wide(t);
    final api = _FakeApi()
      ..cardPages.addAll({
        '': CardPage([demoCard(key: 'PAGE-ONE-0000-0000')], 'cursor-2'),
        'cursor-2': CardPage([demoCard(key: 'PAGE-TWO-0000-0000')], 'cursor-3'),
        'cursor-3': CardPage([demoCard(key: 'PAGE-THREE-0000-0000')], ''),
      });
    final st = _stateWith(api);
    await st.login('admin1', 'pw');
    await t.pumpWidget(_app(st));
    await t.pumpAndSettle();

    expect(api.cardRequests, [(cursor: '', limit: 50)]);
    expect(find.text('第 1 页'), findsOneWidget);
    OutlinedButton previous = t.widget(
      find.ancestor(
        of: find.text('上一页'),
        matching: find.byType(OutlinedButton),
      ),
    );
    expect(previous.onPressed, isNull);

    await t.tap(find.text('下一页'));
    await t.pumpAndSettle();
    expect(api.cardRequests.last, (cursor: 'cursor-2', limit: 50));
    expect(find.text('PAGE-TWO-0000-0000'), findsOneWidget);
    expect(find.text('第 2 页'), findsOneWidget);

    await t.tap(find.text('下一页'));
    await t.pumpAndSettle();
    expect(api.cardRequests.last, (cursor: 'cursor-3', limit: 50));
    expect(find.text('PAGE-THREE-0000-0000'), findsOneWidget);
    expect(find.text('第 3 页'), findsOneWidget);
    OutlinedButton next = t.widget(
      find.ancestor(
        of: find.text('下一页'),
        matching: find.byType(OutlinedButton),
      ),
    );
    expect(next.onPressed, isNull);

    await t.tap(find.text('上一页'));
    await t.pumpAndSettle();
    expect(api.cardRequests.last, (cursor: 'cursor-2', limit: 50));
    expect(find.text('第 2 页'), findsOneWidget);

    await t.tap(find.text('上一页'));
    await t.pumpAndSettle();
    expect(api.cardRequests.last, (cursor: '', limit: 50));
    expect(find.text('第 1 页'), findsOneWidget);
  });

  testWidgets('授权码复制:列表按钮不打开详情,详情按钮复制同一码', (t) async {
    _wide(t);
    String? copied;
    TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
        .setMockMethodCallHandler(SystemChannels.platform, (call) async {
          if (call.method == 'Clipboard.setData') {
            copied =
                (call.arguments as Map<Object?, Object?>)['text'] as String?;
          }
          return null;
        });
    addTearDown(
      () => TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
          .setMockMethodCallHandler(SystemChannels.platform, null),
    );

    final api = _FakeApi()..cardsPage = CardPage([demoCard()], '');
    final st = _stateWith(api);
    await st.login('admin1', 'pw');
    await t.pumpWidget(_app(st));
    await t.pumpAndSettle();

    await t.tap(find.byTooltip('复制授权码'));
    await t.pump();
    expect(copied, 'AAAA-BBBB-CCCC-DDDD');
    // 弹窗标志用「有效天数」(双栏布局无「操作」小标题)
    expect(find.text('有效天数'), findsNothing);

    await t.tap(find.text('AAAA-BBBB-CCCC-DDDD'));
    await t.pumpAndSettle();
    copied = null;
    await t.tap(find.byTooltip('复制授权码').last);
    await t.pump();
    expect(copied, 'AAAA-BBBB-CCCC-DDDD');
    expect(find.text('有效天数'), findsOneWidget);
    await t.pump(const Duration(seconds: 3));
  });

  testWidgets('日期选择器固定显示中文且已选日期隐藏始止前缀', (t) async {
    _wide(t);
    final api = _FakeApi();
    final st = _stateWith(api);
    await st.login('admin1', 'pw');
    await t.pumpWidget(_app(st));
    await t.pumpAndSettle();

    expect(find.text('始于 不限'), findsOneWidget);
    expect(find.text('止于 不限'), findsOneWidget);
    final initialFromSize = t.getSize(
      find.ancestor(
        of: find.text('始于 不限'),
        matching: find.byType(OutlinedButton),
      ),
    );
    final initialToSize = t.getSize(
      find.ancestor(
        of: find.text('止于 不限'),
        matching: find.byType(OutlinedButton),
      ),
    );

    await t.tap(find.text('始于 不限'));
    await t.pumpAndSettle();
    expect(find.byType(DatePickerDialog), findsOneWidget);
    expect(find.text('取消'), findsOneWidget);
    expect(find.text('确定'), findsOneWidget);
    final picked =
        t.widget<DatePickerDialog>(find.byType(DatePickerDialog)).initialDate!;
    final selected =
        '${picked.year}-${picked.month.toString().padLeft(2, '0')}-${picked.day.toString().padLeft(2, '0')}';
    await t.tap(find.text('确定'));
    await t.pumpAndSettle();

    expect(find.text(selected), findsOneWidget);
    expect(find.textContaining('始于 '), findsNothing);
    expect(find.text('止于 不限'), findsOneWidget);
    expect(
      t.getSize(
        find.ancestor(
          of: find.text(selected),
          matching: find.byType(OutlinedButton),
        ),
      ),
      initialFromSize,
    );
    expect(
      t.getSize(
        find.ancestor(
          of: find.text('止于 不限'),
          matching: find.byType(OutlinedButton),
        ),
      ),
      initialToSize,
    );

    await t.tap(find.text('止于 不限'));
    await t.pumpAndSettle();
    await t.tap(find.text('确定'));
    await t.pumpAndSettle();

    expect(find.text(selected), findsNWidgets(2));
    expect(find.textContaining('始于 '), findsNothing);
    expect(find.textContaining('止于 '), findsNothing);
    final selectedButtons = find.ancestor(
      of: find.text(selected),
      matching: find.byType(OutlinedButton),
    );
    expect(t.getSize(selectedButtons.at(0)), initialFromSize);
    expect(t.getSize(selectedButtons.at(1)), initialToSize);

    await t.tap(find.text('重置'));
    await t.pumpAndSettle();
    expect(find.text('始于 不限'), findsOneWidget);
    expect(find.text('止于 不限'), findsOneWidget);
    expect(
      t.getSize(
        find.ancestor(
          of: find.text('始于 不限'),
          matching: find.byType(OutlinedButton),
        ),
      ),
      initialFromSize,
    );
    expect(
      t.getSize(
        find.ancestor(
          of: find.text('止于 不限'),
          matching: find.byType(OutlinedButton),
        ),
      ),
      initialToSize,
    );
  });

  testWidgets('封禁二次确认:原因必填,确认后带原因上行', (t) async {
    _wide(t);
    final api = _FakeApi()..cardsPage = CardPage([demoCard()], '');
    final st = _stateWith(api);
    await st.login('admin1', 'pw');
    await t.pumpWidget(_app(st));
    await t.pumpAndSettle();

    await t.tap(find.text('AAAA-BBBB-CCCC-DDDD'));
    await t.pumpAndSettle();
    await t.tap(find.text('封禁'));
    await t.pumpAndSettle();
    // 原因为空 → 确认禁用
    FilledButton ok = t.widget(
      find.ancestor(of: find.text('确认封禁'), matching: find.byType(FilledButton)),
    );
    expect(ok.onPressed, isNull);
    await t.enterText(find.byType(TextField).last, '渠道违规');
    await t.pumpAndSettle();
    await t.tap(find.text('确认封禁'));
    await t.pumpAndSettle();
    expect(api.lastOp, (key: 'AAAA-BBBB-CCCC-DDDD', op: 'ban', reason: '渠道违规'));
    await t.pump(const Duration(milliseconds: 2600)); // 放完 TopToast 定时器
  });

  testWidgets('生成:校验门禁 + 失败展示 code + 成功明文可复制', (t) async {
    _wide(t);
    final api = _FakeApi();
    final st = _stateWith(api);
    await st.login('admin1', 'pw');
    await t.pumpWidget(_app(st));
    await t.pumpAndSettle();

    await t.tap(find.text('生成授权码'));
    await t.pumpAndSettle();
    // 数量默认 1;批次静默自动分配,对话框不再出现批次输入框
    expect(t.widget<TextField>(_field('数量')).controller!.text, '1');
    expect(_field('批次(服务端自动分配)'), findsNothing);
    // 开发版无需授权,专用开发授权选项已移除
    expect(find.text('专用开发授权'), findsNothing);
    expect(find.byType(CheckboxListTile), findsNothing);
    // 数量 0 → 生成禁用
    await t.enterText(_field('数量'), '0');
    await t.pumpAndSettle();
    expect(find.text('数量须 1..1000'), findsOneWidget);
    final generateButton = find.ancestor(
      of: find.text('生成'),
      matching: find.byType(FilledButton),
    );
    FilledButton gen = t.widget(generateButton);
    expect(gen.onPressed, isNull);

    // 修好数量即通过校验(批次由服务端分配,不再手填)
    await t.enterText(_field('数量'), '2');
    await t.pumpAndSettle();

    // 失败 → 对话框内展示具体 code(顶部 TopToast 会再推一条同文案,限定对话框内计数)
    api.generateError = const ApiException(400, 'BAD_REQUEST', '数量须 1..1000');
    await t.tap(generateButton);
    await t.pumpAndSettle();
    expect(
      find.descendant(
        of: find.byType(AlertDialog),
        matching: find.textContaining('[BAD_REQUEST]'),
      ),
      findsOneWidget,
    );

    // 成功 → 明文清单弹窗
    api.generateError = null;
    await t.tap(generateButton);
    await t.pumpAndSettle();
    expect(find.text('已生成 2 张授权码'), findsOneWidget);
    // 清单是整段 SelectableText,按包含匹配
    expect(find.textContaining('AAAA-BBBB-CCCC-DDDD'), findsOneWidget);
    expect(find.text('复制全部'), findsOneWidget);
    expect(find.text('导出 txt'), findsOneWidget);
  });

  testWidgets('配置导航:授权与用户分栏平铺;用户配置页可达', (t) async {
    _wide(t);
    final api = _FakeApi()..paramsValue = (1, _sixDomainJson());
    final st = _stateWith(api);
    await st.login('admin1', 'pw');
    await t.pumpWidget(_app(st));
    await t.pumpAndSettle();

    expect(find.text('授权管理'), findsNWidgets(2));
    expect(find.text('系统配置'), findsNothing);
    expect(find.text('用户配置'), findsOneWidget);
    expect(find.byKey(const Key('nav-group-system-config')), findsNothing);
    expect(find.byKey(const Key('nav-group-user-config')), findsOneWidget);
    expect(find.byKey(const Key('nav-group-config')), findsNothing);
    expect(find.text('配置V2'), findsNothing);
    expect(find.text('配置V3'), findsNothing);
    expect(find.byKey(const Key('nav-group-v2')), findsNothing);
    expect(find.byKey(const Key('nav-group-v3')), findsNothing);
    expect(find.byIcon(Icons.expand_less), findsNothing);
    expect(find.byIcon(Icons.expand_more), findsNothing);
    final statusBar = find.byKey(const Key('admin-status-bar'));
    expect(statusBar, findsOneWidget);
    expect(t.getSize(statusBar).width, 1280);
    expect(t.getSize(statusBar).height, 34);
    expect(
      find.descendant(of: statusBar, matching: find.text('v$kAppVersion')),
      findsNothing,
    );
    final logoutButton = find.byKey(const Key('admin-logout-button'));
    expect(t.getSize(logoutButton).width, 211);
    expect(
      find.descendant(of: logoutButton, matching: find.byIcon(Icons.logout)),
      findsNothing,
    );
    for (final label in ['前段', '高光', '字幕', '去重', '蒙版', '编码', '规格', '并发']) {
      expect(find.text(label), findsOneWidget);
    }
    final highlightY = t.getTopLeft(find.byKey(const Key('nav-item-v2:highlight'))).dy;
    final subtitleY = t.getTopLeft(find.byKey(const Key('nav-item-v2:subtitle'))).dy;
    final dedupY = t.getTopLeft(find.byKey(const Key('nav-item-v2:dedup'))).dy;
    expect(subtitleY, greaterThan(highlightY));
    expect(subtitleY, lessThan(dedupY));
    expect(find.text('剪辑'), findsNothing);
    expect(find.text('模板管理'), findsNothing);
    expect(find.text('生成配置'), findsNothing);
    expect(find.text('模型配置'), findsNothing);
    expect(find.text('配置发布'), findsNothing);
    expect(find.text('任务界面'), findsNothing);
    expect(find.text('运行策略'), findsNothing);
    expect(find.text('版本管理'), findsOneWidget);

    await t.tap(find.text('前段'));
    await t.pumpAndSettle();
    expect(find.text('导航'), findsOneWidget);
    final banner = find.byType(PageBanner);
    expect(
      find.descendant(of: banner, matching: find.text('用户配置')),
      findsOneWidget,
    );
    expect(find.byKey(const Key('publish-history-toggle')), findsNothing);
    expect(find.text('保存新版本'), findsNothing);
    expect(find.text('重新加载'), findsNothing);
  });

  testWidgets('版本管理页:当前版本徽标;防抖自动保存回传 base_version;冲突 → 自动接管 + Toast', (
    t,
  ) async {
    _wide(t);
    final api = _FakeApi()..paramsValue = (3, _sixDomainJson());
    final st = _stateWith(api);
    await st.login('admin1', 'pw');
    await t.pumpWidget(_app(st));
    await t.pumpAndSettle();

    // 进版本管理页:当前版本徽标 = 加载时的 3(编辑入口在表单页,与 store 同源)
    await _openVersions(t);
    expect(find.text('当前版本 3'), findsOneWidget);

    // 编辑 → 防抖中途不发,1s 到点自动保存:回传 base_version=3,拿到新版本 4
    st.paramsV2.editFromJsonText(_sixDomainJson(targetDuration: 1));
    await t.pump(const Duration(milliseconds: 500));
    expect(api.putBaseVersion, isNull);
    await t.pump(const Duration(milliseconds: 700)); // 累计 1.2s:防抖到点
    await t.pump();
    await t.pump();
    expect(api.putBaseVersion, 3);
    expect(find.text('当前版本 4'), findsOneWidget);

    // 冲突:他人已改到版本 9 → 自动重载接管(FR-5,本地编辑丢弃)+ Toast 明示
    api.paramsValue = (9, _sixDomainJson(targetDuration: 9));
    api.putParamsError = ApiException(
      409,
      'CONFLICT',
      '参数已被他人修改(当前版本 9),请刷新后重试',
      conflictSnapshot: ParamsSnapshot(9, _sixDomainJson(targetDuration: 9)),
    );
    st.paramsV2.editFromJsonText(_sixDomainJson(targetDuration: 2));
    await t.pump(const Duration(milliseconds: 1200)); // 防抖到点 → 冲突 → 接管
    await t.pump();
    await t.pump();
    expect(find.text('参数已被他人修改,已加载最新版本'), findsOneWidget);
    expect(find.text('当前版本 9'), findsOneWidget);
    await t.pump(const Duration(seconds: 3)); // 放完 Toast,避免残留定时器
    await t.pumpAndSettle();
  });

  testWidgets('保存补全:残缺编辑保存 → 服务端补全后的完整 payload 回读呈现', (t) async {
    _wide(t);
    final api = _FakeApi()
      ..paramsValue = (1, _sixDomainJson(includeCroppingDetails: false))
      ..putCompletes = (payload) {
        // 模拟服务端:PUT 后版本+1 且缺项按默认值补全
        final done = jsonDecode(jsonEncode(payload)) as Map<String, dynamic>;
        _fillMissingDefaults(done);
        return (2, jsonEncode(done));
      };
    final st = _stateWith(api);
    await st.login('admin1', 'pw');
    await t.pumpWidget(_app(st));
    await t.pumpAndSettle();

    // 表单改一个键 → 防抖自动保存 → 服务端补全后的完整 payload 回读接管本地态
    st.paramsV2.editFromForm('master.assembly.target_duration_sec', 700);
    await t.pump(const Duration(milliseconds: 1200));
    await t.pump();
    await t.pump();
    expect(getPath(st.paramsV2.data, 'master.assembly.target_duration_sec'), 700);
    expect(getPath(st.paramsV2.data, 'master.cropping.mode'), 'shuffle'); // 服务端补全键立即呈现
    expect(st.paramsV2.version, 2);
    expect(st.paramsV2.savePhase, SavePhase.saved);
  });

  testWidgets('字幕页:既有导航/居左下拉/显式 false 自动保存并回读', (t) async {
    _wide(t);
    final subtitle = _mutableSubtitleDefaults();
    (subtitle['processing'] as Map<String, dynamic>)['mode'] = 'remaster';
    (subtitle['text'] as Map<String, dynamic>)['rewrite'] = true;
    final config = _sixDomainConfig();
    config['subtitle'] = subtitle;
    config['future_domain'] = {'enabled': true};
    final api = _FakeApi()
      ..paramsValue = (3, jsonEncode(config))
      ..putCompletes = (payload) => (4, jsonEncode(payload));
    final st = _stateWith(api);
    addTearDown(st.dispose);
    await st.login('admin1', 'pw');
    await t.pumpWidget(_app(st));
    await t.pumpAndSettle();

    expect(find.byKey(const Key('nav-group-user-config')), findsOneWidget);
    expect(find.byKey(const Key('nav-item-v2:subtitle')), findsOneWidget);
    expect(find.byKey(const Key('nav-group-v3')), findsNothing);
    await t.tap(find.byKey(const Key('nav-item-v2:subtitle')));
    await t.pumpAndSettle();
    expect(find.byKey(const ValueKey('v2:subtitle')), findsOneWidget);
    for (var index = 0; index < 5; index++) {
      expect(
        find.byKey(Key('config-section-nav-subtitle-$index')),
        findsOneWidget,
      );
    }

    final page = find.byKey(const ValueKey('v2:subtitle'));
    final dropdowns = find.descendant(
      of: page,
      matching: find.byType(StyledDropdown),
    );
    expect(dropdowns, findsNWidgets(5)); // mode / inpaint_mode / ocr_model / conversion / font_file
    for (final element in dropdowns.evaluate()) {
      final texts = find.descendant(
        of: find.byWidget(element.widget),
        matching: find.byType(Text),
      );
      expect(texts, findsOneWidget);
      expect(t.widget<Text>(texts).textAlign, TextAlign.left);
    }

    final rewrite = find.byWidgetPredicate(
      (widget) => widget is BoolField && widget.def.key == 'subtitle.text.rewrite',
    );
    await t.ensureVisible(rewrite);
    await t.pump();
    final toggle = find.descendant(of: rewrite, matching: find.byType(Switch));
    expect(t.widget<Switch>(toggle).value, isTrue);
    await t.tap(toggle);
    await t.pump();
    expect(getPath(st.paramsV2.data, 'subtitle.text.rewrite'), isFalse);
    await t.pump(const Duration(milliseconds: 1200));
    await t.pump();
    await t.pump();

    expect(api.putBaseVersion, 3);
    expect(getPath(api.lastPutPayload!, 'subtitle.text.rewrite'), isFalse);
    expect(getPath(api.lastPutPayload!, 'future_domain.enabled'), isTrue);
    expect(st.paramsV2.savePhase, SavePhase.saved);
    expect(st.paramsV2.version, 4);
    expect(getPath(st.paramsV2.data, 'subtitle.text.rewrite'), isFalse);
  });

  testWidgets('版本管理页:单击单看版本;Ctrl+点选两版本 → 统一红−/绿+对比', (t) async {
    _wide(t);
    final api = _FakeApi()
      ..paramsValue = (
        3,
        _sixDomainJson(
          targetDuration: 900,
          includeCroppingDetails: false,
          workerCount: 4,
          versionsPerTask: 3,
          decoderThreads: 2,
          filterThreads: 5,
          complexFilterThreads: 6,
          encoderThreads: 7,
          includeTaskMetadata: true,
        ),
      )
      ..hist = const [
        ParamHistEntry(3, 1759737600, 'root'),
        ParamHistEntry(2, 1759651200, 'admin1'),
      ]
      ..histDetails = {
        3: ParamHistDetail(
          3,
          1759737600,
          'root',
          _sixDomainConfig(
            targetDuration: 900,
            includeCroppingDetails: false,
            workerCount: 4,
            versionsPerTask: 3,
            decoderThreads: 2,
            filterThreads: 5,
            complexFilterThreads: 6,
            encoderThreads: 7,
            includeTaskMetadata: true,
          ),
        ),
        2: ParamHistDetail(
          2,
          1759651200,
          'admin1',
          _sixDomainConfig(
            targetDuration: 600,
            includeCroppingDetails: false,
            includeTaskMetadata: true,
          ),
        ),
      };
    final st = _stateWith(api);
    await st.login('admin1', 'pw');
    await t.pumpWidget(_app(st));
    await t.pumpAndSettle();
    await _openVersions(t);
    // 默认单选最新版本:单版本只读视图,完整展示动态 JSON
    expect(find.textContaining('"target_duration_sec": 900'), findsOneWidget);
    expect(find.textContaining('"target_duration_sec": 600'), findsNothing);
    expect(find.textContaining('"project"'), findsOneWidget);
    expect(find.textContaining('"src_dir"'), findsOneWidget);
    expect(find.textContaining('"workers"'), findsNothing);
    expect(find.textContaining('"concurrency"'), findsOneWidget);
    expect(find.textContaining('"worker_count": 4'), findsOneWidget);
    await t.scrollUntilVisible(
      find.textContaining('"encoder_threads": 7'),
      200,
      scrollable: find.byType(Scrollable).last,
    );
    expect(find.textContaining('"encoder_threads": 7'), findsOneWidget);
    // 单击版本 2 → 改为单看版本 2(仍是单版本视图,不触发对比)
    await t.tap(find.byKey(const Key('v2:version-item-2')));
    await t.pumpAndSettle();
    expect(api.histDetailRequests, contains(2));
    expect(find.textContaining('"target_duration_sec": 600'), findsOneWidget);
    expect(find.textContaining('"target_duration_sec": 900'), findsNothing);
    // Ctrl+单击版本 3 → 两版本对比:基线版本 2 红 −(600),目标版本 3 绿 +(900)
    await t.sendKeyDownEvent(LogicalKeyboardKey.controlLeft);
    await t.tap(find.byKey(const Key('v2:version-item-3')));
    await t.sendKeyUpEvent(LogicalKeyboardKey.controlLeft);
    await t.pumpAndSettle();
    expect(find.byKey(const Key('v2:sign-chip-2')), findsOneWidget);
    expect(find.byKey(const Key('v2:sign-chip-3')), findsOneWidget);
    expect(find.textContaining('"target_duration_sec": 600'), findsOneWidget);
    expect(find.textContaining('"target_duration_sec": 900'), findsOneWidget);
    expect(find.textContaining('"worker_count": 1'), findsOneWidget);
    expect(find.textContaining('"worker_count": 4'), findsOneWidget);
    await t.scrollUntilVisible(
      find.textContaining('"encoder_threads": 7'),
      200,
      scrollable: find.byType(Scrollable).last,
    );
    expect(find.textContaining('"encoder_threads": 1'), findsOneWidget);
    expect(find.textContaining('"encoder_threads": 7'), findsOneWidget);
    await t.scrollUntilVisible(
      find.textContaining('"project"'),
      -200,
      scrollable: find.byType(Scrollable).last,
    );
    expect(find.textContaining('"project"'), findsOneWidget);
    expect(find.textContaining('"src_dir"'), findsOneWidget);
    expect(find.textContaining('"workers"'), findsNothing);
    // 对比模式下回滚按钮禁用(回滚仅针对单选版本)
    expect(
      t.widget<OutlinedButton>(find.byKey(const Key('rollback-btn'))).onPressed,
      isNull,
    );
    // 再单击版本 2 → 退出对比回单看,回滚按钮恢复可用
    await t.tap(find.byKey(const Key('v2:version-item-2')));
    await t.pumpAndSettle();
    expect(find.textContaining('"target_duration_sec": 900'), findsNothing);
    expect(
      t.widget<OutlinedButton>(find.byKey(const Key('rollback-btn'))).onPressed,
      isNotNull,
    );
  });

  testWidgets('字幕历史:旧 Schema 只读不迁移,新旧 diff 携带完整字幕域', (t) async {
    _wide(t);
    final legacy = _sixDomainConfig();
    final current = _configWithSubtitle(mode: 'remove');
    (current['subtitle'] as Map<String, dynamic>)['text']['rewrite'] = false;
    final api = _FakeApi()
      ..paramsValue = (2, jsonEncode(current))
      ..hist = const [
        ParamHistEntry(2, 1759737600, 'root'),
        ParamHistEntry(1, 1759651200, 'admin1'),
      ]
      ..histDetails = {
        2: ParamHistDetail(2, 1759737600, 'root', current),
        1: ParamHistDetail(1, 1759651200, 'admin1', legacy),
      };
    final st = _stateWith(api);
    addTearDown(st.dispose);
    await st.login('admin1', 'pw');
    await t.pumpWidget(_app(st));
    await t.pumpAndSettle();
    await _openVersions(t);

    await t.tap(find.byKey(const Key('v2:version-item-1')));
    await t.pumpAndSettle();
    expect(find.textContaining('"subtitle"'), findsNothing);
    expect(api.histDetails[1]!.payload.containsKey('subtitle'), isFalse);
    // 查看历史绝不把旧 payload 写入当前配置或补出新域。
    expect(st.paramsV2.data.containsKey('subtitle'), isTrue);
    expect(getPath(st.paramsV2.data, 'subtitle.processing.mode'), 'remove');

    await t.sendKeyDownEvent(LogicalKeyboardKey.controlLeft);
    await t.tap(find.byKey(const Key('v2:version-item-2')));
    await t.sendKeyUpEvent(LogicalKeyboardKey.controlLeft);
    await t.pumpAndSettle();
    await t.scrollUntilVisible(
      find.textContaining('"subtitle": {'),
      200,
      scrollable: find.byType(Scrollable).last,
    );
    expect(find.textContaining('"subtitle": {'), findsOneWidget);
    for (final text in [
      '"band_start": 0.58',
      '"rewrite": false',
      '"font_file": "SourceHanSansCN-Regular.otf"',
      '"write_srt": true',
      '"crf": 17',
    ]) {
      await t.scrollUntilVisible(
        find.textContaining(text),
        200,
        scrollable: find.byType(Scrollable).last,
      );
      expect(find.textContaining(text), findsOneWidget);
    }

    await t.tap(find.byKey(const Key('v2:version-item-1')));
    await t.pumpAndSettle();
    expect(find.textContaining('"subtitle"'), findsNothing);
    expect(api.histDetails[1]!.payload.containsKey('subtitle'), isFalse);
  });

  testWidgets('字幕历史:复制与回滚使用完整 payload，显式 false/none 和扩展不丢且历史只读', (t) async {
    _wide(t);
    String? copied;
    TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
        .setMockMethodCallHandler(SystemChannels.platform, (call) async {
      if (call.method == 'Clipboard.setData') {
        copied = (call.arguments as Map<Object?, Object?>)['text'] as String?;
      }
      return null;
    });
    addTearDown(() =>
        TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
            .setMockMethodCallHandler(SystemChannels.platform, null));

    final current = _configWithSubtitle();
    final historical = _configWithSubtitle(mode: 'remaster');
    final subtitle = historical['subtitle'] as Map<String, dynamic>;
    (subtitle['text'] as Map<String, dynamic>)['conversion'] = 'none';
    (subtitle['text'] as Map<String, dynamic>)['rewrite'] = false;
    (subtitle['style'] as Map<String, dynamic>)['override_font'] = false;
    (subtitle['output'] as Map<String, dynamic>)['verify'] = false;
    historical['future_extension'] = {'enabled': true};
    final before = jsonEncode(historical);
    final api = _FakeApi()
      ..paramsValue = (2, jsonEncode(current))
      ..hist = const [
        ParamHistEntry(2, 1759737600, 'root'),
        ParamHistEntry(1, 1759651200, 'admin1'),
      ]
      ..histDetails = {
        2: ParamHistDetail(2, 1759737600, 'root', current),
        1: ParamHistDetail(1, 1759651200, 'admin1', historical),
      }
      ..rollbackResult = 3;
    final st = _stateWith(api);
    addTearDown(st.dispose);
    await st.login('admin1', 'pw');
    await t.pumpWidget(_app(st));
    await t.pumpAndSettle();
    await _openVersions(t);

    await t.tap(find.byKey(const Key('v2:copy-version-1')));
    await t.pumpAndSettle();
    expect(copied, contains('"conversion": "none"'));
    expect(copied, contains('"rewrite": false'));
    expect(copied, contains('"verify": false'));
    expect(copied, contains('"future_extension"'));
    final copiedConfig = jsonDecode(copied!) as Map<String, dynamic>;
    expect(getPath(copiedConfig, 'subtitle.processing.mode'), 'remaster');
    expect(getPath(copiedConfig, 'subtitle.mode'), isNull);
    expect(getPath(st.paramsV2.data, 'subtitle.processing.mode'), 'off');
    expect(jsonEncode(historical), before);

    await t.tap(find.byKey(const Key('v2:version-item-1')));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('rollback-btn')));
    await t.pumpAndSettle();
    await t.tap(find.text('回滚'));
    await t.pumpAndSettle();
    expect(api.lastRollback, 1);
    expect(st.paramsV2.version, 3);
    expect(getPath(st.paramsV2.data, 'subtitle.processing.mode'), 'remaster');
    expect(getPath(st.paramsV2.data, 'subtitle.text.conversion'), 'none');
    expect(getPath(st.paramsV2.data, 'subtitle.text.rewrite'), isFalse);
    expect(getPath(st.paramsV2.data, 'subtitle.style.override_font'), isFalse);
    expect(getPath(st.paramsV2.data, 'subtitle.output.verify'), isFalse);
    expect(getPath(st.paramsV2.data, 'future_extension.enabled'), isTrue);
    expect(jsonEncode(historical), before);
    await t.pump(const Duration(seconds: 3));
    await t.pumpAndSettle();
  });

  testWidgets('版本管理:点击版本行仅切换查看,显式按钮确认回滚 → rollbackParams + Toast', (t) async {
    _wide(t);
    final api = _FakeApi()
      ..paramsValue = (3, _sixDomainJson())
      ..hist = const [
        ParamHistEntry(3, 1759737600, 'root'),
        ParamHistEntry(2, 1759651200, 'admin1'),
      ]
      ..histDetails = {
        3: ParamHistDetail(3, 1759737600, 'root', _sixDomainConfig()),
        2: ParamHistDetail(
          2,
          1759651200,
          'admin1',
          _sixDomainConfig(targetDuration: 600),
        ),
      }
      ..rollbackResult = 4;
    final st = _stateWith(api);
    await st.login('admin1', 'pw');
    await t.pumpWidget(_app(st));
    await t.pumpAndSettle();
    await _openVersions(t);
    expect(find.text('v3'), findsOneWidget);
    expect(find.text('v2'), findsOneWidget);

    // 点击版本行只切换对比,不再直接弹回滚
    await t.tap(find.byKey(const Key('v2:version-item-2')));
    await t.pumpAndSettle();
    expect(find.text('回滚到版本 v2'), findsNothing);
    // 显式回滚按钮 → 确认对话框
    await t.tap(find.byKey(const Key('rollback-btn')));
    await t.pumpAndSettle();
    expect(find.text('回滚到版本 v2'), findsOneWidget);
    await t.tap(find.text('回滚'));
    await t.pumpAndSettle();
    expect(api.lastRollback, 2);
    expect(find.textContaining('已回滚到 v2(新版本 4)'), findsOneWidget);
    await t.pump(const Duration(seconds: 3)); // 放完 Toast 定时器
    await t.pumpAndSettle();
  });

  testWidgets('版本管理:行内拷贝按钮——拷贝该版本完整 payload,不改选中态', (t) async {
    _wide(t);
    String? copied;
    TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
        .setMockMethodCallHandler(SystemChannels.platform, (call) async {
          if (call.method == 'Clipboard.setData') {
            copied =
                (call.arguments as Map<Object?, Object?>)['text'] as String?;
          }
          return null;
        });
    addTearDown(
      () => TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
          .setMockMethodCallHandler(SystemChannels.platform, null),
    );
    final api = _FakeApi()
      ..paramsValue = (3, _sixDomainJson())
      ..hist = const [
        ParamHistEntry(3, 1759737600, 'root'),
        ParamHistEntry(2, 1759651200, 'admin1'),
      ]
      ..histDetails = {
        3: ParamHistDetail(3, 1759737600, 'root', _sixDomainConfig()),
        2: ParamHistDetail(
          2,
          1759651200,
          'admin1',
          _sixDomainConfig(targetDuration: 600),
        ),
      };
    final st = _stateWith(api);
    await st.login('admin1', 'pw');
    await t.pumpWidget(_app(st));
    await t.pumpAndSettle();
    await _openVersions(t);

    expect(find.byKey(const Key('v2:copy-version-3')), findsOneWidget);
    expect(find.byKey(const Key('v2:copy-version-2')), findsOneWidget);
    await t.tap(find.byKey(const Key('v2:copy-version-2')));
    await t.pumpAndSettle();
    expect(copied, contains('"target_duration_sec": 600'));
    expect(find.text('已拷贝 v2 配置 JSON'), findsOneWidget);
    // 拷贝不改动当前选中态(默认单选版本 3,视图仍显示 900)
    expect(find.textContaining('"target_duration_sec": 900'), findsOneWidget);
    expect(find.textContaining('"target_duration_sec": 600'), findsNothing);
    await t.pump(const Duration(seconds: 3)); // 放完 Toast 定时器
    await t.pumpAndSettle();
  });

  testWidgets('版本管理:顶部四按钮作用于选中版本——拷贝/回滚取选中版,锁定/解锁按其锁定线置灰', (t) async {
    _wide(t);
    String? copied;
    TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
        .setMockMethodCallHandler(SystemChannels.platform, (call) async {
          if (call.method == 'Clipboard.setData') {
            copied =
                (call.arguments as Map<Object?, Object?>)['text'] as String?;
          }
          return null;
        });
    addTearDown(
      () => TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
          .setMockMethodCallHandler(SystemChannels.platform, null),
    );
    final api = _FakeApi()
      ..paramsValue = (3, _sixDomainJson())
      ..hist = const [
        ParamHistEntry(3, 1759737600, 'root'),
        ParamHistEntry(2, 1759651200, 'admin1'),
      ]
      ..histDetails = {
        3: ParamHistDetail(3, 1759737600, 'root', _sixDomainConfig()),
        2: ParamHistDetail(
          2,
          1759651200,
          'admin1',
          _sixDomainConfig(targetDuration: 600),
        ),
      }
      ..rollbackResult = 4;
    final st = _stateWith(api);
    await st.login('admin1', 'pw');
    await t.pumpWidget(_app(st));
    await t.pumpAndSettle();
    await _openVersions(t);

    // 默认单选版本 3(未锁):锁定可用、解锁置灰;顶部拷贝 = 版本 3(900)
    expect(
      t
          .widget<OutlinedButton>(find.byKey(const Key('lock-version-button')))
          .onPressed,
      isNotNull,
    );
    expect(
      t
          .widget<OutlinedButton>(
            find.byKey(const Key('unlock-version-button')),
          )
          .onPressed,
      isNull,
    );
    await t.tap(find.byKey(const Key('copy-btn')));
    await t.pumpAndSettle();
    expect(copied, contains('"target_duration_sec": 900'));
    expect(find.text('已拷贝 v3 配置 JSON'), findsOneWidget);
    await t.pump(const Duration(seconds: 3));
    await t.pumpAndSettle();

    // 选中版本 2:顶部拷贝 = 版本 2(600);顶部锁定走阈值弹框,锁定后解锁可用、锁定置灰
    copied = null;
    await t.tap(find.byKey(const Key('v2:version-item-2')));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('copy-btn')));
    await t.pumpAndSettle();
    expect(copied, contains('"target_duration_sec": 600'));
    await t.pump(const Duration(seconds: 3));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('lock-version-button')));
    await t.pumpAndSettle();
    await t.enterText(
      find.byKey(const Key('lock-max-version-field')),
      '2.12.16',
    );
    await t.tap(find.byKey(const Key('lock-confirm-button')));
    await t.pumpAndSettle();
    expect(api.lastLockCreate, (version: 2, max: '2.12.16'));
    await t.pump(const Duration(seconds: 3));
    await t.pumpAndSettle();
    expect(
      t
          .widget<OutlinedButton>(find.byKey(const Key('lock-version-button')))
          .onPressed,
      isNull,
    );
    expect(
      t
          .widget<OutlinedButton>(
            find.byKey(const Key('unlock-version-button')),
          )
          .onPressed,
      isNotNull,
    );
    await t.tap(find.byKey(const Key('unlock-version-button')));
    await t.pumpAndSettle();
    expect(find.text('解锁 v2'), findsOneWidget);
    await t.tap(find.byKey(const Key('unlock-confirm-button')));
    await t.pumpAndSettle();
    expect(api.lastLockDelete, 1);
    await t.pump(const Duration(seconds: 3));
    await t.pumpAndSettle();

    // 顶部回滚选中版本 2 → 对话框(操作人 admin1)→ rollback(2)
    await t.tap(find.byKey(const Key('rollback-btn')));
    await t.pumpAndSettle();
    expect(find.text('回滚到版本 v2'), findsOneWidget);
    expect(find.textContaining('操作人 admin1'), findsOneWidget);
    await t.tap(find.text('回滚'));
    await t.pumpAndSettle();
    expect(api.lastRollback, 2);
    expect(find.textContaining('已回滚到 v2(新版本 4)'), findsOneWidget);
    await t.pump(const Duration(seconds: 3));
    await t.pumpAndSettle();
  });

  testWidgets('版本管理:Ctrl+单击唯一选中版本不退选——任何时刻都有选中', (t) async {
    _wide(t);
    final api = _FakeApi()
      ..paramsValue = (3, _sixDomainJson())
      ..hist = const [
        ParamHistEntry(3, 1759737600, 'root'),
        ParamHistEntry(2, 1759651200, 'admin1'),
      ]
      ..histDetails = {
        3: ParamHistDetail(3, 1759737600, 'root', _sixDomainConfig()),
        2: ParamHistDetail(
          2,
          1759651200,
          'admin1',
          _sixDomainConfig(targetDuration: 600),
        ),
      };
    final st = _stateWith(api);
    await st.login('admin1', 'pw');
    await t.pumpWidget(_app(st));
    await t.pumpAndSettle();
    await _openVersions(t);

    // 默认单选最新版本;Ctrl+单击不退选
    await t.sendKeyDownEvent(LogicalKeyboardKey.controlLeft);
    await t.tap(find.byKey(const Key('v2:version-item-3')));
    await t.sendKeyUpEvent(LogicalKeyboardKey.controlLeft);
    await t.pumpAndSettle();
    expect(find.text('在左侧选择一个历史版本'), findsNothing);
    expect(find.textContaining('"target_duration_sec": 900'), findsOneWidget);
    expect(
      t.widget<OutlinedButton>(find.byKey(const Key('rollback-btn'))).onPressed,
      isNotNull,
    );

    // 对比态 Ctrl+单击其一仍可退出对比回单看(不为空)
    await t.tap(find.byKey(const Key('v2:version-item-2')));
    await t.pumpAndSettle();
    await t.sendKeyDownEvent(LogicalKeyboardKey.controlLeft);
    await t.tap(find.byKey(const Key('v2:version-item-3')));
    await t.sendKeyUpEvent(LogicalKeyboardKey.controlLeft);
    await t.pumpAndSettle();
    expect(find.byKey(const Key('v2:sign-chip-3')), findsOneWidget); // 对比中
    await t.sendKeyDownEvent(LogicalKeyboardKey.controlLeft);
    await t.tap(find.byKey(const Key('v2:version-item-3')));
    await t.sendKeyUpEvent(LogicalKeyboardKey.controlLeft);
    await t.pumpAndSettle();
    // 退掉版本 3 后剩版本 2 单看,仍非空且按钮可用
    expect(find.textContaining('"target_duration_sec": 600'), findsOneWidget);
    expect(find.textContaining('"target_duration_sec": 900'), findsNothing);
    expect(
      t.widget<OutlinedButton>(find.byKey(const Key('rollback-btn'))).onPressed,
      isNotNull,
    );
  });

  testWidgets('版本管理:右键版本行——菜单拷贝配置 / 回滚配置(不经显式按钮)', (t) async {
    _wide(t);
    String? copied;
    TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
        .setMockMethodCallHandler(SystemChannels.platform, (call) async {
          if (call.method == 'Clipboard.setData') {
            copied =
                (call.arguments as Map<Object?, Object?>)['text'] as String?;
          }
          return null;
        });
    addTearDown(
      () => TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
          .setMockMethodCallHandler(SystemChannels.platform, null),
    );
    final api = _FakeApi()
      ..paramsValue = (3, _sixDomainJson())
      ..hist = const [
        ParamHistEntry(3, 1759737600, 'root'),
        ParamHistEntry(2, 1759651200, 'admin1'),
      ]
      ..histDetails = {
        3: ParamHistDetail(3, 1759737600, 'root', _sixDomainConfig()),
        2: ParamHistDetail(
          2,
          1759651200,
          'admin1',
          _sixDomainConfig(targetDuration: 600),
        ),
      }
      ..rollbackResult = 4;
    final st = _stateWith(api);
    await st.login('admin1', 'pw');
    await t.pumpWidget(_app(st));
    await t.pumpAndSettle();
    await _openVersions(t);

    // 右键 v2(未选中)→ 菜单两项(按 Key 断言:菜单项文案与页顶回滚按钮同名)
    await t.tap(
      find.byKey(const Key('v2:version-item-2')),
      buttons: kSecondaryMouseButton,
    );
    await t.pumpAndSettle();
    expect(find.byKey(const Key('menu-copy')), findsOneWidget);
    expect(find.byKey(const Key('menu-rollback')), findsOneWidget);
    expect(
      find.descendant(
        of: find.byKey(const Key('menu-copy')),
        matching: find.text('拷贝配置'),
      ),
      findsOneWidget,
    );
    // 方案A:图标菜单项 + 圆角 hover 主题蓝底高亮
    expect(
      find.descendant(
        of: find.byKey(const Key('menu-copy')),
        matching: find.byIcon(Icons.copy_all),
      ),
      findsOneWidget,
    );
    final mouse = await t.createGesture(kind: PointerDeviceKind.mouse);
    await mouse.addPointer(location: Offset.zero);
    addTearDown(mouse.removePointer);
    await mouse.moveTo(t.getCenter(find.byKey(const Key('menu-copy'))));
    await t.pumpAndSettle();
    final hoverBox = t.widget<Container>(
      find.descendant(
        of: find.byKey(const Key('menu-copy')),
        matching: find.byType(Container),
      ),
    );
    expect(
      (hoverBox.decoration! as BoxDecoration).color,
      isNot(Colors.transparent),
    );
    await mouse.moveTo(Offset.zero);
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('menu-copy')));
    await t.pumpAndSettle();
    expect(copied, contains('"target_duration_sec": 600'));
    expect(find.text('已拷贝 v2 配置 JSON'), findsOneWidget);
    await t.pump(const Duration(seconds: 3));
    await t.pumpAndSettle();

    // 右键 v2 → 回滚:未选中版本详情未加载,对话框信息取自历史条目(含操作人)
    await t.tap(
      find.byKey(const Key('v2:version-item-2')),
      buttons: kSecondaryMouseButton,
    );
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('menu-rollback')));
    await t.pumpAndSettle();
    expect(find.text('回滚到版本 v2'), findsOneWidget);
    expect(find.textContaining('操作人 admin1'), findsOneWidget);
    await t.tap(find.text('回滚'));
    await t.pumpAndSettle();
    expect(api.lastRollback, 2);
    expect(find.textContaining('已回滚到 v2(新版本 4)'), findsOneWidget);
    await t.pump(const Duration(seconds: 3));
    await t.pumpAndSettle();
  });

  testWidgets('字幕锁定路由:新快照完整携带显式 false,旧 Schema 快照不补域', (t) async {
    _wide(t);
    final current = _configWithSubtitle(mode: 'remaster');
    final subtitle = current['subtitle'] as Map<String, dynamic>;
    (subtitle['text'] as Map<String, dynamic>)['rewrite'] = false;
    (subtitle['output'] as Map<String, dynamic>)['verify'] = false;
    current['future_extension'] = {'enabled': true};
    final legacy = _sixDomainConfig();
    final api = _FakeApi()
      ..paramsValue = (7, jsonEncode(current))
      ..hist = const [
        ParamHistEntry(7, 1759737600, 'root'),
        ParamHistEntry(6, 1759651200, 'admin1'),
      ]
      ..histDetails = {
        7: ParamHistDetail(7, 1759737600, 'root', current),
        6: ParamHistDetail(6, 1759651200, 'admin1', legacy),
      };
    final st = _stateWith(api);
    addTearDown(st.dispose);
    await st.login('admin1', 'pw');
    await t.pumpWidget(_app(st));
    await t.pumpAndSettle();
    await _openVersions(t);

    await t.tap(find.byKey(const Key('lock-version-button')));
    await t.pumpAndSettle();
    await t.enterText(
      find.byKey(const Key('lock-max-version-field')),
      '3.13.15',
    );
    await t.tap(find.byKey(const Key('lock-confirm-button')));
    await t.pumpAndSettle();
    expect(api.lastLockCreate, (version: 7, max: '3.13.15'));
    expect(api.lastLockPayload, same(current));
    expect(getPath(api.lastLockPayload!, 'subtitle.processing.mode'), 'remaster');
    expect(getPath(api.lastLockPayload!, 'subtitle.text.rewrite'), isFalse);
    expect(getPath(api.lastLockPayload!, 'subtitle.output.verify'), isFalse);
    expect(getPath(api.lastLockPayload!, 'subtitle.output.burn_in'), isTrue);
    expect(getPath(api.lastLockPayload!, 'future_extension.enabled'), isTrue);
    await t.pump(const Duration(seconds: 3));
    await t.pumpAndSettle();

    await t.tap(find.byKey(const Key('v2:version-item-6')));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('lock-version-button')));
    await t.pumpAndSettle();
    await t.enterText(
      find.byKey(const Key('lock-max-version-field')),
      '2.12.16',
    );
    await t.tap(find.byKey(const Key('lock-confirm-button')));
    await t.pumpAndSettle();
    expect(api.lastLockCreate, (version: 6, max: '2.12.16'));
    expect(api.lastLockPayload, same(legacy));
    expect(api.lastLockPayload!.containsKey('subtitle'), isFalse);
    expect(api.histDetails[6]!.payload.containsKey('subtitle'), isFalse);
    await t.pump(const Duration(seconds: 3));
    await t.pumpAndSettle();
  });

  testWidgets('版本管理:右键菜单锁定/解锁按锁定线置灰,锁定走阈值弹框、解锁走二次确认', (t) async {
    _wide(t);
    final api = _FakeApi()
      ..paramsValue = (3, _sixDomainJson())
      ..hist = const [
        ParamHistEntry(3, 1759737600, 'root'),
        ParamHistEntry(2, 1759651200, 'admin1'),
      ]
      ..histDetails = {
        3: ParamHistDetail(3, 1759737600, 'root', _sixDomainConfig()),
        2: ParamHistDetail(
          2,
          1759651200,
          'admin1',
          _sixDomainConfig(targetDuration: 600),
        ),
      };
    final st = _stateWith(api);
    await st.login('admin1', 'pw');
    await t.pumpWidget(_app(st));
    await t.pumpAndSettle();
    await _openVersions(t);

    // v2 未锁定:锁定可用、解锁置灰
    await t.tap(
      find.byKey(const Key('v2:version-item-2')),
      buttons: kSecondaryMouseButton,
    );
    await t.pumpAndSettle();
    expect(
      t.widget<VersionMenuItem>(find.byKey(const Key('menu-lock'))).enabled,
      isTrue,
    );
    expect(
      t
          .widget<VersionMenuItem>(find.byKey(const Key('menu-unlock')))
          .enabled,
      isFalse,
    );
    // 菜单锁定(无需先选中)→ 阈值弹框 → createParamLock
    await t.tap(find.byKey(const Key('menu-lock')));
    await t.pumpAndSettle();
    expect(find.byKey(const Key('lock-max-version-field')), findsOneWidget);
    await t.enterText(
      find.byKey(const Key('lock-max-version-field')),
      '2.12.16',
    );
    await t.tap(find.byKey(const Key('lock-confirm-button')));
    await t.pumpAndSettle();
    expect(api.lastLockCreate, (version: 2, max: '2.12.16'));
    expect(find.textContaining('已锁定 v2'), findsOneWidget);
    await t.pump(const Duration(seconds: 3)); // 放完 Toast 定时器
    await t.pumpAndSettle();
    // 锁定徽标上行
    expect(find.byKey(const Key('v2:lock-chip-2')), findsOneWidget);

    // v2 已锁定:锁定置灰、解锁可用 → 二次确认 → deleteParamLock
    await t.tap(
      find.byKey(const Key('v2:version-item-2')),
      buttons: kSecondaryMouseButton,
    );
    await t.pumpAndSettle();
    expect(
      t.widget<VersionMenuItem>(find.byKey(const Key('menu-lock'))).enabled,
      isFalse,
    );
    expect(
      t
          .widget<VersionMenuItem>(find.byKey(const Key('menu-unlock')))
          .enabled,
      isTrue,
    );
    await t.tap(find.byKey(const Key('menu-unlock')));
    await t.pumpAndSettle();
    expect(find.text('解锁 v2'), findsOneWidget);
    await t.tap(find.byKey(const Key('unlock-confirm-button')));
    await t.pumpAndSettle();
    expect(api.lastLockDelete, 1);
    expect(find.textContaining('已解锁 v2'), findsOneWidget);
    await t.pump(const Duration(seconds: 3));
    await t.pumpAndSettle();
    expect(find.byKey(const Key('v2:lock-chip-2')), findsNothing);
  });

  testWidgets('版本管理:粘贴新建版本——仅校验 object 并完整替换落盘', (t) async {
    _wide(t);
    final api = _FakeApi()
      ..paramsValue = (
        3,
        _sixDomainJson(includeTaskMetadata: true),
      )
      ..hist = const [ParamHistEntry(3, 1759737600, 'root')]
      ..histDetails = {
        3: ParamHistDetail(
          3,
          1759737600,
          'root',
          _sixDomainConfig(includeTaskMetadata: true),
        ),
      };
    final st = _stateWith(api);
    await st.login('admin1', 'pw');
    await t.pumpWidget(_app(st));
    await t.pumpAndSettle();
    await _openVersions(t);

    await t.tap(find.byKey(const Key('paste-create-btn')));
    await t.pumpAndSettle();
    expect(find.byKey(const Key('paste-json-field')), findsOneWidget);

    // 语法错误:弹框内红字、不关闭、不落盘
    await t.enterText(find.byKey(const Key('paste-json-field')), '{"concat"');
    await t.tap(find.byKey(const Key('paste-create-confirm')));
    await t.pumpAndSettle();
    expect(find.text('JSON 语法错误'), findsOneWidget);
    expect(api.lastPutPayload, isNull);
    // 顶层不是 object
    await t.enterText(find.byKey(const Key('paste-json-field')), '["x"]');
    await t.tap(find.byKey(const Key('paste-create-confirm')));
    await t.pumpAndSettle();
    expect(find.text('JSON 顶层不是 object'), findsOneWidget);
    expect(api.lastPutPayload, isNull);
    // 合法动态 JSON object:完整替换当前 payload 并立即落盘
    final pasted = _sixDomainConfig(
      targetDuration: 700,
      workerCount: 2,
      versionsPerTask: 3,
      decoderThreads: 4,
      filterThreads: 5,
      complexFilterThreads: 6,
      encoderThreads: 7,
    )..['future_domain'] = {'new_field': true};
    await t.enterText(
      find.byKey(const Key('paste-json-field')),
      jsonEncode(pasted),
    );
    await t.tap(find.byKey(const Key('paste-create-confirm')));
    await t.pumpAndSettle();
    expect(api.putBaseVersion, 3);
    expect(api.lastPutPayload, pasted);
    expect(find.textContaining('已新建版本 v4'), findsOneWidget);
    await t.pump(const Duration(seconds: 3)); // 放完 Toast 定时器
    await t.pumpAndSettle();
  });

  testWidgets('版本管理:快速切换版本时旧详情响应被丢弃(防陈旧覆盖)', (t) async {
    _wide(t);
    final api = _FakeApi()
      ..paramsValue = (3, _sixDomainJson(note: 'current'))
      ..hist = const [
        ParamHistEntry(3, 1759737600, 'root'),
        ParamHistEntry(2, 1759651200, 'admin1'),
      ]
      ..histDetails = {
        3: ParamHistDetail(
          3,
          1759737600,
          'root',
          _sixDomainConfig(note: 'new'),
        ),
        2: ParamHistDetail(
          2,
          1759651200,
          'admin1',
          _sixDomainConfig(note: 'old'),
        ),
      };
    // v2 的详情响应延迟 500ms,模拟慢请求
    api.histDetailHook = (v) async {
      if (v == 2) {
        await Future<void>.delayed(const Duration(milliseconds: 500));
      }
      return api.histDetails[v]!;
    };
    final st = _stateWith(api);
    await st.login('admin1', 'pw');
    await t.pumpWidget(_app(st));
    await t.pumpAndSettle();
    await _openVersions(t); // 自动选中最新版
    expect(find.textContaining('"note": "new"'), findsOneWidget);

    await t.tap(find.byKey(const Key('v2:version-item-2'))); // 版本 2 请求在途
    await t.pump();
    await t.tap(find.byKey(const Key('v2:version-item-3'))); // 立即切回版本 3
    await t.pump();
    await t.pump(const Duration(milliseconds: 600)); // 版本 2 旧响应到达,应被丢弃
    await t.pumpAndSettle();
    expect(find.textContaining('"note": "new"'), findsOneWidget);
    expect(find.textContaining('"note": "old"'), findsNothing);
  });

  testWidgets('版本管理:历史详情加载失败 → 错误提示与重试恢复', (t) async {
    _wide(t);
    final api = _FakeApi()
      ..paramsValue = (3, _sixDomainJson())
      ..hist = const [ParamHistEntry(3, 1759737600, 'root')]
      ..histDetailError = const ApiException(500, 'INTERNAL', 'db down');
    final st = _stateWith(api);
    await st.login('admin1', 'pw');
    await t.pumpWidget(_app(st));
    await t.pumpAndSettle();
    await _openVersions(t);
    expect(find.textContaining('加载失败:db down'), findsOneWidget);

    api.histDetailError = null;
    api.histDetails = {
      3: ParamHistDetail(3, 1759737600, 'root', _sixDomainConfig()),
    };
    await t.tap(find.text('重试'));
    await t.pumpAndSettle();
    expect(find.textContaining('历史版本加载失败'), findsNothing);
    expect(find.textContaining('"master"'), findsWidgets);
  });

  test('diffLines 统一内联对齐:增/删/改/行号/空文本', () {
    // 修改:一段差异先整段红 − 再整段绿 +
    final mod = diffLines(['a', 'b', 'c'], ['a', 'x', 'c']);
    expect(mod.map((r) => r.kind), [
      DiffKind.context,
      DiffKind.removed,
      DiffKind.added,
      DiffKind.context,
    ]);
    expect(mod[1].text, 'b');
    expect(mod[1].oldLine, 2);
    expect(mod[1].newLine, isNull);
    expect(mod[2].text, 'x');
    expect(mod[2].oldLine, isNull);
    expect(mod[2].newLine, 2);
    expect(mod[3].oldLine, 3);
    expect(mod[3].newLine, 3);

    // 新增:仅新行号
    final ins = diffLines(['a'], ['a', 'b']);
    expect(ins.map((r) => r.kind), [DiffKind.context, DiffKind.added]);
    expect(ins[1].oldLine, isNull);
    expect(ins[1].newLine, 2);
    expect(ins[1].text, 'b');

    // 删除:仅旧行号
    final del = diffLines(['a', 'b'], ['a']);
    expect(del.map((r) => r.kind), [DiffKind.context, DiffKind.removed]);
    expect(del[1].newLine, isNull);
    expect(del[1].oldLine, 2);

    // 中间删一行 + 末尾增一行,双侧行号各自递增
    final mix = diffLines(['a', 'b', 'c', 'd'], ['a', 'c', 'd', 'e']);
    expect(mix.map((r) => r.kind), [
      DiffKind.context,
      DiffKind.removed,
      DiffKind.context,
      DiffKind.context,
      DiffKind.added,
    ]);
    expect(mix[2].oldLine, 3);
    expect(mix[2].newLine, 2);
    expect(mix[4].oldLine, isNull);
    expect(mix[4].newLine, 4);

    // 空文本边界
    expect(diffLines([], []), isEmpty);
    expect(
      diffLines([], ['x', 'y']).every((r) => r.kind == DiffKind.added),
      isTrue,
    );
    expect(diffLines(['x'], []).single.kind, DiffKind.removed);
  });

  test(
    'ConfigStore 状态机:双向同步/非法 JSON 不写回/NO_PARAMS 首配/loadFailed 禁存/冲突接管',
    () async {
      // —— 双向同步 + 防抖自动保存 ——
      final api = _FakeApi()
        ..paramsValue = (3, _sixDomainJson());
      final st = _stateWith(api);
      await st.login('admin1', 'pw');
      final store = st.paramsV2;
      await store.ensureLoaded();
      expect(store.version, 3);
      expect(store.lastOrigin, EditOrigin.remote);
      expect(store.prettyJson, contains('"target_duration_sec": 900'));
      expect(store.prettyJson, contains('\n    "master": {'));
      expect(store.prettyJson, contains('\n            "target_duration_sec": 900'));
      store.applyRemote({
        'concurrency': {
          'task_scheduling': {'worker_count': 4},
          'future_concurrency': {'mode': 'dynamic'},
        },
        'future_domain': {'enabled': true},
      });
      expect(getPath(store.data, 'concurrency.task_scheduling.worker_count'), 4);
      expect(getPath(store.data, 'concurrency.task_scheduling.versions_per_task'), isNull);
      expect(getPath(store.data, 'concurrency.future_concurrency.mode'), 'dynamic');
      expect(getPath(store.data, 'future_domain.enabled'), isTrue);
      store.data['dedup'] = <String, dynamic>{
        'noise_disturbance': <String, dynamic>{
          'strength': <String, dynamic>{
            'min': 1,
            'max': 3,
            'future_mode': 'adaptive',
          },
        },
      };
      store.editFromForm('dedup.noise_disturbance.strength', {'min': 2, 'max': 4});
      expect(getPath(store.data, 'dedup.noise_disturbance.strength.min'), 2);
      expect(getPath(store.data, 'dedup.noise_disturbance.strength.max'), 4);
      expect(getPath(store.data, 'dedup.noise_disturbance.strength.future_mode'), 'adaptive');

      final invalidApi = _FakeApi()..paramsValue = (8, '[]');
      final invalidState = _stateWith(invalidApi);
      await invalidState.login('admin1', 'pw');
      await invalidState.paramsV2.ensureLoaded();
      expect(invalidState.paramsV2.loadFailed, isTrue);
      expect(invalidState.paramsV2.data, isEmpty);
      invalidApi.paramsValue = (8, '{broken');
      await invalidState.paramsV2.load();
      expect(invalidState.paramsV2.loadFailed, isTrue);

      store.editFromForm('master.assembly.target_duration_sec', 1200);
      expect(store.lastOrigin, EditOrigin.form);
      await Future<void>.delayed(const Duration(milliseconds: 1200));
      expect(api.putBaseVersion, 3);
      expect(store.version, 4); // fake 回传 putResultVersion=4
      expect(store.savePhase, SavePhase.saved);

      store.editFromJsonText(_sixDomainJson(targetDuration: 60));
      expect(store.lastOrigin, EditOrigin.json);
      expect(getPath(store.data, 'master.assembly.target_duration_sec'), 60);
      await Future<void>.delayed(const Duration(milliseconds: 1200));
      expect(api.putBaseVersion, 4); // 第二发自动保存 base=上次版本

      // —— 动态配置:缺少已知域、旧键与未来键均接受并完整保存 ——
      store.editFromJsonText('{"master":{},"future_domain":{"enabled":true}}');
      expect(store.jsonError, isEmpty);
      expect(getPath(store.data, 'future_domain.enabled'), isTrue);
      final legacyConfig = <String, dynamic>{
        'concat': {'target_length': 900},
        'params': {'future_switch': true},
        'unknown': {'value': 7},
      };
      store.editFromJsonText(jsonEncode(legacyConfig));
      expect(store.jsonError, isEmpty);
      expect(getPath(store.data, 'concat.target_length'), 900);
      expect(getPath(store.data, 'unknown.value'), 7);
      await Future<void>.delayed(const Duration(milliseconds: 1200));
      expect(api.putBaseVersion, 4);

      // —— 非法 JSON:仅置 jsonError,data 不变、不触发新保存 ——
      store.editFromJsonText('{broken');
      expect(store.jsonError, isNotEmpty);
      expect(getPath(store.data, 'concat.target_length'), 900);
      await Future<void>.delayed(const Duration(milliseconds: 1200));
      expect(api.putBaseVersion, 4); // 无新保存

      // —— 冲突接管:409 → 重载最新 + Toast(FR-5) ——
      final toasts = <String>[];
      store.onToast = toasts.add;
      api.paramsValue = (9, _sixDomainJson(targetDuration: 999));
      api.putParamsError = ApiException(
        409,
        'CONFLICT',
        '参数已被他人修改',
        conflictSnapshot: ParamsSnapshot(9, _sixDomainJson(targetDuration: 999)),
      );
      store.editFromForm('master.assembly.target_duration_sec', 555);
      await Future<void>.delayed(const Duration(milliseconds: 1200));
      expect(store.version, 9);
      expect(getPath(store.data, 'master.assembly.target_duration_sec'), 999); // 本地编辑已丢弃
      expect(store.lastOrigin, EditOrigin.remote);
      expect(toasts, contains('参数已被他人修改,已加载最新版本'));

      // —— NO_PARAMS:合法首配态 version 0 + 空配置,允许保存建立第一版(C-6) ——
      final api2 = _FakeApi()
        ..paramsError = const ApiException(404, 'NO_PARAMS', '暂无参数');
      final st2 = _stateWith(api2);
      await st2.login('admin1', 'pw');
      await st2.paramsV2.ensureLoaded();
      expect(st2.paramsV2.version, 0);
      expect(st2.paramsV2.loadFailed, isFalse);
      final firstConfig = _sixDomainConfig();
      setPath(firstConfig, 'encoding.encoder.codec', 'libx264');
      st2.paramsV2.editFromJsonText(jsonEncode(firstConfig));
      await Future<void>.delayed(const Duration(milliseconds: 1200));
      expect(api2.putBaseVersion, 0); // 首配保存
      expect(st2.paramsV2.savePhase, SavePhase.saved);

      // —— loadFailed 禁存保护:加载失败(非 NO_PARAMS)后编辑不触发保存 ——
      api2.paramsError = const ApiException(500, 'INTERNAL', 'db down');
      await st2.paramsV2.load();
      expect(st2.paramsV2.loadFailed, isTrue);
      api2.putBaseVersion = null;
      st2.paramsV2.editFromForm('encoding.encoder.codec', 'h264_nvenc');
      await Future<void>.delayed(const Duration(milliseconds: 1200));
      expect(api2.putBaseVersion, isNull); // 禁存:防覆盖线上版本
    },
  );

  testWidgets('账号管理(root):建号回传用户名/密码;禁用回传 version', (t) async {
    _wide(t);
    final api = _FakeApi()
      ..username = 'root'
      ..role = 'root'
      ..users = [
        const AdminUser(
          username: 'root',
          role: 'root',
          status: 'active',
          version: 1,
        ),
        const AdminUser(
          username: 'alice',
          role: 'admin',
          status: 'active',
          version: 2,
        ),
      ];
    final st = _stateWith(api);
    await st.login('root', 'pw');
    await t.pumpWidget(_app(st));
    await t.pumpAndSettle();
    await t.tap(find.text('账号管理')); // root 全功能:默认落授权码页,先进账号管理
    await t.pumpAndSettle();

    // 建号:用户名 + 初始密码 + 确认
    await t.tap(find.text('新建管理员'));
    await t.pumpAndSettle();
    await t.enterText(_field('用户名'), 'bob');
    await t.enterText(_field('初始密码'), 'bob-pass-123');
    await t.enterText(_field('确认密码'), 'bob-pass-123');
    await t.pumpAndSettle();
    await t.tap(find.text('创建'));
    await t.pumpAndSettle();
    expect(api.lastCreate, (user: 'bob', pass: 'bob-pass-123'));
    await t.pump(const Duration(milliseconds: 2600)); // 创建成功 TopToast

    // 禁用 alice:二次确认 → 回传 version=2
    await t.tap(find.text('禁用'));
    await t.pumpAndSettle();
    expect(find.text('确认禁用'), findsOneWidget);
    await t.tap(find.text('确认禁用'));
    await t.pumpAndSettle();
    expect(api.lastStatus, (user: 'alice', status: 'disabled', version: 2));
    await t.pump(const Duration(milliseconds: 2600)); // 禁用成功 TopToast

    // 删除 alice:二次确认(危险文案)→ 回传 version=2
    await t.tap(find.text('删除'));
    await t.pumpAndSettle();
    expect(find.text('删除账号'), findsOneWidget);
    expect(find.textContaining('不可恢复'), findsOneWidget);
    await t.tap(find.text('确认删除'));
    await t.pumpAndSettle();
    expect(api.lastDelete, (user: 'alice', version: 2));
    await t.pump(const Duration(milliseconds: 2600)); // 删除成功 TopToast
  });

  testWidgets('账号乐观锁冲突:禁用撞版本 → 提示重试并自动刷新', (t) async {
    _wide(t);
    final api = _FakeApi()
      ..username = 'root'
      ..role = 'root'
      ..users = [
        const AdminUser(
          username: 'alice',
          role: 'admin',
          status: 'active',
          version: 2,
        ),
      ]
      ..statusError = const ApiException(409, 'CONFLICT', '账号已被他人修改');
    final st = _stateWith(api);
    await st.login('root', 'pw');
    await t.pumpWidget(_app(st));
    await t.pumpAndSettle();
    await t.tap(find.text('账号管理'));
    await t.pumpAndSettle();

    final before = api.listCount;
    await t.tap(find.text('禁用'));
    await t.pumpAndSettle();
    await t.tap(find.text('确认禁用'));
    await t.pumpAndSettle();
    // 冲突 → 自动 _load 刷新(listCount 增加)+ TopToast 提示重试
    expect(api.listCount, greaterThan(before));
    expect(find.textContaining('请重试'), findsOneWidget);
    await t.pump(const Duration(milliseconds: 2600));
  });

  testWidgets('账号乐观锁冲突:删除撞版本/已不存在 → 提示重试并自动刷新', (t) async {
    _wide(t);
    final api = _FakeApi()
      ..username = 'root'
      ..role = 'root'
      ..users = [
        const AdminUser(
          username: 'alice',
          role: 'admin',
          status: 'active',
          version: 2,
        ),
      ]
      ..deleteError = const ApiException(
        409,
        'CONFLICT',
        '账号不存在或已被他人修改,请刷新后重试',
      );
    final st = _stateWith(api);
    await st.login('root', 'pw');
    await t.pumpWidget(_app(st));
    await t.pumpAndSettle();
    await t.tap(find.text('账号管理'));
    await t.pumpAndSettle();

    final before = api.listCount;
    await t.tap(find.text('删除'));
    await t.pumpAndSettle();
    await t.tap(find.text('确认删除'));
    await t.pumpAndSettle();
    // 冲突 → 自动 _load 刷新(listCount 增加)+ toast 覆盖「不存在/被改」两情形
    expect(api.listCount, greaterThan(before));
    expect(find.textContaining('不存在或已被他人修改'), findsOneWidget);
    await t.pump(const Duration(milliseconds: 2600)); // 放完 TopToast 定时器
  });

  testWidgets('修改自己密码:成功后会话失效 → 登出回登录页', (t) async {
    _wide(t);
    final api = _FakeApi(); // admin
    final st = _stateWith(api);
    await st.login('admin1', 'pw');
    await t.pumpWidget(_app(st));
    await t.pumpAndSettle();

    await t.tap(find.text('修改密码'));
    await t.pumpAndSettle();
    await t.enterText(_field('当前密码'), 'pw');
    await t.enterText(_field('新密码'), 'new-pass-123');
    await t.enterText(_field('确认新密码'), 'new-pass-123');
    await t.pumpAndSettle();
    await t.tap(find.text('确认修改'));
    await t.pumpAndSettle();
    expect(api.lastChange, (current: 'pw', next: 'new-pass-123'));
    expect(st.loggedIn, isFalse); // 会话已失效,自动登出
    await t.pump(const Duration(milliseconds: 2600)); // 放完 TopToast 定时器
  });

  // ==================== 引擎会话边界 ====================

  testWidgets('启动恢复成功直接进主壳', (t) async {
    _wide(t);
    final api = _FakeApi()..renewError = null;
    final st = _stateWith(api);
    expect(st.booting, isTrue);
    expect(st.loggedIn, isFalse);
    await t.pumpWidget(AdminApp(state: st));
    await t.pumpAndSettle();
    expect(api.renewCalls, 1);
    expect(st.booting, isFalse);
    expect(st.loggedIn, isTrue);
    expect(st.session, 'tok-renewed');
    expect(find.text('授权码'), findsWidgets);
  });

  testWidgets('启动无可恢复会话回登录页', (t) async {
    _wide(t);
    final api = _FakeApi();
    final st = _stateWith(api);
    await t.pumpWidget(AdminApp(state: st));
    await t.pumpAndSettle();
    expect(api.renewCalls, 1);
    expect(st.loggedIn, isFalse);
    expect(st.booting, isFalse);
    expect(find.text('用户名'), findsOneWidget);
  });

  test('登出只委托引擎并清本地句柄', () async {
    final api = _FakeApi();
    final st = _stateWith(api);
    await st.login('admin1', 'pw');
    await st.logout();
    expect(api.logoutCalls, 1);
    expect(st.loggedIn, isFalse);
    expect(st.session, isNull);
  });

  test('引擎返回最终 401 后 Flutter 不再自行续期', () async {
    final api = _FakeApi();
    final st = _stateWith(api);
    await st.login('admin1', 'pw');
    api.meError = const ApiException(401, 'UNAUTHORIZED', '会话已失效');
    await st.resume();
    expect(api.renewCalls, 0);
    expect(api.logoutCalls, 1);
    expect(st.loggedIn, isFalse);
    expect(st.session, isNull);
  });

  testWidgets('启动恢复网络失败回登录页', (t) async {
    _wide(t);
    final api = _FakeApi()
      ..renewError = const ApiException(0, 'NETWORK', '网络请求失败');
    final st = _stateWith(api);
    await t.pumpWidget(AdminApp(state: st));
    await t.pumpAndSettle();
    expect(api.renewCalls, 1);
    expect(st.loggedIn, isFalse);
    expect(find.text('用户名'), findsOneWidget);
  });
}
