import 'package:flutter/foundation.dart';

import 'api.dart';
import 'server_url.dart';
import 'token_store.dart';

/// 管理端全局状态:服务地址 + 会话(session/username/role)+ 当前项目。
/// 会话经 token_store 存放(桌面/移动=内存,Web=sessionStorage),不落盘;不存密码。
/// 两级角色:root 拥有所有功能管理权(账号 + 业务),admin 只管业务;UI 据 role 分流导航。
class AdminState extends ChangeNotifier {
  /// 线上默认服务地址(Lambda Function URL,ap-east-1 香港;无阶段前缀,结尾不加斜杠,客户端拼 /admin/...)。
  /// 地址优先级:调试构建的环境变量 CARDKEY_URL(发布版忽略,防劫持) > 上次登录地址(session) > 此线上默认。
  static const onlineBaseUrl =
      'https://ovxd6uvmeuto2icxuqtzjzrbpe0qmudq.lambda-url.ap-east-1.on.aws';

  String baseUrl;
  String? _session;
  String _username = '';
  String _role = '';
  AdminApi? _api;
  String project = '';
  List<String> projects = const [];

  /// 项目清单加载失败原因(null=正常;页面据此展示错误条 + 重试按钮)。
  /// 登录时该步失败不阻断登录,但必须可见可重试,否则项目下拉永远空转。
  String? projectsError;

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
      if (isAdmin) {
        try {
          await _loadProjects();
        } on ApiException catch (e) {
          // 项目清单失败:projectsError 已记录,必须先通知页面显示错误条再向上抛,
          // 否则监听方永远看不到失败(审计发现:此路径此前跳过 notifyListeners)
          if (handleUnauthorized(e)) return;
          notifyListeners();
          rethrow;
        }
      }
      notifyListeners();
    } on ApiException catch (e) {
      if (!handleUnauthorized(e)) rethrow;
    }
  }

  Future<void> _loadProjects() async {
    try {
      final ps = await api.projects();
      projects = ps;
      projectsError = null;
      if (ps.isNotEmpty && !ps.contains(project)) project = ps.first;
    } on ApiException catch (e) {
      projectsError = e.message;
      rethrow;
    }
  }

  /// 项目清单加载失败后的手动重试(页面错误条按钮调用)。
  Future<void> retryProjects() async {
    try {
      await _loadProjects();
    } on ApiException catch (e) {
      if (handleUnauthorized(e)) return;
    }
    notifyListeners();
  }

  /// 登录:用户名+密码换会话令牌。登录本身失败即抛出,不保存会话。
  /// root 只见账号管理;admin 再拉项目清单(该步失败不阻断登录,经 projectsError 展示可重试)。
  Future<void> login(String user, String pass) async {
    final loginApi = (apiFactory ?? AdminApi.new)(baseUrl, '');
    final s = await loginApi.login(user.trim(), pass);
    _session = s.token;
    _username = s.username;
    _role = s.role;
    _api = null;
    projectsError = null;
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

  /// 登出:revoke=true 时先服务端吊销会话(bump pass_epoch → 该账号所有在途令牌立即失效),
  /// 再清本地。吊销请求失败(断网等)不阻塞本地登出——本地令牌同样丢弃。
  /// revoke=false 用于会话已被服务端判死的场景(401 全局登出/改密后服务端已 bump):
  /// 此刻再发吊销请求注定 401,纯属浪费,只做本地清除。
  Future<void> logout({bool revoke = true}) async {
    final a = _api;
    if (revoke && a != null && _session != null && _session!.isNotEmpty) {
      try {
        await a.logout();
      } catch (_) {/* 尽力吊销:本地登出照常 */}
    }
    _session = null;
    _username = '';
    _role = '';
    _api = null;
    project = '';
    projects = const [];
    projectsError = null;
    clearAuth();
    clearBaseUrl();
    notifyListeners();
  }

  void selectProject(String p) {
    if (p == project) return;
    project = p;
    notifyListeners();
  }

  /// 401 全局回登录(需求 14.2):会话已失效,本地登出即可(服务端吊销已无意义,不 await)。
  bool handleUnauthorized(Object e) {
    if (e is ApiException && e.unauthorized) {
      // ignore: discarded_futures
      logout(revoke: false);
      return true;
    }
    return false;
  }
}
