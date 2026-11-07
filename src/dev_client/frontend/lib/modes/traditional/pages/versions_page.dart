import 'dart:convert';
import 'dart:math' as math;

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../app_state.dart';
import '../diff.dart';
import '../models.dart';
import '../../../theme.dart';
import '../../../widgets/page_banner.dart';
import '../../../widgets/top_toast.dart';

/// 版本管理页(与管理版同构):二级侧栏列历史版本。单击版本行单独查看该版本(只读);
/// Ctrl+单击点选两个版本做统一内联对比(红 − 删除 / 绿 + 新增,基线=较旧版本)。
/// 每行右侧有拷贝按钮,右键行/版本片弹菜单(拷贝配置 / 回滚配置,不改动当前选中态)。
/// 回滚为显式确认:取历史 payload 回填唯一数据源,
/// 走正常防抖自动保存落盘(回滚本身产生新版本,链可追溯)。
/// 历史 payload 只作本页本地状态,绝不直接写 AppState.config。
class VersionsPage extends StatefulWidget {
  final AppState state;
  const VersionsPage({super.key, required this.state});

  @override
  State<VersionsPage> createState() => _VersionsPageState();
}

class _VersionsPageState extends State<VersionsPage> {
  List<ConfigHistEntry> _hist = const [];
  String _histErr = '';
  List<int> _picked = const []; // 0~2 个版本:1=单看,2=对比
  final Map<int, Map<String, dynamic>> _details = {};
  final Set<int> _loading = {};
  final Map<int, String> _errs = {};
  SavePhase _lastPhase = SavePhase.idle;

  bool get _comparing => _picked.length == 2;
  int get _base => _comparing ? math.min(_picked[0], _picked[1]) : -1;
  int get _target => _comparing ? math.max(_picked[0], _picked[1]) : -1;

  @override
  void initState() {
    super.initState();
    _lastPhase = widget.state.savePhase;
    widget.state.addListener(_onState);
    // ignore: discarded_futures
    _loadHist();
  }

  @override
  void dispose() {
    widget.state.removeListener(_onState);
    super.dispose();
  }

  // 自动保存/回滚落盘完成后刷新历史列表(新→旧)。
  void _onState() {
    final ph = widget.state.savePhase;
    if (_lastPhase != SavePhase.saved && ph == SavePhase.saved) _loadHist();
    _lastPhase = ph;
  }

  Future<void> _loadHist() async {
    try {
      final items = await widget.state.client.configHistory();
      if (!mounted) return;
      setState(() {
        _hist = items;
        _histErr = '';
        _picked = [
          for (final v in _picked)
            if (items.any((e) => e.version == v)) v,
        ];
      });
      // 默认选最新一条;已选版本被清掉时回落
      if (_picked.isEmpty && items.isNotEmpty) {
        _pick(items.first.version, false);
      }
    } catch (e) {
      if (mounted) setState(() => _histErr = '$e');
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
    widget.state.client
        .configHistoryPayload(version)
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
            _errs[version] = '$e';
          });
        });
  }

  int _savedAtOf(int v) {
    for (final e in _hist) {
      if (e.version == v) return e.savedAt;
    }
    return 0;
  }

  /// 拷贝指定历史版本(行内拷贝按钮/右键菜单/顶部按钮):payload 未加载就先拉取并缓存,
  /// 只写配置域。
  Future<void> _copyVersion(int v) async {
    try {
      final cached = _details[v];
      final payload =
          cached ?? await widget.state.client.configHistoryPayload(v);
      if (!mounted) return;
      if (cached == null) setState(() => _details[v] = payload);
      await Clipboard.setData(
        ClipboardData(
          text: const JsonEncoder.withIndent(
            '    ',
          ).convert(_configOnly(payload)),
        ),
      );
      if (mounted) TopToast.show(context, '已拷贝 v$v 配置 JSON(仅配置项)');
    } catch (e) {
      if (mounted) TopToast.show(context, '拷贝 v$v 失败:$e', error: true);
    }
  }

  /// 版本行/版本片右键菜单:拷贝配置 / 回滚配置(不改动当前选中态)。
  Future<void> _rowMenu(Offset pos, int v) async {
    final overlay = Overlay.of(context).context.findRenderObject()! as RenderBox;
    final picked = await showMenu<String>(
      context: context,
      position: RelativeRect.fromRect(
        pos & const Size(1, 1),
        Offset.zero & overlay.size,
      ),
      shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(12)),
      menuPadding: const EdgeInsets.all(6),
      items: const [
        VersionMenuItem(
          key: Key('menu-copy'),
          value: 'copy',
          icon: Icons.copy_all,
          label: '拷贝配置',
        ),
        VersionMenuItem(
          key: Key('menu-rollback'),
          value: 'rollback',
          icon: Icons.history,
          label: '回滚配置',
        ),
      ],
    );
    if (!mounted || picked == null) return;
    if (picked == 'copy') await _copyVersion(v);
    if (picked == 'rollback') await _rollback(v);
  }

  Future<void> _rollback([int? version]) async {
    final v = version ?? (_picked.length == 1 ? _picked[0] : -1);
    if (v < 0) return;
    final ok = await showDialog<bool>(
      context: context,
      builder: (c) => AlertDialog(
        title: Text('回滚到版本 v$v'),
        content: Text(
          '当前配置将替换为 ${_fmtFull(_savedAtOf(v))} 保存的内容,\n'
          '并作为新版本自动保存。',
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
      final payload = await widget.state.client.configHistoryPayload(v);
      widget.state.setConfigJson(
        const JsonEncoder.withIndent('    ').convert(payload),
      );
      if (mounted) TopToast.show(context, '已回滚到 v$v,自动保存中');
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
    await widget.state.mergeConfigAndSave(m);
    if (!mounted) return;
    if (widget.state.savePhase == SavePhase.failed) {
      TopToast.show(context, '新建失败:${widget.state.saveError}', error: true);
      return;
    }
    await _loadHist();
    if (mounted && _hist.isNotEmpty) {
      TopToast.show(context, '已新建版本 v${_hist.first.version}');
    }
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
      listenable: widget.state,
      builder: (context, _) {
        final narrow = MediaQuery.of(context).size.width < 720;
        final versionBadge = _hist.isNotEmpty
            ? Container(
                padding: const EdgeInsets.symmetric(
                  horizontal: 9,
                  vertical: 3,
                ),
                decoration: BoxDecoration(
                  color: t.primarySoft,
                  borderRadius: BorderRadius.circular(99),
                ),
                child: Text(
                  '当前版本 ${_hist.first.version}',
                  style: TextStyle(
                    fontSize: 11,
                    fontWeight: FontWeight.w700,
                    color: t.primaryInk,
                  ),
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
              onPressed: _picked.length == 1
                  ? () => _copyVersion(_picked[0])
                  : null,
              icon: const Icon(Icons.copy_all, size: 15),
              label: const Text('拷贝配置'),
              style: OutlinedButton.styleFrom(
                minimumSize: const Size(0, 34),
                padding: const EdgeInsets.symmetric(horizontal: 13),
              ),
            ),
            OutlinedButton.icon(
              key: const Key('rollback-btn'),
              onPressed: _picked.length == 1 ? _rollback : null,
              icon: const Icon(Icons.history, size: 15),
              label: const Text('回滚配置'),
              style: OutlinedButton.styleFrom(
                minimumSize: const Size(0, 34),
                padding: const EdgeInsets.symmetric(horizontal: 13),
              ),
            ),
            FilledButton.icon(
              key: const Key('paste-create-btn'),
              onPressed: widget.state.config.isEmpty ? null : _pasteCreate,
              icon: const Icon(Icons.content_paste_go, size: 15),
              label: const Text('新建版本'),
              style: FilledButton.styleFrom(
                minimumSize: const Size(0, 34),
                padding: const EdgeInsets.symmetric(horizontal: 14),
              ),
            ),
          ],
        );
        return Padding(
          padding: const EdgeInsets.fromLTRB(24, 20, 24, 24),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              PageBanner(
                icon: Icons.history,
                breadcrumb: '配置',
                title: '版本管理',
                subtitle: Text(
                    '保存即追加不可变版本;单击查看、Ctrl+单击两版红−/绿+对比;可拷贝/回滚,回滚同样产生新版本',
                    style: TextStyle(fontSize: 12, color: t.dim)),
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
                                text: _picked.length == 2 ? '当前对比 ' : '当前查看 ',
                              ),
                              TextSpan(
                                text: _picked.length == 2
                                    ? 'v${_picked[0]} ↔ v${_picked[1]}'
                                    : 'v${_picked[0]}',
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
              const SizedBox(height: 6),
              Text(
                '单击版本行单独查看该版本;Ctrl+单击点选两个版本做红−/绿+对比;'
                '顶部按钮(作用于单选版本)、行右侧拷贝按钮与右键菜单均可拷贝/回滚版本;'
                '配置改动防抖 1s 自动保存并产生新版本;'
                '新建版本(粘贴 JSON)顶层合并配置键(任务/引擎键保留);'
                '保存时未填写的配置项自动补全(优先沿用当前值,缺省用默认值)',
                style: TextStyle(fontSize: 12, color: t.dim),
              ),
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
                            // 256:vN+使用中徽章+时间戳+行内拷贝按钮单行约 240(对比态再加 ± 标记)
                            width: 256,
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
        for (final e in _hist)
          Padding(
            padding: const EdgeInsets.symmetric(vertical: 1),
            child: GestureDetector(
              behavior: HitTestBehavior.opaque,
              onSecondaryTapUp: (d) => _rowMenu(d.globalPosition, e.version),
              child: InkWell(
                key: Key('version-item-${e.version}'),
                borderRadius: BorderRadius.circular(8),
                onTap: () =>
                    _pick(e.version, HardwareKeyboard.instance.isControlPressed),
                child: Container(
                  padding: const EdgeInsets.symmetric(
                    horizontal: 10,
                    vertical: 8,
                  ),
                  decoration: BoxDecoration(
                    color: _rowBg(t, e.version),
                    borderRadius: BorderRadius.circular(8),
                  ),
                  child: Row(
                    children: [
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
                      if (e.version == _hist.first.version) ...[
                        const SizedBox(width: 7),
                        _currentVersionChip(t, e.version),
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
                          key: Key('copy-version-${e.version}'),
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

  Widget _currentVersionChip(AppTokens t, int version) {
    return Container(
      key: Key('current-version-chip-$version'),
      padding: const EdgeInsets.symmetric(horizontal: 6, vertical: 2),
      decoration: BoxDecoration(
        color: t.primarySoft,
        borderRadius: BorderRadius.circular(99),
      ),
      child: Text(
        '使用中',
        style: TextStyle(
          fontSize: 10,
          fontWeight: FontWeight.w700,
          color: t.primaryInk,
        ),
      ),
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
      key: Key('sign-chip-$v'),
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
                key: Key('version-item-${e.version}'),
                label: Text(
                  e.version == _hist.first.version
                      ? 'v${e.version} · 使用中'
                      : 'v${e.version}',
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

  /// 版本管理只看配置参数:按配置页顶层键过滤,任务/引擎字段不展示。
  Map<String, dynamic> _configOnly(Map<String, dynamic> m) => {
    for (final e in m.entries)
      if (configTopKeys.contains(e.key)) e.key: e.value,
  };

  List<String> _linesOf(int v) => const JsonEncoder.withIndent(
    '    ',
  ).convert(_configOnly(_details[v]!)).split('\n');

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
      final schemaError = validateSevenDomainConfig(value);
      if (schemaError != null) {
        setState(() => _err = schemaError);
        return;
      }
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
              '粘贴配置 JSON(与「拷贝配置」输出同构)。确认后配置顶层键以粘贴为准、'
              '任务/引擎顶层键保留现值,并立即保存为新版本;'
              '未填写的配置项自动补全(优先沿用当前值,缺省用默认值)。',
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
