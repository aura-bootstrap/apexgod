import 'package:flutter/material.dart';

import '../api.dart';
import '../state.dart';
import '../theme.dart';
import '../util.dart';

/// 审计页:按授权码查询时间序列表(需求 4.2/14.3)。
/// 表格形态与授权码列表同款(表头 + 胶囊行);明细全文明文展示,
/// 历史打码行用卡记录全长机器码改写为分组明文(与详情弹窗同则)。
class AuditPage extends StatefulWidget {
  final AdminState state;
  const AuditPage({super.key, required this.state});

  @override
  State<AuditPage> createState() => _AuditPageState();
}

class _AuditPageState extends State<AuditPage> {
  final _key = TextEditingController();
  List<AuditRow>? _rows;
  // 本卡记录:历史打码审计行明文改写的重算依据;拿不到不阻塞展示(保持原文)
  AdminCard? _card;
  bool _loading = false;
  String _error = '';
  // 查询序号:连续查不同授权码时,后到期的旧响应不得覆盖新结果(审计发现:响应乱序)
  int _querySeq = 0;

  AdminState get st => widget.state;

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
          _rows = rows;
          _card = card;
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

  /// 动作徽标文案:英文动作码 → 中文;未知动作原样显示。
  String _actionLabel(String action) => switch (action) {
    'generate' => '生成',
    'activate' => '激活',
    'verify' => '验证',
    'ban' => '封禁',
    'unban' => '解封',
    'unbind' => '解绑',
    'params_update' => '参数更新',
    _ => action,
  };

  /// 动作徽标配色:与详情弹窗审计条目色则一致。
  (Color, Color) _actionStyle(AppTokens t, String action) => switch (action) {
    'activate' || 'verify' || 'unban' => (t.success, t.successSoft),
    'ban' => (t.danger, t.dangerSoft),
    'unbind' => (t.warn, t.warn.withValues(alpha: .12)),
    _ => (t.dim, t.bg),
  };

  Widget _badge(String text, Color fg, Color bg) => Container(
    padding: const EdgeInsets.symmetric(horizontal: 9, vertical: 3),
    decoration: BoxDecoration(
      color: bg,
      borderRadius: BorderRadius.circular(99),
    ),
    child: Text(
      text,
      style: TextStyle(fontSize: 11, fontWeight: FontWeight.w700, color: fg),
    ),
  );

  Widget _header(AppTokens t) => DefaultTextStyle.merge(
    style: TextStyle(
      fontSize: 11.5,
      fontWeight: FontWeight.w600,
      fontFamily: 'Consolas',
      color: t.faint,
    ),
    child: const Padding(
      padding: EdgeInsets.fromLTRB(16, 0, 16, 5),
      child: Row(
        children: [
          SizedBox(width: 150, child: Text('时间', textAlign: TextAlign.center)),
          SizedBox(width: 108, child: Text('动作', textAlign: TextAlign.center)),
          SizedBox(width: 84, child: Text('操作者', textAlign: TextAlign.center)),
          Expanded(child: Text('原因', textAlign: TextAlign.center)),
          Expanded(flex: 2, child: Text('明细', textAlign: TextAlign.center)),
        ],
      ),
    ),
  );

  Widget _row(AppTokens t, AuditRow a) {
    final (fg, bg) = _actionStyle(t, a.action);
    final detail = auditDetailPlain(
      a.detail,
      deviceId: _card?.deviceId ?? '',
      machineHash: _card?.machineHash ?? '',
    );
    return DefaultTextStyle.merge(
      style: const TextStyle(fontFamily: 'Consolas'),
      child: Card(
        margin: const EdgeInsets.only(bottom: 5),
        child: Padding(
          padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 9),
          child: Row(
            children: [
              SizedBox(
                width: 150,
                child: Text(
                  fmtTs(a.ts),
                  textAlign: TextAlign.center,
                  style: TextStyle(fontSize: 12, color: t.faint),
                ),
              ),
              SizedBox(
                width: 108,
                child: Center(child: _badge(_actionLabel(a.action), fg, bg)),
              ),
              SizedBox(
                width: 84,
                child: Text(
                  a.actor,
                  textAlign: TextAlign.center,
                  style: TextStyle(fontSize: 12, color: t.dim),
                ),
              ),
              Expanded(
                child: Text(
                  a.reason.isEmpty ? '-' : a.reason,
                  textAlign: TextAlign.center,
                  style: TextStyle(fontSize: 12, color: t.dim),
                ),
              ),
              Expanded(
                flex: 2,
                child: SelectableText(
                  detail.isEmpty ? '-' : detail,
                  textAlign: TextAlign.center,
                  style: TextStyle(fontSize: 12, color: t.faint),
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return ListView(
      padding: const EdgeInsets.fromLTRB(24, 20, 24, 24),
      children: [
        Text('审计',
            style: TextStyle(
                fontSize: 21, fontWeight: FontWeight.w700, color: t.ink)),
        const SizedBox(height: 6),
        Text('按授权码查操作链(生成/封禁/解封/解绑/激活/参数更新),明细全文明文',
            style: TextStyle(fontSize: 12, color: t.dim)),
        const SizedBox(height: 14),
        Row(children: [
          SizedBox(
            width: 300,
            child: TextField(
              controller: _key,
              style: TextStyle(
                  fontSize: 13, fontFamily: AppConst.fontMono, color: t.ink),
              decoration: const InputDecoration(
                  labelText: '授权码', hintText: 'XXXX-XXXX-XXXX-XXXX'),
              onSubmitted: (_) => _query(),
            ),
          ),
          const SizedBox(width: 10),
          FilledButton(
              onPressed: _loading ? null : _query, child: const Text('查询')),
        ]),
        const SizedBox(height: 14),
        if (_error.isNotEmpty)
          Container(
            margin: const EdgeInsets.only(bottom: 12),
            padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 9),
            decoration: BoxDecoration(
                color: t.dangerSoft, borderRadius: BorderRadius.circular(8)),
            child: Text(_error, style: TextStyle(fontSize: 12.5, color: t.danger)),
          ),
        if (_loading)
          const Padding(
              padding: EdgeInsets.all(40),
              child: Center(child: CircularProgressIndicator()))
        else if (_rows != null && _rows!.isEmpty)
          Text('该授权码暂无审计记录', style: TextStyle(fontSize: 12.5, color: t.faint))
        else if (_rows != null) ...[
          _header(t),
          for (final a in _rows!) _row(t, a),
        ],
      ],
    );
  }
}
