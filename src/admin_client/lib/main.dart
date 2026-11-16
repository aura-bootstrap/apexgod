import 'package:flutter/material.dart';
import 'package:flutter_localizations/flutter_localizations.dart';

import 'config_def.dart';
import 'deps_check.dart';
import 'engine_bootstrap.dart';
import 'error_widget_capture.dart';
import 'model_center.dart';
import 'pages/audit_page.dart';
import 'pages/cards_page.dart';
import 'pages/change_password_page.dart';
import 'pages/config_form_page.dart';
import 'pages/highlight_config_page.dart';
import 'pages/login_page.dart';
import 'pages/users_page.dart';
import 'pages/v3_publish_page.dart';
import 'pages/versions_page.dart';
import 'settings.dart';
import 'state.dart';
import 'theme.dart';
import 'window_frame.dart';
import 'widgets/deps_check_capsule.dart';
import 'widgets/theme_color_capsule.dart';
import 'widgets/themed_logo.dart';
import 'widgets/top_toast.dart';
import 'widgets/work_mode_capsule.dart';
import 'work_mode.dart';

/// 应用版本号(侧栏展示;发版时与 pubspec version 同步)。
const kAppVersion = '3.13.0';

/// 管理版标识(三端统一命名:开发版/用户版/管理版)。
const kAppEdition = '管理版';
const kAppDisplayName = '峰神引擎-挂载生成器($kAppEdition) v$kAppVersion';

Future<void> main() async {
  WidgetsFlutterBinding.ensureInitialized();
  installErrorWidgetCapture();
  await initAdminWindow(title: kAppDisplayName);
  final themeColor = await UiSettings.loadThemeColor();
  final engine = AdminEngineBootstrap();
  try {
    await engine.start();
  } catch (error) {
    runApp(EngineUnavailableApp(
      message: error.toString(),
      onRetry: main,
      themeColor: themeColor,
    ));
    return;
  }
  final state = AdminState(baseUrl: engine.baseUrl, localToken: engine.token);
  runApp(AdminApp(
    state: state,
    initialThemeColor: themeColor,
  ));
}

class EngineUnavailableApp extends StatelessWidget {
  final String message;
  final Future<void> Function() onRetry;
  final ThemeColor themeColor;
  const EngineUnavailableApp({
    super.key,
    required this.message,
    required this.onRetry,
    this.themeColor = ThemeColor.green,
  });

  @override
  Widget build(BuildContext context) {
    return MaterialApp(
      title: kAppDisplayName,
      debugShowCheckedModeBanner: false,
      theme: buildAppTheme(themeColor),
      themeMode: ThemeMode.light,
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
  final ThemeColor initialThemeColor;
  const AdminApp({
    super.key,
    required this.state,
    this.initialThemeColor = ThemeColor.blue,
  });

  @override
  State<AdminApp> createState() => _AdminAppState();
}

class _AdminAppState extends State<AdminApp> {
  AdminState get st => widget.state;
  late ThemeColor _themeColor;

  @override
  void initState() {
    super.initState();
    _themeColor = widget.initialThemeColor;
    // 启动恢复:有内存会话则 me() 校验;有记住令牌则 renew 换发新会话;401 自动回登录。
    // booting 期间显示 splash,收敛后再定去向(见 build 三分支)。
    st.resume().catchError((_) {});
  }

  void _changeThemeColor(ThemeColor color) {
    if (_themeColor == color) return;
    setState(() => _themeColor = color);
    UiSettings.saveThemeColor(color);
  }

  @override
  Widget build(BuildContext context) {
    return MaterialApp(
      title: kAppDisplayName,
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
      themeMode: ThemeMode.light,
      home: AnimatedBuilder(
        animation: st,
        builder: (context, _) {
          final Widget page;
          if (st.loggedIn) {
            page = AdminShell(
              state: st,
              themeColor: _themeColor,
              onThemeColorChanged: _changeThemeColor,
            );
          } else if (st.booting) {
            page = const Scaffold(
              body: Center(child: CircularProgressIndicator()),
            );
          } else {
            page = LoginPage(state: st);
          }
          return AdminWindowFrame(
            versionLabel: '$kAppEdition v$kAppVersion',
            child: page,
          );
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
  final DepsCheckHandler? onCheckDeps;
  /// 首启配置版本:v2=切片模式(缺省),v3=生成模式(仅经品牌区五击进入)。
  final String initialConfigVersion;
  const AdminShell({
    super.key,
    required this.state,
    this.themeColor = ThemeColor.green,
    this.onThemeColorChanged,
    this.onCheckDeps,
    this.initialConfigVersion = 'v2',
  });

  @override
  State<AdminShell> createState() => _AdminShellState();
}

class _AdminShellState extends State<AdminShell> {
  /// 当前导航 id(字符串;分组顺序 = 侧栏顺序,body 按 id 命中,design §4)。
  String _page = 'cards';
  /// 授权码详情「查看全部审计记录」带入的授权码;手动进入审计页时清空。
  String _auditKey = '';
  late String _configVersion;
  int _brandTapCount = 0;

  AdminState get st => widget.state;
  WorkMode get _workMode =>
      _configVersion == 'v2' ? WorkMode.traditional : WorkMode.ai;

  Future<String?> _switchWorkMode(WorkMode target) async {
    setState(() {
      _configVersion = target == WorkMode.traditional ? 'v2' : 'v3';
      _page = target == WorkMode.traditional ? 'v2:master' : 'v3:templates';
    });
    return null;
  }

  @override
  void initState() {
    super.initState();
    _configVersion = widget.initialConfigVersion;
    st.startUsagePolling();
    // 参数状态机的 Toast 通道(冲突接管提示等,FR-5)。
    st.paramsV2.onToast = (m) {
      if (mounted) TopToast.show(context, m);
    };
    st.paramsV3.onToast = (m) {
      if (mounted) TopToast.show(context, m);
    };
    st.paramsV2.onErrorToast = (m) {
      if (mounted) TopToast.show(context, m, error: true);
    };
    st.paramsV3.onErrorToast = (m) {
      if (mounted) TopToast.show(context, m, error: true);
    };
  }

  @override
  void dispose() {
    st.stopUsagePolling();
    st.paramsV2.onToast = null;
    st.paramsV3.onToast = null;
    st.paramsV2.onErrorToast = null;
    st.paramsV3.onErrorToast = null;
    super.dispose();
  }

  ConfigPage _cfgV2(String navId) =>
      configPages.firstWhere((p) => p.navId == navId);

  List<_NavGroup> get _groups => [
    _NavGroup('workspace', '授权管理', [
      _NavItem('cards', Icons.key, '授权码', () => CardsPage(state: st, onOpenAudit: _openAudit)),
      _NavItem(
        'audit',
        Icons.receipt_long,
        '审计',
        () => AuditPage(
          key: ValueKey('audit:$_auditKey'),
          state: st,
          initialKey: _auditKey,
        ),
      ),
      if (st.isRoot)
        _NavItem('users', Icons.people_alt, '账号管理', () => UsersPage(state: st)),
      _NavItem(
        'password',
        Icons.password,
        '修改密码',
        () => ChangePasswordPage(state: st),
      ),
    ]),
    if (_configVersion == 'v2')
      _NavGroup('user-config', '用户配置', [
        _NavItem(
          'v2:master',
          Icons.link,
          '前段',
          () => ConfigFormPage(
            key: const ValueKey('v2:master'),
            store: st.paramsV2,
            page: _cfgV2('master'),
            disabledRule: fieldDisabled,
          ),
        ),
        _NavItem(
          'v2:highlight',
          Icons.auto_awesome,
          '高光',
          () => HighlightConfigPage(
            key: const ValueKey('v2:highlight'),
            store: st.paramsV2,
          ),
        ),
        _NavItem(
          'v2:clip',
          Icons.content_cut,
          '剪辑',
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

  void _openAudit(String cardKey) {
    setState(() {
      _auditKey = cardKey;
      _page = 'audit';
    });
  }

  void _onNav(String id) {
    setState(() {
      _page = id;
      // 手动进入审计页一律从空白查询开始,不复用详情带入的授权码
      if (id == 'audit') _auditKey = '';
    });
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
          currentMode: _workMode,
          cpuUsage: st.cpuUsage,
          gpuUsage: st.gpuUsage,
          memUsage: st.memUsage,
          onSwitchWorkMode: _switchWorkMode,
          onCheckDeps: widget.onCheckDeps ?? st.checkDeps,
          themeColor: widget.themeColor,
          onThemeColorChanged: widget.onThemeColorChanged,
          onOpenModelCenter: () async {
            try {
              await openModelCenterViaEngine(st.api.openModelCenter);
            } catch (e) {
              if (context.mounted) TopToast.show(context, '打开模型中心失败：$e', error: true);
            }
          },
          onManageLicense: () {
            Navigator.of(context).pop();
            _onNav(st.isRoot ? 'users' : 'password');
          },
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
        currentMode: _workMode,
        cpuUsage: st.cpuUsage,
        gpuUsage: st.gpuUsage,
        memUsage: st.memUsage,
        onSwitchWorkMode: _switchWorkMode,
        onCheckDeps: widget.onCheckDeps ?? st.checkDeps,
        themeColor: widget.themeColor,
        onThemeColorChanged: widget.onThemeColorChanged,
        onOpenModelCenter: () async {
          try {
            await openModelCenterViaEngine(st.api.openModelCenter);
          } catch (e) {
            if (context.mounted) TopToast.show(context, '打开模型中心失败：$e', error: true);
          }
        },
        onManageLicense: () {
          Navigator.of(context).pop();
          _onNav(st.isRoot ? 'users' : 'password');
        },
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
                    child: ThemedLogo(
                      size: 36,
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
                          '挂载生成器',
                          overflow: TextOverflow.ellipsis,
                          style: TextStyle(
                            fontSize: 20,
                            fontWeight: FontWeight.w700,
                            letterSpacing: 0.2,
                            color: t.ink,
                          ),
                        ),
                        Text(
                          '$kAppEdition v$kAppVersion',
                          overflow: TextOverflow.ellipsis,
                          style: TextStyle(
                            fontSize: 13,
                            fontWeight: FontWeight.w400,
                            letterSpacing: 0.2,
                            color: t.dim,
                          ),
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
  final WorkMode currentMode;
  final WorkModeSwitchHandler onSwitchWorkMode;
  final DepsCheckHandler onCheckDeps;
  final ThemeColor themeColor;
  final ValueChanged<ThemeColor>? onThemeColorChanged;
  final Future<void> Function()? onOpenModelCenter;
  final VoidCallback? onManageLicense;
  final double cpuUsage;
  final double gpuUsage;
  final double memUsage;
  const _StatusBar({
    required this.currentMode,
    required this.onSwitchWorkMode,
    required this.onCheckDeps,
    this.themeColor = ThemeColor.green,
    this.onThemeColorChanged,
    this.onOpenModelCenter,
    this.onManageLicense,
    this.cpuUsage = 0,
    this.gpuUsage = 0,
    this.memUsage = 0,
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
      padding: const EdgeInsets.only(left: 8, right: 20),
      child: Row(
        children: [
          _usageBadge('CPU ${cpuUsage.round()}%', cpuUsage, t),
          const SizedBox(width: 5),
          _usageBadge('GPU ${gpuUsage.round()}%', gpuUsage, t),
          const SizedBox(width: 5),
          _usageBadge('MEM ${memUsage.round()}%', memUsage, t),
          const Spacer(),
          ThemeColorCapsule(
            currentColor: themeColor,
            onColorChanged: onThemeColorChanged ?? (_) {},
          ),
          const SizedBox(width: 8),
          DepsCheckCapsule(
            currentMode: currentMode,
            onCheckDeps: onCheckDeps,
            onOpenModelCenter: onOpenModelCenter,
            onManageLicense: onManageLicense,
          ),
          const SizedBox(width: 8),
          WorkModeCapsule(
            currentMode: currentMode,
            onSwitch: onSwitchWorkMode,
          ),
        ],
      ),
    );
  }
}

Color usageBadgeColor(double value) {
  final v = value.clamp(0, 100).toDouble();
  const blue = Color(0xFF3B82F6);
  const yellow = Color(0xFFFACC15);
  const red = Color(0xFFEF4444);
  if (v < 50) return blue;
  if (v <= 85) return Color.lerp(yellow, red, (v - 50) / 35)!;
  return red;
}

/// 水银温度计监控(设计方案9):球泡+汞柱,柱长=百分比;
/// 固定蓝→黄→红(与主题无关):<50% 蓝,50% 起黄→红,85%+ 红,>=85% 柱末端冒泡。
class _UsageBadge extends StatefulWidget {
  final String label;
  final double value;
  final AppTokens t;
  const _UsageBadge(this.label, this.value, this.t);

  @override
  State<_UsageBadge> createState() => _UsageBadgeState();
}

class _UsageBadgeState extends State<_UsageBadge>
    with SingleTickerProviderStateMixin {
  late final AnimationController _bubble;

  @override
  void initState() {
    super.initState();
    _bubble = AnimationController(
      vsync: this,
      duration: const Duration(milliseconds: 800),
    );
    if (widget.value >= 85) _bubble.repeat();
  }

  @override
  void didUpdateWidget(_UsageBadge oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (widget.value >= 85 && !_bubble.isAnimating) {
      _bubble.repeat();
    } else if (widget.value < 85 && _bubble.isAnimating) {
      _bubble.stop();
    }
  }

  @override
  void dispose() {
    _bubble.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final t = widget.t;
    final prefix = widget.label.split(' ').first;
    final percent = widget.label.substring(prefix.length + 1);
    // 等宽数字+隐藏两位数占位串:个位→两位数切换宽度不变,状态栏不抖动。
    final labelStyle = TextStyle(
      fontSize: 10,
      fontWeight: FontWeight.w700,
      color: t.ink,
      fontFeatures: const [FontFeature.tabularFigures()],
    );
    final valueStyle = labelStyle.copyWith(fontWeight: FontWeight.w800);
    return TweenAnimationBuilder<double>(
      tween: Tween(end: widget.value.clamp(0, 100).toDouble()),
      duration: const Duration(milliseconds: 900),
      curve: Curves.easeOut,
      builder: (context, v, _) {
        final load = usageBadgeColor(v);
        final valueInk = Color.lerp(load, t.ink, 0.28)!;
        return Row(
          key: ValueKey('usage-$prefix'),
          mainAxisSize: MainAxisSize.min,
          children: [
            Container(
              key: ValueKey('usage-bulb-$prefix'),
              width: 12,
              height: 12,
              decoration: BoxDecoration(
                color: load,
                shape: BoxShape.circle,
                boxShadow: [
                  BoxShadow(
                    color: load.withValues(alpha: .25),
                    spreadRadius: 2,
                  ),
                ],
              ),
            ),
            const SizedBox(width: 6),
            SizedBox(
              width: 64,
              height: 8,
              child: Stack(
                children: [
                  Container(
                    decoration: BoxDecoration(
                      color: t.ink.withValues(alpha: .10),
                      borderRadius: BorderRadius.circular(99),
                    ),
                  ),
                  Container(
                    key: ValueKey('usage-mercury-$prefix'),
                    width: 64 * v / 100,
                    decoration: BoxDecoration(
                      gradient: LinearGradient(
                        colors: [Color.lerp(load, Colors.white, 0.3)!, load],
                      ),
                      borderRadius: BorderRadius.circular(99),
                    ),
                  ),
                  if (widget.value >= 85)
                    Positioned(
                      right: 2,
                      bottom: 2,
                      child: AnimatedBuilder(
                        animation: _bubble,
                        builder: (context, _) => Transform.translate(
                          offset: Offset(0, -6 * _bubble.value),
                          child: Opacity(
                            opacity: 0.9 * (1 - _bubble.value),
                            child: Container(
                              key: ValueKey('usage-bubble-$prefix'),
                              width: 3,
                              height: 3,
                              decoration: const BoxDecoration(
                                color: Colors.white,
                                shape: BoxShape.circle,
                              ),
                            ),
                          ),
                        ),
                      ),
                    ),
                ],
              ),
            ),
            const SizedBox(width: 6),
            Stack(
              children: [
                ExcludeSemantics(
                  child: Opacity(
                    opacity: 0,
                    child: Text.rich(
                      TextSpan(children: [
                        TextSpan(text: '$prefix ', style: labelStyle),
                        TextSpan(text: '99%', style: valueStyle),
                      ]),
                    ),
                  ),
                ),
                Text.rich(
                  TextSpan(children: [
                    TextSpan(text: '$prefix ', style: labelStyle),
                    TextSpan(
                      text: percent,
                      style: valueStyle.copyWith(color: valueInk),
                    ),
                  ]),
                ),
              ],
            ),
          ],
        );
      },
    );
  }
}

Widget _usageBadge(String label, double value, AppTokens t) =>
    _UsageBadge(label, value, t);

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
