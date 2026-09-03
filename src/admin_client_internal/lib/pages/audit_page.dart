import 'package:flutter/material.dart';

import '../api.dart';
import '../state.dart';
import '../theme.dart';
import '../util.dart';

/// 审计页:按卡密查询时间序列表(需求 4.2/14.3)。
class AuditPage extends StatefulWidget {
  final AdminState state;
  const AuditPage({super.key, required this.state});

  @override
  State<AuditPage> createState() => _AuditPageState();
}

class _AuditPageState extends State<AuditPage> {
  final _key = TextEditingController();
  List<AuditRow>? _rows;
  bool _loading = false;
  String _error = '';

  AdminState get st => widget.state;

  @override
  void dispose() {
    _key.dispose();
    super.dispose();
  }

  Future<void> _query() async {
    final k = _key.text.trim().toUpperCase();
    if (k.isEmpty || st.project.isEmpty) return;
    setState(() {
      _loading = true;
      _error = '';
      _rows = null;
    });
    try {
      final rows = await st.api.audit(st.project, k);
      if (mounted) setState(() => _rows = rows);
    } on ApiException catch (e) {
      if (!st.handleUnauthorized(e) && mounted) {
        setState(() => _error = e.message);
      }
    } finally {
      if (mounted) setState(() => _loading = false);
    }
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
        Text('项目 ${st.project} · 按卡密查操作链(生成/封卡/解封/解绑/激活/参数更新)',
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
                  labelText: '卡密', hintText: 'XXXX-XXXX-XXXX-XXXX'),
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
          Text('该卡密暂无审计记录', style: TextStyle(fontSize: 12.5, color: t.faint))
        else if (_rows != null)
          Card(
            child: Padding(
              padding: const EdgeInsets.symmetric(vertical: 8),
              child: Column(children: [
                for (final a in _rows!)
                  Padding(
                    padding: const EdgeInsets.symmetric(
                        horizontal: 16, vertical: 7),
                    child: Row(crossAxisAlignment: CrossAxisAlignment.start,
                        children: [
                          SizedBox(
                            width: 130,
                            child: Text(fmtTs(a.ts),
                                style: TextStyle(
                                    fontSize: 12,
                                    fontFamily: AppConst.fontMono,
                                    color: t.faint)),
                          ),
                          SizedBox(
                            width: 110,
                            child: Text(a.action,
                                style: TextStyle(
                                    fontSize: 12.5,
                                    fontWeight: FontWeight.w600,
                                    color: t.ink)),
                          ),
                          SizedBox(
                            width: 70,
                            child: Text(a.actor,
                                style:
                                    TextStyle(fontSize: 12, color: t.dim)),
                          ),
                          Expanded(
                            child: Text(
                                [a.reason, a.detail]
                                    .where((s) => s.isNotEmpty)
                                    .join(' · '),
                                style:
                                    TextStyle(fontSize: 12, color: t.dim)),
                          ),
                        ]),
                  ),
              ]),
            ),
          ),
      ],
    );
  }
}
