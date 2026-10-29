import 'package:flutter/foundation.dart';

import 'api.dart';
import 'params_store.dart';
import 'remember_store.dart';
import 'token_store.dart';

/// 管理端全局状态:固定线上服务地址 + 会话(session/username/role)+ 记住令牌。
/// 会话经 token_store 存放(桌面/移动=内存,Web=sessionStorage),不落盘;
/// 记住令牌经 remember_store 持久化(桌面/移动=应用私有目录,Web=no-op),用于启动 renew 换发新会话。
/// 二者皆不存密码。两级角色:root 拥有所有功能管理权(账号 + 业务),admin 只管业务;UI 据 role 分流导航。
class AdminState extends ChangeNotifier {
  static const onlineBaseUrl =
      'https://ovxd6uvmeuto2icxuqtzjzrbpe0qmudq.lambda-url.ap-east-1.on.aws';
  static const sandboxBaseUrl = String.fromEnvironment(
    'SANDBOX_CARDKEY_URL',
  );

  final String baseUrl =
      sandboxBaseUrl.isEmpty ? onlineBaseUrl : sandboxBaseUrl;
  String? _session;
  String _username = '';
  String _role = '';
  AdminApi? _api;

  /// 记住令牌(kind=r,30d):无内存会话时用于启动 renew 换发,或在途 401 后台自愈(FR-5/FR-8)。
  /// 仅内存持有;持久化经 remember_store(桌面/移动落私有目录,Web no-op)。绝不存密码。
  String? _rememberToken;

  /// 启动还原进行中:AdminApp 据此先显示 splash,还原(renew/校验)完成后再定去向(FR-10)。
  bool booting = false;

  /// 在途 401 自愈的单飞句柄:并发多次 401 只触发一次 renew(见 _recoverViaRemember)。
  Future<void>? _recovering;

  /// 两条配置轨道各自固定持有状态机,不通过当前页或客户端版本切换。
  late final ConfigStore paramsV2 = ConfigStore(
    this,
    track: ConfigTrack.v2,
  );
  late final ConfigStore paramsV3 = ConfigStore(
    this,
    track: ConfigTrack.v3,
  );
  late final ConfigStore systemConfig = ConfigStore(
    this,
    track: ConfigTrack.v3,
    system: true,
  );

  AdminState() {
    final a = loadAuth();
    if (a != null) {
      _session = a.session;
      _username = a.username;
      _role = a.role;
    }
    // 无内存会话时,尝试用持久化的记住令牌启动还原(仅桌面/移动;Web loadRemembered 恒 null)。
    final r = loadRemembered();
    if (r != null && r.token.isNotEmpty) _rememberToken = r.token;
    // 有会话或有记住令牌 → 启动先还原(splash),避免闪一下登录页(FR-10)。
    booting = _session != null || _rememberToken != null;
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

  /// 启动恢复会话(FR-5/FR-10):
  ///   ① 无内存会话但有记住令牌 → renew 换发新会话(旋转回写);401/403 清持久化,网络失败保留;
  ///   ② 有会话(内存直有 或 刚换发)→ me() 验令牌 + 刷新角色;
  ///   ③ 还原后仍无会话 → 登录页。
  /// 无论哪条路径,退出前一律 booting=false + 通知(splash 收敛)。
  Future<void> resume() async {
    try {
      if (!loggedIn && _rememberToken != null) {
        try {
          final s = await (apiFactory ?? AdminApi.new)(baseUrl, _rememberToken!)
              .renew();
          _session = s.token;
          _username = s.username;
          _role = s.role;
          _api = null;
          saveAuth(_session!, _username, _role);
          _rememberToken = s.rememberToken;
          await saveRemembered((
            token: s.rememberToken,
            username: _username,
            role: _role,
            savedAt: DateTime.now().millisecondsSinceEpoch,
          ));
        } on ApiException catch (e) {
          if (e.unauthorized || e.forbidden) {
            // 记住令牌已失效(过期/吊销/禁用):清持久化,回登录页(FR-5)
            await clearRemembered();
            _rememberToken = null;
          }
          // 网络失败:保留记住令牌,下次启动再试(手动登录离线同样失败,与现状等效)
        }
      }
      if (!loggedIn) return; // 无会话也无可用记住令牌 → 登录页(finally 收敛 booting)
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

  /// 登录:用户名+密码换会话令牌。登录本身失败即抛出,不保存会话。
  /// 成功且服务端签发记住令牌 → 持久化(FR-6);root 只见账号管理;admin 只管业务。
  Future<void> login(String user, String pass) async {
    final loginApi = (apiFactory ?? AdminApi.new)(baseUrl, '');
    final s = await loginApi.login(user.trim(), pass);
    paramsV2.reset();
    paramsV3.reset();
    systemConfig.reset();
    _session = s.token;
    _username = s.username;
    _role = s.role;
    _api = null;
    saveAuth(_session!, _username, _role);
    // 记住登录态:仅当服务端签发记住令牌才持久化(旧服务端/旧响应无此字段则跳过,行为同现状)。
    if (s.rememberToken.isNotEmpty) {
      _rememberToken = s.rememberToken;
      await saveRemembered((
        token: s.rememberToken,
        username: _username,
        role: _role,
        savedAt: DateTime.now().millisecondsSinceEpoch,
      ));
    }
    notifyListeners();
  }

  /// 登出:revoke=true 时先服务端吊销会话(bump pass_epoch → 该账号所有在途令牌立即失效,含记住令牌),
  /// 再清本地(会话 + 记住令牌持久化,FR-7)。吊销请求失败(断网等)不阻塞本地登出——本地令牌同样丢弃。
  /// revoke=false 用于会话已被服务端判死的场景(401 全局登出/改密后已 bump):只做本地清除,不再发注定 401 的吊销。
  /// keepRemember=true 用于自愈遇网络失败:清会话回登录页,但保留记住令牌供下次启动再试。
  Future<void> logout({bool revoke = true, bool keepRemember = false}) async {
    paramsV2.reset();
    paramsV3.reset();
    systemConfig.reset();
    if (revoke && _session != null && _session!.isNotEmpty) {
      try {
        // 用 api getter 惰性建实例(绑当前 session):去 project 后登录不再顺带初始化 _api,
        // 但只要仍有会话,主动登出就必须吊销(bump pass_epoch 使该账号全部令牌即刻失效)。
        await api.logout();
      } catch (_) {/* 尽力吊销:本地登出照常 */}
    }
    _session = null;
    _username = '';
    _role = '';
    _api = null;
    clearAuth();
    if (!keepRemember) {
      _rememberToken = null;
      await clearRemembered();
    }
    notifyListeners();
  }

  /// 401 全局处理(需求 14.2):保持同步签名(页面 12 处调用零改动)。
  ///   有记住令牌 → 后台自愈 renew(单飞,FR-8),吞掉本次失败返回 true(恢复后自动 notify 重建);
  ///   无记住令牌 → 本地登出(服务端已判死,再吊销纯属浪费,不 await)。
  bool handleUnauthorized(Object e) {
    if (e is ApiException && e.unauthorized) {
      if (_rememberToken != null) {
        // ignore: discarded_futures
        _recoverViaRemember();
        return true;
      }
      // ignore: discarded_futures
      logout(revoke: false);
      return true;
    }
    return false;
  }

  /// 在途 401 自愈:用记住令牌 renew 换发新会话(FR-8)。单飞:并发多次 401 只跑一次 renew。
  Future<void> _recoverViaRemember() {
    return _recovering ??=
        _runRecover().whenComplete(() => _recovering = null);
  }

  Future<void> _runRecover() async {
    final rt = _rememberToken;
    if (rt == null) {
      await logout(revoke: false);
      return;
    }
    try {
      final s = await (apiFactory ?? AdminApi.new)(baseUrl, rt).renew();
      _session = s.token;
      _username = s.username;
      _role = s.role;
      _api = null;
      saveAuth(_session!, _username, _role);
      _rememberToken = s.rememberToken;
      await saveRemembered((
        token: s.rememberToken,
        username: _username,
        role: _role,
        savedAt: DateTime.now().millisecondsSinceEpoch,
      ));
      notifyListeners(); // 自愈成功:会话已换,页面重建后可重试原操作
    } on ApiException catch (e) {
      if (e.unauthorized || e.forbidden) {
        await logout(revoke: false); // 记住令牌已死:清持久化 + 本地登出
      } else {
        // 网络等失败:仅本地登出,保留记住令牌,下次启动再试(FR-8)
        await logout(revoke: false, keepRemember: true);
      }
    } catch (_) {
      await logout(revoke: false, keepRemember: true);
    }
  }

  @override
  void dispose() {
    paramsV2.dispose();
    paramsV3.dispose();
    systemConfig.dispose();
    super.dispose();
  }
}
