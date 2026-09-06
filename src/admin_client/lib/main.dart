import 'package:flutter/material.dart';
import 'package:flutter_localizations/flutter_localizations.dart';

import 'api.dart';
import 'config_def.dart';
import 'pages/audit_page.dart';
import 'pages/cards_page.dart';
import 'pages/change_password_page.dart';
import 'pages/config_form_page.dart';
import 'pages/login_page.dart';
import 'pages/params_page.dart';
import 'pages/users_page.dart';
import 'params_store.dart';
import 'remember_store.dart';
import 'state.dart';
import 'theme.dart';
import 'window_frame.dart';
import 'widgets/top_toast.dart';

/// 应用版本号(侧栏展示;发版时与 pubspec version 同步)。
const kAppVersion = '1.2.0';

/// 管理版标识(三端统一命名:开发版/用户版/管理版)。
const kAppEdition = '管理版';

Future<void> main() async {
  WidgetsFlutterBinding.ensureInitialized();
  await initAdminWindow();
  // 先初始化记住令牌存储(解析私有目录 + 读回缓存),再构造 AdminState(据缓存定 booting 初值)。
  // Web 下 rememberInit 为 no-op;内部全路径降级,绝不阻断启动。
  await rememberInit();
  final state = AdminState();
  runApp(AdminApp(state: state));
}

/// 应用外壳:据登录态三分支——已登录进主壳;启动还原中(booting)先显示 splash 再定去向(FR-10);
/// 否则登录页。会话恢复统一在此 initState 触发一次(不再由 AdminShell 触发,避免重复 resume)。
class AdminApp extends StatefulWidget {
  final AdminState state;
  const AdminApp({super.key, required this.state});

  @override
  State<AdminApp> createState() => _AdminAppState();
}

class _AdminAppState extends State<AdminApp> {
  AdminState get st => widget.state;

  @override
  void initState() {
    super.initState();
    // 启动恢复:有内存会话则 me() 校验;有记住令牌则 renew 换发新会话;401 自动回登录。
    // booting 期间显示 splash,收敛后再定去向(见 build 三分支)。
    st.resume().catchError((_) {});
  }

  @override
  Widget build(BuildContext context) {
    return MaterialApp(
      title: '峰神引擎 · 切片生成器(管理版)',
      debugShowCheckedModeBanner: false,
      // 日期选择器等 Material 控件全中文(不跟随系统语言)
      locale: const Locale('zh', 'CN'),
      localizationsDelegates: const [
        GlobalMaterialLocalizations.delegate,
        GlobalWidgetsLocalizations.delegate,
        GlobalCupertinoLocalizations.delegate,
      ],
      supportedLocales: const [Locale('zh', 'CN'), Locale('en')],
      theme: buildAppTheme(),
      darkTheme: buildAppDarkTheme(),
      home: AnimatedBuilder(
        animation: st,
        builder: (context, _) {
          final Widget page;
          if (st.loggedIn) {
            page = AdminShell(state: st);
          } else if (st.booting) {
            page = const Scaffold(
                body: Center(child: CircularProgressIndicator()));
          } else {
            page = LoginPage(state: st);
          }
          return AdminWindowFrame(child: page);
        },
      ),
    );
  }
}

/// 响应式骨架:≥900 侧栏双栏(工作区/配置两分区),<900 AppBar+Drawer(同款分组)。
/// 导航按角色分流:root 拥有所有功能管理权(业务 + 账号管理);admin 只见业务;
/// 两者皆有「修改密码」与登出。配置区 = 5 表单页 + JSON 编辑(FR-1)。
class AdminShell extends StatefulWidget {
  final AdminState state;
  const AdminShell({super.key, required this.state});

  @override
  State<AdminShell> createState() => _AdminShellState();
}

class _AdminShellState extends State<AdminShell> {
  /// 当前导航 id(字符串;分组顺序 = 侧栏顺序,body 按 id 命中,design §4)。
  String _page = 'cards';

  AdminState get st => widget.state;

  @override
  void initState() {
    super.initState();
    // 参数状态机的 Toast 通道(冲突接管提示等,FR-5)。
    st.params.onToast = (m) {
      if (mounted) TopToast.show(context, m);
    };
  }

  @override
  void dispose() {
    st.params.onToast = null;
    super.dispose();
  }

  ConfigPage _cfg(String navId) =>
      configPages.firstWhere((p) => p.navId == navId);

  /// 导航分组(FR-1):工作区=授权码/审计/账号管理[root]/修改密码;配置=5 表单页+文本配置;
  /// 版本管理为独立分区(历史列表,非导航项),见侧栏 _VersionList。
  List<_NavGroup> get _groups => [
        _NavGroup('工作区', [
          _NavItem('cards', Icons.key, '授权码', () => CardsPage(state: st)),
          _NavItem('audit', Icons.receipt_long, '审计',
              () => AuditPage(state: st)),
          if (st.isRoot)
            _NavItem('users', Icons.people_alt, '账号管理',
                () => UsersPage(state: st)),
          _NavItem('password', Icons.password, '修改密码',
              () => ChangePasswordPage(state: st)),
        ]),
        _NavGroup('配置', [
          _NavItem('concat', Icons.link, '拼接与重叠',
              () => ConfigFormPage(state: st, page: _cfg('concat'))),
          _NavItem('clip', Icons.content_cut, '裁剪',
              () => ConfigFormPage(state: st, page: _cfg('clip'))),
          _NavItem('dedup', Icons.tune, '去重参数',
              () => ConfigFormPage(state: st, page: _cfg('dedup'))),
          _NavItem('texts', Icons.palette_outlined, '颜色与文案',
              () => ConfigFormPage(state: st, page: _cfg('texts'))),
          _NavItem('encode', Icons.memory, '编码',
              () => ConfigFormPage(state: st, page: _cfg('encode'))),
          _NavItem('json', Icons.data_object, '文本配置',
              () => ParamsPage(state: st)),
        ]),
      ];

  String get _roleLabel => st.isRoot ? '超级管理员' : '管理员';

  void _onNav(String id) {
    setState(() => _page = id);
    // 窄屏从 Drawer 选择后收起抽屉。
    if (MediaQuery.of(context).size.width < 900 &&
        Navigator.canPop(context)) {
      Navigator.pop(context);
    }
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final wide = MediaQuery.of(context).size.width >= 900;
    final groups = _groups;
    // 角色可能在 resume() 后变化;id 失效(如非 root 停留在账号管理)回落首项。
    final all = [for (final g in groups) ...g.items];
    final cur = all.firstWhere((i) => i.id == _page, orElse: () => all[0]);
    final body = SafeArea(child: cur.build());
    if (!wide) {
      return Scaffold(
        appBar: AppBar(
          title: Text(cur.label,
              style: const TextStyle(fontSize: 15, fontWeight: FontWeight.w700)),
          actions: [
            Center(
              child: Padding(
                padding: const EdgeInsets.only(right: 4),
                child: Text('${st.username} · $_roleLabel',
                    style: const TextStyle(fontSize: 12)),
              ),
            ),
            IconButton(
              icon: const Icon(Icons.logout, size: 18),
              tooltip: '退出登录',
              onPressed: st.logout,
            ),
          ],
        ),
        // 10+ 导航项底栏不可用,窄屏可达性由 Drawer 保证(design §4)
        drawer: Drawer(
          child: SafeArea(
            child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
              Padding(
                padding: const EdgeInsets.fromLTRB(18, 16, 18, 10),
                child: Text('${st.username} · $_roleLabel',
                    style: TextStyle(fontSize: 12, color: t.faint)),
              ),
              Expanded(
                child: ListView(
                  padding: const EdgeInsets.symmetric(horizontal: 10),
                  children: [
                    for (final g in groups) ...[
                      if (g.section.isNotEmpty) _SectionLabel(g.section),
                      for (final it in g.items)
                        _navItem(t, it, cur.id == it.id),
                      const SizedBox(height: 6),
                    ],
                    _SectionLabel('版本管理'),
                    _VersionList(state: st),
                  ],
                ),
              ),
              Padding(
                padding: const EdgeInsets.all(12),
                child: OutlinedButton.icon(
                  onPressed: st.logout,
                  icon: const Icon(Icons.logout, size: 15),
                  label: const Text('退出登录'),
                ),
              ),
            ]),
          ),
        ),
        body: body,
      );
    }
    return Scaffold(
      body: Row(children: [
        Container(
          width: 236,
          decoration: BoxDecoration(
            color: t.surface,
            border: Border(right: BorderSide(color: t.border)),
          ),
          child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
            Padding(
              padding: const EdgeInsets.fromLTRB(22, 20, 18, 6),
              child: Row(children: [
                ClipRRect(
                  borderRadius: BorderRadius.circular(10),
                  child: Image.asset('assets/logo.png', width: 36, height: 36,
                      errorBuilder: (context, error, stackTrace) => Icon(
                          Icons.admin_panel_settings, size: 36, color: t.primary)),
                ),
                const SizedBox(width: 11),
                Expanded(
                  child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Text('峰神引擎',
                            overflow: TextOverflow.ellipsis,
                            style: TextStyle(
                                fontSize: 15,
                                fontWeight: FontWeight.w700,
                                color: t.ink)),
                        Text('切片生成器 $kAppEdition v$kAppVersion',
                            overflow: TextOverflow.ellipsis,
                            style: TextStyle(fontSize: 11, color: t.faint)),
                      ]),
                ),
              ]),
            ),
            Padding(
              padding: const EdgeInsets.fromLTRB(18, 0, 18, 8),
              child: Text('${st.username} · $_roleLabel',
                  style: TextStyle(fontSize: 11.5, color: t.faint)),
            ),
            Expanded(
              child: ListView(
                padding: const EdgeInsets.symmetric(horizontal: 10),
                children: [
                  for (final g in groups) ...[
                    if (g.section.isNotEmpty) _SectionLabel(g.section),
                    for (final it in g.items) _navItem(t, it, cur.id == it.id),
                    const SizedBox(height: 6),
                  ],
                  _SectionLabel('版本管理'),
                  _VersionList(state: st),
                ],
              ),
            ),
            Padding(
              padding: const EdgeInsets.all(12),
              child: OutlinedButton.icon(
                onPressed: st.logout,
                icon: const Icon(Icons.logout, size: 15),
                label: const Text('退出登录'),
              ),
            ),
          ]),
        ),
        Expanded(child: body),
      ]),
    );
  }

  Widget _navItem(AppTokens t, _NavItem item, bool on) {
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 1),
      child: InkWell(
        borderRadius: BorderRadius.circular(8),
        onTap: () => _onNav(item.id),
        child: Container(
          padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 9),
          decoration: BoxDecoration(
            color: on ? t.primarySoft : Colors.transparent,
            borderRadius: BorderRadius.circular(8),
          ),
          child: Row(children: [
            Icon(item.icon, size: 17, color: on ? t.primaryInk : t.dim),
            const SizedBox(width: 10),
            Text(item.label,
                style: TextStyle(
                    fontSize: 13,
                    fontWeight: on ? FontWeight.w700 : FontWeight.w400,
                    color: on ? t.primaryInk : t.ink)),
          ]),
        ),
      ),
    );
  }
}

class _NavGroup {
  final String section; // 空 = 无节标题(修改密码)
  final List<_NavItem> items;
  const _NavGroup(this.section, this.items);
}

class _NavItem {
  final String id;
  final IconData icon;
  final String label;
  final Widget Function() build;
  const _NavItem(this.id, this.icon, this.label, this.build);
}

/// 侧栏节标题(dev app_shell 同款样式,config-zone-dual-view T5):
/// 主色指示条 + 加粗墨色 + 延伸分隔线。
class _SectionLabel extends StatelessWidget {
  final String text;
  const _SectionLabel(this.text);

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Padding(
      padding: const EdgeInsets.fromLTRB(12, 12, 12, 7),
      child: Row(children: [
        Container(
          width: 3,
          height: 13,
          decoration: BoxDecoration(
            color: t.primary,
            borderRadius: BorderRadius.circular(2),
          ),
        ),
        const SizedBox(width: 7),
        Text(text,
            style: TextStyle(
                fontSize: 12,
                fontWeight: FontWeight.w700,
                letterSpacing: 1.5,
                color: t.ink)),
        const SizedBox(width: 10),
        Expanded(child: Container(height: 1, color: t.border)),
      ]),
    );
  }
}

/// 版本管理:参数历史列表(新→旧,服务端 dynamo_fengshen_params_hist)。
/// 点击条目确认回滚——服务端取历史 payload 走乐观锁写新版本(审计 params_rollback),
/// 随后 load() 把最新数据拉回编辑器/表单页;回滚本身产生新版本,链可追溯。
class _VersionList extends StatefulWidget {
  final AdminState state;
  const _VersionList({required this.state});

  @override
  State<_VersionList> createState() => _VersionListState();
}

class _VersionListState extends State<_VersionList> {
  List<ParamHistEntry> _items = const [];
  SavePhase _lastPhase = SavePhase.idle;

  AdminState get st => widget.state;

  @override
  void initState() {
    super.initState();
    _lastPhase = st.params.savePhase;
    st.params.addListener(_onStore);
    _load();
  }

  @override
  void dispose() {
    st.params.removeListener(_onStore);
    super.dispose();
  }

  // ParamsStore 为共享可变对象:自记上一相位,转入 saved(编辑/回滚落盘完成)才刷新
  void _onStore() {
    final ph = st.params.savePhase;
    if (_lastPhase != SavePhase.saved && ph == SavePhase.saved) _load();
    _lastPhase = ph;
  }

  Future<void> _load() async {
    if (!st.loggedIn) return;
    try {
      final items = await st.api.paramsHistory();
      if (mounted) setState(() => _items = items);
    } catch (_) {
      // 历史只是回滚素材:读失败保留旧列表,不打断侧栏
    }
  }

  Future<void> _rollback(ParamHistEntry e) async {
    final ok = await showDialog<bool>(
      context: context,
      builder: (c) => AlertDialog(
        title: Text('回滚到版本 v${e.version}'),
        content: Text('当前参数将替换为 ${_fmt(e.savedAt)} 保存的内容'
            '(操作人 ${e.actor}),\n并作为新版本自动保存且写审计。'),
        actions: [
          TextButton(
              onPressed: () => Navigator.pop(c, false), child: const Text('取消')),
          FilledButton(
              onPressed: () => Navigator.pop(c, true), child: const Text('回滚')),
        ],
      ),
    );
    if (ok != true || !mounted) return;
    try {
      final nv = await st.api.rollbackParams(e.version);
      await st.params.load();
      if (mounted) {
        TopToast.show(context, '已回滚到 v${e.version}(新版本 $nv)');
        _load();
      }
    } on ApiException catch (e) {
      if (mounted) {
        TopToast.show(context, '回滚失败[${e.code}]: ${e.message}', error: true);
      }
    } catch (e) {
      if (mounted) TopToast.show(context, '回滚失败:$e', error: true);
    }
  }

  String _fmt(int ts) {
    final d = DateTime.fromMillisecondsSinceEpoch(ts * 1000);
    String two(int v) => v.toString().padLeft(2, '0');
    return '${two(d.month)}-${two(d.day)} ${two(d.hour)}:${two(d.minute)}';
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    if (_items.isEmpty) {
      return Padding(
        padding: const EdgeInsets.fromLTRB(12, 2, 12, 8),
        child: Text('暂无历史版本',
            style: TextStyle(fontSize: 11.5, color: t.faint)),
      );
    }
    return Column(children: [
      for (final e in _items.take(30))
        Padding(
          padding: const EdgeInsets.symmetric(vertical: 1),
          child: InkWell(
            borderRadius: BorderRadius.circular(8),
            onTap: () => _rollback(e),
            child: Container(
              padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 7),
              decoration: BoxDecoration(borderRadius: BorderRadius.circular(8)),
              child: Row(children: [
                Icon(Icons.history, size: 14, color: t.faint),
                const SizedBox(width: 9),
                Text('v${e.version}',
                    style: TextStyle(
                        fontSize: 12.5,
                        fontWeight: FontWeight.w600,
                        color: t.dim)),
                const SizedBox(width: 8),
                Flexible(
                  child: Text(_fmt(e.savedAt),
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(fontSize: 11, color: t.faint)),
                ),
              ]),
            ),
          ),
        ),
    ]);
  }
}
