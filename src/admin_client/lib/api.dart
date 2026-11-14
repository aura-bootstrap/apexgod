import 'dart:convert';

import 'package:http/http.dart' as http;

import 'util.dart';

/// 管理 API 异常:status=HTTP 状态码,code=服务端错误码(如 UNAUTHORIZED)。
class ApiException implements Exception {
  final int status;
  final String code;
  final String message;
  final ParamsSnapshot? conflictSnapshot;
  const ApiException(
    this.status,
    this.code,
    this.message, {
    this.conflictSnapshot,
  });

  bool get unauthorized => status == 401 || code == 'UNAUTHORIZED';
  bool get forbidden => status == 403 || code == 'FORBIDDEN';
  bool get conflict => status == 409 || code == 'CONFLICT';

  @override
  String toString() => '$code: $message';
}

/// 登录会话:引擎签发的本地不透明句柄 + 用户名 + 角色(root|admin)。
/// 远端会话与记住令牌仅存在 Go 引擎；第四个兼容字段不再承载真实记住令牌。
class Session {
  final String token;
  final String username;
  final String role;
  final String rememberToken;
  const Session(
    this.token,
    this.username,
    this.role, [
    this.rememberToken = '',
  ]);
}

/// 管理员账号(root 的账号管理页列出;pass_hash 服务端不下发)。
class AdminUser {
  final String username;
  final String role;
  final String status; // active | disabled
  final int version;
  final int createdAt;
  final String createdBy;
  const AdminUser({
    required this.username,
    required this.role,
    required this.status,
    this.version = 0,
    this.createdAt = 0,
    this.createdBy = '',
  });

  bool get disabled => status == 'disabled';
  bool get isRoot => role == 'root';

  factory AdminUser.fromJson(Map<String, dynamic> j) => AdminUser(
    username: j['username'] as String? ?? '',
    role: j['role'] as String? ?? '',
    status: j['status'] as String? ?? '',
    version: (j['version'] as num?)?.toInt() ?? 0,
    createdAt: (j['created_at'] as num?)?.toInt() ?? 0,
    createdBy: j['created_by'] as String? ?? '',
  );
}

/// 授权码(与 billingserver Card json 同构;param_key_enc/GSI 服务端不下发)。
class AdminCard {
  final String pk; // 授权码原文(去 project 迁移后扁平 pk,无项目前缀)
  final String status; // new | bound | banned(惰性过期仍 bound)
  final String machineHash;
  final String deviceId;
  final int gen;
  final int validDays;
  final int activatedAt;
  final int expiresAt;
  final String batch;
  final String note;
  final int createdAt;
  final int verifyCount;
  final int firstVerifyAt;
  final int lastVerifyAt;
  final int unbindCount;
  final bool degraded; // 激活时磁盘序列号缺失,机器码为降级采集
  final bool vmHint; // 激活时检测到虚拟机迹象(仅提示,不作裁决)

  const AdminCard({
    required this.pk,
    required this.status,
    this.machineHash = '',
    this.deviceId = '',
    this.gen = 0,
    this.validDays = 0,
    this.activatedAt = 0,
    this.expiresAt = 0,
    this.batch = '',
    this.note = '',
    this.createdAt = 0,
    this.verifyCount = 0,
    this.firstVerifyAt = 0,
    this.lastVerifyAt = 0,
    this.unbindCount = 0,
    this.degraded = false,
    this.vmHint = false,
  });

  bool get expired =>
      status == 'bound' &&
      expiresAt > 0 &&
      expiresAt <= DateTime.now().millisecondsSinceEpoch ~/ 1000;

  /// 机器码展示值:优先稳定 device_id、回退 machine_hash(与用户版同则),
  /// 取前 16 位分组明文 XXXX-XXXX-XXXX-XXXX;未绑定返回空串。
  /// 全长 64 位值仅用于审计历史行改写与筛选上行,不外显。
  String get machineLabel =>
      groupMachine16(deviceId.isNotEmpty ? deviceId : machineHash);

  factory AdminCard.fromJson(Map<String, dynamic> j) => AdminCard(
    pk: j['pk'] as String? ?? '',
    status: j['status'] as String? ?? '',
    machineHash: j['machine_hash'] as String? ?? '',
    deviceId: j['device_id'] as String? ?? '',
    gen: (j['gen'] as num?)?.toInt() ?? 0,
    validDays: (j['valid_days'] as num?)?.toInt() ?? 0,
    activatedAt: (j['activated_at'] as num?)?.toInt() ?? 0,
    expiresAt: (j['expires_at'] as num?)?.toInt() ?? 0,
    batch: j['batch'] as String? ?? '',
    note: j['note'] as String? ?? '',
    createdAt: (j['created_at'] as num?)?.toInt() ?? 0,
    verifyCount: (j['verify_count'] as num?)?.toInt() ?? 0,
    firstVerifyAt: (j['first_verify_at'] as num?)?.toInt() ?? 0,
    lastVerifyAt: (j['last_verify_at'] as num?)?.toInt() ?? 0,
    unbindCount: (j['unbind_count'] as num?)?.toInt() ?? 0,
    degraded: j['degraded'] as bool? ?? false,
    vmHint: j['vm_hint'] as bool? ?? false,
  );
}

/// 一页授权码列表。
class CardPage {
  final List<AdminCard> cards;
  final String nextCursor;
  const CardPage(this.cards, this.nextCursor);
}

/// 审计行(sk=ts#seq#rand,ts 从 sk 拆)。
class AuditRow {
  final String actor;
  final String action;
  final String reason;
  final String detail;
  final int ts;
  const AuditRow(this.actor, this.action, this.reason, this.detail, this.ts);

  factory AuditRow.fromJson(Map<String, dynamic> j) {
    final sk = j['sk'] as String? ?? '';
    return AuditRow(
      j['actor'] as String? ?? '',
      j['action'] as String? ?? '',
      j['reason'] as String? ?? '',
      j['detail'] as String? ?? '',
      int.tryParse(sk.split('#').first) ?? 0,
    );
  }
}

enum ConfigTrack { v2, v3 }

class ParamsSnapshot {
  final int version;
  final String payload;
  const ParamsSnapshot(this.version, this.payload);
}

/// 参数历史索引条目(服务端 dynamo_fengshen_params_hist;版本管理列表用)。
class ParamHistEntry {
  final int version;
  final int savedAt;
  final String actor;
  const ParamHistEntry(this.version, this.savedAt, this.actor);

  factory ParamHistEntry.fromJson(Map<String, dynamic> j) => ParamHistEntry(
    (j['version'] as num?)?.toInt() ?? 0,
    (j['saved_at'] as num?)?.toInt() ?? 0,
    j['actor'] as String? ?? '',
  );
}

/// 单个历史版本详情(含完整 payload;版本对比页用,只读)。
class ParamHistDetail {
  final int version;
  final int savedAt;
  final String actor;
  final Map<String, dynamic> payload;
  const ParamHistDetail(this.version, this.savedAt, this.actor, this.payload);

  factory ParamHistDetail.fromJson(Map<String, dynamic> j) => ParamHistDetail(
    (j['version'] as num?)?.toInt() ?? 0,
    (j['saved_at'] as num?)?.toInt() ?? 0,
    j['actor'] as String? ?? '',
    ((j['payload'] as Map?) ?? const {}).cast<String, dynamic>(),
  );
}

/// 配置版本锁定线索引条目(不含 payload)。锁定线 = 某次参数 payload 的只读快照,
/// 服务客户端版本 <= [maxClientVersion] 的请求;不上报版本的老客户端按 0.0.0 命中最早一条。
class ParamLockEntry {
  final int id;
  final String maxClientVersion;
  final int version; // 快照来源的参数版本号
  final int createdAt;
  final String actor;
  const ParamLockEntry(
    this.id,
    this.maxClientVersion,
    this.version,
    this.createdAt,
    this.actor,
  );

  factory ParamLockEntry.fromJson(Map<String, dynamic> j) => ParamLockEntry(
    (j['id'] as num?)?.toInt() ?? 0,
    j['max_client_version'] as String? ?? '',
    (j['version'] as num?)?.toInt() ?? 0,
    (j['created_at'] as num?)?.toInt() ?? 0,
    j['actor'] as String? ?? '',
  );
}

/// 单条锁定线详情(含完整 payload;只读查看与拷贝用,不可编辑、不可回滚)。
class ParamLockDetail {
  final int id;
  final String maxClientVersion;
  final int version;
  final int createdAt;
  final String actor;
  final Map<String, dynamic> payload;
  const ParamLockDetail(
    this.id,
    this.maxClientVersion,
    this.version,
    this.createdAt,
    this.actor,
    this.payload,
  );

  factory ParamLockDetail.fromJson(Map<String, dynamic> j) => ParamLockDetail(
    (j['id'] as num?)?.toInt() ?? 0,
    j['max_client_version'] as String? ?? '',
    (j['version'] as num?)?.toInt() ?? 0,
    (j['created_at'] as num?)?.toInt() ?? 0,
    j['actor'] as String? ?? '',
    ((j['payload'] as Map?) ?? const {}).cast<String, dynamic>(),
  );
}

/// 列表筛选(空=不限)。
class CardFilter {
  String status;
  String batch;
  String keyPrefix;
  String machine;
  int from; // created_at 下界(秒),0=不限
  int to;
  CardFilter({
    this.status = '',
    this.batch = '',
    this.keyPrefix = '',
    this.machine = '',
    this.from = 0,
    this.to = 0,
  });

  /// 拼 query 串(测试断言点:只带非空项)。
  Map<String, String> toQuery() => {
    if (status.isNotEmpty) 'status': status,
    if (batch.isNotEmpty) 'batch': batch,
    if (keyPrefix.isNotEmpty) 'key_prefix': keyPrefix,
    if (machine.isNotEmpty) 'machine': machine,
    if (from > 0) 'from': '$from',
    if (to > 0) 'to': '$to',
  };
}

class V3TemplateSummaryPage {
  final List<Map<String, dynamic>> templates;
  final int page;
  final int pageSize;
  final int total;
  final int totalPages;

  const V3TemplateSummaryPage({
    required this.templates,
    required this.page,
    required this.pageSize,
    required this.total,
    required this.totalPages,
  });
}

/// 本地管理引擎 /admin/* 客户端。远端连接与续期由 Go 引擎承载。
class AdminApi {
  final String
  baseUrl; // 本地引擎回环地址(无阶段前缀;与 /admin/... 拼接)
  final String session; // 登录换来的会话令牌;登录前为空
  final http.Client Function()? clientFactory; // 测试注入
  final String localToken;

  const AdminApi(
    this.baseUrl,
    this.session, {
    this.clientFactory,
    this.localToken = '',
  });

  Uri _u(String path, [Map<String, String>? q]) =>
      Uri.parse('$baseUrl$path').replace(queryParameters: q);

  Future<Map<String, dynamic>> modelCenterStatus() =>
      _modelCenterRequest('GET', 'status');

  Future<Map<String, dynamic>> openModelCenter() =>
      _modelCenterRequest('POST', 'open');

  /// 整机资源占用(CPU/GPU/MEM),状态栏每秒轮询;原始 JSON,非 admin 信封。
  Future<Map<String, dynamic>> resourceUsage() async {
    final client = (clientFactory ?? http.Client.new)();
    try {
      final request = http.Request('GET', _u('/api/resource-usage'));
      request.followRedirects = false;
      request.headers['X-Fengshen-Token'] = localToken;
      final response = await http.Response.fromStream(await client.send(request))
          .timeout(const Duration(seconds: 5));
      if (response.statusCode < 200 || response.statusCode >= 300) {
        throw ApiException(
            response.statusCode, 'resource_usage_failed', '资源占用读取失败');
      }
      final decoded = jsonDecode(utf8.decode(response.bodyBytes));
      return decoded is Map<String, dynamic> ? decoded : const {};
    } finally {
      client.close();
    }
  }

  // Local integration returns raw JSON, not the admin envelope.
  Future<Map<String, dynamic>> _modelCenterRequest(String method, String action) async {
    final client = (clientFactory ?? http.Client.new)();
    try {
      final request = http.Request(method, _u('/api/model-center/$action'));
      request.followRedirects = false;
      request.headers['X-Fengshen-Token'] = localToken;
      if (method == 'POST') {
        request.headers['Content-Type'] = 'application/json';
        request.body = '{}';
      }
      final response = await http.Response.fromStream(await client.send(request))
          .timeout(const Duration(seconds: 25));
      Object? decoded;
      try {
        decoded = jsonDecode(utf8.decode(response.bodyBytes));
      } on FormatException {
        if (response.statusCode >= 200 && response.statusCode < 300) {
          throw ApiException(502, 'center_invalid_response', '模型中心响应格式无效，请检查本地引擎版本');
        }
      }
      final json = decoded is Map<String, dynamic> ? decoded : null;
      if (response.statusCode < 200 || response.statusCode >= 300) {
        final error = json?['error'];
        final detail = error is Map<String, dynamic> ? error : json;
        final code = detail?['code'];
        final message = detail?['message'];
        throw ApiException(response.statusCode,
            code is String && code.isNotEmpty ? code : 'center_request_failed',
            message is String && message.isNotEmpty ? message :
                error is String && error.isNotEmpty ? error :
                '模型中心请求失败（HTTP ${response.statusCode}），请检查本地引擎版本');
      }
      if (json == null) {
        throw ApiException(502, 'center_invalid_response', '模型中心响应格式无效，请检查本地引擎版本');
      }
      return json;
    } finally {
      client.close();
    }
  }

  Future<Map<String, dynamic>> _req(
    String method,
    String path, {
    Map<String, String>? query,
    Object? body,
  }) async {
    final c = (clientFactory ?? http.Client.new)();
    try {
      final req = http.Request(method, _u(path, query));
      if (session.isNotEmpty) {
        req.headers['Authorization'] = 'Bearer $session';
      }
      if (localToken.isNotEmpty) {
        req.headers['X-Fengshen-Token'] = localToken;
      }
      if (body != null) {
        req.headers['Content-Type'] = 'application/json';
        req.body = jsonEncode(body);
      }
      final res = await http.Response.fromStream(await c.send(req));
      Map<String, dynamic> j;
      try {
        j = jsonDecode(utf8.decode(res.bodyBytes)) as Map<String, dynamic>;
      } catch (_) {
        throw ApiException(res.statusCode, '', '服务返回非 JSON(${res.statusCode})');
      }
      if (j['ok'] != true) {
        final latestPayload = j['latest_payload'] as String?;
        throw ApiException(
          res.statusCode,
          j['code'] as String? ?? '',
          j['message'] as String? ?? '操作失败(${res.statusCode})',
          conflictSnapshot: latestPayload == null
              ? null
              : ParamsSnapshot(
                  (j['param_version'] as num?)?.toInt() ?? 0,
                  latestPayload,
                ),
        );
      }
      return j;
    } on ApiException {
      rethrow;
    } catch (e) {
      throw ApiException(0, 'NETWORK', '网络请求失败: $e');
    } finally {
      c.close();
    }
  }

  /// 授权码列表(筛选+游标分页)。
  Future<CardPage> cards(
    CardFilter f, {
    String cursor = '',
    int limit = 50,
  }) async {
    final j = await _req(
      'GET',
      '/admin/cards',
      query: {
        ...f.toQuery(),
        'limit': '$limit',
        if (cursor.isNotEmpty) 'cursor': cursor,
      },
    );
    final m =
        jsonDecode(j['message'] as String? ?? '{}') as Map<String, dynamic>;
    final list = ((m['cards'] as List?) ?? [])
        .map((e) => AdminCard.fromJson((e as Map).cast<String, dynamic>()))
        .toList();
    return CardPage(list, m['next_cursor'] as String? ?? '');
  }

  Future<AdminCard> card(String key) async {
    final j = await _req('GET', '/admin/cards/$key');
    return AdminCard.fromJson(
      (jsonDecode(j['message'] as String? ?? '{}') as Map)
          .cast<String, dynamic>(),
    );
  }

  /// 生成授权码:返回明文清单(仅此一次可见)。
  Future<List<String>> generate({
    required int count,
    required String batch,
    required int validDays,
    String note = '',
  }) async {
    final j = await _req(
      'POST',
      '/admin/cards/generate',
      body: {
        'count': count,
        'batch': batch,
        'valid_days': validDays,
        'note': note,
      },
    );
    return (j['message'] as String? ?? '')
        .split('\n')
        .where((s) => s.isNotEmpty)
        .toList();
  }

  /// 封禁/解封/解绑(reason 必填,写审计)。
  Future<void> cardOp(String key, String op, String reason) =>
      _req('POST', '/admin/cards/$key/$op', body: {'reason': reason});

  /// 当前参数；秘密状态不属于 payload。
  Future<ParamsSnapshot> params({required ConfigTrack track}) async {
    final j = await _req(
      'GET',
      '/admin/params',
      query: {'track': track.name},
    );
    return ParamsSnapshot(
      (j['param_version'] as num?)?.toInt() ?? 0,
      j['message'] as String? ?? '{}',
    );
  }

  /// 更新参数(payload 必须是 JSON object),返回新版本号。
  /// baseVersion=加载时的版本;服务端校验不一致 → 抛 CONFLICT(409),不写。
  Future<int> putParams(
    Map<String, dynamic> payload, {
    required ConfigTrack track,
    required int baseVersion,
  }) async {
    final j = await _req(
      'PUT',
      '/admin/params',
      query: {'track': track.name},
      body: {'payload': payload, 'base_version': baseVersion},
    );
    return (j['param_version'] as num?)?.toInt() ?? 0;
  }

  Future<V3TemplateSummaryPage> v3TemplateSummaries({
    int version = 0,
    int page = 1,
    int pageSize = 50,
  }) async {
    final j = await _req(
      'GET',
      '/admin/params/templates',
      query: {
        'track': ConfigTrack.v3.name,
        if (version > 0) 'version': '$version',
        'page': '$page',
        'page_size': '$pageSize',
      },
    );
    final message =
        jsonDecode(j['message'] as String? ?? '{}') as Map<String, dynamic>;
    final templates = [
      for (final item in message['templates'] as List? ?? const [])
        if (item is Map) Map<String, dynamic>.from(item),
    ];
    return V3TemplateSummaryPage(
      templates: templates,
      page: (message['page'] as num?)?.toInt() ?? 1,
      pageSize: (message['page_size'] as num?)?.toInt() ?? (templates.isEmpty ? pageSize : templates.length),
      total: (message['total'] as num?)?.toInt() ?? templates.length,
      totalPages: (message['total_pages'] as num?)?.toInt() ?? 1,
    );
  }

  Future<Map<String, dynamic>> v3TemplateDetail(
    String id, {
    int version = 0,
  }) async {
    final j = await _req(
      'GET',
      '/admin/params/templates/$id',
      query: {
        'track': ConfigTrack.v3.name,
        if (version > 0) 'version': '$version',
      },
    );
    final message =
        jsonDecode(j['message'] as String? ?? '{}') as Map<String, dynamic>;
    return Map<String, dynamic>.from(message['template'] as Map);
  }

  Future<int> putV3Template(
    Map<String, dynamic> template, {
    required int baseVersion,
  }) async {
    final id = template['id'] as String;
    final j = await _req(
      'PUT',
      '/admin/params/templates/$id',
      query: {'track': ConfigTrack.v3.name},
      body: {'payload': template, 'base_version': baseVersion},
    );
    return (j['param_version'] as num?)?.toInt() ?? 0;
  }

  Future<int> deleteV3Template(
    String id, {
    required int baseVersion,
  }) async {
    final j = await _req(
      'POST',
      '/admin/params/templates/$id/delete',
      query: {'track': ConfigTrack.v3.name},
      body: {'base_version': baseVersion},
    );
    return (j['param_version'] as num?)?.toInt() ?? 0;
  }

  /// 参数历史索引(新→旧;版本管理列表用)。
  Future<List<ParamHistEntry>> paramsHistory({
    required ConfigTrack track,
  }) async {
    final j = await _req(
      'GET',
      '/admin/params/history',
      query: {'track': track.name},
    );
    return ((jsonDecode(j['message'] as String? ?? '[]') as List?) ?? [])
        .map((e) => ParamHistEntry.fromJson((e as Map).cast<String, dynamic>()))
        .toList();
  }

  /// 单个历史版本详情(含完整 payload;只读,版本对比用)。
  Future<ParamHistDetail> paramsHistoryDetail(
    int version, {
    required ConfigTrack track,
  }) async {
    final j = await _req(
      'GET',
      '/admin/params/history/$version',
      query: {'track': track.name},
    );
    return ParamHistDetail.fromJson(
      (jsonDecode(j['message'] as String? ?? '{}') as Map)
          .cast<String, dynamic>(),
    );
  }

  /// 回滚到历史版本:服务端取历史 payload 走乐观锁写新版本,返回新版本号。
  Future<int> rollbackParams(
    int version, {
    required ConfigTrack track,
  }) async {
    final j = await _req(
      'POST',
      '/admin/params/rollback',
      query: {'track': track.name},
      body: {'version': version},
    );
    return (j['param_version'] as num?)?.toInt() ?? 0;
  }

  /// 配置版本锁定线列表(阈值升序;不含 payload)。
  Future<List<ParamLockEntry>> paramLocks({
    required ConfigTrack track,
  }) async {
    final j = await _req(
      'GET',
      '/admin/params/locks',
      query: {'track': track.name},
    );
    return ((jsonDecode(j['message'] as String? ?? '[]') as List?) ?? [])
        .map((e) => ParamLockEntry.fromJson((e as Map).cast<String, dynamic>()))
        .toList();
  }

  /// 锁定指定参数历史版本:把该版本 payload 快照成锁定线,服务客户端版本
  /// <= [maxClientVersion] 的请求。服务端规则:被锁版本须大于已锁定版本、阈值不得重复。
  Future<ParamLockEntry> createParamLock(
    int version,
    String maxClientVersion, {
    required ConfigTrack track,
  }) async {
    final j = await _req(
      'POST',
      '/admin/params/locks',
      query: {'track': track.name},
      body: {'version': version, 'max_client_version': maxClientVersion},
    );
    return ParamLockEntry.fromJson(
      (jsonDecode(j['message'] as String? ?? '{}') as Map)
          .cast<String, dynamic>(),
    );
  }

  /// 单条锁定线详情(含完整 payload;只读)。
  Future<ParamLockDetail> paramLockDetail(
    int id, {
    required ConfigTrack track,
  }) async {
    final j = await _req(
      'GET',
      '/admin/params/locks/$id',
      query: {'track': track.name},
    );
    return ParamLockDetail.fromJson(
      (jsonDecode(j['message'] as String? ?? '{}') as Map)
          .cast<String, dynamic>(),
    );
  }

  /// 删除锁定线:该阈值区间的客户端回落到最新配置,故须确认已无存量客户端依赖。
  Future<void> deleteParamLock(int id, {required ConfigTrack track}) => _req(
    'POST',
    '/admin/params/locks/$id/delete',
    query: {'track': track.name},
  );

  /// 审计链(时间序):业务行按授权码 cardKey;账号行按 account(用户名)。
  /// 服务端要求二者且仅其一(都缺 → BAD_REQUEST),故 account 非空时只发 account。
  Future<List<AuditRow>> audit(String cardKey, {String account = ''}) async {
    final j = await _req(
      'GET',
      '/admin/audit',
      query: {
        if (account.isNotEmpty) 'account': account else 'card_key': cardKey,
      },
    );
    return ((jsonDecode(j['message'] as String? ?? '[]') as List?) ?? [])
        .map((e) => AuditRow.fromJson((e as Map).cast<String, dynamic>()))
        .toList();
  }

  // ---- 会话 / 账号(两级管理员:root 管账号,admin 管业务)----

  /// 登录:用户名+密码换会话令牌(免认证端点)。
  Future<Session> login(String username, String password) async {
    final j = await _req(
      'POST',
      '/admin/login',
      body: {'username': username, 'password': password},
    );
    final m =
        jsonDecode(j['message'] as String? ?? '{}') as Map<String, dynamic>;
    return Session(
      m['token'] as String? ?? '',
      m['username'] as String? ?? '',
      m['role'] as String? ?? '',
      m['remember_token'] as String? ?? '',
    );
  }

  /// 启动恢复:引擎读取并旋转持久化的记住令牌，返回新的本地会话句柄。
  Future<Session> renew() async {
    final j = await _req('POST', '/admin/renew');
    final m =
        jsonDecode(j['message'] as String? ?? '{}') as Map<String, dynamic>;
    return Session(
      m['token'] as String? ?? '',
      m['username'] as String? ?? '',
      m['role'] as String? ?? '',
      m['remember_token'] as String? ?? '',
    );
  }

  /// 当前会话身份(验证令牌有效性 + 刷新角色)。
  Future<({String username, String role})> me() async {
    final j = await _req('GET', '/admin/me');
    final m =
        jsonDecode(j['message'] as String? ?? '{}') as Map<String, dynamic>;
    return (
      username: m['username'] as String? ?? '',
      role: m['role'] as String? ?? '',
    );
  }

  /// 登出由引擎清会话与记住令牌；revoke=false 只清本地，不再请求已失效的上游会话。
  Future<void> logout({bool revoke = true}) => _req(
    'POST',
    '/admin/logout',
    query: {if (!revoke) 'revoke': 'false'},
  );

  /// 改自己密码(当前+新);成功后旧会话立即失效,须重新登录。
  Future<void> changePassword(String current, String next) => _req(
    'POST',
    '/admin/password',
    body: {'current_password': current, 'new_password': next},
  );

  /// 账号清单(仅 root)。
  Future<List<AdminUser>> listUsers() async {
    final j = await _req('GET', '/admin/users');
    return ((jsonDecode(j['message'] as String? ?? '[]') as List?) ?? [])
        .map((e) => AdminUser.fromJson((e as Map).cast<String, dynamic>()))
        .toList();
  }

  /// 建 admin 账号(仅 root;服务端建新密码字段为 new_password)。
  Future<void> createUser(String username, String password) => _req(
    'POST',
    '/admin/users',
    body: {'username': username, 'new_password': password},
  );

  /// 禁用/启用账号(仅 root;乐观锁 version,冲突 → CONFLICT)。
  Future<void> setUserStatus(String username, String status, int version) =>
      _req(
        'POST',
        '/admin/users/$username/status',
        body: {'status': status, 'version': version},
      );

  /// 重置他人密码(仅 root;bump pass_epoch → 其旧会话失效;乐观锁 version)。
  Future<void> resetUserPassword(
    String username,
    String newPassword,
    int version,
  ) => _req(
    'POST',
    '/admin/users/$username/password',
    body: {'new_password': newPassword, 'version': version},
  );

  /// 删除账号(仅 root;硬删,其会话即刻失效,不可恢复,写审计;乐观锁 version)。
  Future<void> deleteUser(String username, int version) =>
      _req('POST', '/admin/users/$username/delete', body: {'version': version});
}
