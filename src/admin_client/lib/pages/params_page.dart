import 'dart:convert';

import 'package:flutter/material.dart';

import '../api.dart';
import '../state.dart';
import '../theme.dart';
import '../widgets/top_toast.dart';

/// 参数管理页:查看当前版本 payload;JSON 编辑器更新(本地语法校验,
/// 服务端再校验结构);更新写审计(actor=当前登录用户名)。
/// 乐观锁:保存回传加载时的版本(base_version),被他人改过 → CONFLICT,提示刷新重试。
class ParamsPage extends StatefulWidget {
  final AdminState state;
  const ParamsPage({super.key, required this.state});

  @override
  State<ParamsPage> createState() => _ParamsPageState();
}

class _ParamsPageState extends State<ParamsPage> {
  final _editor = TextEditingController();
  int _version = 0;
  bool _loading = true;
  bool _busy = false;
  bool _dirty = false;
  String _error = '';

  AdminState get st => widget.state;

  @override
  void initState() {
    super.initState();
    st.addListener(_onProject);
    _load();
  }

  @override
  void dispose() {
    st.removeListener(_onProject);
    _editor.dispose();
    super.dispose();
  }

  void _onProject() {
    if (mounted) _load();
  }

  Future<void> _load() async {
    if (st.project.isEmpty) return;
    setState(() {
      _loading = true;
      _error = '';
    });
    try {
      final (v, payload) = await st.api.params(st.project);
      if (!mounted) return;
      setState(() {
        _version = v;
        _editor.text = _pretty(payload);
        _dirty = false;
      });
    } on ApiException catch (e) {
      if (!st.handleUnauthorized(e) && mounted) {
        setState(() => _error = e.message);
      }
    } finally {
      if (mounted) setState(() => _loading = false);
    }
  }

  String _pretty(String raw) {
    try {
      return const JsonEncoder.withIndent('  ').convert(jsonDecode(raw));
    } catch (_) {
      return raw;
    }
  }

  /// 本地语法校验:必须是合法 JSON 且为 object。
  Map<String, dynamic>? _parse() {
    try {
      final v = jsonDecode(_editor.text);
      if (v is Map<String, dynamic>) return v;
      if (v is Map) return v.cast<String, dynamic>();
      return null;
    } catch (_) {
      return null;
    }
  }

  Future<void> _save() async {
    final payload = _parse();
    if (payload == null) {
      setState(() => _error = 'JSON 语法错误或顶层不是 object,未提交');
      return;
    }
    setState(() {
      _busy = true;
      _error = '';
    });
    try {
      final v =
          await st.api.putParams(st.project, payload, baseVersion: _version);
      if (!mounted) return;
      setState(() {
        _version = v;
        _dirty = false;
        _editor.text = _pretty(_editor.text);
      });
      TopToast.show(context, '参数已更新到版本 $v(已写审计,客户端下次运行生效)');
    } on ApiException catch (e) {
      if (st.handleUnauthorized(e)) return;
      if (!mounted) return;
      setState(() => _error = e.conflict
          ? e.message // 「参数已被他人修改(当前版本 N),请刷新后重试」→ 点右上「重新加载」
          : '${e.code.isEmpty ? '' : '[${e.code}] '}${e.message}');
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return ListView(
      padding: const EdgeInsets.fromLTRB(24, 20, 24, 24),
      children: [
        Row(children: [
          Text('核心参数',
              style: TextStyle(
                  fontSize: 21, fontWeight: FontWeight.w700, color: t.ink)),
          const SizedBox(width: 12),
          if (_version > 0)
            Container(
              padding: const EdgeInsets.symmetric(horizontal: 9, vertical: 3),
              decoration: BoxDecoration(
                  color: t.primarySoft,
                  borderRadius: BorderRadius.circular(99)),
              child: Text('版本 $_version',
                  style: TextStyle(
                      fontSize: 11,
                      fontWeight: FontWeight.w700,
                      color: t.primaryInk)),
            ),
          const Spacer(),
          OutlinedButton.icon(
            onPressed: _loading ? null : _load,
            icon: const Icon(Icons.refresh, size: 15),
            label: const Text('重新加载'),
          ),
          const SizedBox(width: 10),
          FilledButton.icon(
            onPressed: _busy || _loading || !_dirty ? null : _save,
            icon: const Icon(Icons.save, size: 15),
            label: const Text('保存新版本'),
          ),
        ]),
        const SizedBox(height: 6),
        Text('项目 ${st.project} · 更新立即生效于下一次 verify-task;每次保存写一条审计(params_update)',
            style: TextStyle(fontSize: 12, color: t.dim)),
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
        else
          Card(
            child: Padding(
              padding: const EdgeInsets.all(12),
              child: TextField(
                controller: _editor,
                maxLines: null,
                minLines: 18,
                style: TextStyle(
                    fontSize: 12.5, fontFamily: AppConst.fontMono, color: t.ink),
                decoration: const InputDecoration(
                  border: InputBorder.none,
                  hintText: '{\n  "concat": {},\n  "clip": {},\n  "params": {}\n}',
                ),
                onChanged: (_) => setState(() {
                  _dirty = true;
                  _error = '';
                }),
              ),
            ),
          ),
      ],
    );
  }
}
