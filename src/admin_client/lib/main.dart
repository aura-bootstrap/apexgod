import 'package:flutter/material.dart';

import 'pages/audit_page.dart';
import 'pages/cards_page.dart';
import 'pages/change_password_page.dart';
import 'pages/login_page.dart';
import 'pages/params_page.dart';
import 'pages/users_page.dart';
import 'state.dart';
import 'theme.dart';

Future<void> main() async {
  WidgetsFlutterBinding.ensureInitialized();
  final state = AdminState();
  runApp(AdminApp(state: state));
}

class AdminApp extends StatelessWidget {
  final AdminState state;
  const AdminApp({super.key, required this.state});

  @override
  Widget build(BuildContext context) {
    return MaterialApp(
      title: '峰神授权码管理',
      debugShowCheckedModeBanner: false,
      theme: buildAppTheme(),
      darkTheme: buildAppDarkTheme(),
      home: AnimatedBuilder(
        animation: state,
        builder: (context, _) =>
            state.loggedIn ? AdminShell(state: state) : LoginPage(state: state),
      ),
    );
  }
}

/// 响应式骨架:≥900 侧栏双栏,<900 底栏(需求 14.4)。
/// 导航按角色分流:root 拥有所有功能管理权(业务三段 + 账号管理);admin 只见业务三段;
/// 两者皆有「修改密码」与登出。
class AdminShell extends StatefulWidget {
  final AdminState state;
  const AdminShell({super.key, required this.state});

  @override
  State<AdminShell> createState() => _AdminShellState();
}

class _AdminShellState extends State<AdminShell> {
  int _nav = 0;

  AdminState get st => widget.state;

  @override
  void initState() {
    super.initState();
    // 会话恢复(web 刷新后):me() 验令牌 + 刷新角色;401 自动回登录
    st.resume().catchError((_) {});
  }

  /// 角色分流导航项(icon/label/页面构造)。
  /// root=业务三段 + 账号管理(全功能);admin=业务三段;均含修改密码。
  List<({IconData icon, String label, Widget Function() build})> get _dests {
    final business = [
      (icon: Icons.key, label: '授权码', build: () => CardsPage(state: st)),
      (icon: Icons.tune, label: '参数', build: () => ParamsPage(state: st)),
      (
        icon: Icons.receipt_long,
        label: '审计',
        build: () => AuditPage(state: st)
      ),
    ];
    final account = (
      icon: Icons.people_alt,
      label: '账号管理',
      build: () => UsersPage(state: st)
    );
    final password = (
      icon: Icons.password,
      label: '修改密码',
      build: () => ChangePasswordPage(state: st)
    );
    if (st.isRoot) return [...business, account, password];
    return [...business, password];
  }

  String get _roleLabel => st.isRoot ? '超级管理员' : '管理员';

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final wide = MediaQuery.of(context).size.width >= 900;
    final dests = _dests;
    // 角色可能在 resume() 后变化;越界回落到首项,保证 body 与高亮一致。
    final cur = _nav < 0 ? 0 : (_nav >= dests.length ? dests.length - 1 : _nav);
    final body = SafeArea(child: dests[cur].build());
    if (!wide) {
      return Scaffold(
        appBar: AppBar(
          title: const Text('峰神授权码管理',
              style: TextStyle(fontSize: 15, fontWeight: FontWeight.w700)),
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
        body: body,
        bottomNavigationBar: NavigationBar(
          selectedIndex: cur,
          onDestinationSelected: (i) => setState(() => _nav = i),
          destinations: [
            for (final d in dests)
              NavigationDestination(icon: Icon(d.icon), label: d.label),
          ],
        ),
      );
    }
    return Scaffold(
      body: Row(children: [
        Container(
          width: 216,
          decoration: BoxDecoration(
            color: t.surface,
            border: Border(right: BorderSide(color: t.border)),
          ),
          child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
            Padding(
              padding: const EdgeInsets.fromLTRB(18, 20, 18, 6),
              child: Row(children: [
                ClipRRect(
                  borderRadius: BorderRadius.circular(5),
                  child: Image.asset('assets/logo.png', width: 20, height: 20,
                      errorBuilder: (context, error, stackTrace) => Icon(
                          Icons.admin_panel_settings, size: 20, color: t.primary)),
                ),
                const SizedBox(width: 8),
                Text('峰神授权码管理',
                    style: TextStyle(
                        fontSize: 15, fontWeight: FontWeight.w700, color: t.ink)),
              ]),
            ),
            Padding(
              padding: const EdgeInsets.fromLTRB(18, 0, 18, 12),
              child: Text('${st.username} · $_roleLabel',
                  style: TextStyle(fontSize: 11.5, color: t.faint)),
            ),
            for (var i = 0; i < dests.length; i++)
              _navItem(t, i, cur, dests[i].icon, dests[i].label),
            const Spacer(),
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

  Widget _navItem(AppTokens t, int i, int cur, IconData icon, String label) {
    final on = cur == i;
    return Padding(
      padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 2),
      child: InkWell(
        borderRadius: BorderRadius.circular(8),
        onTap: () => setState(() => _nav = i),
        child: Container(
          padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 10),
          decoration: BoxDecoration(
            color: on ? t.primarySoft : Colors.transparent,
            borderRadius: BorderRadius.circular(8),
          ),
          child: Row(children: [
            Icon(icon, size: 17, color: on ? t.primaryInk : t.dim),
            const SizedBox(width: 10),
            Text(label,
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
