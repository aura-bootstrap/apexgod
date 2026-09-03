import 'package:flutter/material.dart';

import 'pages/audit_page.dart';
import 'pages/cards_page.dart';
import 'pages/login_page.dart';
import 'pages/params_page.dart';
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
      title: '峰神卡密管理',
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
class AdminShell extends StatefulWidget {
  final AdminState state;
  const AdminShell({super.key, required this.state});

  @override
  State<AdminShell> createState() => _AdminShellState();
}

class _AdminShellState extends State<AdminShell> {
  int _nav = 0;

  static const _dests = [
    (Icons.key, '卡密'),
    (Icons.tune, '参数'),
    (Icons.receipt_long, '审计'),
  ];

  AdminState get st => widget.state;

  @override
  void initState() {
    super.initState();
    // 会话恢复(web 刷新后):验证口令并拉项目清单;401 自动回登录
    st.resume().catchError((_) {});
  }

  Widget get _page => switch (_nav) {
        1 => ParamsPage(state: st),
        2 => AuditPage(state: st),
        _ => CardsPage(state: st),
      };

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final wide = MediaQuery.of(context).size.width >= 900;
    final body = SafeArea(child: _page);
    if (!wide) {
      return Scaffold(
        body: body,
        bottomNavigationBar: NavigationBar(
          selectedIndex: _nav,
          onDestinationSelected: (i) => setState(() => _nav = i),
          destinations: [
            for (final d in _dests)
              NavigationDestination(icon: Icon(d.$1), label: d.$2),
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
              padding: const EdgeInsets.fromLTRB(18, 20, 18, 14),
              child: Row(children: [
                Icon(Icons.admin_panel_settings, size: 20, color: t.primary),
                const SizedBox(width: 8),
                Text('峰神卡密管理',
                    style: TextStyle(
                        fontSize: 15, fontWeight: FontWeight.w700, color: t.ink)),
              ]),
            ),
            for (var i = 0; i < _dests.length; i++)
              _navItem(t, i, _dests[i].$1, _dests[i].$2),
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

  Widget _navItem(AppTokens t, int i, IconData icon, String label) {
    final on = _nav == i;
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
