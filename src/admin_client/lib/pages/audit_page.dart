import 'package:flutter/material.dart';

import '../api.dart';
import '../state.dart';
import '../theme.dart';
import '../util.dart';

/// 审计页:按授权码查询时间序列表(需求 4.2/14.3)。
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
  // 结果归属的项目:切项目后旧项目结果不得继续展示(审计发现:切换项目后列表仍是旧项目数据)
  String _rowsProject = '';
  // 查询序号:同项目连续查不同授权码时,后到期的旧响应不得覆盖新结果(审计发现:此前只比项目)
  int _querySeq = 0;

  AdminState get st => widget.state;

  @override
  void initState() {
    super.initState();
    st.addListener(_onProject);
  }

  @override
  void dispose() {
    st.removeListener(_onProject);
    _key.dispose();
    super.dispose();
  }

  void _onProject() {
    if (!mounted) return;
    // 项目切换:作废旧结果;已输入授权码则按新项目自动重查
    setState(() {
      _rows = null;
      _rowsProject = '';
      _error = '';
    });
    if (_key.text.trim().isNotEmpty) _query();
  }

  Future<void> _query() async {
    if (_loading) return; // 查询中拒重入(onSubmitted/按钮连点)
    final k = _key.text.trim().toUpperCase();
    if (k.isEmpty || st.project.isEmpty) return;
    final proj = st.project;
    final seq = ++_querySeq;
    setState(() {
      _loading = true;
      _error = '';
      _rows = null;
    });
    try {
      final rows = await st.api.audit(proj, k);
      // 过期响应丢弃(查询期间又切了项目,或又发起了更新的查询)
      if (mounted && proj == st.project && seq == _querySeq) {
        setState(() {
          _rows = rows;
          _rowsProject = proj;
        });
      }
    } on ApiException catch (e) {
      if (!st.handleUnauthorized(e) &&
          mounted &&
          proj == st.project &&
          seq == _querySeq) {
        setState(() => _error = e.message);
      }
    } finally {
      if (mounted && seq == _querySeq) setState(() => _loading = false);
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
        Text('项目 ${st.project} · 按授权码查操作链(生成/封禁/解封/解绑/激活/参数更新)',
            style: TextStyle(fontSize: 12, color: t.dim)),
        const SizedBox(height: 14),
        // 项目清单加载失败:可见 + 可重试(否则 project 为空时查询静默无反应)
        if (st.projectsError != null)
          Container(
            margin: const EdgeInsets.only(bottom: 12),
            padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 9),
            decoration: BoxDecoration(
                color: t.dangerSoft, borderRadius: BorderRadius.circular(8)),
            child: Row(children: [
              Expanded(
                child: Text('项目清单加载失败: ${st.projectsError}',
                    style: TextStyle(fontSize: 12.5, color: t.danger)),
              ),
              TextButton(
                onPressed: st.retryProjects,
                child: const Text('重试'),
              ),
            ]),
          ),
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
          // 结果归属项目明示(切项目后旧结果已被 _onProject 作废,这里双保险)
          Padding(
            padding: const EdgeInsets.only(bottom: 6),
            child: Text('以下结果属于项目 $_rowsProject',
                style: TextStyle(fontSize: 11.5, color: t.faint)),
          ),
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
      ],
    );
  }
}
