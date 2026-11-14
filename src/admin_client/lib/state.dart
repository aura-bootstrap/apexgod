import 'dart:async';
import 'dart:convert';

import 'package:flutter/foundation.dart';
import 'package:http/http.dart' as http;

import 'api.dart';
import 'deps_check.dart';
import 'params_store.dart';
import 'token_store.dart';
import 'work_mode.dart';

/// 管理端 UI 状态。远端会话、记住令牌与 401 自愈均由本地引擎承载；
/// 这里的 session 只是引擎签发的进程内不透明句柄。
class AdminState extends ChangeNotifier {
  static const onlineBaseUrl = 'http://127.0.0.1';

  final String baseUrl;
  final String _localToken;
  String? _session;
  String _username = '';
  String _role = '';
  AdminApi? _api;

  bool booting = true;

  /// 状态栏整机资源占用(与用户版/开发版同口径,引擎 /api/resource-usage 每秒采样)。
  double cpuUsage = 0;
  double gpuUsage = 0;
  double memUsage = 0;
  Timer? _usageTimer;
  bool _usageInFlight = false;

  late final ConfigStore paramsV2 = ConfigStore(
    this,
    track: ConfigTrack.v2,
  );
  late final ConfigStore paramsV3 = ConfigStore(
    this,
    track: ConfigTrack.v3,
  );

  AdminState({String? baseUrl, this._localToken = ''})
    : baseUrl = baseUrl ?? onlineBaseUrl {
    final a = loadAuth();
    if (a != null) {
      _session = a.session;
      _username = a.username;
      _role = a.role;
    }
  }

  String? get session => _session;
  String get username => _username;
  String get role => _role;
  bool get isRoot => _role == 'root';
  bool get isAdmin => _role == 'admin';
  bool get loggedIn =>
      _session != null && _session!.isNotEmpty && baseUrl.isNotEmpty;

  AdminApi Function(String baseUrl, String session)? apiFactory;

  AdminApi _newApi(String session) {
    final factory = apiFactory;
    if (factory != null) return factory(baseUrl, session);
    return AdminApi(baseUrl, session, localToken: _localToken);
  }

  AdminApi get api => _api ??= _newApi(_session ?? '');

  void _applySession(Session s) {
    _session = s.token;
    _username = s.username;
    _role = s.role;
    _api = null;
    booting = false;
    saveAuth(_session!, _username, _role);
  }

  Future<void> resume() async {
    try {
      if (!loggedIn) {
        try {
          _applySession(await api.renew());
        } on ApiException {
          return;
        }
      }
      if (!loggedIn) return;
      try {
        final w = await api.me();
        _username = w.username;
        _role = w.role;
        saveAuth(_session!, _username, _role);
        notifyListeners();
      } on ApiException catch (e) {
        if (!handleUnauthorized(e)) rethrow;
      }
    } finally {
      booting = false;
      notifyListeners();
    }
  }

  Future<void> login(String user, String pass) async {
    final s = await _newApi('').login(user.trim(), pass);
    paramsV2.reset();
    paramsV3.reset();
    _applySession(s);
    notifyListeners();
  }

  Future<void> logout({bool revoke = true}) async {
    paramsV2.reset();
    paramsV3.reset();
    if (_session != null && _session!.isNotEmpty) {
      if (revoke) {
        try {
          await api.logout();
        } catch (_) {}
      } else {
        unawaited(api.logout(revoke: false).catchError((_) {}));
      }
    }
    _session = null;
    _username = '';
    _role = '';
    _api = null;
    booting = false;
    clearAuth();
    notifyListeners();
  }

  bool handleUnauthorized(Object e) {
    if (e is ApiException && e.unauthorized) {
      // ignore: discarded_futures
      logout(revoke: false);
      return true;
    }
    return false;
  }

  Stream<DepsFrame> checkDeps(WorkMode target) async* {
    if (baseUrl.isEmpty) {
      yield const DepsFrame.engineDown();
      return;
    }
    final client = http.Client();
    try {
      final request = http.Request('POST', Uri.parse('$baseUrl/api/deps/check'))
        ..body = jsonEncode({'mode': target.wire});
      if (_localToken.isNotEmpty) {
        request.headers['X-Fengshen-Token'] = _localToken;
      }
      final response = await client.send(request);
      if (response.statusCode != 200) {
        final text = await response.stream.transform(utf8.decoder).join();
        yield DepsFrame.error(
          '依赖检查失败(HTTP ${response.statusCode})${text.trim()}',
        );
        return;
      }
      await for (final event in parseSseChunks(
        response.stream.transform(utf8.decoder),
      )) {
        final frame = depsFrameFromSse(event);
        if (frame == null) continue;
        yield frame;
        if (frame.isDone) return;
      }
    } catch (error) {
      yield DepsFrame.error('依赖检查请求失败：$error');
    } finally {
      client.close();
    }
  }

  /// 进入主壳(已登录)即开始每秒采样整机占用;退出主壳停止并归零。
  void startUsagePolling() {
    if (_usageTimer != null) return;
    _tickUsage();
    _usageTimer = Timer.periodic(const Duration(seconds: 1), (_) => _tickUsage());
  }

  void stopUsagePolling() {
    _usageTimer?.cancel();
    _usageTimer = null;
    cpuUsage = 0;
    gpuUsage = 0;
    memUsage = 0;
  }

  Future<void> _tickUsage() async {
    if (_usageInFlight || !loggedIn) return;
    _usageInFlight = true;
    try {
      final j = await api.resourceUsage();
      cpuUsage =
          ((j['cpu_usage'] as num?)?.toDouble() ?? 0).clamp(0, 100).toDouble();
      gpuUsage =
          ((j['gpu_usage'] as num?)?.toDouble() ?? 0).clamp(0, 100).toDouble();
      memUsage =
          ((j['mem_usage'] as num?)?.toDouble() ?? 0).clamp(0, 100).toDouble();
      notifyListeners();
    } catch (_) {
      // 保留上一份采样,下一秒继续对账。
    } finally {
      _usageInFlight = false;
    }
  }

  @override
  void dispose() {
    _usageTimer?.cancel();
    paramsV2.dispose();
    paramsV3.dispose();
    super.dispose();
  }
}
