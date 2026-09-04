import 'package:flutter/foundation.dart';

import 'api.dart';
import 'server_url.dart';
import 'token_store.dart';

/// 管理端全局状态:服务地址 + 会话(session/username/role)+ 当前项目。
/// 会话经 token_store 存放(桌面/移动=内存,Web=sessionStorage),不落盘;不存密码。
/// 两级角色:root 只管账号,admin 只管业务;UI 据 role 分流导航。
class AdminState extends ChangeNotifier {
  /// 线上默认服务地址(Lambda Function URL,ap-east-1 香港;无阶段前缀,结尾不加斜杠,客户端拼 /admin/...)。
  /// 地址优先级:运行时环境变量 CARDKEY_URL > 上次登录地址(session) > 此线上默认。
  static const onlineBaseUrl =
      'https://ovxd6uvmeuto2icxuqtzjzrbpe0qmudq.lambda-url.ap-east-1.on.aws';

  String baseUrl;
  String? _session;
  String _username = '';
  String _role = '';
  AdminApi? _api;
  String project = '';
  List<String> projects = const [];

  AdminState({String? baseUrl})
      : baseUrl = baseUrl ?? envServerUrl() ?? loadBaseUrl() ?? onlineBaseUrl {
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

  /// 当前会话下的 API 客户端(测试可换 clientFactory/apiFactory)。
  AdminApi Function(String baseUrl, String session)? apiFactory;

  AdminApi get api =>
      _api ??= (apiFactory ?? AdminApi.new)(baseUrl, _session ?? '');

  /// 启动恢复会话:me() 验令牌 + 刷新角色;admin 再拉项目清单。401 自动登出。
  Future<void> resume() async {
    if (!loggedIn) return;
    try {
      final w = await api.me();
      _username = w.username;
      _role = w.role;
      saveAuth(_session!, _username, _role);
      if (isAdmin) await _loadProjects();
      notifyListeners();
    } on ApiException catch (e) {
      if (!handleUnauthorized(e)) rethrow;
    }
  }

  Future<void> _loadProjects() async {
    final ps = await api.projects();
    projects = ps;
    if (ps.isNotEmpty && !ps.contains(project)) project = ps.first;
  }

  /// 登录:用户名+密码换会话令牌。登录本身失败即抛出,不保存会话。
  /// root 只见账号管理;admin 再拉项目清单(该步失败不阻断登录,页面内可重试)。
  Future<void> login(String user, String pass) async {
    final loginApi = (apiFactory ?? AdminApi.new)(baseUrl, '');
    final s = await loginApi.login(user.trim(), pass);
    _session = s.token;
    _username = s.username;
    _role = s.role;
    _api = null;
    saveAuth(_session!, _username, _role);
    saveBaseUrl(baseUrl);
    if (isAdmin) {
      try {
        await _loadProjects();
      } on ApiException catch (e) {
        if (handleUnauthorized(e)) return; // 会话竟失效 → 登出回登录页
      }
    }
    notifyListeners();
  }

  /// 登出:清本地会话即可(服务端令牌无状态,丢弃即失效)。
  void logout() {
    _session = null;
    _username = '';
    _role = '';
    _api = null;
    project = '';
    projects = const [];
    clearAuth();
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
