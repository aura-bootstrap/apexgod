import 'dart:convert';

import 'package:http/http.dart' as http;

/// 管理 API 异常:status=HTTP 状态码,code=服务端错误码(如 UNAUTHORIZED)。
class ApiException implements Exception {
  final int status;
  final String code;
  final String message;
  const ApiException(this.status, this.code, this.message);

  bool get unauthorized => status == 401 || code == 'UNAUTHORIZED';

  @override
  String toString() => '$code: $message';
}

/// 卡密(与 cardserver Card json 同构;param_key_enc/GSI 服务端不下发)。
class AdminCard {
  final String pk; // project#KEY
  final String status; // new | bound | banned(惰性过期仍 bound)
  final String machineHash;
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

  const AdminCard({
    required this.pk,
    required this.status,
    this.machineHash = '',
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
  });

  /// 卡密原文(pk 去掉项目前缀)。
  String get key => pk.contains('#') ? pk.split('#').sublist(1).join('#') : pk;

  bool get expired =>
      status == 'bound' &&
      expiresAt > 0 &&
      expiresAt <= DateTime.now().millisecondsSinceEpoch ~/ 1000;

  /// 机器码前 8 脱敏(详情页也只展示脱敏)。
  String get machineMasked =>
      machineHash.isEmpty ? '' : '${machineHash.substring(0, machineHash.length < 8 ? machineHash.length : 8)}…';

  factory AdminCard.fromJson(Map<String, dynamic> j) => AdminCard(
        pk: j['pk'] as String? ?? '',
        status: j['status'] as String? ?? '',
        machineHash: j['machine_hash'] as String? ?? '',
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
      );
}

/// 一页卡密列表。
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

/// cardserver /admin/* 客户端。token 只进 Authorization 头,不落盘。
class AdminApi {
  final String baseUrl; // 例:https://xxx.lambda-url.us-west-1.on.aws
  final String token;
  final http.Client Function()? clientFactory; // 测试注入

  const AdminApi(this.baseUrl, this.token, {this.clientFactory});

  Uri _u(String path, [Map<String, String>? q]) =>
      Uri.parse('$baseUrl$path').replace(queryParameters: q);

  Future<Map<String, dynamic>> _req(String method, String path,
      {Map<String, String>? query, Object? body}) async {
    final c = (clientFactory ?? http.Client.new)();
    try {
      final req = http.Request(method, _u(path, query));
      req.headers['Authorization'] = 'Bearer $token';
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
        throw ApiException(res.statusCode, j['code'] as String? ?? '',
            j['message'] as String? ?? '操作失败(${res.statusCode})');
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

  /// 项目号清单。
  Future<List<String>> projects() async {
    final j = await _req('GET', '/admin/projects');
    return ((jsonDecode(j['message'] as String? ?? '[]') as List?) ?? [])
        .cast<String>();
  }

  /// 卡密列表(筛选+游标分页)。
  Future<CardPage> cards(String project, CardFilter f,
      {String cursor = '', int limit = 50}) async {
    final j = await _req('GET', '/admin/cards', query: {
      'project': project,
      ...f.toQuery(),
      'limit': '$limit',
      if (cursor.isNotEmpty) 'cursor': cursor,
    });
    final m = jsonDecode(j['message'] as String? ?? '{}') as Map<String, dynamic>;
    final list = ((m['cards'] as List?) ?? [])
        .map((e) => AdminCard.fromJson((e as Map).cast<String, dynamic>()))
        .toList();
    return CardPage(list, m['next_cursor'] as String? ?? '');
  }

  Future<AdminCard> card(String project, String key) async {
    final j = await _req('GET', '/admin/cards/$key', query: {'project': project});
    return AdminCard.fromJson(
        (jsonDecode(j['message'] as String? ?? '{}') as Map).cast<String, dynamic>());
  }

  /// 生成卡密:返回明文清单(仅此一次可见)。
  Future<List<String>> generate(String project,
      {required int count,
      required String batch,
      required int validDays,
      String note = ''}) async {
    final j = await _req('POST', '/admin/cards/generate', body: {
      'project': project,
      'count': count,
      'batch': batch,
      'valid_days': validDays,
      'note': note,
    });
    return (j['message'] as String? ?? '')
        .split('\n')
        .where((s) => s.isNotEmpty)
        .toList();
  }

  /// 封卡/解封/解绑(reason 必填,写审计)。
  Future<void> cardOp(String project, String key, String op, String reason) =>
      _req('POST', '/admin/cards/$key/$op',
          body: {'project': project, 'reason': reason});

  /// 当前参数(版本+payload 原文)。
  Future<(int, String)> params(String project) async {
    final j = await _req('GET', '/admin/params', query: {'project': project});
    return ((j['param_version'] as num?)?.toInt() ?? 0,
        j['message'] as String? ?? '{}');
  }

  /// 更新参数(payload 必须是 JSON object),返回新版本号。
  Future<int> putParams(String project, Map<String, dynamic> payload) async {
    final j = await _req('PUT', '/admin/params',
        body: {'project': project, 'payload': payload});
    return (j['param_version'] as num?)?.toInt() ?? 0;
  }

  /// 审计链(按卡密,时间序)。
  Future<List<AuditRow>> audit(String project, String cardKey) async {
    final j = await _req('GET', '/admin/audit',
        query: {'project': project, 'card_key': cardKey});
    return ((jsonDecode(j['message'] as String? ?? '[]') as List?) ?? [])
        .map((e) => AuditRow.fromJson((e as Map).cast<String, dynamic>()))
        .toList();
  }
}
