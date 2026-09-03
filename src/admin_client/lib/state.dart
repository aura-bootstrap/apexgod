import 'package:flutter/foundation.dart';

import 'api.dart';
import 'server_url.dart';
import 'token_store.dart';

/// 管理端全局状态:服务地址 + Bearer 口令 + 当前项目。
/// 口令经 token_store 存放(桌面/移动=内存,Web=sessionStorage),不落盘。
class AdminState extends ChangeNotifier {
  /// 线上默认服务地址(API Gateway,cn-northwest-1/Prod)。
  /// 地址优先级:运行时环境变量 CARDKEY_URL > 上次登录手动输入(session) > 此线上默认。
  static const onlineBaseUrl =
      'https://15075qu327.execute-api.cn-northwest-1.amazonaws.com.cn/Prod';

  String baseUrl;
  String? _token;
  AdminApi? _api;
  String project = '';
  List<String> projects = const [];

  AdminState({String? baseUrl})
      : baseUrl =
            baseUrl ?? envServerUrl() ?? loadBaseUrl() ?? onlineBaseUrl {
    _token = loadToken();
  }

  String? get token => _token;
  bool get loggedIn =>
      _token != null && _token!.isNotEmpty && baseUrl.isNotEmpty;

  /// 启动恢复会话:有口令则重拉项目清单验真伪;401 自动登出。
  Future<void> resume() async {
    if (!loggedIn) return;
    try {
      final ps = await api.projects();
      projects = ps;
      if (ps.isNotEmpty && !ps.contains(project)) project = ps.first;
      notifyListeners();
    } on ApiException catch (e) {
      if (!handleUnauthorized(e)) rethrow;
    }
  }

  /// 当前口令下的 API 客户端(测试可换 clientFactory)。
  AdminApi Function(String baseUrl, String token)? apiFactory;

  AdminApi get api =>
      _api ??= (apiFactory ?? AdminApi.new)(baseUrl, _token ?? '');

  /// 登录:先用口令拉一次项目清单验真伪(401 → 回登录页)。
  /// 失败不保留口令(否则 loggedIn 误判为 true)。
  Future<void> login(String base, String tok) async {
    baseUrl = base.trim();
    _token = tok.trim();
    _api = null;
    late final List<String> ps;
    try {
      ps = await api.projects(); // 401 抛 ApiException.unauthorized
    } catch (_) {
      _token = null;
      _api = null;
      rethrow;
    }
    projects = ps;
    if (ps.isNotEmpty && !ps.contains(project)) project = ps.first;
    saveToken(_token!);
    saveBaseUrl(baseUrl);
    notifyListeners();
  }

  void logout() {
    _token = null;
    _api = null;
    project = '';
    projects = const [];
    clearToken();
    clearBaseUrl();
    notifyListeners();
  }

  void selectProject(String p) {
    if (p == project) return;
    project = p;
    notifyListeners();
  }

  /// 401 全局回登录(需求 14.2)。
  bool handleUnauthorized(Object e) {
    if (e is ApiException && e.unauthorized) {
      logout();
      return true;
    }
    return false;
  }
}
