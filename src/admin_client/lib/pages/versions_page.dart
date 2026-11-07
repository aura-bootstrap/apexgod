import 'dart:convert';
import 'dart:math' as math;

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../api.dart';
import '../diff.dart';
import '../params_store.dart';
import '../state.dart';
import '../theme.dart';
import '../widgets/page_banner.dart';
import '../widgets/top_toast.dart';

/// 版本管理页:二级侧栏列历史版本。单击版本行单独查看该版本(只读);
/// Ctrl+单击点选两个版本做统一内联对比(红 − 删除 / 绿 + 新增,基线=较旧版本)。
/// 每行右侧有拷贝按钮,右键行/版本片弹菜单(拷贝配置/回滚配置/锁定版本/解锁版本,
/// 不改动当前选中态,锁定/解锁按现有锁定线互斥置灰)。
/// 回滚为显式确认,确认后走服务端乐观锁写新版本并写审计。
/// 历史 payload 只作本页本地状态,绝不写入 ConfigStore。
class VersionsPage extends StatefulWidget {
  final AdminState state;
  final ConfigStore store;
  final bool embedded;
  const VersionsPage({
    super.key,
    required this.state,
    required this.store,
    this.embedded = false,
  });

  @override
  State<VersionsPage> createState() => _VersionsPageState();
}

class _VersionsPageState extends State<VersionsPage> {
  List<ParamHistEntry> _hist = const [];
  String _histErr = '';
  List<int> _picked = const []; // 0~2 个版本:1=单看,2=对比
  final Map<int, ParamHistDetail> _details = {};
  final Set<int> _loading = {};
  final Map<int, String> _errs = {};
  SavePhase _lastPhase = SavePhase.idle;
  List<ParamLockEntry> _locks = const []; // 锁定线(快照来源版本 → 客户端版本阈值)
  String _locksErr = '';
  bool _busy = false; // 锁定/解锁请求进行中,防重复点击

  ConfigStore get store => widget.store;

  bool get _comparing => _picked.length == 2;
  int get _base => _comparing ? math.min(_picked[0], _picked[1]) : -1;
  int get _target => _comparing ? math.max(_picked[0], _picked[1]) : -1;

  /// 选中且仅选中一个版本时锁定/解锁按钮才可用(对比模式下「当前版本」无定义)。
  bool get _singlePicked => _picked.length == 1;
  ParamLockEntry? _lockOf(int v) {
    for (final l in _locks) {
      if (l.version == v) return l;
    }
    return null;
  }

  @override
  void initState() {
    super.initState();
    _lastPhase = store.savePhase;
    store.addListener(_onStore);
    // ignore: discarded_futures
    store.ensureLoaded();
    // ignore: discarded_futures
    _loadHist();
    // ignore: discarded_futures
    _loadLocks();
  }

  @override
  void dispose() {
    store.removeListener(_onStore);
    super.dispose();
  }

  // 自动保存/回滚落盘完成后刷新历史列表(新→旧)。
  void _onStore() {
    final ph = store.savePhase;
    if (_lastPhase != SavePhase.saved && ph == SavePhase.saved) _loadHist();
    _lastPhase = ph;
  }

  Future<void> _loadHist() async {
    if (!widget.state.loggedIn) return;
    try {
      final items = await widget.state.api.paramsHistory(track: store.track);
      if (!mounted) return;
      setState(() {
        _hist = items;
        _histErr = '';
        _picked = [
          for (final v in _picked)
            if (items.any((e) => e.version == v)) v,
        ];
      });
      // 默认选最新一条;已选版本被 TTL 清掉时回落
      if (_picked.isEmpty && items.isNotEmpty) {
        _pick(items.first.version, false);
      }
    } on ApiException catch (e) {
      if (mounted) setState(() => _histErr = e.message);
    } catch (e) {
      if (mounted) setState(() => _histErr = '$e');
    }
  }

  Future<void> _loadLocks() async {
    if (!widget.state.loggedIn) return;
    try {
      final items = await widget.state.api.paramLocks(track: store.track);
      if (!mounted) return;
      setState(() {
        _locks = items;
        _locksErr = '';
      });
    } on ApiException catch (e) {
      if (mounted) setState(() => _locksErr = e.message);
    } catch (e) {
      if (mounted) setState(() => _locksErr = '$e');
    }
  }

  void _pick(int version, bool ctrl) {
    setState(() {
      if (!ctrl) {
        _picked = [version];
      } else if (_picked.contains(version)) {
        // 单选态再 Ctrl+点击不退选:任何时刻都保持至少一个选中版本
        if (_picked.length > 1) {
          _picked = [
            for (final v in _picked)
              if (v != version) v,
          ];
        }
      } else {
        _picked = [..._picked, version];
        if (_picked.length > 2) _picked = _picked.sublist(_picked.length - 2);
      }
    });
    for (final v in _picked) {
      _ensureDetail(v);
    }
  }

  void _ensureDetail(int version) {
    if (_details.containsKey(version) || _loading.contains(version)) return;
    setState(() {
      _loading.add(version);
      _errs.remove(version);
    });
    widget.state.api
        .paramsHistoryDetail(version, track: store.track)
        .then((d) {
          if (!mounted) return;
          setState(() {
            _loading.remove(version);
            _details[version] = d;
          });
        })
        .catchError((Object e) {
          if (!mounted) return;
          setState(() {
            _loading.remove(version);
            _errs[version] = e is ApiException ? e.message : '$e';
          });
        });
  }

  /// 拷贝指定历史版本(行内拷贝按钮/右键菜单/顶部按钮):详情未加载就先拉取并缓存,
  /// 写完整 payload。
  Future<void> _copyVersion(int v) async {
    try {
      final cached = _details[v];
      final d = cached ??
          await widget.state.api.paramsHistoryDetail(v, track: store.track);
      if (!mounted) return;
      if (cached == null) setState(() => _details[v] = d);
      await Clipboard.setData(
        ClipboardData(
          text: const JsonEncoder.withIndent('    ').convert(d.payload),
        ),
      );
      if (mounted) TopToast.show(context, '已拷贝 v$v 配置 JSON');
    } on ApiException catch (e) {
      if (mounted) {
        TopToast.show(context, '拷贝 v$v 失败[${e.code}]: ${e.message}',
            error: true);
      }
    } catch (e) {
      if (mounted) TopToast.show(context, '拷贝 v$v 失败:$e', error: true);
    }
  }

  /// 版本行/版本片右键菜单:拷贝配置 / 回滚配置 / 锁定版本 / 解锁版本
  /// (不改动当前选中态;锁定/解锁按该版本现有锁定线互斥置灰)。
  Future<void> _rowMenu(Offset pos, int v) async {
    final overlay = Overlay.of(context).context.findRenderObject()! as RenderBox;
    final locked = _lockOf(v) != null;
    final picked = await showMenu<String>(
      context: context,
      position: RelativeRect.fromRect(
        pos & const Size(1, 1),
        Offset.zero & overlay.size,
      ),
      shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(12)),
      menuPadding: const EdgeInsets.all(6),
      items: [
        const VersionMenuItem(
          key: Key('menu-copy'),
          value: 'copy',
          icon: Icons.copy_all,
          label: '拷贝配置',
        ),
        const VersionMenuItem(
          key: Key('menu-rollback'),
          value: 'rollback',
          icon: Icons.history,
          label: '回滚配置',
        ),
        const PopupMenuDivider(),
        VersionMenuItem(
          key: const Key('menu-lock'),
          value: 'lock',
          icon: Icons.lock_outline,
          label: '锁定版本',
          enabled: !locked && !_busy,
        ),
        VersionMenuItem(
          key: const Key('menu-unlock'),
          value: 'unlock',
          icon: Icons.lock_open,
          label: '解锁版本',
          enabled: locked && !_busy,
        ),
      ],
    );
    if (!mounted || picked == null) return;
    if (picked == 'copy') await _copyVersion(v);
    if (picked == 'rollback') await _rollback(v);
    if (picked == 'lock') await _lockVersion(v);
    if (picked == 'unlock') await _unlockVersion(v);
  }

  ParamHistEntry? _entryOf(int v) {
    for (final e in _hist) {
      if (e.version == v) return e;
    }
    return null;
  }

  Future<void> _rollback([int? version]) async {
    final v = version ?? (_picked.length == 1 ? _picked[0] : -1);
    if (v < 0) return;
    final e = _entryOf(v);
    final ok = await showDialog<bool>(
      context: context,
      builder: (c) => AlertDialog(
        title: Text('回滚到版本 v$v'),
        content: Text(
          '当前参数将替换为 ${_fmtFull(e?.savedAt ?? 0)} 保存的内容'
          '${e == null || e.actor.isEmpty ? '' : '(操作人 ${e.actor})'},\n'
          '并作为新版本自动保存且写审计。',
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(c, false),
            child: const Text('取消'),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(c, true),
            child: const Text('回滚'),
          ),
        ],
      ),
    );
    if (ok != true || !mounted) return;
    try {
      final nv = await widget.state.api.rollbackParams(v, track: store.track);
      if (!mounted) return;
      await store.load();
      if (!mounted) return;
      TopToast.show(context, '已回滚到 v$v(新版本 $nv)');
      // ignore: discarded_futures
      _loadHist();
    } on ApiException catch (e) {
      if (mounted) {
        TopToast.show(context, '回滚失败[${e.code}]: ${e.message}', error: true);
      }
    } catch (e) {
      if (mounted) TopToast.show(context, '回滚失败:$e', error: true);
    }
  }

  Future<void> _pasteCreate() async {
    final m = await showDialog<Map<String, dynamic>>(
      context: context,
      builder: (c) => const _PasteCreateDialog(),
    );
    if (m == null || !mounted) return;
    await store.mergeConfigAndSave(m);
    if (!mounted) return;
    if (store.savePhase == SavePhase.failed) {
      TopToast.show(context, '新建失败:${store.saveError}', error: true);
    } else {
      TopToast.show(context, '已新建版本 v${store.version}');
    }
  }

  /// 锁定指定版本:对话框问客户端版本阈值,确定后服务端做规则检查
  /// (被锁版本须大于已锁定版本、阈值不得重复),失败回显服务端消息。
  Future<void> _lockVersion(int v) async {
    final max = await showDialog<String>(
      context: context,
      builder: (c) => _LockDialog(version: v),
    );
    if (max == null || max.isEmpty || !mounted) return;
    setState(() => _busy = true);
    try {
      final e = await widget.state.api.createParamLock(
        v,
        max,
        track: store.track,
      );
      if (!mounted) return;
      TopToast.show(
        context,
        '已锁定 v${e.version}:客户端 ≤ ${e.maxClientVersion} 固定读此快照',
      );
      await _loadLocks();
    } on ApiException catch (e) {
      if (mounted) {
        TopToast.show(context, '锁定失败[${e.code}]: ${e.message}', error: true);
      }
    } catch (e) {
      if (mounted) TopToast.show(context, '锁定失败:$e', error: true);
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  /// 解锁指定版本:二次确认即可,任意位置可解;删除后该阈值区间回落最新配置。
  Future<void> _unlockVersion(int v) async {
    final lock = _lockOf(v);
    if (lock == null) return;
    final ok = await showDialog<bool>(
      context: context,
      builder: (c) => AlertDialog(
        title: Text('解锁 v$v'),
        content: Text(
          '解锁后,客户端版本 ≤ ${lock.maxClientVersion} 的请求会回落读取最新配置。\n'
          '若该区间仍有存量客户端在用旧配置 schema,它们会立刻读不到自己认识的键'
          '(色带等参数静默失效)。确认这批客户端已淘汰再解锁。',
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(c, false),
            child: const Text('取消'),
          ),
          FilledButton(
            key: const Key('unlock-confirm-button'),
            onPressed: () => Navigator.pop(c, true),
            child: const Text('解锁'),
          ),
        ],
      ),
    );
    if (ok != true || !mounted) return;
    setState(() => _busy = true);
    try {
      await widget.state.api.deleteParamLock(lock.id, track: store.track);
      if (!mounted) return;
      TopToast.show(context, '已解锁 v$v');
      await _loadLocks();
    } on ApiException catch (e) {
      if (mounted) {
        TopToast.show(context, '解锁失败[${e.code}]: ${e.message}', error: true);
      }
    } catch (e) {
      if (mounted) TopToast.show(context, '解锁失败:$e', error: true);
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  /// 操作人头像调色板:饱和色,浅/深底都可读。
  static const _avatarPalette = <Color>[
    Color(0xFF7A5AF8),
    Color(0xFF3B5BFD),
    Color(0xFF1E9E62),
    Color(0xFFC98A0B),
    Color(0xFFC03535),
    Color(0xFF0EA5E9),
    Color(0xFFEC4899),
    Color(0xFF14B8A6),
  ];

  /// 同一用户名永远映射到同一颜色:对码元做 31 进制累加哈希再取模,不依赖 String.hashCode。
  static Color _avatarColor(String name) {
    var h = 0;
    for (final cu in name.codeUnits) {
      h = (h * 31 + cu) & 0x7FFFFFFF;
    }
    return _avatarPalette[h % _avatarPalette.length];
  }

  /// 行首圆形首字母头像;悬停(或长按)浮出完整用户名。
  Widget _actorAvatar(AppTokens t, String actor) {
    final color = _avatarColor(actor);
    return Tooltip(
      message: actor,
      waitDuration: const Duration(milliseconds: 300),
      child: Container(
        width: 20,
        height: 20,
        alignment: Alignment.center,
        decoration: BoxDecoration(color: color, shape: BoxShape.circle),
        child: Text(
          actor.substring(0, 1).toUpperCase(),
          style: const TextStyle(
            fontSize: 10,
            height: 1,
            fontWeight: FontWeight.w700,
            color: Colors.white,
          ),
        ),
      ),
    );
  }

  /// 历史版本行上的锁定标记:琥珀色低透明度实底胶囊(锁图标+阈值),不用描边框。
  /// 不用紫色:与同行首字母头像及选中底色太接近,分不清。
  Widget _lockChip(AppTokens t, ParamLockEntry l) {
    return Container(
      key: Key('${store.track.name}:lock-chip-${l.version}'),
      padding: const EdgeInsets.symmetric(horizontal: 6, vertical: 2),
      decoration: BoxDecoration(
        color: t.warn.withValues(alpha: 0.12),
        borderRadius: BorderRadius.circular(99),
      ),
      child: Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          Icon(Icons.lock_outline, size: 11, color: t.warn),
          const SizedBox(width: 3),
          ConstrainedBox(
            // 阈值最长 4 组点分(如 ≤ 2.12.16.9)约 58px;限宽防行溢出,超出省略
            constraints: const BoxConstraints(maxWidth: 72),
            child: Text(
              '≤ ${l.maxClientVersion}',
              softWrap: false,
              overflow: TextOverflow.ellipsis,
              style: TextStyle(
                fontSize: 10,
                fontWeight: FontWeight.w700,
                color: t.warn,
              ),
            ),
          ),
        ],
      ),
    );
  }

  static String _fmtFull(int ts) {
    if (ts <= 0) return '';
    final d = DateTime.fromMillisecondsSinceEpoch(ts * 1000);
    String two(int v) => v.toString().padLeft(2, '0');
    return '${d.year}-${two(d.month)}-${two(d.day)} ${two(d.hour)}:${two(d.minute)}';
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return ListenableBuilder(
      listenable: store,
      builder: (context, _) {
        final narrow = MediaQuery.of(context).size.width < 720;
        final versionBadge = store.version > 0
            ? Container(
                padding: const EdgeInsets.symmetric(horizontal: 9, vertical: 3),
                decoration: BoxDecoration(
                  color: t.primarySoft,
                  borderRadius: BorderRadius.circular(99),
                ),
                child: Row(
                  mainAxisSize: MainAxisSize.min,
                  children: [
                    Icon(Icons.sell_outlined, size: 11, color: t.primaryInk),
                    const SizedBox(width: 5),
                    Text(
                      '当前版本 ${store.version}',
                      style: TextStyle(
                        fontSize: 11,
                        fontWeight: FontWeight.w700,
                        color: t.primaryInk,
                      ),
                    ),
                  ],
                ),
              )
            : null;

        final actions = Wrap(
          spacing: 8,
          runSpacing: 8,
          alignment: WrapAlignment.end,
          children: [
            OutlinedButton.icon(
              key: const Key('copy-btn'),
              onPressed:
                  _singlePicked ? () => _copyVersion(_picked.single) : null,
              icon: const Icon(Icons.copy_all, size: 15),
              label: const Text('拷贝配置'),
              style: OutlinedButton.styleFrom(
                minimumSize: const Size(0, 34),
                padding: const EdgeInsets.symmetric(horizontal: 13),
              ),
            ),
            OutlinedButton.icon(
              key: const Key('rollback-btn'),
              onPressed: _singlePicked ? _rollback : null,
              icon: const Icon(Icons.history, size: 15),
              label: const Text('回滚配置'),
              style: OutlinedButton.styleFrom(
                minimumSize: const Size(0, 34),
                padding: const EdgeInsets.symmetric(horizontal: 13),
              ),
            ),
            OutlinedButton.icon(
              key: const Key('lock-version-button'),
              onPressed:
                  (_singlePicked && !_busy && _lockOf(_picked.single) == null)
                      ? () => _lockVersion(_picked.single)
                      : null,
              icon: const Icon(Icons.lock_outline, size: 15),
              label: const Text('锁定版本'),
              style: OutlinedButton.styleFrom(
                minimumSize: const Size(0, 34),
                padding: const EdgeInsets.symmetric(horizontal: 13),
              ),
            ),
            OutlinedButton.icon(
              key: const Key('unlock-version-button'),
              onPressed:
                  (_singlePicked && !_busy && _lockOf(_picked.single) != null)
                      ? () => _unlockVersion(_picked.single)
                      : null,
              icon: const Icon(Icons.lock_open, size: 15),
              label: const Text('解锁版本'),
              style: OutlinedButton.styleFrom(
                minimumSize: const Size(0, 34),
                padding: const EdgeInsets.symmetric(horizontal: 13),
              ),
            ),
            FilledButton.icon(
              key: const Key('paste-create-btn'),
              onPressed: store.loading ? null : _pasteCreate,
              icon: const Icon(Icons.content_paste_go, size: 15),
              label: const Text('新建版本'),
              style: FilledButton.styleFrom(
                minimumSize: const Size(0, 34),
                padding: const EdgeInsets.symmetric(horizontal: 14),
              ),
            ),
          ],
        );
        final subtitle = Text(
          '单击版本行单独查看该版本;Ctrl+单击点选两个版本做红−/绿+对比;'
          '顶部按钮(作用于单选版本)、行右侧拷贝按钮与右键菜单均可拷贝/回滚/锁定/解锁版本;'
          '锁定后客户端版本不高于阈值的请求固定读该快照,'
          '解锁需二次确认;表单页改动防抖 1s 自动保存并产生新版本;'
          '新建版本(粘贴 JSON)会将完整 JSON 对象保存为新版本(未填写的配置项自动补全:优先沿用当前值,缺省用默认值)',
          style: TextStyle(fontSize: 12, color: t.dim),
        );
        return Padding(
          padding: widget.embedded
              ? const EdgeInsets.fromLTRB(16, 0, 16, 16)
              : const EdgeInsets.fromLTRB(24, 20, 24, 24),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              if (widget.embedded) ...[
                Row(
                  children: [
                    Text(
                      '发布记录',
                      style: TextStyle(
                        fontSize: 14,
                        fontWeight: FontWeight.w700,
                        color: t.ink,
                      ),
                    ),
                    const SizedBox(width: 12),
                    ?versionBadge,
                    const Spacer(),
                    actions,
                  ],
                ),
                const SizedBox(height: 6),
                subtitle,
              ] else ...[
                PageBanner(
                  icon: Icons.history,
                  breadcrumb: '用户配置',
                  title: '版本管理',
                  subtitle: Text(
                    '保存即追加不可变版本;单击查看、Ctrl+单击两版对比;可拷贝/回滚/锁定/解锁',
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(fontSize: 12, color: t.dim),
                  ),
                  trailing: versionBadge,
                ),
                const SizedBox(height: 10),
                // 独立工具条:左侧版本计数提示,右侧操作按钮
                Container(
                  padding: const EdgeInsets.symmetric(
                    horizontal: 14,
                    vertical: 9,
                  ),
                  decoration: BoxDecoration(
                    color: t.surface,
                    border: Border.all(color: t.border),
                    borderRadius: BorderRadius.circular(12),
                    boxShadow: [
                      BoxShadow(
                        color: t.ink.withValues(alpha: .04),
                        blurRadius: 8,
                        offset: const Offset(0, 2),
                      ),
                    ],
                  ),
                  child: Row(
                    children: [
                      Icon(Icons.info_outline, size: 15, color: t.faint),
                      const SizedBox(width: 8),
                      Expanded(
                        child: Text.rich(
                          TextSpan(
                            style: TextStyle(fontSize: 12, color: t.dim),
                            children: [
                              const TextSpan(text: '共 '),
                              TextSpan(
                                text: '${_hist.length}',
                                style: TextStyle(
                                  fontWeight: FontWeight.w700,
                                  color: t.ink,
                                ),
                              ),
                              const TextSpan(text: ' 个版本'),
                              if (_picked.isNotEmpty) ...[
                                const TextSpan(text: ' · '),
                                TextSpan(
                                  text: _comparing ? '当前对比 ' : '当前查看 ',
                                ),
                                TextSpan(
                                  text: _comparing
                                      ? 'v${_picked[0]} ↔ v${_picked[1]}'
                                      : 'v${_picked.single}',
                                  style: TextStyle(
                                    fontWeight: FontWeight.w700,
                                    color: t.ink,
                                  ),
                                ),
                              ],
                            ],
                          ),
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                        ),
                      ),
                      const SizedBox(width: 16),
                      actions,
                    ],
                  ),
                ),
              ],
              const SizedBox(height: 14),
              Expanded(
                child: narrow
                    ? Column(
                        children: [
                          SizedBox(height: 44, child: _versionChips(t)),
                          const SizedBox(height: 10),
                          Expanded(child: _content(t)),
                        ],
                      )
                    : Row(
                        children: [
                          Container(
                            // 336:头像20+vN+锁定徽章+时间戳+行内拷贝按钮单行约 330;对比态再加 ± 标记
                            width: 336,
                            decoration: BoxDecoration(
                              color: t.surface,
                              border: Border.all(color: t.border),
                              borderRadius: BorderRadius.circular(
                                AppConst.radiusCard,
                              ),
                            ),
                            child: _versionList(t),
                          ),
                          const SizedBox(width: 14),
                          Expanded(child: _content(t)),
                        ],
                      ),
              ),
            ],
          ),
        );
      },
    );
  }

  // ---- 二级侧栏(宽屏) ----

  Widget _versionList(AppTokens t) {
    if (_histErr.isNotEmpty) {
      return _errBox(t, '历史版本加载失败:$_histErr', _loadHist);
    }
    if (_hist.isEmpty) {
      return Center(
        child: Text('暂无历史版本', style: TextStyle(fontSize: 12, color: t.faint)),
      );
    }
    return ListView(
      padding: const EdgeInsets.all(8),
      children: [
        if (_locksErr.isNotEmpty)
          Padding(
            padding: const EdgeInsets.only(bottom: 6),
            child: Text(
              '锁定线加载失败:$_locksErr',
              style: TextStyle(fontSize: 11, color: t.danger),
            ),
          ),
        for (final e in _hist)
          Padding(
            padding: const EdgeInsets.symmetric(vertical: 1),
            child: GestureDetector(
              behavior: HitTestBehavior.opaque,
              onSecondaryTapUp: (d) => _rowMenu(d.globalPosition, e.version),
              child: InkWell(
                key: Key('${store.track.name}:version-item-${e.version}'),
                borderRadius: BorderRadius.circular(8),
                onTap: () =>
                    _pick(e.version, HardwareKeyboard.instance.isControlPressed),
                child: Container(
                  padding: const EdgeInsets.symmetric(
                    horizontal: 12,
                    vertical: 8,
                  ),
                  decoration: BoxDecoration(
                    color: _rowBg(t, e.version),
                    borderRadius: BorderRadius.circular(8),
                  ),
                  child: Row(
                    children: [
                      if (e.actor.isNotEmpty) ...[
                        _actorAvatar(t, e.actor),
                        const SizedBox(width: 8),
                      ],
                      if (_comparing && _picked.contains(e.version)) ...[
                        _signChip(t, e.version),
                        const SizedBox(width: 6),
                      ],
                      Text(
                        'v${e.version}',
                        style: TextStyle(
                          fontSize: 13,
                          fontWeight: FontWeight.w700,
                          color: _picked.contains(e.version)
                              ? t.primaryInk
                              : t.ink,
                        ),
                      ),
                      const SizedBox(width: 8),
                      if (_lockOf(e.version) != null) ...[
                        _lockChip(t, _lockOf(e.version)!),
                        const SizedBox(width: 8),
                      ],
                      const Spacer(),
                      SizedBox(
                        width: 100,
                        child: Text(
                          _fmtFull(e.savedAt),
                          softWrap: false,
                          overflow: TextOverflow.ellipsis,
                          style: TextStyle(
                            fontSize: 11,
                            fontFamily: AppConst.fontMono,
                            color: t.faint,
                          ),
                        ),
                      ),
                      const SizedBox(width: 2),
                      SizedBox(
                        width: 20,
                        height: 20,
                        child: IconButton(
                          key: Key('${store.track.name}:copy-version-${e.version}'),
                          padding: EdgeInsets.zero,
                          iconSize: 12.5,
                          tooltip: '拷贝配置',
                          onPressed: () => _copyVersion(e.version),
                          icon: Icon(Icons.copy_all, color: t.faint),
                        ),
                      ),
                    ],
                  ),
                ),
              ),
            ),
          ),
      ],
    );
  }

  Color? _rowBg(AppTokens t, int v) {
    if (!_picked.contains(v)) return Colors.transparent;
    if (!_comparing) return t.primarySoft;
    return v == _base ? t.dangerSoft : t.successSoft;
  }

  /// 对比模式下基线行红 −、目标行绿 + 的小标记。
  Widget _signChip(AppTokens t, int v) {
    final isBase = v == _base;
    return Container(
      key: Key('${store.track.name}:sign-chip-$v'),
      width: 14,
      height: 14,
      alignment: Alignment.center,
      decoration: BoxDecoration(
        color: isBase ? t.danger : t.success,
        borderRadius: BorderRadius.circular(3),
      ),
      child: Text(
        isBase ? '−' : '+',
        style: const TextStyle(
          fontSize: 10,
          height: 1,
          fontWeight: FontWeight.w700,
          color: Colors.white,
        ),
      ),
    );
  }

  // ---- 窄屏版本选择条 ----

  Widget _versionChips(AppTokens t) {
    if (_histErr.isNotEmpty) {
      return Align(
        alignment: Alignment.centerLeft,
        child: Text(
          '历史版本加载失败:$_histErr',
          style: TextStyle(fontSize: 12, color: t.danger),
        ),
      );
    }
    return ListView(
      scrollDirection: Axis.horizontal,
      children: [
        for (final e in _hist)
          Padding(
            padding: const EdgeInsets.only(right: 8),
            child: GestureDetector(
              onSecondaryTapUp: (d) => _rowMenu(d.globalPosition, e.version),
              child: ChoiceChip(
                key: Key('${store.track.name}:version-item-${e.version}'),
                label: Row(
                  mainAxisSize: MainAxisSize.min,
                  children: [
                    if (_lockOf(e.version) != null) ...[
                      Icon(Icons.lock_outline, size: 12, color: t.warn),
                      const SizedBox(width: 4),
                    ],
                    Text('v${e.version}'),
                  ],
                ),
                selected: _picked.contains(e.version),
                onSelected: (_) =>
                    _pick(e.version, HardwareKeyboard.instance.isControlPressed),
              ),
            ),
          ),
      ],
    );
  }

  // ---- 内容区:单版本视图 / 统一对比 ----

  Widget _content(AppTokens t) {
    if (_hist.isEmpty && _histErr.isEmpty) {
      return _hint(t, '保存过一版配置后,这里可查看与对比历史版本');
    }
    if (_picked.isEmpty) return _hint(t, '在左侧选择一个历史版本');
    for (final v in _picked) {
      if (_errs.containsKey(v)) {
        return _errBox(t, '历史版本 v$v 加载失败:${_errs[v]}', () => _ensureDetail(v));
      }
    }
    if (_picked.any((v) => !_details.containsKey(v))) {
      return const Center(child: CircularProgressIndicator());
    }
    if (_comparing) return _unifiedDiff(t);
    return _singleView(t);
  }

  List<String> _linesOf(int v) => const JsonEncoder.withIndent(
    '    ',
  ).convert(_details[v]!.payload).split('\n');

  Widget _singleView(AppTokens t) {
    final v = _picked[0];
    return _codeBox(t, _linesOf(v));
  }

  Widget _unifiedDiff(AppTokens t) {
    final rows = diffLines(_linesOf(_base), _linesOf(_target));
    return Container(
      decoration: BoxDecoration(
        color: t.surface,
        border: Border.all(color: t.border),
        borderRadius: BorderRadius.circular(AppConst.radiusCard),
      ),
      clipBehavior: Clip.antiAlias,
      child: _rowsView(t, rows),
    );
  }

  /// 统一内联 diff:行号双列(旧/新)+ 符号列,红 − 绿 + 整行底色。
  Widget _rowsView(AppTokens t, List<DiffRow> rows) {
    return LayoutBuilder(
      builder: (context, c) {
        var maxLen = 0;
        for (final r in rows) {
          maxLen = math.max(maxLen, r.text.length);
        }
        // 12 号等宽 ≈7.3px/字符;边条 3 + 行号 40×2 + 符号 16 + 内边距
        final w = math
            .max(c.maxWidth, 3 + 80 + 16 + maxLen * 7.3 + 20)
            .ceilToDouble();
        return SingleChildScrollView(
          scrollDirection: Axis.horizontal,
          child: SizedBox(
            width: w,
            child: ListView.builder(
              itemCount: rows.length,
              itemExtent: 21,
              itemBuilder: (context, i) {
                final r = rows[i];
                final bg = switch (r.kind) {
                  DiffKind.removed => t.dangerSoft,
                  DiffKind.added => t.successSoft,
                  DiffKind.context => null,
                };
                final bar = switch (r.kind) {
                  DiffKind.removed => t.danger,
                  DiffKind.added => t.success,
                  DiffKind.context => Colors.transparent,
                };
                final sign = switch (r.kind) {
                  DiffKind.removed => '−',
                  DiffKind.added => '+',
                  DiffKind.context => '',
                };
                return Container(
                  height: 21,
                  color: bg,
                  child: Row(
                    children: [
                      Container(width: 3, height: 21, color: bar),
                      _lineNo(t, r.oldLine),
                      _lineNo(t, r.newLine),
                      SizedBox(
                        width: 16,
                        child: Text(
                          sign,
                          textAlign: TextAlign.center,
                          style: TextStyle(
                            fontSize: 12,
                            fontWeight: FontWeight.w700,
                            fontFamily: AppConst.fontMono,
                            color: r.kind == DiffKind.removed
                                ? t.danger
                                : r.kind == DiffKind.added
                                ? t.success
                                : Colors.transparent,
                          ),
                        ),
                      ),
                      Expanded(
                        child: Text(
                          r.text,
                          softWrap: false,
                          overflow: TextOverflow.clip,
                          style: TextStyle(
                            fontSize: 12,
                            height: 1.45,
                            fontFamily: AppConst.fontMono,
                            color: t.ink,
                          ),
                        ),
                      ),
                    ],
                  ),
                );
              },
            ),
          ),
        );
      },
    );
  }

  Widget _lineNo(AppTokens t, int? line) => SizedBox(
    width: 40,
    child: Text(
      line == null ? '' : '$line',
      textAlign: TextAlign.right,
      style: TextStyle(
        fontSize: 10.5,
        fontFamily: AppConst.fontMono,
        color: t.faint,
      ),
    ),
  );

  /// 单版本只读视图:单行号列,无高亮。
  Widget _codeBox(AppTokens t, List<String> lines) {
    return LayoutBuilder(
      builder: (context, c) {
        var maxLen = 0;
        for (final l in lines) {
          maxLen = math.max(maxLen, l.length);
        }
        final w = math
            .max(c.maxWidth, 3 + 40 + 16 + maxLen * 7.3 + 20)
            .ceilToDouble();
        return Container(
          decoration: BoxDecoration(
            color: t.surface,
            border: Border.all(color: t.border),
            borderRadius: BorderRadius.circular(AppConst.radiusCard),
          ),
          clipBehavior: Clip.antiAlias,
          child: SingleChildScrollView(
            scrollDirection: Axis.horizontal,
            child: SizedBox(
              width: w,
              child: ListView.builder(
                itemCount: lines.length,
                itemExtent: 21,
                itemBuilder: (context, i) => SizedBox(
                  height: 21,
                  child: Row(
                    children: [
                      const SizedBox(width: 3),
                      _lineNo(t, i + 1),
                      const SizedBox(width: 16),
                      Expanded(
                        child: Text(
                          lines[i],
                          softWrap: false,
                          overflow: TextOverflow.clip,
                          style: TextStyle(
                            fontSize: 12,
                            height: 1.45,
                            fontFamily: AppConst.fontMono,
                            color: t.ink,
                          ),
                        ),
                      ),
                    ],
                  ),
                ),
              ),
            ),
          ),
        );
      },
    );
  }

  Widget _hint(AppTokens t, String msg) => Center(
    child: Text(msg, style: TextStyle(fontSize: 12.5, color: t.faint)),
  );

  Widget _errBox(AppTokens t, String msg, void Function() retry) {
    return Center(
      child: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          Text(msg, style: TextStyle(fontSize: 12.5, color: t.danger)),
          const SizedBox(height: 10),
          OutlinedButton(onPressed: retry, child: const Text('重试')),
        ],
      ),
    );
  }
}

/// 粘贴新建版本弹框:校验通过 pop 出顶层 map,失败弹框内红字且不关闭。
class _PasteCreateDialog extends StatefulWidget {
  const _PasteCreateDialog();

  @override
  State<_PasteCreateDialog> createState() => _PasteCreateDialogState();
}

class _PasteCreateDialogState extends State<_PasteCreateDialog> {
  final _ctrl = TextEditingController();
  String _err = '';

  @override
  void dispose() {
    _ctrl.dispose();
    super.dispose();
  }

  void _confirm() {
    try {
      final v = jsonDecode(_ctrl.text);
      if (v is! Map) {
        setState(() => _err = 'JSON 顶层不是 object');
        return;
      }
      final value = v.cast<String, dynamic>();
      Navigator.pop(context, value);
    } catch (_) {
      setState(() => _err = 'JSON 语法错误');
    }
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return AlertDialog(
      title: const Text('粘贴新建版本'),
      content: SizedBox(
        width: 520,
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text(
              '粘贴配置 JSON(与「拷贝配置」输出同构)。'
              '确认后该对象将保存为新版本;未填写的配置项自动补全(优先沿用当前值,缺省用默认值)。',
              style: TextStyle(fontSize: 12, color: t.dim),
            ),
            const SizedBox(height: 10),
            TextField(
              key: const Key('paste-json-field'),
              controller: _ctrl,
              autofocus: true,
              maxLines: 10,
              style: const TextStyle(
                fontSize: 12,
                fontFamily: AppConst.fontMono,
              ),
              decoration: const InputDecoration(
                hintText: '在此粘贴 JSON…',
                isDense: true,
              ),
            ),
            if (_err.isNotEmpty) ...[
              const SizedBox(height: 6),
              Text(_err, style: TextStyle(fontSize: 12, color: t.danger)),
            ],
          ],
        ),
      ),
      actions: [
        TextButton(
          onPressed: () => Navigator.pop(context),
          child: const Text('取消'),
        ),
        FilledButton(
          key: const Key('paste-create-confirm'),
          onPressed: _confirm,
          child: const Text('新建版本'),
        ),
      ],
    );
  }
}

/// 锁定弹框:问客户端版本阈值。格式校验在弹框内做(不关闭),
/// 版本递增/阈值重复等业务规则由服务端校验并回显。
class _LockDialog extends StatefulWidget {
  const _LockDialog({required this.version});

  final int version;

  @override
  State<_LockDialog> createState() => _LockDialogState();
}

class _LockDialogState extends State<_LockDialog> {
  final _ctrl = TextEditingController();
  String _err = '';

  static final _verRe = RegExp(r'^\d+(\.\d+){0,3}$');

  @override
  void dispose() {
    _ctrl.dispose();
    super.dispose();
  }

  void _confirm() {
    final v = _ctrl.text.trim();
    if (!_verRe.hasMatch(v)) {
      setState(() => _err = '阈值须为点分非负整数,如 2.12.16');
      return;
    }
    Navigator.pop(context, v);
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return AlertDialog(
      title: Text('锁定 v${widget.version}'),
      content: SizedBox(
        width: 420,
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text(
              '锁定后,客户端版本不高于所填阈值的请求将固定读取 v${widget.version} '
              '的配置快照(用于旧客户端仍在用旧 schema 的过渡期)。'
              '被锁版本须大于已锁定的版本,解锁前该区间不会读最新配置。',
              style: TextStyle(fontSize: 12, color: t.dim),
            ),
            const SizedBox(height: 10),
            TextField(
              key: const Key('lock-max-version-field'),
              controller: _ctrl,
              autofocus: true,
              style: const TextStyle(
                fontSize: 12,
                fontFamily: AppConst.fontMono,
              ),
              decoration: const InputDecoration(
                hintText: '客户端版本阈值,如 2.12.16',
                isDense: true,
              ),
            ),
            if (_err.isNotEmpty) ...[
              const SizedBox(height: 6),
              Text(_err, style: TextStyle(fontSize: 12, color: t.danger)),
            ],
          ],
        ),
      ),
      actions: [
        TextButton(
          onPressed: () => Navigator.pop(context),
          child: const Text('取消'),
        ),
        FilledButton(
          key: const Key('lock-confirm-button'),
          onPressed: _confirm,
          child: const Text('锁定'),
        ),
      ],
    );
  }
}

/// 右键菜单项:图标+单行文案,圆角 hover 主题蓝底高亮,禁用置灰。
class VersionMenuItem extends PopupMenuEntry<String> {
  const VersionMenuItem({
    super.key,
    required this.value,
    required this.icon,
    required this.label,
    this.enabled = true,
  });

  final String value;
  final IconData icon;
  final String label;
  final bool enabled;

  @override
  double get height => 40;

  @override
  bool represents(String? value) => value == this.value;

  @override
  State<VersionMenuItem> createState() => _VersionMenuItemState();
}

class _VersionMenuItemState extends State<VersionMenuItem> {
  bool _hover = false;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final active = widget.enabled && _hover;
    final fg = !widget.enabled
        ? t.dim
        : active
        ? t.primaryInk
        : t.ink;
    return MouseRegion(
      cursor: widget.enabled
          ? SystemMouseCursors.click
          : SystemMouseCursors.basic,
      onEnter: (_) => setState(() => _hover = true),
      onExit: (_) => setState(() => _hover = false),
      child: GestureDetector(
        behavior: HitTestBehavior.opaque,
        onTap: widget.enabled
            ? () => Navigator.pop(context, widget.value)
            : null,
        child: Container(
          height: widget.height,
          padding: const EdgeInsets.symmetric(horizontal: 12),
          decoration: BoxDecoration(
            color: active ? t.primarySoft : Colors.transparent,
            borderRadius: BorderRadius.circular(8),
          ),
          child: Row(
            children: [
              Icon(widget.icon, size: 16, color: fg),
              const SizedBox(width: 10),
              Text(widget.label, style: TextStyle(fontSize: 13, color: fg)),
            ],
          ),
        ),
      ),
    );
  }
}
