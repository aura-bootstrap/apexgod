import 'package:flutter/material.dart';
import 'package:flutter_localizations/flutter_localizations.dart';

import 'config_def.dart';
import 'config_def_v3.dart';
import 'engine_bootstrap.dart';
import 'error_widget_capture.dart';
import 'pages/audit_page.dart';
import 'pages/cards_page.dart';
import 'pages/change_password_page.dart';
import 'pages/config_form_page.dart';
import 'pages/login_page.dart';
import 'pages/users_page.dart';
import 'pages/v3_publish_page.dart';
import 'pages/versions_page.dart';
import 'settings.dart';
import 'state.dart';
import 'theme.dart';
import 'window_frame.dart';
import 'widgets/theme_color_capsule.dart';
import 'widgets/top_toast.dart';

/// 应用版本号(侧栏展示;发版时与 pubspec version 同步)。
const kAppVersion = '3.5.0';

/// 管理版标识(三端统一命名:开发版/用户版/管理版)。
const kAppEdition = '管理版';

Future<void> main() async {
  WidgetsFlutterBinding.ensureInitialized();
  installErrorWidgetCapture();
  await initAdminWindow();
  final themeMode = await UiSettings.loadThemeMode();
  final themeColor = await UiSettings.loadThemeColor();
  final engine = AdminEngineBootstrap();
  try {
    await engine.start();
  } catch (error) {
    runApp(EngineUnavailableApp(
      message: error.toString(),
      onRetry: main,
      themeMode: themeMode,
      themeColor: themeColor,
    ));
    return;
  }
  final state = AdminState(baseUrl: engine.baseUrl, localToken: engine.token);
  runApp(AdminApp(
    state: state,
    initialThemeMode: themeMode,
    initialThemeColor: themeColor,
  ));
}

class EngineUnavailableApp extends StatelessWidget {
  final String message;
  final Future<void> Function() onRetry;
  final ThemeMode themeMode;
  final ThemeColor themeColor;
  const EngineUnavailableApp({
    super.key,
    required this.message,
    required this.onRetry,
    this.themeMode = ThemeMode.light,
    this.themeColor = ThemeColor.blue,
  });

  @override
  Widget build(BuildContext context) {
    return MaterialApp(
      debugShowCheckedModeBanner: false,
      theme: buildAppTheme(themeColor),
      darkTheme: buildAppDarkTheme(themeColor),
      themeMode: themeMode,
      home: Scaffold(
        body: Center(
          child: ConstrainedBox(
            constraints: const BoxConstraints(maxWidth: 520),
            child: Column(
              mainAxisSize: MainAxisSize.min,
              children: [
                const Icon(Icons.cloud_off, size: 48),
                const SizedBox(height: 20),
                Text('引擎未连接', style: Theme.of(context).textTheme.headlineSmall),
                const SizedBox(height: 12),
                Text(message, textAlign: TextAlign.center),
                const SizedBox(height: 24),
                FilledButton.icon(
                  onPressed: onRetry,
                  icon: const Icon(Icons.refresh),
                  label: const Text('重新连接'),
                ),
              ],
            ),
          ),
        ),
      ),
    );
  }
}

/// 应用外壳:据登录态三分支——已登录进主壳;启动还原中(booting)先显示 splash 再定去向(FR-10);
/// 否则登录页。会话恢复统一在此 initState 触发一次(不再由 AdminShell 触发,避免重复 resume)。
class AdminApp extends StatefulWidget {
  final AdminState state;
  final ThemeMode initialThemeMode;
  final ThemeColor initialThemeColor;
  const AdminApp({
    super.key,
    required this.state,
    this.initialThemeMode = ThemeMode.light,
    this.initialThemeColor = ThemeColor.blue,
  });

  @override
  State<AdminApp> createState() => _AdminAppState();
}

class _AdminAppState extends State<AdminApp> {
  AdminState get st => widget.state;
  late ThemeMode _themeMode;
  late ThemeColor _themeColor;

  @override
  void initState() {
    super.initState();
    _themeMode = widget.initialThemeMode;
    _themeColor = widget.initialThemeColor;
    // 启动恢复:有内存会话则 me() 校验;有记住令牌则 renew 换发新会话;401 自动回登录。
    // booting 期间显示 splash,收敛后再定去向(见 build 三分支)。
    st.resume().catchError((_) {});
  }

  void _cycleTheme() {
    final next = _themeMode == ThemeMode.dark ? ThemeMode.light : ThemeMode.dark;
    setState(() => _themeMode = next);
    UiSettings.saveThemeMode(next);
  }

  void _changeThemeColor(ThemeColor color) {
    if (_themeColor == color) return;
    setState(() => _themeColor = color);
    UiSettings.saveThemeColor(color);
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
      theme: buildAppTheme(_themeColor),
      darkTheme: buildAppDarkTheme(_themeColor),
      themeMode: _themeMode,
      home: AnimatedBuilder(
        animation: st,
        builder: (context, _) {
          final Widget page;
          if (st.loggedIn) {
            page = AdminShell(
              state: st,
              themeColor: _themeColor,
              onThemeColorChanged: _changeThemeColor,
              onCycleTheme: _cycleTheme,
            );
          } else if (st.booting) {
            page = const Scaffold(
              body: Center(child: CircularProgressIndicator()),
            );
          } else {
            page = LoginPage(state: st);
          }
          return AdminWindowFrame(child: page);
        },
      ),
    );
  }
}

/// 响应式骨架:≥900 固定侧栏,<900 AppBar+Drawer。
/// 导航按角色分流:root 拥有所有功能管理权(业务 + 账号管理);admin 只见业务;
/// 两者皆有「修改密码」与登出。配置项使用 V3 Store,提供表单自动保存。
class AdminShell extends StatefulWidget {
  final AdminState state;
  final ThemeColor themeColor;
  final ValueChanged<ThemeColor>? onThemeColorChanged;
  final VoidCallback? onCycleTheme;
  const AdminShell({
    super.key,
    required this.state,
    this.themeColor = ThemeColor.blue,
    this.onThemeColorChanged,
    this.onCycleTheme,
  });

  @override
  State<AdminShell> createState() => _AdminShellState();
}

class _AdminShellState extends State<AdminShell> {
  /// 当前导航 id(字符串;分组顺序 = 侧栏顺序,body 按 id 命中,design §4)。
  String _page = 'cards';
  String _configVersion = 'v3';
  int _brandTapCount = 0;

  AdminState get st => widget.state;

  @override
  void initState() {
    super.initState();
    // 参数状态机的 Toast 通道(冲突接管提示等,FR-5)。
    st.paramsV2.onToast = (m) {
      if (mounted) TopToast.show(context, m);
    };
    st.paramsV3.onToast = (m) {
      if (mounted) TopToast.show(context, m);
    };
    st.systemConfig.onToast = (m) {
      if (mounted) TopToast.show(context, m);
    };
  }

  @override
  void dispose() {
    st.paramsV2.onToast = null;
    st.paramsV3.onToast = null;
    st.systemConfig.onToast = null;
    super.dispose();
  }

  ConfigPage _cfgV2(String navId) =>
      configPages.firstWhere((p) => p.navId == navId);
  ConfigPage _cfgV3(String navId) =>
      configPagesV3.firstWhere((p) => p.navId == navId);

  List<_NavGroup> get _groups => [
    _NavGroup('workspace', '授权管理', [
      _NavItem('cards', Icons.key, '授权码', () => CardsPage(state: st)),
      _NavItem('audit', Icons.receipt_long, '审计', () => AuditPage(state: st)),
      if (st.isRoot)
        _NavItem('users', Icons.people_alt, '账号管理', () => UsersPage(state: st)),
      _NavItem(
        'password',
        Icons.password,
        '修改密码',
        () => ChangePasswordPage(state: st),
      ),
    ]),
    if (_configVersion == 'v3')
      _NavGroup('system-config', '系统配置', [
        _NavItem(
          'v3:models',
          Icons.smart_toy_outlined,
          '模型配置',
          () => ConfigFormPage(
            key: const ValueKey('v3:models'),
            store: st.systemConfig,
            page: _cfgV3('v3:models'),
            disabledRule: v3FieldDisabled,
          ),
        ),
      ]),
    if (_configVersion == 'v2')
      _NavGroup('user-config', '用户配置', [
        _NavItem(
          'v2:master',
          Icons.link,
          '母版',
          () => ConfigFormPage(
            key: const ValueKey('v2:master'),
            store: st.paramsV2,
            page: _cfgV2('master'),
            disabledRule: fieldDisabled,
          ),
        ),
        _NavItem(
          'v2:clip',
          Icons.content_cut,
          '裁剪',
          () => ConfigFormPage(
            key: const ValueKey('v2:clip'),
            store: st.paramsV2,
            page: _cfgV2('clip'),
            disabledRule: fieldDisabled,
          ),
        ),
        _NavItem(
          'v2:dedup',
          Icons.tune,
          '去重',
          () => ConfigFormPage(
            key: const ValueKey('v2:dedup'),
            store: st.paramsV2,
            page: _cfgV2('dedup'),
            disabledRule: fieldDisabled,
          ),
        ),
        _NavItem(
          'v2:overlay',
          Icons.palette_outlined,
          '蒙版',
          () => ConfigFormPage(
            key: const ValueKey('v2:overlay'),
            store: st.paramsV2,
            page: _cfgV2('overlay'),
            disabledRule: fieldDisabled,
          ),
        ),
        _NavItem(
          'v2:encoding',
          Icons.memory,
          '编码',
          () => ConfigFormPage(
            key: const ValueKey('v2:encoding'),
            store: st.paramsV2,
            page: _cfgV2('encoding'),
            disabledRule: fieldDisabled,
          ),
        ),
        _NavItem(
          'v2:spec',
          Icons.straighten,
          '规格',
          () => ConfigFormPage(
            key: const ValueKey('v2:spec'),
            store: st.paramsV2,
            page: _cfgV2('spec'),
            disabledRule: fieldDisabled,
          ),
        ),
        _NavItem(
          'v2:concurrency',
          Icons.account_tree_outlined,
          '并发',
          () => ConfigFormPage(
            key: const ValueKey('v2:concurrency'),
            store: st.paramsV2,
            page: _cfgV2('concurrency'),
            disabledRule: fieldDisabled,
          ),
        ),
        _NavItem(
          'v2:versions',
          Icons.history,
          '版本管理',
          () => VersionsPage(
            key: const ValueKey('v2:versions'),
            state: st,
            store: st.paramsV2,
          ),
        ),
      ])
    else
      _NavGroup('user-config', '用户配置', [
        _NavItem(
          'v3:templates',
          Icons.article_outlined,
          '模板管理',
          () => V3PublishPage(
            key: const ValueKey('v3:templates'),
            state: st,
            store: st.paramsV3,
            section: V3PublishSection.templates,
          ),
        ),
        _NavItem(
          'v3:generation',
          Icons.tune,
          '生成配置',
          () => V3PublishPage(
            key: const ValueKey('v3:generation'),
            state: st,
            store: st.paramsV3,
            section: V3PublishSection.generation,
          ),
        ),
        _NavItem(
          'v3:versions',
          Icons.history,
          '版本管理',
          () => VersionsPage(
            key: const ValueKey('v3:versions'),
            state: st,
            store: st.paramsV3,
          ),
        ),
      ]),
  ];

  void _onBrandTap() {
    _brandTapCount++;
    if (_brandTapCount < 5) return;
    _brandTapCount = 0;
    _showConfigVersionDialog();
  }

  void _showConfigVersionDialog() {
    showDialog<void>(
      context: context,
      barrierDismissible: false,
      builder: (dialogContext) => StatefulBuilder(
        builder: (context, setDialogState) {
          final t = context.tokens;
          return AlertDialog(
            key: const Key('config-version-dialog'),
            title: const Text('切换配置版本'),
            content: SizedBox(
              width: 420,
              child: Row(
                children: [
                  for (final version in const ['v2', 'v3']) ...[
                    if (version == 'v3') const SizedBox(width: 12),
                    Expanded(
                      child: SizedBox(
                        height: 112,
                        child: Material(
                          color: _configVersion == version
                              ? t.primarySoft
                              : t.surface,
                          shape: RoundedRectangleBorder(
                            borderRadius: BorderRadius.circular(12),
                            side: BorderSide(
                              color: _configVersion == version
                                  ? t.primary
                                  : t.border,
                              width: _configVersion == version ? 1.5 : 1,
                            ),
                          ),
                          child: InkWell(
                            key: Key('config-version-$version'),
                            borderRadius: BorderRadius.circular(12),
                            onTap: () {
                              setDialogState(() {});
                              setState(() {
                                _configVersion = version;
                                _page = version == 'v2'
                                    ? 'v2:master'
                                    : 'v3:templates';
                              });
                            },
                            child: Padding(
                              padding: const EdgeInsets.all(16),
                              child: Column(
                                crossAxisAlignment: CrossAxisAlignment.start,
                                children: [
                                  Row(
                                    mainAxisAlignment:
                                        MainAxisAlignment.spaceBetween,
                                    children: [
                                      Text(
                                        version.toUpperCase(),
                                        style: TextStyle(
                                          fontSize: 22,
                                          fontWeight: FontWeight.w800,
                                          color: _configVersion == version
                                              ? t.primaryInk
                                              : t.ink,
                                        ),
                                      ),
                                      Icon(
                                        _configVersion == version
                                            ? Icons.check_circle
                                            : Icons.circle_outlined,
                                        size: 20,
                                        color: _configVersion == version
                                            ? t.primary
                                            : t.faint,
                                      ),
                                    ],
                                  ),
                                  const SizedBox(height: 12),
                                  Text(
                                    _configVersion == version
                                        ? '当前使用'
                                        : '点击切换',
                                    style: TextStyle(
                                      fontSize: 12,
                                      color: t.dim,
                                    ),
                                  ),
                                ],
                              ),
                            ),
                          ),
                        ),
                      ),
                    ),
                  ],
                ],
              ),
            ),
            actions: [
              TextButton(
                key: const Key('config-version-dialog-close'),
                onPressed: () => Navigator.pop(dialogContext),
                child: const Text('关闭'),
              ),
            ],
          );
        },
      ),
    );
  }

  void _onNav(String id) {
    setState(() => _page = id);
    // 窄屏从 Drawer 选择后收起抽屉。
    if (MediaQuery.of(context).size.width < 900 && Navigator.canPop(context)) {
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
          title: Text(
            cur.label,
            style: const TextStyle(fontSize: 15, fontWeight: FontWeight.w700),
          ),
          actions: [
            IconButton(
              icon: const Icon(Icons.logout, size: 18),
              tooltip: '退出登录',
              onPressed: st.logout,
            ),
          ],
        ),
        // 10+ 导航项底栏不可用,窄屏可达性由 Drawer 保证(design §4)
        drawer: Drawer(
          width: 236,
          child: SafeArea(child: _sidebar(t, groups, cur.id)),
        ),
        body: body,
        bottomNavigationBar: _StatusBar(
          configVersion: _configVersion,
          onVersionTap: _showConfigVersionDialog,
          themeColor: widget.themeColor,
          onThemeColorChanged: widget.onThemeColorChanged,
          onCycleTheme: widget.onCycleTheme ?? () {},
        ),
      );
    }
    return Scaffold(
      body: Row(
        children: [
          _sidebar(t, groups, cur.id),
          Expanded(child: body),
        ],
      ),
      bottomNavigationBar: _StatusBar(
        configVersion: _configVersion,
        onVersionTap: _showConfigVersionDialog,
        themeColor: widget.themeColor,
        onThemeColorChanged: widget.onThemeColorChanged,
        onCycleTheme: widget.onCycleTheme ?? () {},
      ),
    );
  }

  Widget _sidebar(AppTokens t, List<_NavGroup> groups, String currentId) {
    return Container(
      width: 236,
      decoration: BoxDecoration(
        color: t.surface,
        border: Border(right: BorderSide(color: t.border)),
      ),
      padding: const EdgeInsets.fromLTRB(12, 18, 12, 14),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          GestureDetector(
            key: const Key('brand-version-switch'),
            behavior: HitTestBehavior.opaque,
            onTap: _onBrandTap,
            child: Padding(
              padding: const EdgeInsets.fromLTRB(10, 2, 10, 16),
              child: Row(
                children: [
                  ClipRRect(
                    borderRadius: BorderRadius.circular(10),
                    child: Image.asset(
                      'assets/logo.png',
                      width: 36,
                      height: 36,
                      errorBuilder: (context, error, stackTrace) => Icon(
                        Icons.admin_panel_settings,
                        size: 36,
                        color: t.primary,
                      ),
                    ),
                  ),
                  const SizedBox(width: 11),
                  Expanded(
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Text(
                          '峰神引擎',
                          overflow: TextOverflow.ellipsis,
                          style: TextStyle(
                            fontSize: 15,
                            fontWeight: FontWeight.w700,
                            color: t.ink,
                          ),
                        ),
                        Text(
                          '切片生成器 $kAppEdition v$kAppVersion',
                          overflow: TextOverflow.ellipsis,
                          style: TextStyle(fontSize: 11, color: t.faint),
                        ),
                      ],
                    ),
                  ),
                ],
              ),
            ),
          ),
          Expanded(
            child: ListView(
              padding: EdgeInsets.zero,
              children: [
                for (final g in groups) ...[
                  if (g.section.isNotEmpty)
                    _SectionLabel(
                      g.section,
                      key: Key('nav-group-${g.id}'),
                    ),
                  for (final it in g.items)
                    _navItem(t, it, currentId == it.id),
                  const SizedBox(height: 10),
                ],
              ],
            ),
          ),
          SizedBox(
            width: double.infinity,
            child: OutlinedButton(
              key: const Key('admin-logout-button'),
              onPressed: st.logout,
              child: const Text('退出登录'),
            ),
          ),
        ],
      ),
    );
  }

  Widget _navItem(AppTokens t, _NavItem item, bool on) {
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 1),
      child: InkWell(
        key: Key('nav-item-${item.id}'),
        borderRadius: BorderRadius.circular(8),
        onTap: () => _onNav(item.id),
        child: Container(
          padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 10),
          decoration: BoxDecoration(
            color: on ? t.primarySoft : Colors.transparent,
            borderRadius: BorderRadius.circular(8),
            // 与 V2 侧栏同构:圆角容器仅描左边框,左缘自然收成弧线
            border: on
                ? Border(left: BorderSide(color: t.primary, width: 3))
                : null,
          ),
          child: Row(
            children: [
              Icon(item.icon,
                  size: 17, color: on ? t.primaryInk : t.faint),
              const SizedBox(width: 11),
              Text(
                item.label,
                style: TextStyle(
                  fontSize: 13.5,
                  fontWeight: on ? FontWeight.w600 : FontWeight.w500,
                  color: on ? t.primaryInk : t.dim,
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }
}

class _StatusBar extends StatelessWidget {
  final String configVersion;
  final VoidCallback onVersionTap;
  final ThemeColor themeColor;
  final ValueChanged<ThemeColor>? onThemeColorChanged;
  final VoidCallback onCycleTheme;
  const _StatusBar({
    required this.configVersion,
    required this.onVersionTap,
    this.themeColor = ThemeColor.blue,
    this.onThemeColorChanged,
    required this.onCycleTheme,
  });

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Container(
      key: const Key('admin-status-bar'),
      height: 34,
      decoration: BoxDecoration(
        color: t.surface,
        border: Border(top: BorderSide(color: t.border)),
      ),
      padding: const EdgeInsets.symmetric(horizontal: 20),
      child: Row(
        children: [
          _usageBadge('CPU 0%', 0, t),
          const SizedBox(width: 5),
          _usageBadge('GPU 0%', 0, t),
          const SizedBox(width: 5),
          _usageBadge('MEM 0%', 0, t),
          const Spacer(),
          ThemeColorCapsule(
            currentColor: themeColor,
            onColorChanged: onThemeColorChanged ?? (_) {},
            onCycleTheme: onCycleTheme,
          ),
          const SizedBox(width: 8),
          Material(
            key: const Key('status-version-capsule'),
            color: t.primarySoft.withValues(alpha: .45),
            shape: const StadiumBorder(),
            clipBehavior: Clip.antiAlias,
            child: InkWell(
              key: const Key('status-version-switch'),
              onTap: onVersionTap,
              customBorder: const StadiumBorder(),
              hoverColor: t.primarySoft.withValues(alpha: .65),
              child: SizedBox(
                height: 26,
                child: Padding(
                  padding: const EdgeInsets.only(left: 8, right: 7),
                  child: Row(
                    mainAxisSize: MainAxisSize.min,
                    children: [
                      Container(
                        key: const Key('status-version-badge'),
                        padding: const EdgeInsets.symmetric(
                          horizontal: 7,
                          vertical: 4,
                        ),
                        decoration: BoxDecoration(
                          color: t.primary,
                          borderRadius: BorderRadius.circular(99),
                        ),
                        child: Text(
                          configVersion.toUpperCase(),
                          style: TextStyle(
                            fontSize: 10,
                            fontFamily: AppConst.fontMono,
                            fontWeight: FontWeight.w800,
                            height: 1,
                            color: t.surface,
                          ),
                        ),
                      ),
                      const SizedBox(width: 7),
                      Text(
                        '产品版本',
                        style: TextStyle(
                          fontSize: 11.5,
                          fontWeight: FontWeight.w500,
                          color: t.primaryInk,
                        ),
                      ),
                      const SizedBox(width: 7),
                      Icon(
                        Icons.repeat,
                        size: 13,
                        color: t.faint,
                      ),
                    ],
                  ),
                ),
              ),
            ),
          ),
        ],
      ),
    );
  }
}

Color usageBadgeColor(double value) {
  final ratio = value.clamp(0, 100).toDouble() / 100;
  return HSVColor.fromAHSV(1, 240 * (1 - ratio), 0.72, 0.92).toColor();
}

Widget _usageBadge(String label, double value, AppTokens t) {
  final background = usageBadgeColor(value);
  final foreground =
      ThemeData.estimateBrightnessForColor(background) == Brightness.dark
      ? t.surface
      : t.ink;
  final style = TextStyle(
    fontSize: 10,
    fontWeight: FontWeight.w700,
    color: foreground,
    fontFeatures: const [FontFeature.tabularFigures()],
  );
  final prefix = label.split(' ').first;
  final probe = '$prefix 99%';
  return Container(
    padding: const EdgeInsets.symmetric(horizontal: 7, vertical: 2),
    decoration: BoxDecoration(
      color: background,
      borderRadius: BorderRadius.circular(99),
      border: Border.all(color: Color.lerp(background, t.ink, 0.18)!),
    ),
    child: Stack(
      alignment: Alignment.center,
      children: [
        ExcludeSemantics(
          child: Opacity(opacity: 0, child: Text(probe, style: style)),
        ),
        Text(label, style: style),
      ],
    ),
  );
}

class _NavGroup {
  final String id;
  final String section;
  final List<_NavItem> items;
  const _NavGroup(this.id, this.section, this.items);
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
  const _SectionLabel(this.text, {super.key});

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Padding(
      padding: const EdgeInsets.fromLTRB(12, 14, 12, 8),
      child: Row(
        children: [
          Container(
            width: 3,
            height: 13,
            decoration: BoxDecoration(
              color: t.primary,
              borderRadius: BorderRadius.circular(2),
            ),
          ),
          const SizedBox(width: 7),
          Text(
            text,
            style: TextStyle(
              fontSize: 12.5,
              fontWeight: FontWeight.w700,
              letterSpacing: 1.5,
              color: t.ink,
            ),
          ),
          const SizedBox(width: 10),
          Expanded(child: Container(height: 1, color: t.border)),
        ],
      ),
    );
  }
}
