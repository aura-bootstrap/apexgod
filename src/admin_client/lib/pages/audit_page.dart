import 'package:flutter/material.dart';

import '../api.dart';
import '../export_txt.dart';
import '../state.dart';
import '../theme.dart';
import '../util.dart';
import '../widgets/page_banner.dart';
import '../widgets/top_toast.dart';

/// 审计页:按授权码查操作链(需求 4.2/14.3)。
/// 从授权码详情「查看全部审计记录」进入时带入授权码并自动查询;
/// 顶部统计、动作筛选与分页只作用于当前视图,明细全文明文展示,
/// 历史打码行用卡记录全长机器码改写为分组明文(与详情弹窗同则)。
class AuditPage extends StatefulWidget {
  final AdminState state;

  /// 详情跳转带入的授权码:非空则进入即自动查询。
  final String initialKey;

  /// 返回授权码页;独立打开时为空,不显示返回按钮。
  final VoidCallback? onBackCards;

  const AuditPage({
    super.key,
    required this.state,
    this.initialKey = '',
    this.onBackCards,
  });

  @override
  State<AuditPage> createState() => _AuditPageState();
}

class _AuditPageState extends State<AuditPage> {
  static const _pageSize = 10;
  // 筛选项的固定展示顺序:常用生命周期动作在前,参数/账号类在后
  static const _actionOrder = [
    'generate',
    'activate',
    'verify',
    'ban',
    'unban',
    'unbind',
    'migrate-device',
    'params_update',
    'params_rollback',
    'params_lock',
    'params_unlock',
    'logout',
    'user_create',
    'user_enable',
    'user_disable',
    'user_resetpw',
    'user_delete',
    'password_change',
  ];
  // 「管理操作」统计与明细同源:只数真正改变卡状态的写动作,
  // 激活/验证/解封等生命周期事件不计入,避免次数与明细互相矛盾
  static const _opActions = {
    'generate',
    'ban',
    'unban',
    'unbind',
    'migrate-device',
    'params_update',
    'params_rollback',
    'params_lock',
    'params_unlock',
  };

  final _key = TextEditingController();
  List<AuditRow>? _rows;
  // 本卡记录:历史打码审计行明文改写的重算依据;拿不到不阻塞展示(保持原文)
  AdminCard? _card;
  bool _loading = false;
  String _error = '';
  // 查询序号:连续查不同授权码时,后到期的旧响应不得覆盖新结果(审计发现:响应乱序)
  int _querySeq = 0;
  // 当前动作筛选('' = 全部)与页码
  String _action = '';
  int _page = 0;
  // 详情跳转来源标记:展示来源 chip 与「已自动查询」状态
  bool _fromDetail = false;
  bool _autoQueryFired = false;

  AdminState get st => widget.state;

  @override
  void initState() {
    super.initState();
    final k = widget.initialKey.trim().toUpperCase();
    if (k.isEmpty) return;
    _key.text = k;
    _fromDetail = true;
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (mounted) _query();
    });
  }

  @override
  void dispose() {
    _key.dispose();
    super.dispose();
  }

  Future<void> _query() async {
    if (_loading) return; // 查询中拒重入(onSubmitted/按钮连点)
    final k = _key.text.trim().toUpperCase();
    if (k.isEmpty) return;
    final seq = ++_querySeq;
    setState(() {
      _loading = true;
      _error = '';
      _rows = null;
      _card = null;
      _action = '';
      _page = 0;
    });
    try {
      final rows = await st.api.audit(k);
      AdminCard? card;
      try {
        card = await st.api.card(k);
      } on ApiException catch (e) {
        // 卡记录拿不到(已删等)仅失去明文改写能力,审计行仍按原文展示
        if (st.handleUnauthorized(e)) return;
      }
      // 过期响应丢弃(查询期间又发起了更新的查询)
      if (mounted && seq == _querySeq) {
        setState(() {
          // 接口返回升序全量:视图统一按时间倒序,最新活动在上
          _rows = rows.toList()..sort((a, b) => b.ts.compareTo(a.ts));
          _card = card;
          if (_fromDetail) _autoQueryFired = true;
        });
      }
    } on ApiException catch (e) {
      if (!st.handleUnauthorized(e) && mounted && seq == _querySeq) {
        setState(() => _error = e.message);
      }
    } finally {
      if (mounted && seq == _querySeq) setState(() => _loading = false);
    }
  }

  void _reset() {
    _querySeq++; // 使在途响应失效,不被回填
    setState(() {
      _key.clear();
      _rows = null;
      _card = null;
      _loading = false;
      _error = '';
      _action = '';
      _page = 0;
      _fromDetail = false;
      _autoQueryFired = false;
    });
  }

  String _detail(AuditRow a) => auditDetailZh(auditDetailPlain(
    a.detail,
    deviceId: _card?.deviceId ?? '',
    machineHash: _card?.machineHash ?? '',
  ));

  List<AuditRow> get _filtered {
    final rows = _rows ?? const <AuditRow>[];
    if (_action.isEmpty) return rows;
    return rows.where((r) => r.action == _action).toList();
  }

  int get _pageCount {
    final n = _filtered.length;
    return n == 0 ? 1 : (n / _pageSize).ceil();
  }

  int get _curPage => _page.clamp(0, _pageCount - 1);

  List<AuditRow> get _paged {
    final rows = _filtered;
    final start = _curPage * _pageSize;
    if (start >= rows.length) return const [];
    return rows.sublist(start, (start + _pageSize).clamp(0, rows.length));
  }

  List<String> get _actions {
    final counts = <String, int>{};
    for (final r in _rows ?? const <AuditRow>[]) {
      counts[r.action] = (counts[r.action] ?? 0) + 1;
    }
    final known = _actionOrder.where((a) => (counts[a] ?? 0) > 0);
    final unknown = counts.keys.where((a) => !_actionOrder.contains(a)).toList()
      ..sort();
    return [...known, ...unknown];
  }

  /// 动作徽标文案走共享实现(util.auditActionLabel),配色与详情弹窗审计条目色则一致。
  (Color, Color) _actionStyle(AppTokens t, String action) => switch (action) {
    'activate' || 'verify' || 'unban' => (t.success, t.successSoft),
    'ban' => (t.danger, t.dangerSoft),
    'unbind' => (t.warn, t.warnSoft),
    _ => (t.dim, t.bg),
  };

  String _ago(int ts) {
    final diff = DateTime.now()
        .difference(DateTime.fromMillisecondsSinceEpoch(ts * 1000));
    if (diff.inSeconds < 60) return '刚刚';
    if (diff.inMinutes < 60) return '${diff.inMinutes} 分钟前';
    if (diff.inHours < 24) return '${diff.inHours} 小时前';
    if (diff.inDays < 30) return '${diff.inDays} 天前';
    return fmtDay(ts);
  }

  String _opBreakdown(List<AuditRow> rows) {
    final counts = <String, int>{};
    for (final r in rows) {
      if (_opActions.contains(r.action)) {
        counts[r.action] = (counts[r.action] ?? 0) + 1;
      }
    }
    if (counts.isEmpty) return '无管理动作';
    final top = counts.entries.toList()
      ..sort((a, b) => b.value.compareTo(a.value));
    return top
        .take(2)
        .map((e) => '${auditActionLabel(e.key)} ${e.value}')
        .join(' · ');
  }

  Future<void> _exportCsv() async {
    final rows = _rows;
    if (rows == null || rows.isEmpty) return;
    String q(String s) => '"${s.replaceAll('"', '""')}"';
    final buf = StringBuffer('时间,动作,操作者,原因,明细\n');
    for (final a in rows) {
      buf.writeln(
        [fmtTs(a.ts), auditActionLabel(a.action), a.actor, a.reason, _detail(a)]
            .map(q)
            .join(','),
      );
    }
    try {
      final msg = await exportTxt(
        'audit-${_key.text.trim().toUpperCase()}.csv',
        '\uFEFF$buf',
      );
      if (msg != null && mounted) TopToast.show(context, msg);
    } on Exception catch (e) {
      if (mounted) TopToast.show(context, '导出失败:$e', error: true);
    }
  }

  // ---- 查询区 ----

  Widget _queryCard(AppTokens t) {
    return Container(
      padding: const EdgeInsets.fromLTRB(14, 12, 14, 12),
      decoration: BoxDecoration(
        color: t.surface,
        border: Border.all(color: t.border),
        borderRadius: BorderRadius.circular(12),
      ),
      child: Wrap(
        spacing: 10,
        runSpacing: 10,
        crossAxisAlignment: WrapCrossAlignment.center,
        children: [
          SizedBox(
            width: 300,
            child: TextField(
              controller: _key,
              style: TextStyle(
                fontSize: 13,
                fontFamily: AppConst.fontMono,
                color: t.ink,
              ),
              decoration: const InputDecoration(
                labelText: '授权码',
                hintText: 'XXXX-XXXX-XXXX-XXXX',
                isDense: true,
              ),
              onSubmitted: (_) => _query(),
            ),
          ),
          FilledButton(
            onPressed: _loading ? null : _query,
            child: const Text('查询'),
          ),
          OutlinedButton(
            onPressed: _reset,
            child: const Text('重置'),
          ),
          if (_fromDetail) _sourceChip(t),
          if (_autoQueryFired)
            Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                Icon(Icons.check_circle, size: 13, color: t.success),
                const SizedBox(width: 4),
                Text(
                  '已自动查询',
                  style: TextStyle(
                    fontSize: 11.5,
                    fontWeight: FontWeight.w600,
                    color: t.success,
                  ),
                ),
              ],
            ),
        ],
      ),
    );
  }

  Widget _sourceChip(AppTokens t) => Container(
    padding: const EdgeInsets.symmetric(horizontal: 9, vertical: 4),
    decoration: BoxDecoration(
      color: t.primarySoft,
      borderRadius: BorderRadius.circular(99),
    ),
    child: Row(
      mainAxisSize: MainAxisSize.min,
      children: [
        Icon(Icons.open_in_new, size: 11, color: t.primaryInk),
        const SizedBox(width: 4),
        Text(
          '来自授权码详情',
          style: TextStyle(
            fontSize: 11,
            fontWeight: FontWeight.w700,
            color: t.primaryInk,
          ),
        ),
      ],
    ),
  );

  // ---- 统计 ----

  Widget _stat(
    AppTokens t, {
    required IconData icon,
    required Color accent,
    required Color soft,
    required String label,
    required String value,
    required String sub,
  }) {
    return Container(
      padding: const EdgeInsets.fromLTRB(12, 11, 12, 11),
      decoration: BoxDecoration(
        color: t.surface,
        border: Border.all(color: t.border),
        borderRadius: BorderRadius.circular(12),
      ),
      child: Row(
        children: [
          Container(
            width: 34,
            height: 34,
            decoration: BoxDecoration(
              color: soft,
              borderRadius: BorderRadius.circular(10),
            ),
            child: Icon(icon, size: 17, color: accent),
          ),
          const SizedBox(width: 10),
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  label,
                  style: TextStyle(
                    fontSize: 11,
                    fontWeight: FontWeight.w600,
                    color: t.faint,
                  ),
                ),
                const SizedBox(height: 2),
                Text(
                  value,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(
                    fontSize: 15,
                    fontWeight: FontWeight.w800,
                    color: t.ink,
                  ),
                ),
                if (sub.isNotEmpty)
                  Text(
                    sub,
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(
                      fontSize: 10.5,
                      color: t.faint,
                      height: 1.5,
                    ),
                  ),
              ],
            ),
          ),
        ],
      ),
    );
  }

  Widget _stats(AppTokens t, List<AuditRow> rows) {
    final latest = rows.first;
    final since = DateTime.now()
        .subtract(const Duration(days: 30))
        .millisecondsSinceEpoch ~/
        1000;
    final recent30 = rows.where((r) => r.ts >= since).length;
    final verify = rows.where((r) => r.action == 'verify').length;
    final pct = rows.isEmpty ? 0 : (verify * 100 / rows.length).round();
    final ops = rows.where((r) => _opActions.contains(r.action)).length;
    return Row(
      children: [
        Expanded(
          child: _stat(
            t,
            icon: Icons.receipt_long,
            accent: t.primary,
            soft: t.primarySoft,
            label: '总记录',
            value: '${rows.length} 条',
            sub: '最近 30 天 $recent30 条',
          ),
        ),
        const SizedBox(width: 12),
        Expanded(
          child: _stat(
            t,
            icon: Icons.bolt,
            accent: t.violet,
            soft: t.violetSoft,
            label: '最近活动',
            value: fmtDay(latest.ts),
            sub: '${auditActionLabel(latest.action)} · ${_ago(latest.ts)}',
          ),
        ),
        const SizedBox(width: 12),
        Expanded(
          child: _stat(
            t,
            icon: Icons.verified_outlined,
            accent: t.success,
            soft: t.successSoft,
            label: '验证次数',
            value: '$verify 次',
            sub: '占比 $pct%',
          ),
        ),
        const SizedBox(width: 12),
        Expanded(
          child: _stat(
            t,
            icon: Icons.admin_panel_settings_outlined,
            accent: t.warn,
            soft: t.warnSoft,
            label: '管理操作',
            value: '$ops 次',
            sub: _opBreakdown(rows),
          ),
        ),
      ],
    );
  }

  // ---- 动作筛选 ----

  Widget _chip(String label, bool on, VoidCallback onTap, AppTokens t) {
    return InkWell(
      onTap: onTap,
      borderRadius: BorderRadius.circular(99),
      child: Container(
        padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 6),
        decoration: BoxDecoration(
          color: on ? t.primarySoft : t.surface,
          border: Border.all(color: on ? t.primary : t.border),
          borderRadius: BorderRadius.circular(99),
        ),
        child: Text(
          label,
          style: TextStyle(
            fontSize: 12,
            fontWeight: FontWeight.w700,
            color: on ? t.primaryInk : t.dim,
          ),
        ),
      ),
    );
  }

  Widget _filters(AppTokens t, List<AuditRow> rows) {
    final counts = <String, int>{};
    for (final r in rows) {
      counts[r.action] = (counts[r.action] ?? 0) + 1;
    }
    return Row(
      crossAxisAlignment: CrossAxisAlignment.center,
      children: [
        Expanded(
          child: Wrap(
            spacing: 8,
            runSpacing: 8,
            children: [
              _chip(
                '全部 ${rows.length}',
                _action.isEmpty,
                () => setState(() {
                  _action = '';
                  _page = 0;
                }),
                t,
              ),
              for (final a in _actions)
                _chip(
                  '${auditActionLabel(a)} ${counts[a]}',
                  _action == a,
                  () => setState(() {
                    _action = a;
                    _page = 0;
                  }),
                  t,
                ),
            ],
          ),
        ),
        const SizedBox(width: 12),
        Text(
          '按时间倒序 · 共 $_pageCount 页',
          style: TextStyle(fontSize: 11.5, color: t.faint),
        ),
      ],
    );
  }

  // ---- 表格 ----

  Widget _header(AppTokens t) => Container(
    height: 34,
    padding: const EdgeInsets.symmetric(horizontal: 16),
    alignment: Alignment.centerLeft,
    decoration: BoxDecoration(
      color: Color.lerp(t.surface, t.border, .18),
      border: Border(bottom: BorderSide(color: t.border)),
    ),
    child: DefaultTextStyle.merge(
      style: TextStyle(
        fontSize: 10.5,
        fontWeight: FontWeight.w800,
        letterSpacing: .6,
        color: t.faint,
      ),
      child: const Row(
        children: [
          SizedBox(width: 146, child: Text('时间')),
          SizedBox(width: 96, child: Text('动作')),
          SizedBox(width: 86, child: Text('操作者')),
          Expanded(flex: 10, child: Text('原因')),
          Expanded(flex: 17, child: Text('明细')),
        ],
      ),
    ),
  );

  Widget _row(AppTokens t, AuditRow a, int index) {
    final (fg, bg) = _actionStyle(t, a.action);
    final detail = _detail(a);
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 9),
      decoration: BoxDecoration(
        color: index.isOdd ? Color.lerp(t.surface, t.border, .10) : null,
        border: Border(
          bottom: BorderSide(color: t.border.withValues(alpha: .55)),
        ),
      ),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          SizedBox(
            width: 146,
            child: Text(
              fmtTs(a.ts),
              style: TextStyle(
                fontSize: 11.5,
                fontFamily: AppConst.fontMono,
                color: t.dim,
              ),
            ),
          ),
          SizedBox(
            width: 96,
            child: Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                Container(
                  width: 6,
                  height: 6,
                  decoration: BoxDecoration(color: fg, shape: BoxShape.circle),
                ),
                const SizedBox(width: 6),
                Flexible(
                  child: Text(
                    auditActionLabel(a.action),
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(
                      fontSize: 11.5,
                      fontWeight: FontWeight.w700,
                      color: fg,
                      backgroundColor: bg,
                    ),
                  ),
                ),
              ],
            ),
          ),
          SizedBox(
            width: 86,
            child: Text(
              a.actor,
              overflow: TextOverflow.ellipsis,
              style: TextStyle(fontSize: 11.5, color: t.dim),
            ),
          ),
          Expanded(
            flex: 10,
            child: Text(
              a.reason.isEmpty ? '-' : a.reason,
              style: TextStyle(fontSize: 11.5, color: t.dim, height: 1.5),
            ),
          ),
          const SizedBox(width: 10),
          Expanded(
            flex: 17,
            child: SelectableText(
              detail.isEmpty ? '-' : detail,
              style: TextStyle(
                fontSize: 11,
                fontFamily: AppConst.fontMono,
                color: t.faint,
                height: 1.5,
              ),
            ),
          ),
        ],
      ),
    );
  }

  List<int> _pageWindow(int pages, int cur) {
    if (pages <= 7) return [for (var i = 0; i < pages; i++) i];
    final picked = <int>{0, pages - 1, cur};
    if (cur > 2) picked.add(cur - 1);
    if (cur < pages - 3) picked.add(cur + 1);
    final list = picked.toList()..sort();
    final out = <int>[];
    for (var i = 0; i < list.length; i++) {
      if (i > 0 && list[i] - list[i - 1] > 1) out.add(-1);
      out.add(list[i]);
    }
    return out;
  }

  Widget _pageChip(
    AppTokens t,
    String label, {
    bool active = false,
    VoidCallback? onTap,
  }) {
    return Padding(
      padding: const EdgeInsets.symmetric(horizontal: 2),
      child: InkWell(
        onTap: onTap,
        borderRadius: BorderRadius.circular(6),
        child: Container(
          constraints: const BoxConstraints(minWidth: 26),
          height: 26,
          padding: const EdgeInsets.symmetric(horizontal: 6),
          alignment: Alignment.center,
          decoration: BoxDecoration(
            color: active ? t.primarySoft : null,
            borderRadius: BorderRadius.circular(6),
          ),
          child: Text(
            label,
            style: TextStyle(
              fontSize: 12,
              fontWeight: active ? FontWeight.w800 : FontWeight.w600,
              color: active
                  ? t.primaryInk
                  : (onTap == null ? t.faint.withValues(alpha: .45) : t.dim),
            ),
          ),
        ),
      ),
    );
  }

  Widget _pager(AppTokens t) {
    final pages = _pageCount;
    final cur = _curPage;
    return Container(
      padding: const EdgeInsets.fromLTRB(14, 8, 16, 8),
      decoration: BoxDecoration(
        border: Border(
          top: BorderSide(color: t.border.withValues(alpha: .6)),
        ),
      ),
      child: Row(
        children: [
          _pageChip(
            t,
            '‹',
            onTap: cur > 0 ? () => setState(() => _page = cur - 1) : null,
          ),
          for (final p in _pageWindow(pages, cur))
            p < 0
                ? _pageChip(t, '…')
                : _pageChip(
                    t,
                    '${p + 1}',
                    active: p == cur,
                    onTap: p == cur ? null : () => setState(() => _page = p),
                  ),
          _pageChip(
            t,
            '›',
            onTap: cur < pages - 1
                ? () => setState(() => _page = cur + 1)
                : null,
          ),
          const Spacer(),
          Text(
            '第 ${cur + 1} / $pages 页',
            style: TextStyle(fontSize: 11.5, color: t.faint),
          ),
          const SizedBox(width: 14),
          Text(
            '每页 $_pageSize 条',
            style: TextStyle(fontSize: 11.5, color: t.faint),
          ),
        ],
      ),
    );
  }

  Widget _table(AppTokens t, List<AuditRow> rows) {
    final paged = _paged;
    return Container(
      clipBehavior: Clip.antiAlias,
      decoration: BoxDecoration(
        color: t.surface,
        border: Border.all(color: t.border),
        borderRadius: BorderRadius.circular(12),
      ),
      child: Column(
        children: [
          _header(t),
          if (paged.isEmpty)
            Padding(
              padding: const EdgeInsets.all(28),
              child: Text(
                '该筛选下暂无记录',
                style: TextStyle(fontSize: 12.5, color: t.faint),
              ),
            )
          else ...[
            for (var i = 0; i < paged.length; i++) _row(t, paged[i], i),
            _pager(t),
          ],
        ],
      ),
    );
  }

  Widget _note(AppTokens t) => Row(
    crossAxisAlignment: CrossAxisAlignment.start,
    children: [
      Container(
        padding: const EdgeInsets.symmetric(horizontal: 7, vertical: 2),
        decoration: BoxDecoration(
          color: t.infoSoft,
          borderRadius: BorderRadius.circular(5),
        ),
        child: Text(
          '提示',
          style: TextStyle(
            fontSize: 10.5,
            fontWeight: FontWeight.w700,
            color: t.info,
          ),
        ),
      ),
      const SizedBox(width: 8),
      Expanded(
        child: Text(
          '动作筛选与分页只改变当前视图,不改变查询的授权码;明细列可选中复制。',
          style: TextStyle(fontSize: 11.5, color: t.faint, height: 1.6),
        ),
      ),
    ],
  );

  Widget _emptyHint(AppTokens t) => Padding(
    padding: const EdgeInsets.fromLTRB(0, 60, 0, 40),
    child: Column(
      children: [
        Icon(
          Icons.manage_search,
          size: 40,
          color: t.faint.withValues(alpha: .6),
        ),
        const SizedBox(height: 12),
        Text(
          '输入授权码后查询该卡的完整操作链',
          style: TextStyle(fontSize: 12.5, color: t.faint),
        ),
      ],
    ),
  );

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final rows = _rows;
    return ListView(
      padding: const EdgeInsets.fromLTRB(24, 20, 24, 28),
      children: [
        PageBanner(
          icon: Icons.receipt_long,
          breadcrumb: '授权管理',
          title: '审计',
          subtitle: Text(
            '按授权码查操作链(生成/封禁/解封/解绑/激活/参数更新),明细全文明文',
            style: TextStyle(fontSize: 12, color: t.dim),
          ),
          trailing: Row(
            mainAxisSize: MainAxisSize.min,
            children: [
              if (widget.onBackCards != null) ...[
                OutlinedButton.icon(
                  onPressed: widget.onBackCards,
                  icon: const Icon(Icons.arrow_back, size: 15),
                  label: const Text('返回授权码'),
                ),
                const SizedBox(width: 8),
              ],
              OutlinedButton.icon(
                onPressed: rows == null || rows.isEmpty ? null : _exportCsv,
                icon: const Icon(Icons.download_outlined, size: 15),
                label: const Text('导出 CSV'),
              ),
            ],
          ),
        ),
        const SizedBox(height: 14),
        _queryCard(t),
        const SizedBox(height: 14),
        if (_error.isNotEmpty)
          Container(
            margin: const EdgeInsets.only(bottom: 12),
            padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 9),
            decoration: BoxDecoration(
              color: t.dangerSoft,
              borderRadius: BorderRadius.circular(8),
            ),
            child: Text(
              _error,
              style: TextStyle(fontSize: 12.5, color: t.danger),
            ),
          ),
        if (_loading)
          const Padding(
            padding: EdgeInsets.all(40),
            child: Center(child: CircularProgressIndicator()),
          )
        else if (rows == null)
          _emptyHint(t)
        else if (rows.isEmpty)
          Text(
            '该授权码暂无审计记录',
            style: TextStyle(fontSize: 12.5, color: t.faint),
          )
        else ...[
          _stats(t, rows),
          const SizedBox(height: 12),
          _filters(t, rows),
          const SizedBox(height: 12),
          _table(t, rows),
          const SizedBox(height: 10),
          _note(t),
        ],
      ],
    );
  }
}
