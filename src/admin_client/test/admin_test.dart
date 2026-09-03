import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_card_admin/api.dart';
import 'package:fengshen_card_admin/main.dart';
import 'package:fengshen_card_admin/state.dart';
import 'package:fengshen_card_admin/theme.dart';

/// 假管理 API:记录调用参数,可注入错误。
class _FakeApi extends AdminApi {
  _FakeApi() : super('', '');

  List<String> projectsList = ['fengshen'];
  Object? projectsError;
  Object? generateError;
  List<String> generated = ['AAAA-BBBB-CCCC-DDDD', 'EEEE-FFFF-0000-1111'];
  CardPage cardsPage = const CardPage([], '');
  ({String project, String key, String op, String reason})? lastOp;
  Map<String, String>? lastCardsQuery; // 由 cards() 的 filter 拼装结果
  (int, String) paramsValue = (3, '{"concat":{}}');

  @override
  Future<List<String>> projects() async {
    final e = projectsError;
    if (e != null) throw e;
    return projectsList;
  }

  @override
  Future<CardPage> cards(String project, CardFilter f,
      {String cursor = '', int limit = 50}) async {
    lastCardsQuery = {'project': project, ...f.toQuery()};
    return cardsPage;
  }

  @override
  Future<List<String>> generate(String project,
      {required int count,
      required String batch,
      required int validDays,
      String note = ''}) async {
    final e = generateError;
    if (e != null) throw e;
    return generated;
  }

  @override
  Future<void> cardOp(
      String project, String key, String op, String reason) async {
    lastOp = (project: project, key: key, op: op, reason: reason);
  }

  @override
  Future<(int, String)> params(String project) async => paramsValue;

  @override
  Future<List<AuditRow>> audit(String project, String cardKey) async => [];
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

AdminCard demoCard({
  String key = 'AAAA-BBBB-CCCC-DDDD',
  String status = 'bound',
  String machine = '0123456789abcdef',
}) =>
    AdminCard(
      pk: 'fengshen#$key',
      status: status,
      machineHash: machine,
      validDays: 365,
      batch: '2026-09',
      createdAt: 1756800000,
      expiresAt: 1893456000,
    );

void main() {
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
      'pk': 'fengshen#AAAA-BBBB-CCCC-DDDD',
      'status': 'bound',
      'machine_hash': '0123456789abcdef',
      'expires_at': 1, // 远古时间 → 已过期
    });
    expect(c.key, 'AAAA-BBBB-CCCC-DDDD');
    expect(c.machineMasked, '01234567…');
    expect(c.expired, isTrue);
    // 服务端 json 不含 param_key_enc/GSI 内部字段(fromJson 不读也不崩)
    expect(c.note, '');
  });

  testWidgets('登录门禁:未登录只见登录页;401 回登录;成功进主壳', (t) async {
    t.view.physicalSize = const Size(1280, 860);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final api = _FakeApi();
    final st = _stateWith(api);
    await t.pumpWidget(AdminApp(state: st));
    await t.pumpAndSettle();
    // 未登录 → 登录页
    expect(find.text('管理口令'), findsOneWidget);
    expect(find.text('退出登录'), findsNothing);

    // 401 → 错误提示且仍在登录页
    api.projectsError = const ApiException(401, 'UNAUTHORIZED', '管理口令错误或缺失');
    await t.enterText(
        find.byType(TextField).first, 'http://dev.local');
    await t.enterText(find.byType(TextField).last, 'bad-token');
    await t.pumpAndSettle(); // enterText 不自带 pump,按钮刷新后才是可用态
    await t.tap(find.text('登 录'));
    await t.pumpAndSettle();
    expect(find.text('管理口令错误'), findsOneWidget);
    expect(st.loggedIn, isFalse);

    // 成功 → 主壳(侧栏三入口)
    api.projectsError = null;
    await t.tap(find.text('登 录'));
    await t.pumpAndSettle();
    expect(find.text('卡密'), findsWidgets);
    expect(find.text('参数'), findsOneWidget);
    expect(find.text('审计'), findsOneWidget);
    expect(st.project, 'fengshen');
  });

  testWidgets('卡密页:筛选拼装到 API + 行徽标 + 详情审计', (t) async {
    t.view.physicalSize = const Size(1280, 860);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final api = _FakeApi()
      ..cardsPage = CardPage([
        demoCard(),
        demoCard(key: 'WXYZ-0000-0000-0000', status: 'inactive', machine: ''),
        demoCard(key: 'BBBB-1111-2222-3333', status: 'banned', machine: ''),
      ], '');
    final st = _stateWith(api);
    await st.login('http://dev.local', 'tok');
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
    await t.enterText(
        find.byWidgetPredicate(
            (w) => w is TextField && w.decoration?.labelText == '卡密前缀'),
        'AAAA');
    await t.tap(find.text('查询'));
    await t.pumpAndSettle();
    expect(api.lastCardsQuery,
        {'project': 'fengshen', 'status': 'bound', 'key_prefix': 'AAAA'});

    // 详情抽屉:全字段 + 操作入口
    await t.tap(find.text('AAAA-BBBB-CCCC-DDDD').first);
    await t.pumpAndSettle();
    expect(find.text('操作与审计'), findsOneWidget);
    expect(find.text('验证次数'), findsOneWidget);
    expect(find.text('封卡'), findsOneWidget);
    expect(find.text('解绑'), findsOneWidget);
  });

  testWidgets('封卡二次确认:原因必填,确认后带原因上行', (t) async {
    t.view.physicalSize = const Size(1280, 860);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final api = _FakeApi()..cardsPage = CardPage([demoCard()], '');
    final st = _stateWith(api);
    await st.login('http://dev.local', 'tok');
    await t.pumpWidget(_app(st));
    await t.pumpAndSettle();

    await t.tap(find.text('AAAA-BBBB-CCCC-DDDD'));
    await t.pumpAndSettle();
    await t.tap(find.text('封卡'));
    await t.pumpAndSettle();
    // 原因为空 → 确认禁用
    FilledButton ok = t.widget(find.ancestor(
        of: find.text('确认封卡'), matching: find.byType(FilledButton)));
    expect(ok.onPressed, isNull);
    await t.enterText(find.byType(TextField).last, '渠道违规');
    await t.pumpAndSettle();
    await t.tap(find.text('确认封卡'));
    await t.pumpAndSettle();
    expect(api.lastOp,
        (project: 'fengshen', key: 'AAAA-BBBB-CCCC-DDDD', op: 'ban', reason: '渠道违规'));
    await t.pump(const Duration(milliseconds: 2600)); // 放完 TopToast 定时器
  });

  testWidgets('生成:校验门禁 + 失败展示 code + 成功明文可复制', (t) async {
    t.view.physicalSize = const Size(1280, 860);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final api = _FakeApi();
    final st = _stateWith(api);
    await st.login('http://dev.local', 'tok');
    await t.pumpWidget(_app(st));
    await t.pumpAndSettle();

    await t.tap(find.text('生成卡密'));
    await t.pumpAndSettle();
    // 数量 0 → 生成禁用
    await t.enterText(
        find.byWidgetPredicate(
            (w) => w is TextField && w.decoration?.labelText == '数量'),
        '0');
    await t.pumpAndSettle();
    expect(find.text('数量须 1..1000'), findsOneWidget);
    FilledButton gen = t.widget(find.ancestor(
        of: find.text('生成'), matching: find.byType(FilledButton)));
    expect(gen.onPressed, isNull);

    // 修好数量但没批次 → 仍禁用;补批次(筛选条也有「批次」框,取对话框里的 last)
    await t.enterText(
        find.byWidgetPredicate(
            (w) => w is TextField && w.decoration?.labelText == '数量'),
        '2');
    await t.enterText(
        find
            .byWidgetPredicate(
                (w) => w is TextField && w.decoration?.labelText == '批次')
            .last,
        '2026-09');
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
    expect(find.text('已生成 2 张卡密'), findsOneWidget);
    // 清单是整段 SelectableText,按包含匹配
    expect(find.textContaining('AAAA-BBBB-CCCC-DDDD'), findsOneWidget);
    expect(find.text('复制全部'), findsOneWidget);
    expect(find.text('导出 txt'), findsOneWidget);
  });
}
