import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../api.dart';
import '../config_def.dart';
import '../params_store.dart';
import '../state.dart';
import '../theme.dart';
import '../widgets/top_toast.dart';

/// 版本控制页:管理「配置版本锁定线」。
///
/// 一条锁定线 = 当时参数 payload 的只读快照 + 一个客户端版本阈值(闭区间上界)。
/// 客户端 verify-task 上报自己的版本,服务端把「阈值 >= 客户端版本」中阈值最小的那条
/// 锁定线发给它;越过全部阈值则拿最新配置。不上报版本的存量老客户端一律按 0.0.0,
/// 命中最早一条锁定线——配置 schema 演进(删键/改名)因此不会打死老客户端。
///
/// 锁定线只读:可看、可拷贝,不能改也不能回滚。改它等于把新 schema 写回给老客户端,
/// 正是本机制要防的事;要变更就删掉重锁一条。
class ParamLocksPage extends StatefulWidget {
  final AdminState state;
  const ParamLocksPage({super.key, required this.state});

  @override
  State<ParamLocksPage> createState() => _ParamLocksPageState();
}

class _ParamLocksPageState extends State<ParamLocksPage> {
  List<ParamLockEntry> _locks = const [];
  String _listErr = '';
  int _picked = -1;
  final Map<int, ParamLockDetail> _details = {};
  final Set<int> _loading = {};
  final Map<int, String> _errs = {};
  bool _busy = false;

  ParamsStore get store => widget.state.params;

  @override
  void initState() {
    super.initState();
    // ignore: discarded_futures
    store.ensureLoaded(); // 顶部「当前配置版本」胶囊与锁定动作都依赖它
    // ignore: discarded_futures
    _load();
  }

  Future<void> _load() async {
    if (!widget.state.loggedIn) return;
    try {
      final items = await widget.state.api.paramLocks();
      if (!mounted) return;
      setState(() {
        _locks = items;
        _listErr = '';
        if (!items.any((e) => e.id == _picked)) {
          _picked = items.isEmpty ? -1 : items.first.id;
        }
      });
      if (_picked >= 0) {
        // ignore: discarded_futures
        _ensureDetail(_picked);
      }
    } on ApiException catch (e) {
      if (mounted) setState(() => _listErr = e.message);
    } catch (e) {
      if (mounted) setState(() => _listErr = '$e');
    }
  }

  void _pick(int id) {
    setState(() => _picked = id);
    // ignore: discarded_futures
    _ensureDetail(id);
  }

  Future<void> _ensureDetail(int id) async {
    if (_details.containsKey(id) || _loading.contains(id)) return;
    setState(() {
      _loading.add(id);
      _errs.remove(id);
    });
    try {
      final d = await widget.state.api.paramLockDetail(id);
      if (!mounted) return;
      setState(() {
        _loading.remove(id);
        _details[id] = d;
      });
    } catch (e) {
      if (!mounted) return;
      setState(() {
        _loading.remove(id);
        _errs[id] = e is ApiException ? e.message : '$e';
      });
    }
  }

  Future<void> _create() async {
    final threshold = await showDialog<String>(
      context: context,
      builder: (c) => const _LockDialog(),
    );
    if (threshold == null || threshold.isEmpty || !mounted) return;
    setState(() => _busy = true);
    try {
      final e = await widget.state.api.createParamLock(threshold);
      if (!mounted) return;
      TopToast.show(context, '已锁定当前配置(v${e.version})服务客户端 ≤ ${e.maxClientVersion}');
      await _load();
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

  Future<void> _remove(ParamLockEntry e) async {
    final ok = await showDialog<bool>(
      context: context,
      builder: (c) => AlertDialog(
        title: Text('删除锁定线 ≤ ${e.maxClientVersion}'),
        content: Text(
          '删除后,客户端版本 ≤ ${e.maxClientVersion} 的请求会回落到最新配置。\n'
          '若该区间仍有存量客户端在用旧配置 schema,它们会立刻读不到自己认识的键'
          '(色带等参数静默失效)。确认这批客户端已淘汰再删。',
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(c, false),
            child: const Text('取消'),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(c, true),
            child: const Text('删除'),
          ),
        ],
      ),
    );
    if (ok != true || !mounted) return;
    setState(() => _busy = true);
    try {
      await widget.state.api.deleteParamLock(e.id);
      if (!mounted) return;
      TopToast.show(context, '已删除锁定线 ≤ ${e.maxClientVersion}');
      await _load();
    } on ApiException catch (err) {
      if (mounted) {
        TopToast.show(context, '删除失败[${err.code}]: ${err.message}', error: true);
      }
    } catch (err) {
      if (mounted) TopToast.show(context, '删除失败:$err', error: true);
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Future<void> _copy(ParamLockDetail d) async {
    await Clipboard.setData(
      ClipboardData(
        text: const JsonEncoder.withIndent('    ').convert(_configOnly(d.payload)),
      ),
    );
    if (mounted) {
      TopToast.show(context, '已拷贝锁定线 ≤ ${d.maxClientVersion} 的配置 JSON');
    }
  }

  /// 与版本管理页同口径:只拷配置项,任务/引擎顶层字段不带。
  Map<String, dynamic> _configOnly(Map<String, dynamic> m) => {
    for (final e in m.entries)
      if (configTopKeys.contains(e.key)) e.key: e.value,
  };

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
        return Padding(
          padding: const EdgeInsets.fromLTRB(24, 20, 24, 24),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Row(
                children: [
                  Text(
                    '版本控制',
                    style: TextStyle(
                      fontSize: 21,
                      fontWeight: FontWeight.w700,
                      color: t.ink,
                    ),
                  ),
                  const SizedBox(width: 12),
                  if (store.version > 0)
                    Container(
                      padding: const EdgeInsets.symmetric(
                        horizontal: 9,
                        vertical: 3,
                      ),
                      decoration: BoxDecoration(
                        color: t.primarySoft,
                        borderRadius: BorderRadius.circular(99),
                      ),
                      child: Text(
                        '最新配置 v${store.version}',
                        style: TextStyle(
                          fontSize: 11,
                          fontWeight: FontWeight.w700,
                          color: t.primaryInk,
                        ),
                      ),
                    ),
                  const Spacer(),
                  FilledButton.icon(
                    key: const Key('lock-create-btn'),
                    onPressed: _busy || store.loading || store.version == 0
                        ? null
                        : _create,
                    icon: const Icon(Icons.lock_outline, size: 15),
                    label: const Text('锁定当前配置…'),
                  ),
                ],
              ),
              const SizedBox(height: 6),
              Text(
                '客户端按自身版本取配置:命中「阈值 ≥ 客户端版本」中阈值最小的锁定线,'
                '越过全部阈值则取最新配置。不上报版本的存量老客户端按 0.0.0 处理,'
                '命中最早一条。锁定线只读——可看可拷,不能改也不能回滚;要变更请删除后重锁。',
                style: TextStyle(fontSize: 12, color: t.dim),
              ),
              const SizedBox(height: 14),
              Expanded(
                child: narrow
                    ? Column(
                        children: [
                          SizedBox(height: 44, child: _chips(t)),
                          const SizedBox(height: 10),
                          Expanded(child: _content(t)),
                        ],
                      )
                    : Row(
                        children: [
                          Container(
                            width: 268,
                            decoration: BoxDecoration(
                              color: t.surface,
                              border: Border.all(color: t.border),
                              borderRadius: BorderRadius.circular(
                                AppConst.radiusCard,
                              ),
                            ),
                            child: _lockList(t),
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

  // ---- 锁定线列表(宽屏二级侧栏) ----

  Widget _lockList(AppTokens t) {
    if (_listErr.isNotEmpty) {
      return _errBox(t, '锁定线加载失败:$_listErr', _load);
    }
    if (_locks.isEmpty) {
      return Center(
        child: Padding(
          padding: const EdgeInsets.all(18),
          child: Text(
            '暂无锁定线\n所有客户端都取最新配置',
            textAlign: TextAlign.center,
            style: TextStyle(fontSize: 12, color: t.faint, height: 1.6),
          ),
        ),
      );
    }
    return ListView.builder(
      padding: const EdgeInsets.all(8),
      itemCount: _locks.length,
      itemBuilder: (context, i) {
        final e = _locks[i];
        final on = e.id == _picked;
        return Padding(
          padding: const EdgeInsets.only(bottom: 6),
          child: Material(
            color: on ? t.primarySoft : Colors.transparent,
            borderRadius: BorderRadius.circular(8),
            child: InkWell(
              borderRadius: BorderRadius.circular(8),
              onTap: () => _pick(e.id),
              child: Padding(
                padding: const EdgeInsets.symmetric(
                  horizontal: 10,
                  vertical: 9,
                ),
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(
                      '客户端 ≤ ${e.maxClientVersion}',
                      style: TextStyle(
                        fontSize: 12.5,
                        fontWeight: FontWeight.w700,
                        color: on ? t.primaryInk : t.ink,
                      ),
                    ),
                    const SizedBox(height: 3),
                    Text(
                      '快照自 v${e.version} · ${_fmtFull(e.createdAt)}'
                      '${e.actor.isEmpty ? '' : ' · ${e.actor}'}',
                      style: TextStyle(fontSize: 11, color: t.faint),
                    ),
                  ],
                ),
              ),
            ),
          ),
        );
      },
    );
  }

  /// 窄屏:横向胶囊替代二级侧栏。
  Widget _chips(AppTokens t) {
    if (_listErr.isNotEmpty) return _errBox(t, '加载失败:$_listErr', _load);
    if (_locks.isEmpty) {
      return _hint(t, '暂无锁定线,所有客户端都取最新配置');
    }
    return ListView(
      scrollDirection: Axis.horizontal,
      children: [
        for (final e in _locks)
          Padding(
            padding: const EdgeInsets.only(right: 8),
            child: ChoiceChip(
              label: Text('≤ ${e.maxClientVersion}'),
              selected: e.id == _picked,
              onSelected: (_) => _pick(e.id),
            ),
          ),
      ],
    );
  }

  // ---- 右侧只读详情 ----

  Widget _content(AppTokens t) {
    if (_listErr.isNotEmpty) return _errBox(t, '锁定线加载失败:$_listErr', _load);
    if (_picked < 0) {
      return _hint(t, '左侧选一条锁定线查看其配置快照');
    }
    if (_loading.contains(_picked)) {
      return const Center(child: CircularProgressIndicator(strokeWidth: 2));
    }
    final err = _errs[_picked];
    if (err != null) {
      final id = _picked;
      return _errBox(t, '快照加载失败:$err', () {
        // ignore: discarded_futures
        _ensureDetail(id);
      });
    }
    final d = _details[_picked];
    if (d == null) return _hint(t, '加载中…');
    final idx = _locks.indexWhere((e) => e.id == d.id);
    if (idx < 0) return _hint(t, '该锁定线已被删除');
    final entry = _locks[idx];
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Row(
          children: [
            Text(
              '只读快照 · 客户端 ≤ ${d.maxClientVersion}',
              style: TextStyle(
                fontSize: 13,
                fontWeight: FontWeight.w700,
                color: t.ink,
              ),
            ),
            const SizedBox(width: 10),
            Text(
              '快照自 v${d.version} · ${_fmtFull(d.createdAt)}'
              '${d.actor.isEmpty ? '' : ' · 操作人 ${d.actor}'}',
              style: TextStyle(fontSize: 11.5, color: t.faint),
            ),
            const Spacer(),
            OutlinedButton.icon(
              onPressed: () => _copy(d),
              icon: const Icon(Icons.copy_all, size: 15),
              label: const Text('拷贝配置'),
            ),
            const SizedBox(width: 10),
            OutlinedButton.icon(
              onPressed: _busy ? null : () => _remove(entry),
              icon: const Icon(Icons.lock_open, size: 15),
              label: const Text('删除锁定'),
            ),
          ],
        ),
        const SizedBox(height: 10),
        Expanded(child: _jsonBox(t, d)),
      ],
    );
  }

  Widget _jsonBox(AppTokens t, ParamLockDetail d) {
    final text = const JsonEncoder.withIndent('    ').convert(
      _configOnly(d.payload),
    );
    return Container(
      width: double.infinity,
      decoration: BoxDecoration(
        color: t.surface,
        border: Border.all(color: t.border),
        borderRadius: BorderRadius.circular(AppConst.radiusCard),
      ),
      clipBehavior: Clip.antiAlias,
      child: SingleChildScrollView(
        padding: const EdgeInsets.all(14),
        child: SelectableText(
          text,
          style: TextStyle(
            fontSize: 12,
            height: 1.5,
            fontFamily: AppConst.fontMono,
            color: t.ink,
          ),
        ),
      ),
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

/// 锁定当前配置对话框:填客户端版本阈值(闭区间上界)。
class _LockDialog extends StatefulWidget {
  const _LockDialog();

  @override
  State<_LockDialog> createState() => _LockDialogState();
}

class _LockDialogState extends State<_LockDialog> {
  final _ctl = TextEditingController();
  String _err = '';

  @override
  void dispose() {
    _ctl.dispose();
    super.dispose();
  }

  void _submit() {
    final v = _ctl.text.trim();
    final segs = v.split('.');
    final okNum = v.isNotEmpty &&
        segs.length <= 4 &&
        segs.every((s) => int.tryParse(s) != null && int.parse(s) >= 0);
    if (!okNum) {
      setState(() => _err = '须为点分非负整数,最多 4 段(如 2.12.16)');
      return;
    }
    Navigator.pop(context, v);
  }

  @override
  Widget build(BuildContext context) {
    return AlertDialog(
      title: const Text('锁定当前配置'),
      content: SizedBox(
        width: 420,
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            const Text(
              '把当前最新配置快照成一条只读锁定线。此后客户端版本 ≤ 阈值的请求'
              '(含不上报版本的存量老客户端)都拿这份快照,不再跟随最新配置的改动。',
              style: TextStyle(fontSize: 12.5, height: 1.6),
            ),
            const SizedBox(height: 14),
            TextField(
              controller: _ctl,
              autofocus: true,
              decoration: InputDecoration(
                labelText: '客户端版本阈值',
                hintText: '如 2.12.16',
                errorText: _err.isEmpty ? null : _err,
                border: const OutlineInputBorder(),
                isDense: true,
              ),
              onSubmitted: (_) => _submit(),
            ),
            const SizedBox(height: 10),
            const Text(
              '填最后一个仍在使用当前这套配置 schema 的客户端版本号。'
              '阈值不可与既有锁定线重复。',
              style: TextStyle(fontSize: 11.5, height: 1.6),
            ),
          ],
        ),
      ),
      actions: [
        TextButton(
          onPressed: () => Navigator.pop(context),
          child: const Text('取消'),
        ),
        FilledButton(onPressed: _submit, child: const Text('锁定')),
      ],
    );
  }
}
