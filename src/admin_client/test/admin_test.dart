import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_card_admin/api.dart';
import 'package:fengshen_card_admin/main.dart';
import 'package:fengshen_card_admin/remember_store.dart';
import 'package:fengshen_card_admin/state.dart';
import 'package:fengshen_card_admin/theme.dart';
import 'package:fengshen_card_admin/token_store.dart';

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
  ({String key, String op, String reason})? lastOp;
  Map<String, String>? lastCardsQuery; // 由 cards() 的 filter 拼装结果
  (int, String) paramsValue = (3, '{"concat":{}}');
  int? putBaseVersion;
  int putResultVersion = 4;
  Object? putParamsError;

  @override
  Future<Session> login(String u, String p) async {
    final e = loginError;
    if (e != null) throw e;
    return Session('tok-$u', username, role, loginRemember);
  }

  // ---- 记住令牌换发(T8/T11)----
  String loginRemember = ''; // login 返回的记住令牌(空=不触发持久化,兼容既有测试)
  Object? renewError; // 注入 401/NETWORK 等,模拟换发失败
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
  Future<void> logout() async {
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
  Future<CardPage> cards(CardFilter f,
      {String cursor = '', int limit = 50}) async {
    lastCardsQuery = f.toQuery();
    return cardsPage;
  }

  @override
  Future<List<String>> generate(
      {required int count,
      required String batch,
      required int validDays,
      String note = ''}) async {
    final e = generateError;
    if (e != null) throw e;
    return generated;
  }

  @override
  Future<void> cardOp(String key, String op, String reason) async {
    lastOp = (key: key, op: op, reason: reason);
  }

  @override
  Future<(int, String)> params() async => paramsValue;

  @override
  Future<int> putParams(Map<String, dynamic> payload,
      {required int baseVersion}) async {
    putBaseVersion = baseVersion;
    final e = putParamsError;
    if (e != null) throw e;
    return putResultVersion;
  }

  @override
  Future<List<AuditRow>> audit(String cardKey, {String account = ''}) async => [];
}

AdminState _stateWith(_FakeApi api) {
  final st = AdminState(baseUrl: 'http://dev.local');
  st.apiFactory = (_, _) => api;
  return st;
}

Widget _app(AdminState st) => MaterialApp(
      theme: buildAppTheme(),
      home: AnimatedBuilder(
        animation: st,
        builder: (context, _) =>
            st.loggedIn ? AdminShell(state: st) : const SizedBox(),
      ),
    );

/// 按 labelText 定位输入框(对话框/页面里同名类型多,用标签精确取)。
Finder _field(String label) => find.byWidgetPredicate(
    (w) => w is TextField && w.decoration?.labelText == label);

/// 宽屏(≥900)视口:走侧栏布局。
void _wide(WidgetTester t) {
  t.view.physicalSize = const Size(1280, 860);
  t.view.devicePixelRatio = 1.0;
  addTearDown(t.view.resetPhysicalSize);
}

AdminCard demoCard({
  String key = 'AAAA-BBBB-CCCC-DDDD',
  String status = 'bound',
  String machine = '0123456789abcdef',
}) =>
    AdminCard(
      pk: key,
      status: status,
      machineHash: machine,
      validDays: 365,
      batch: '2026-09',
      createdAt: 1756800000,
      expiresAt: 1893456000,
    );

void main() {
  // token_store / remember_store 均为进程级静态,跨 testWidgets 会残留会话或记住令牌 → 每例前清空。
  setUp(() async {
    clearAuth();
    await clearRemembered(); // 复位内存 _cached,避免 seed 记录污染后续用例
  });

  test('401 全局登出只做本地清除:不再发注定 401 的吊销请求', () async {
    final api = _FakeApi();
    final st = _stateWith(api);
    await st.login('admin1', 'pass');
    api.logoutCalls = 0;
    api.meError = const ApiException(401, 'UNAUTHORIZED', '会话已失效');
    await st.resume();
    expect(st.loggedIn, isFalse);
    expect(api.logoutCalls, 0); // 服务端已判死,再吊销纯属浪费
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
      CardFilter(status: 'bound', batch: 'b1', keyPrefix: 'AAAA', from: 100)
          .toQuery(),
      {'status': 'bound', 'batch': 'b1', 'key_prefix': 'AAAA', 'from': '100'},
    );
  });

  test('AdminCard 解析 + 脱敏 + 惰性过期', () {
    final c = AdminCard.fromJson({
      'pk': 'AAAA-BBBB-CCCC-DDDD',
      'status': 'bound',
      'machine_hash': '0123456789abcdef',
      'expires_at': 1, // 远古时间 → 已过期
    });
    expect(c.pk, 'AAAA-BBBB-CCCC-DDDD');
    expect(c.machineMasked, '01234567…');
    expect(c.expired, isTrue);
    // 服务端 json 不含 param_key_enc/GSI 内部字段(fromJson 不读也不崩)
    expect(c.note, '');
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
    final r = AdminUser.fromJson(
        {'username': 'root', 'role': 'root', 'status': 'active'});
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
    expect(st.loggedIn, isFalse);

    // 成功 → 主壳(admin 见业务三段 + 修改密码,不见账号管理)
    api.loginError = null;
    await t.tap(find.text('登 录'));
    await t.pumpAndSettle();
    expect(find.text('授权码'), findsWidgets);
    expect(find.text('参数'), findsOneWidget);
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
            username: 'root', role: 'root', status: 'active', version: 1),
        const AdminUser(
            username: 'alice', role: 'admin', status: 'active', version: 2),
      ];
    final st = _stateWith(api);
    await st.login('root', 'pw');
    await t.pumpWidget(_app(st));
    await t.pumpAndSettle();
    // root 导航 = 业务三段 + 账号管理 + 修改密码(默认落首项授权码页)
    expect(find.text('授权码'), findsWidgets); // 导航项 + 页标题
    expect(find.text('参数'), findsOneWidget);
    expect(find.text('审计'), findsOneWidget);
    expect(find.text('账号管理'), findsOneWidget);
    expect(find.text('修改密码'), findsOneWidget);
    // 点账号管理:root 自身行不可操作(避免自锁);alice 行有禁用/重置入口
    await t.tap(find.text('账号管理'));
    await t.pumpAndSettle();
    expect(find.text('本人·不可操作'), findsOneWidget);
    expect(find.text('禁用'), findsOneWidget);
  });

  testWidgets('授权码页:筛选拼装到 API + 行徽标 + 详情审计', (t) async {
    _wide(t);
    final api = _FakeApi()
      ..cardsPage = CardPage([
        demoCard(),
        demoCard(key: 'WXYZ-0000-0000-0000', status: 'inactive', machine: ''),
        demoCard(key: 'BBBB-1111-2222-3333', status: 'banned', machine: ''),
      ], '');
    final st = _stateWith(api);
    await st.login('admin1', 'pw');
    await t.pumpWidget(_app(st));
    await t.pumpAndSettle();

    // 三行徽标
    expect(find.text('已激活'), findsOneWidget);
    expect(find.text('未激活'), findsOneWidget);
    expect(find.text('已封禁'), findsOneWidget);
    // 机器码只显示脱敏前 8
    expect(find.textContaining('01234567…'), findsOneWidget);
    expect(find.textContaining('0123456789abcdef'), findsNothing);

    // 筛选:状态=已激活 + 前缀 → 查询
    await t.tap(find.byType(DropdownButtonFormField<String>));
    await t.pumpAndSettle();
    await t.tap(find.text('已激活').last);
    await t.pumpAndSettle();
    await t.enterText(_field('授权码前缀'), 'AAAA');
    await t.tap(find.text('查询'));
    await t.pumpAndSettle();
    expect(api.lastCardsQuery, {'status': 'bound', 'key_prefix': 'AAAA'});

    // 详情抽屉:全字段 + 操作入口
    await t.tap(find.text('AAAA-BBBB-CCCC-DDDD').first);
    await t.pumpAndSettle();
    expect(find.text('操作与审计'), findsOneWidget);
    expect(find.text('验证次数'), findsOneWidget);
    expect(find.text('封禁'), findsOneWidget);
    expect(find.text('解绑'), findsOneWidget);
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
    FilledButton ok = t.widget(find.ancestor(
        of: find.text('确认封禁'), matching: find.byType(FilledButton)));
    expect(ok.onPressed, isNull);
    await t.enterText(find.byType(TextField).last, '渠道违规');
    await t.pumpAndSettle();
    await t.tap(find.text('确认封禁'));
    await t.pumpAndSettle();
    expect(api.lastOp,
        (key: 'AAAA-BBBB-CCCC-DDDD', op: 'ban', reason: '渠道违规'));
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
    // 数量 0 → 生成禁用
    await t.enterText(_field('数量'), '0');
    await t.pumpAndSettle();
    expect(find.text('数量须 1..1000'), findsOneWidget);
    FilledButton gen = t.widget(find.ancestor(
        of: find.text('生成'), matching: find.byType(FilledButton)));
    expect(gen.onPressed, isNull);

    // 修好数量但没批次 → 仍禁用;补批次(筛选条也有「批次」框,取对话框里的 last)
    await t.enterText(_field('数量'), '2');
    await t.enterText(_field('批次').last, '2026-09');
    await t.pumpAndSettle();

    // 失败 → 展示具体 code
    api.generateError = const ApiException(400, 'BAD_REQUEST', '数量须 1..1000');
    await t.tap(find.text('生成'));
    await t.pumpAndSettle();
    expect(find.textContaining('[BAD_REQUEST]'), findsOneWidget);

    // 成功 → 明文清单弹窗
    api.generateError = null;
    await t.tap(find.text('生成'));
    await t.pumpAndSettle();
    expect(find.text('已生成 2 张授权码'), findsOneWidget);
    // 清单是整段 SelectableText,按包含匹配
    expect(find.textContaining('AAAA-BBBB-CCCC-DDDD'), findsOneWidget);
    expect(find.text('复制全部'), findsOneWidget);
    expect(find.text('导出 txt'), findsOneWidget);
  });

  testWidgets('参数乐观锁:回传 base_version;冲突 → 提示刷新重试', (t) async {
    _wide(t);
    final api = _FakeApi()..paramsValue = (3, '{"concat":{}}');
    final st = _stateWith(api);
    await st.login('admin1', 'pw');
    await t.pumpWidget(_app(st));
    await t.pumpAndSettle();

    // 进参数页:版本徽标 = 加载时的 3
    await t.tap(find.text('参数'));
    await t.pumpAndSettle();
    expect(find.text('版本 3'), findsOneWidget);

    // 编辑并保存 → 回传 base_version=3,拿到新版本 4
    await t.enterText(find.byType(TextField).last, '{"concat":{"x":1}}');
    await t.pumpAndSettle();
    await t.tap(find.text('保存新版本'));
    await t.pumpAndSettle();
    expect(api.putBaseVersion, 3);
    expect(find.text('版本 4'), findsOneWidget);
    await t.pump(const Duration(milliseconds: 2600)); // 放完成功 TopToast

    // 冲突:他人已改到版本 9 → 明确提示刷新重试(不覆盖)
    api.putParamsError = const ApiException(
        409, 'CONFLICT', '参数已被他人修改(当前版本 9),请刷新后重试');
    await t.enterText(find.byType(TextField).last, '{"concat":{"x":2}}');
    await t.pumpAndSettle();
    await t.tap(find.text('保存新版本'));
    await t.pumpAndSettle();
    expect(find.textContaining('请刷新后重试'), findsOneWidget);
    expect(find.text('版本 4'), findsOneWidget); // 版本未被冲突写改动
  });

  testWidgets('账号管理(root):建号回传用户名/密码;禁用回传 version', (t) async {
    _wide(t);
    final api = _FakeApi()
      ..username = 'root'
      ..role = 'root'
      ..users = [
        const AdminUser(
            username: 'root', role: 'root', status: 'active', version: 1),
        const AdminUser(
            username: 'alice', role: 'admin', status: 'active', version: 2),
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
            username: 'alice', role: 'admin', status: 'active', version: 2),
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
            username: 'alice', role: 'admin', status: 'active', version: 2),
      ]
      ..deleteError =
          const ApiException(409, 'CONFLICT', '账号不存在或已被他人修改,请刷新后重试');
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

  // ==================== 记住登录态(T11 P2 场景)====================
  // 说明:测试环境未调 rememberInit,_dir 为 null,save/clear 仅更新内存 _cached、不触发
  // path_provider 与磁盘 IO(磁盘往返已由 remember_store_test.dart 覆盖)。此处聚焦 state 还原/自愈逻辑。

  testWidgets('①启动直进:seed 记住令牌 → booting → renew 换发 → 主壳 + 新令牌回写', (t) async {
    _wide(t);
    final api = _FakeApi();
    await saveRemembered((
      token: 'rt-seed',
      username: 'admin1',
      role: 'admin',
      baseUrl: 'http://dev.local',
      savedAt: 1,
    ));
    final st = _stateWith(api); // 构造读 loadRemembered → _rememberToken, booting=true
    expect(st.booting, isTrue); // 首帧据此显示 splash
    expect(st.loggedIn, isFalse);
    await t.pumpWidget(AdminApp(state: st));
    await t.pumpAndSettle();
    expect(api.renewCalls, 1); // 用记住令牌换发一次
    expect(st.booting, isFalse); // 还原收敛
    expect(st.loggedIn, isTrue);
    expect(st.session, 'tok-renewed'); // 会话已换发
    expect(loadRemembered()?.token, 'rtok-rotated'); // 记住令牌旋转回写
    expect(find.text('授权码'), findsWidgets); // 进主壳(admin 业务三段)
  });

  testWidgets('②启动 renew 401:记住令牌失效 → 登录页 + 持久化已清(FR-5)', (t) async {
    _wide(t);
    final api = _FakeApi()
      ..renewError = const ApiException(401, 'UNAUTHORIZED', '记住令牌已失效');
    await saveRemembered((
      token: 'rt-dead',
      username: 'admin1',
      role: 'admin',
      baseUrl: 'http://dev.local',
      savedAt: 1,
    ));
    final st = _stateWith(api);
    await t.pumpWidget(AdminApp(state: st));
    await t.pumpAndSettle();
    expect(api.renewCalls, 1);
    expect(st.loggedIn, isFalse);
    expect(st.booting, isFalse);
    expect(loadRemembered(), isNull); // 失效即清持久化,不反复重试
    expect(find.text('用户名'), findsOneWidget); // 回登录页
  });

  test('③登出清除记住令牌持久化(FR-7)', () async {
    final api = _FakeApi()..loginRemember = 'rt-issued';
    final st = _stateWith(api);
    await st.login('admin1', 'pw');
    expect(loadRemembered()?.token, 'rt-issued'); // 登录签发即持久化
    await st.logout();
    expect(loadRemembered(), isNull); // 登出即清
    expect(st.loggedIn, isFalse);
  });

  testWidgets('④在途 401 自愈:me 401 → handleUnauthorized 单飞 renew → 仍登录、会话已换(FR-8)', (t) async {
    final api = _FakeApi()..loginRemember = 'rt-issued';
    final st = _stateWith(api);
    await st.login('admin1', 'pw');
    final oldSession = st.session; // 'tok-admin1'
    await t.pumpWidget(_app(st));
    await t.pumpAndSettle();
    // 会话被服务端判死:下次 me() 命中 401
    api.meError = const ApiException(401, 'UNAUTHORIZED', '会话已失效');
    await st.resume(); // me 401 → handleUnauthorized 触发后台自愈(fire-and-forget)
    await t.pumpAndSettle(); // 让自愈 renew 跑完
    expect(api.renewCalls, 1);
    expect(st.loggedIn, isTrue); // 自愈成功:未掉登录
    expect(st.session, 'tok-renewed'); // 会话已换
    expect(st.session, isNot(oldSession));
    expect(loadRemembered()?.token, 'rtok-rotated'); // 记住令牌旋转回写
  });

  testWidgets('⑤启动 renew 网络失败:→ 登录页但持久化保留(下次再试,FR-5)', (t) async {
    _wide(t);
    final api = _FakeApi()
      ..renewError = const ApiException(0, 'NETWORK', '网络请求失败');
    await saveRemembered((
      token: 'rt-seed',
      username: 'admin1',
      role: 'admin',
      baseUrl: 'http://dev.local',
      savedAt: 1,
    ));
    final st = _stateWith(api);
    await t.pumpWidget(AdminApp(state: st));
    await t.pumpAndSettle();
    expect(api.renewCalls, 1);
    expect(st.loggedIn, isFalse); // 换发失败 → 登录页
    expect(loadRemembered()?.token, 'rt-seed'); // 网络失败保留持久化,不误清
    expect(find.text('用户名'), findsOneWidget);
  });
}
