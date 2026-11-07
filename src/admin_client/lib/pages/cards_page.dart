import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../api.dart';
import '../export_txt.dart';
import '../state.dart';
import '../theme.dart';
import '../util.dart';
import '../widgets/page_banner.dart';
import '../widgets/param_field.dart';
import '../widgets/top_toast.dart';

/// 授权码列表页:筛选 + 游标分页 + 行内徽标;
/// 点行进详情抽屉(全字段脱敏 + 封/解封/解绑 + 该授权码审计链)。
class CardsPage extends StatefulWidget {
  final AdminState state;

  /// 详情弹窗「查看全部审计记录」:带授权码跳到审计页。
  final void Function(String cardKey)? onOpenAudit;
  const CardsPage({super.key, required this.state, this.onOpenAudit});

  @override
  State<CardsPage> createState() => _CardsPageState();
}

class _CardsPageState extends State<CardsPage> {
  final _batch = TextEditingController();
  final _prefix = TextEditingController();
  final _machine = TextEditingController();
  String _status = ''; // '' | inactive | bound | banned
  DateTime? _from, _to;

  List<AdminCard> _cards = [];
  String _nextCursor = '';
  final _cursorStack = <String>[]; // 上一页游标栈
  bool _loading = false;
  String _error = '';
  String? _prefixError;
  String? _machineError;
  String _filterError = '';
  // 加载序号:过期响应(连续点击查询/翻页期间的旧请求)一律丢弃(审计发现:响应乱序覆盖新数据)
  int _loadSeq = 0;

  AdminState get st => widget.state;

  @override
  void initState() {
    super.initState();
    _reload();
  }

  @override
  void dispose() {
    _batch.dispose();
    _prefix.dispose();
    _machine.dispose();
    super.dispose();
  }

  CardFilter get _filter => CardFilter(
    status: _status,
    batch: _batch.text.trim(),
    keyPrefix: _prefix.text.trim(),
    machine: _machine.text.trim().toUpperCase(),
    from: _from == null ? 0 : _from!.millisecondsSinceEpoch ~/ 1000,
    // 结束日期取当天 23:59:59
    to: _to == null
        ? 0
        : DateTime(
                _to!.year,
                _to!.month,
                _to!.day,
                23,
                59,
                59,
              ).millisecondsSinceEpoch ~/
              1000,
  );

  bool _validateFilters() {
    final prefix = _prefix.text.trim();
    final rawMachine = _machine.text.trim();
    final machine = rawMachine.replaceAll(RegExp(r'[-\s]'), '');
    final prefixError = prefix.isNotEmpty && prefix.length < 4
        ? '至少输入 4 位'
        : null;
    final machineError = rawMachine.isNotEmpty && machine.length < 4
        ? '至少输入 4 位'
        : null;
    final hasDate = _from != null || _to != null;
    final hasLocator =
        prefix.isNotEmpty || machine.isNotEmpty || _batch.text.trim().isNotEmpty;
    final filterError = _status.isNotEmpty && hasDate && !hasLocator
        ? '状态与时间不可单独组合查询，请添加授权码前缀、机器码前缀或批次'
        : '';
    setState(() {
      _prefixError = prefixError;
      _machineError = machineError;
      _filterError = filterError;
    });
    return prefixError == null &&
        machineError == null &&
        filterError.isEmpty;
  }

  Future<void> _query() async {
    if (_validateFilters()) await _reload();
  }

  void _resetFilters() {
    setState(() {
      _status = '';
      _batch.clear();
      _prefix.clear();
      _machine.clear();
      _from = _to = null;
      _prefixError = null;
      _machineError = null;
      _filterError = '';
    });
    _reload();
  }

  Future<void> _load({String cursor = '', List<String>? cursorStack}) async {
    final seq = ++_loadSeq;
    setState(() {
      _loading = true;
      _error = '';
    });
    try {
      final page = await st.api.cards(_filter, cursor: cursor, limit: 50);
      // 过期响应丢弃:期间又发起了更新的加载(翻页/改筛选)
      if (!mounted || seq != _loadSeq) return;
      final cards = [...page.cards]
        ..sort((a, b) {
          final byCreatedAt = b.createdAt.compareTo(a.createdAt);
          return byCreatedAt != 0 ? byCreatedAt : a.pk.compareTo(b.pk);
        });
      setState(() {
        _cursorStack
          ..clear()
          ..addAll(cursorStack ?? const []);
        _cards = cards;
        _nextCursor = page.nextCursor;
      });
    } on ApiException catch (e) {
      if (seq != _loadSeq) return;
      if (!st.handleUnauthorized(e) && mounted) {
        setState(() => _error = e.message);
      }
    } finally {
      if (mounted && seq == _loadSeq) setState(() => _loading = false);
    }
  }

  Future<void> _reload() => _load(cursorStack: const []);

  Future<void> _refresh() async {
    if (_validateFilters()) await _reload();
  }

  Future<void> _nextPage() async {
    if (!_validateFilters()) return;
    final stack = [..._cursorStack, _nextCursor];
    await _load(cursor: _nextCursor, cursorStack: stack);
  }

  Future<void> _previousPage() async {
    if (!_validateFilters()) return;
    final stack = _cursorStack.take(_cursorStack.length - 1).toList();
    await _load(cursor: stack.isEmpty ? '' : stack.last, cursorStack: stack);
  }

  Future<void> _pickDate(bool isFrom) async {
    final now = DateTime.now();
    final d = await showDatePicker(
      context: context,
      initialDate: now,
      firstDate: DateTime(2024),
      lastDate: DateTime(now.year + 1),
    );
    if (d != null) setState(() => isFrom ? _from = d : _to = d);
  }

  String _dayLabel(DateTime? d) => d == null
      ? '不限'
      : '${d.year}-${d.month.toString().padLeft(2, '0')}-${d.day.toString().padLeft(2, '0')}';

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return ListView(
      padding: const EdgeInsets.fromLTRB(24, 20, 24, 24),
      children: [
        PageBanner(
          icon: Icons.key,
          breadcrumb: '授权管理',
          title: '授权码',
          subtitle: Text(
            '生成授权码与封禁/解封/解绑管理;时长自首次绑定起算,解绑换绑不重算',
            style: TextStyle(fontSize: 12, color: t.dim),
          ),
          trailing: Row(
            mainAxisSize: MainAxisSize.min,
            children: [
              OutlinedButton.icon(
                onPressed: _loading ? null : _refresh,
                icon: const Icon(Icons.refresh, size: 15),
                label: const Text('刷新'),
              ),
              const SizedBox(width: 10),
              FilledButton.icon(
                onPressed: _openGenerate,
                icon: const Icon(Icons.add, size: 16),
                label: const Text('生成授权码'),
              ),
            ],
          ),
        ),
        const SizedBox(height: 14),
        // 筛选条
        Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Row(
              children: [
                Expanded(child: _filterField(_batch, '批次')),
                const SizedBox(width: 10),
                Expanded(
                  child: _filterField(
                    _prefix,
                    '授权码前缀',
                    errorText: _prefixError,
                  ),
                ),
                const SizedBox(width: 10),
                Expanded(
                  child: _filterField(
                    _machine,
                    '机器码前缀',
                    errorText: _machineError,
                  ),
                ),
                const SizedBox(width: 10),
                Expanded(
                  child: StyledDropdown(
                    value: _status,
                    options: const ['', 'inactive', 'bound', 'banned'],
                    labelOf: (v) => switch (v) {
                      '' => '全部',
                      'inactive' => '未激活',
                      'bound' => '已激活',
                      'banned' => '已封禁',
                      _ => v,
                    },
                    // 触发器用描边输入框式(方案A);图标保留方案B的小三角(StyledDropdown 内)
                    decoration:
                        const InputDecoration(labelText: '状态', isDense: true),
                    // 选具体子项才显值;「全部」(空值)回到占位态,label 沉回框内
                    showValue: _status.isNotEmpty,
                    onChanged: (v) => setState(() => _status = v ?? ''),
                  ),
                ),
                const SizedBox(width: 10),
                Expanded(
                  child: OutlinedButton(
                    onPressed: () => _pickDate(true),
                    child: Stack(
                      alignment: Alignment.center,
                      children: [
                        const ExcludeSemantics(
                          child: Opacity(
                            opacity: 0,
                            child: Text('0000-00-00'),
                          ),
                        ),
                        Text(_from == null ? '始于 不限' : _dayLabel(_from)),
                      ],
                    ),
                  ),
                ),
                const SizedBox(width: 10),
                Expanded(
                  child: OutlinedButton(
                    onPressed: () => _pickDate(false),
                    child: Stack(
                      alignment: Alignment.center,
                      children: [
                        const ExcludeSemantics(
                          child: Opacity(
                            opacity: 0,
                            child: Text('0000-00-00'),
                          ),
                        ),
                        Text(_to == null ? '止于 不限' : _dayLabel(_to)),
                      ],
                    ),
                  ),
                ),
              ],
            ),
            const SizedBox(height: 12),
            Row(
              children: [
                Icon(Icons.filter_alt_outlined, size: 14, color: t.faint),
                const SizedBox(width: 6),
                Expanded(
                  child: Text(
                    '按批次、前缀、状态或时间筛选',
                    style: TextStyle(fontSize: 11, color: t.faint),
                  ),
                ),
                FilledButton.icon(
                  onPressed: _query,
                  style: FilledButton.styleFrom(
                    minimumSize: const Size(104, 42),
                  ),
                  icon: const Icon(Icons.search, size: 16),
                  label: const Text('查询'),
                ),
                const SizedBox(width: 10),
                OutlinedButton.icon(
                  onPressed: _resetFilters,
                  style: OutlinedButton.styleFrom(
                    minimumSize: const Size(104, 42),
                  ),
                  icon: const Icon(Icons.replay, size: 16),
                  label: const Text('重置'),
                ),
              ],
            ),
          ],
        ),
        const SizedBox(height: 14),
        if (_filterError.isNotEmpty)
          Container(
            margin: const EdgeInsets.only(bottom: 12),
            padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 9),
            decoration: BoxDecoration(
              color: t.dangerSoft,
              borderRadius: BorderRadius.circular(8),
            ),
            child: Text(
              _filterError,
              style: TextStyle(fontSize: 12.5, color: t.danger),
            ),
          ),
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
        if (_loading && _cards.isEmpty)
          const Padding(
            padding: EdgeInsets.all(40),
            child: Center(child: CircularProgressIndicator()),
          )
        else if (_cards.isEmpty)
          Card(
            child: Padding(
              padding: const EdgeInsets.symmetric(vertical: 48),
              child: Center(
                child: Text(
                  '没有匹配的授权码',
                  style: TextStyle(fontSize: 13, color: t.faint),
                ),
              ),
            ),
          )
        else ...[
          _cardHeader(t),
          for (final c in _cards) _cardRow(t, c),
        ],
        // 分页
        if (_cursorStack.isNotEmpty || _nextCursor.isNotEmpty)
          Padding(
            padding: const EdgeInsets.only(top: 8),
            child: Row(
              mainAxisAlignment: MainAxisAlignment.center,
              children: [
                // 加载中禁翻页:否则会把旧筛选的游标发给新查询(审计发现:游标串页)
                OutlinedButton(
                  onPressed: _loading || _cursorStack.isEmpty
                      ? null
                      : _previousPage,
                  child: const Text('上一页'),
                ),
                const SizedBox(width: 12),
                Text(
                  '第 ${_cursorStack.length + 1} 页',
                  style: TextStyle(fontSize: 12.5, color: t.dim),
                ),
                const SizedBox(width: 12),
                OutlinedButton(
                  onPressed: _loading || _nextCursor.isEmpty ? null : _nextPage,
                  child: const Text('下一页'),
                ),
              ],
            ),
          ),
      ],
    );
  }

  Widget _filterField(
    TextEditingController c,
    String label, {
    String? errorText,
  }) => TextField(
    controller: c,
    style: const TextStyle(fontSize: 13),
    decoration: InputDecoration(
      labelText: label,
      isDense: true,
      errorText: errorText,
    ),
    onSubmitted: (_) => _query(),
  );

  Widget _cardHeader(AppTokens t) => DefaultTextStyle.merge(
    style: TextStyle(
      fontSize: 11.5,
      fontWeight: FontWeight.w600,
      fontFamily: 'Consolas',
      color: t.faint,
    ),
    child: Padding(
      padding: const EdgeInsets.fromLTRB(16, 0, 16, 5),
      child: Row(
        children: const [
          SizedBox(width: 200, child: Text('授权码', textAlign: TextAlign.center)),
          SizedBox(width: 94, child: Text('状态', textAlign: TextAlign.center)),
          SizedBox(width: 12),
          Expanded(child: Text('批次', textAlign: TextAlign.center)),
          // 机器码是定长 19 字符分组串,flex 3 保证全屏限宽(1100)下仍有约 166px
          Expanded(flex: 3, child: Text('机器码', textAlign: TextAlign.center)),
          Expanded(flex: 2, child: Text('备注', textAlign: TextAlign.center)),
          SizedBox(
            width: 150,
            child: Text('创建时间', textAlign: TextAlign.center),
          ),
          SizedBox(width: 20),
        ],
      ),
    ),
  );

/// 状态徽标配色:列表行与详情弹窗共用,文案取 statusLabel。
/// 解绑回未激活但已过期的卡与 bound 过期同色系(warn),提醒客服该卡须续期才能再用。
(Color, Color) _statusStyle(AppTokens t, AdminCard c) => switch (c.status) {
      'bound' when c.expired => (t.warn, t.warn.withValues(alpha: .12)),
      'bound' => (t.success, t.successSoft),
      'banned' => (t.danger, t.dangerSoft),
      _ when c.expired => (t.warn, t.warn.withValues(alpha: .12)),
      _ => (t.dim, t.bg),
    };

  Widget _cardRow(AppTokens t, AdminCard c) {
    final (fg, bg) = _statusStyle(t, c);
    final label = statusLabel(c.status, expired: c.expired);
    return DefaultTextStyle.merge(
      style: const TextStyle(fontFamily: 'Consolas'),
      child: Card(
        margin: const EdgeInsets.only(bottom: 5),
        child: InkWell(
          borderRadius: BorderRadius.circular(AppConst.radiusCard),
          onTap: () => _openDetail(c),
          child: Padding(
            padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 8),
            child: Row(
              children: [
                SizedBox(
                  width: 200,
                  child: Center(
                    child: Row(
                      mainAxisSize: MainAxisSize.min,
                      children: [
                        Flexible(
                          fit: FlexFit.loose,
                          child: Text(
                            c.pk,
                            maxLines: 1,
                            overflow: TextOverflow.ellipsis,
                            style: TextStyle(fontSize: 13, color: t.ink),
                          ),
                        ),
                        _CopyCodeBtn(c.pk),
                      ],
                    ),
                  ),
                ),
                SizedBox(
                  width: 94,
                  child: Center(child: _badge(label, fg, bg)),
                ),
                const SizedBox(width: 12),
                Expanded(
                  child: Text(
                    c.batch,
                    style: TextStyle(fontSize: 12, color: t.dim),
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    textAlign: TextAlign.center,
                  ),
                ),
                Expanded(
                  flex: 3,
                  child: Text(
                    c.machineLabel,
                    style: TextStyle(fontSize: 12, color: t.faint),
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    textAlign: TextAlign.center,
                  ),
                ),
                Expanded(
                  flex: 2,
                  child: Text(
                    c.note,
                    style: TextStyle(fontSize: 12, color: t.faint),
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    textAlign: TextAlign.center,
                  ),
                ),
                SizedBox(
                  width: 150,
                  child: Text(
                    fmtTs(c.createdAt),
                    style: TextStyle(fontSize: 12, color: t.faint),
                    textAlign: TextAlign.center,
                  ),
                ),
                const SizedBox(width: 4),
                Icon(Icons.chevron_right, size: 16, color: t.faint),
              ],
            ),
          ),
        ),
      ),
    );
  }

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

  Future<void> _openDetail(AdminCard c) async {
    final changed = await showDialog<bool>(
      context: context,
      builder: (_) => CardDetailDialog(
        state: st,
        card: c,
        onOpenAudit: widget.onOpenAudit,
      ),
    );
    if (changed == true) _reload();
  }

  Future<void> _openGenerate() async {
    final keys = await showDialog<List<String>>(
      context: context,
      builder: (_) => GenerateDialog(state: st),
    );
    if (keys == null || keys.isEmpty || !mounted) return;
    _reload();
    await showDialog(
      context: context,
      builder: (_) => GenerateResultDialog(keys: keys),
    );
  }
}

/// 状态徽标配色:列表行与详情弹窗共用,文案取 statusLabel。
/// 解绑回未激活但已过期的卡与 bound 过期同色系(warn),提醒客服该卡须续期才能再用。
(Color, Color) _statusStyle(AppTokens t, AdminCard c) => switch (c.status) {
      'bound' when c.expired => (t.warn, t.warn.withValues(alpha: .12)),
      'bound' => (t.success, t.successSoft),
      'banned' => (t.danger, t.dangerSoft),
      _ when c.expired => (t.warn, t.warn.withValues(alpha: .12)),
      _ => (t.dim, t.bg),
    };

/// 授权码详情弹窗(方案13:方案04 顶部 + 方案05 生命周期单轨合一)。
/// 标题行 + 四宫格指标;左详情表,右生命周期与最近两条审计接在同一根竖轨上;
/// 完整审计链经「查看全部审计记录」跳转审计页。
class CardDetailDialog extends StatefulWidget {
  final AdminState state;
  final AdminCard card;

  /// 跳转审计页:弹窗先关闭,再由外层切页并带上本卡授权码自动查询。
  final void Function(String cardKey)? onOpenAudit;
  const CardDetailDialog({
    super.key,
    required this.state,
    required this.card,
    this.onOpenAudit,
  });

  @override
  State<CardDetailDialog> createState() => _CardDetailDialogState();
}

class _CardDetailDialogState extends State<CardDetailDialog> {
  List<AuditRow>? _audit;
  bool _busy = false;

  AdminState get st => widget.state;
  AdminCard get c => widget.card;

  @override
  void initState() {
    super.initState();
    _loadAudit();
  }

  Future<void> _loadAudit() async {
    try {
      final rows = await st.api.audit(c.pk);
      if (mounted) setState(() => _audit = rows);
    } on ApiException catch (e) {
      if (!st.handleUnauthorized(e) && mounted) setState(() => _audit = []);
    }
  }

  /// 审计明细明文改写走共享实现(util.auditDetailPlain),本卡全长机器码作重算依据;
  /// 展示前再过 auditDetailZh 把 machine=/device= 等键中文化。
  String _auditDetail(String detail) => auditDetailZh(auditDetailPlain(
    detail,
    deviceId: c.deviceId,
    machineHash: c.machineHash,
  ));

  /// 激活环境提示小徽标(降级采集/疑似虚拟机)。
  Widget _flag(AppTokens t, String label, String tip) => Padding(
    padding: const EdgeInsets.only(right: 8),
    child: Tooltip(
      message: tip,
      child: Container(
        padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 2),
        decoration: BoxDecoration(
          color: t.warn.withValues(alpha: .12),
          borderRadius: BorderRadius.circular(99),
        ),
        child: Text(
          label,
          style: TextStyle(
            fontSize: 11,
            fontWeight: FontWeight.w700,
            color: t.warn,
          ),
        ),
      ),
    ),
  );

  /// 封禁/解封/解绑:二次确认 + 原因必填;失败展示具体 code(需求 14.5)。
  Future<void> _op(String op, String title) async {
    final reason = await showDialog<String>(
      context: context,
      builder: (_) => ReasonConfirmDialog(
        title: title,
        cardKey: c.pk,
        // 解绑后果提示:旧机凭据即刻作废(param_key 已轮换),可在新机激活;
        // 时长从首次绑定起算——解绑/换绑均不重算到期时间,计时继续。
        hint: op == 'unbind' ? '解绑后:旧机器的本地授权立即失效(密钥已轮换),该授权码可在其他电脑重新激活;到期时间不变、计时继续。' : null,
      ),
    );
    if (reason == null || !mounted) return;
    setState(() => _busy = true);
    try {
      await st.api.cardOp(c.pk, op, reason);
      if (mounted) {
        TopToast.show(context, '$title 成功');
        Navigator.of(context).pop(true);
      }
    } on ApiException catch (e) {
      if (!st.handleUnauthorized(e) && mounted) {
        TopToast.show(
          context,
          '$title 失败[${e.code}]: ${e.message}',
          error: true,
        );
        setState(() => _busy = false);
      }
    }
  }

  /// 四宫格指标:左侧图标方块 + 右侧数值/标签,各有强调色与淡彩底。
  Widget _metric(
    AppTokens t,
    IconData icon,
    String value,
    String label, {
    required Color accent,
    required Color soft,
    required Color text,
  }) =>
      Container(
    padding: const EdgeInsets.symmetric(horizontal: 13, vertical: 12),
    decoration: BoxDecoration(
      color: soft,
      borderRadius: BorderRadius.circular(12),
      border: Border.all(color: Color.lerp(soft, accent, .22)!),
    ),
    child: Row(
      children: [
        Container(
          width: 30,
          height: 30,
          decoration: BoxDecoration(
            color: Color.lerp(soft, accent, .18),
            borderRadius: BorderRadius.circular(9),
          ),
          child: Icon(icon, size: 16, color: text),
        ),
        const SizedBox(width: 10),
        Expanded(
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Text(
                value,
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: TextStyle(
                  fontSize: 16,
                  fontWeight: FontWeight.w800,
                  letterSpacing: .2,
                  color: text,
                ),
              ),
              const SizedBox(height: 2),
              Text(label, style: TextStyle(fontSize: 11, color: t.faint)),
            ],
          ),
        ),
      ],
    ),
  );

  /// 详情表行:隔行淡底,标签右对齐定宽,值可选中复制。
  Widget _trow(
    AppTokens t,
    String k,
    String v, {
    bool mono = false,
    required int index,
  }) =>
      Container(
    color: index.isOdd ? Color.lerp(t.surface, t.border, .12) : t.surface,
    padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 9),
    child: Row(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        SizedBox(
          width: 66,
          child: Text(
            k,
            textAlign: TextAlign.right,
            style: TextStyle(fontSize: 12, color: t.faint),
          ),
        ),
        const SizedBox(width: 12),
        Expanded(
          child: SelectableText(
            v,
            style: TextStyle(
              fontSize: 13,
              fontWeight: FontWeight.w700,
              color: t.ink,
              fontFamily: mono ? AppConst.fontMono : null,
              height: 1.4,
            ),
          ),
        ),
      ],
    ),
  );

  /// 分组标题:文字 + 发丝分隔线。
  Widget _section(AppTokens t, String title, {double top = 22}) => Padding(
    padding: EdgeInsets.only(top: top, bottom: 14),
    child: Row(
      children: [
        Text(
          title,
          style: TextStyle(fontSize: 12, fontWeight: FontWeight.w700, color: t.dim),
        ),
        const SizedBox(width: 10),
        Expanded(child: Container(height: 1, color: t.border.withValues(alpha: .55))),
      ],
    ),
  );

  Color _auditDot(AppTokens t, String action) => switch (action) {
    'activate' || 'verify' || 'unban' => t.success,
    'ban' => t.danger,
    'unbind' => t.warn,
    _ => t.faint,
  };

  /// 定亮度强调色:浅色主题把颜色压到指定 HSL 亮度(深调),深色主题原样返回。
  Color _shade(AppTokens t, Color c, double lightness) {
    if (HSLColor.fromColor(t.bg).lightness < .3) return c;
    return HSLColor.fromColor(c).withLightness(lightness).toColor();
  }

  /// 最近两条审计(按时间升序取末两条,展示时新的在前)。
  List<AuditRow> get _recentAudit {
    final rows = [...?_audit]..sort((a, b) => a.ts.compareTo(b.ts));
    return rows.reversed.take(2).toList();
  }

  /// 到期剩余天数(向上取整);已过期返回「已过期」。
  String get _remainingDays {
    if (c.expiresAt <= 0) return '';
    final now = DateTime.now().millisecondsSinceEpoch ~/ 1000;
    final left = ((c.expiresAt - now) / 86400).ceil();
    return left > 0 ? '剩余 $left 天' : '已过期';
  }

  Widget _nodeDot(AppTokens t, _NodeState state) {
    final (Color color, bool hollow) = switch (state) {
      _NodeState.done => (t.success, false),
      _NodeState.current => (t.primary, false),
      _NodeState.danger => (t.danger, false),
      _NodeState.pending => (Color.lerp(t.border, t.dim, .35)!, true),
    };
    return Container(
      width: 10,
      height: 10,
      decoration: BoxDecoration(
        color: hollow ? t.surface : color,
        shape: BoxShape.circle,
        border: Border.all(color: color, width: 2),
        boxShadow: state == _NodeState.current
            ? [BoxShadow(color: t.primarySoft, spreadRadius: 4)]
            : null,
      ),
    );
  }

  /// 生命周期里程碑:时间、标题、说明与可选明细,左侧节点落在共用竖轨上。
  Widget _milestone(
    AppTokens t, {
    required _NodeState state,
    required String when,
    required String title,
    String? note,
    String? extra,
    bool last = false,
  }) =>
      Stack(
    children: [
      Positioned(left: 0, top: 4, child: _nodeDot(t, state)),
      Padding(
        padding: EdgeInsets.only(left: 26, bottom: last ? 6 : 15),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text(
              when,
              style: TextStyle(
                fontSize: 11,
                color: t.faint,
                fontFamily: AppConst.fontMono,
              ),
            ),
            Padding(
              padding: const EdgeInsets.only(top: 1),
              child: Row(
                crossAxisAlignment: CrossAxisAlignment.baseline,
                textBaseline: TextBaseline.alphabetic,
                children: [
                  Text(
                    title,
                    style: TextStyle(
                      fontSize: 13,
                      fontWeight: FontWeight.w800,
                      color: t.ink,
                    ),
                  ),
                  if (note != null && note.isNotEmpty) ...[
                    const SizedBox(width: 8),
                    Flexible(
                      child: Text(
                        note,
                        style: TextStyle(fontSize: 12, color: t.dim),
                      ),
                    ),
                  ],
                ],
              ),
            ),
            if (extra != null && extra.isNotEmpty)
              Padding(
                padding: const EdgeInsets.only(top: 3),
                child: SelectableText(
                  extra,
                  style: TextStyle(
                    fontSize: 11.5,
                    color: t.faint,
                    fontFamily: AppConst.fontMono,
                    height: 1.55,
                  ),
                ),
              ),
          ],
        ),
      ),
    ],
  );

  /// 竖轨上的「里程碑 / 审计」分隔:虚线圆环节点 + 小标题。
  Widget _auditSeparator(AppTokens t) {
    final caption = _audit == null
        ? '最近审计'
        : '最近审计 · 最近 ${_recentAudit.length} 条';
    return Stack(
      children: [
        Positioned(
          left: 0,
          top: 3,
          child: SizedBox(
            width: 10,
            height: 10,
            child: CustomPaint(
              painter: _DashedRing(t.border.withValues(alpha: .95)),
            ),
          ),
        ),
        Padding(
          padding: const EdgeInsets.only(left: 26, top: 1, bottom: 12),
          child: Text(
            caption,
            style: TextStyle(
              fontSize: 11.5,
              fontWeight: FontWeight.w800,
              color: t.dim,
              letterSpacing: .3,
            ),
          ),
        ),
      ],
    );
  }

  /// 审计事件节点:动作与时间一行,原因与明文明细各占一行。
  Widget _auditEvent(AppTokens t, AuditRow a, {required bool last}) {
    final detail = _auditDetail(a.detail);
    final dot = _auditDot(t, a.action);
    return Stack(
      children: [
        Positioned(
          left: 0,
          top: 4,
          child: Container(
            width: 10,
            height: 10,
            decoration: BoxDecoration(
              color: dot,
              shape: BoxShape.circle,
              border: Border.all(color: dot, width: 2),
            ),
          ),
        ),
        Padding(
          padding: EdgeInsets.only(left: 26, bottom: last ? 2 : 13),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Row(
                children: [
                  Text(
                    auditActionLabel(a.action),
                    style: TextStyle(
                      fontSize: 12.5,
                      fontWeight: FontWeight.w800,
                      color: dot,
                    ),
                  ),
                  const SizedBox(width: 8),
                  Text(
                    fmtTs(a.ts),
                    style: TextStyle(
                      fontSize: 11,
                      color: t.faint,
                      fontFamily: AppConst.fontMono,
                    ),
                  ),
                ],
              ),
              if (a.reason.isNotEmpty)
                Padding(
                  padding: const EdgeInsets.only(top: 2),
                  child: Text(
                    a.reason,
                    style: TextStyle(fontSize: 12, color: t.dim),
                  ),
                ),
              if (detail.isNotEmpty)
                Padding(
                  padding: const EdgeInsets.only(top: 3),
                  child: SelectableText(
                    detail,
                    style: TextStyle(
                      fontSize: 11.5,
                      color: t.faint,
                      fontFamily: AppConst.fontMono,
                      height: 1.55,
                    ),
                  ),
                ),
            ],
          ),
        ),
      ],
    );
  }

  /// 左栏:详情表。
  Widget _detailColumn(AppTokens t) => Column(
    crossAxisAlignment: CrossAxisAlignment.start,
    children: [
      _section(t, '详情', top: 0),
      Container(
        clipBehavior: Clip.antiAlias,
        decoration: BoxDecoration(
          border: Border.all(color: t.border.withValues(alpha: .7)),
          borderRadius: BorderRadius.circular(12),
        ),
        child: Column(
          children: [
            _trow(t, '备注', c.note.isEmpty ? '-' : c.note, index: 0),
            _trow(
              t,
              '机器码',
              c.machineLabel.isEmpty ? '未绑定' : c.machineLabel,
              mono: true,
              index: 1,
            ),
            _trow(t, '创建', fmtTs(c.createdAt), mono: true, index: 2),
            _trow(t, '激活', fmtTs(c.activatedAt), mono: true, index: 3),
            _trow(t, '到期', fmtTs(c.expiresAt), mono: true, index: 4),
            _trow(t, '最近验证', fmtTs(c.lastVerifyAt), mono: true, index: 5),
          ],
        ),
      ),
    ],
  );

  /// 右栏:生命周期与最近两条审计共用一根竖轨,底部为审计页跳转。
  Widget _chainColumn(AppTokens t) {
    final items = <Widget>[
      _milestone(
        t,
        state: _NodeState.done,
        when: fmtTs(c.createdAt),
        title: '创建授权码',
        note: c.batch.isEmpty
            ? '生效 ${c.validDays} 天'
            : '批次 ${c.batch} · 生效 ${c.validDays} 天',
      ),
      _milestone(
        t,
        state: c.activatedAt > 0 ? _NodeState.done : _NodeState.pending,
        when: c.activatedAt > 0 ? fmtTs(c.activatedAt) : '待激活',
        title: '激活',
        note: c.machineHash.isEmpty ? '尚未绑定设备' : '设备已绑定',
        extra: c.machineLabel.isEmpty ? null : '机器码=${c.machineLabel}',
      ),
      _milestone(
        t,
        state: c.lastVerifyAt > 0 ? _NodeState.done : _NodeState.pending,
        when: c.lastVerifyAt > 0 ? fmtTs(c.lastVerifyAt) : '暂无验证',
        title: '最近验证',
        note: '累计 ${c.verifyCount} 次',
      ),
      _milestone(
        t,
        state: c.expired || c.status == 'banned'
            ? _NodeState.danger
            : _NodeState.current,
        when: fmtTs(c.expiresAt),
        title: '到期',
        note: _remainingDays,
        last: true,
      ),
      _auditSeparator(t),
    ];
    if (_audit == null) {
      items.add(
        Padding(
          padding: const EdgeInsets.only(left: 26, bottom: 6),
          child: SizedBox(
            width: 18,
            height: 18,
            child: CircularProgressIndicator(strokeWidth: 2, color: t.primary),
          ),
        ),
      );
    } else if (_recentAudit.isEmpty) {
      items.add(
        Padding(
          padding: const EdgeInsets.only(left: 26, bottom: 6),
          child: Text(
            '暂无审计记录',
            style: TextStyle(fontSize: 12, color: t.faint),
          ),
        ),
      );
    } else {
      final recent = _recentAudit;
      for (var i = 0; i < recent.length; i++) {
        items.add(_auditEvent(t, recent[i], last: i == recent.length - 1));
      }
    }
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        _section(t, '生命周期与最近审计', top: 0),
        Stack(
          children: [
            Positioned(
              left: 4,
              top: 10,
              bottom: 18,
              child: Container(
                width: 2,
                color: t.border.withValues(alpha: .8),
              ),
            ),
            Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: items,
            ),
          ],
        ),
        Align(
          alignment: Alignment.centerLeft,
          child: TextButton(
            onPressed: widget.onOpenAudit == null ? null : _openAudit,
            style: TextButton.styleFrom(
              padding: const EdgeInsets.symmetric(horizontal: 2),
              minimumSize: const Size(0, 30),
              tapTargetSize: MaterialTapTargetSize.shrinkWrap,
              foregroundColor: t.primaryInk,
            ),
            child: const Text(
              '查看全部审计记录 →',
              style: TextStyle(fontSize: 12, fontWeight: FontWeight.w800),
            ),
          ),
        ),
      ],
    );
  }

  void _openAudit() {
    Navigator.of(context).pop();
    widget.onOpenAudit!(c.pk);
  }

  /// 标题行:标题 + 授权码胶囊 + 状态徽标 + 环境标志 + 复制/关闭。
  Widget _head(AppTokens t) {
    final (fg, bg) = _statusStyle(t, c);
    return Padding(
      padding: const EdgeInsets.fromLTRB(24, 18, 14, 14),
      child: Row(
        children: [
          Text(
            '授权码详情',
            style: TextStyle(
              fontSize: 17,
              fontWeight: FontWeight.w800,
              color: t.ink,
            ),
          ),
          const SizedBox(width: 10),
          Container(
            padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 3),
            decoration: BoxDecoration(
              color: Color.lerp(t.surface, t.border, .35),
              border: Border.all(color: t.border),
              borderRadius: BorderRadius.circular(7),
            ),
            child: Text(
              c.pk,
              style: TextStyle(
                fontSize: 12.5,
                color: t.dim,
                fontFamily: AppConst.fontMono,
                letterSpacing: .2,
              ),
            ),
          ),
          const SizedBox(width: 10),
          Container(
            padding: const EdgeInsets.symmetric(horizontal: 9, vertical: 3),
            decoration: BoxDecoration(
              color: bg,
              borderRadius: BorderRadius.circular(99),
            ),
            child: Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                Container(
                  width: 5,
                  height: 5,
                  decoration: BoxDecoration(
                    color: fg,
                    shape: BoxShape.circle,
                  ),
                ),
                const SizedBox(width: 5),
                Text(
                  statusLabel(c.status, expired: c.expired),
                  style: TextStyle(
                    fontSize: 11,
                    fontWeight: FontWeight.w700,
                    color: fg,
                  ),
                ),
              ],
            ),
          ),
          if (c.degraded) _flag(t, '降级采集', '激活时磁盘序列号缺失,机器码仅按网卡计算'),
          if (c.vmHint) _flag(t, '疑似虚拟机', '激活时检测到虚拟化网卡特征'),
          const Spacer(),
          Container(
            decoration: BoxDecoration(
              border: Border.all(color: t.border),
              borderRadius: BorderRadius.circular(8),
            ),
            child: _CopyCodeBtn(c.pk),
          ),
          const SizedBox(width: 4),
          InkWell(
            borderRadius: BorderRadius.circular(9),
            onTap: () => Navigator.of(context).pop(),
            child: Padding(
              padding: const EdgeInsets.all(6),
              child: Icon(Icons.close, size: 18, color: t.faint),
            ),
          ),
        ],
      ),
    );
  }

  ButtonStyle _footStyle({required Color fg, Color? bg, Color? border}) =>
      ButtonStyle(
        minimumSize: const WidgetStatePropertyAll(Size(0, 34)),
        padding: const WidgetStatePropertyAll(
          EdgeInsets.symmetric(horizontal: 14),
        ),
        textStyle: const WidgetStatePropertyAll(
          TextStyle(fontSize: 13, fontWeight: FontWeight.w700),
        ),
        shape: WidgetStatePropertyAll(
          RoundedRectangleBorder(borderRadius: BorderRadius.circular(9)),
        ),
        backgroundColor: bg == null ? null : WidgetStatePropertyAll(bg),
        foregroundColor: WidgetStatePropertyAll(fg),
        side: border == null
            ? null
            : WidgetStatePropertyAll(BorderSide(color: border)),
      );

  /// 底部操作条:左侧后果提示,右侧封禁/解禁/解绑/关闭。
  Widget _foot(AppTokens t) => Padding(
    padding: const EdgeInsets.fromLTRB(24, 10, 24, 16),
    child: Row(
      children: [
        Expanded(
          child: Text(
            '解绑后旧机凭据立即失效,该码可在其他电脑重新激活',
            style: TextStyle(fontSize: 11.5, color: t.faint),
          ),
        ),
        if (c.status != 'banned')
          FilledButton.icon(
            onPressed: _busy ? null : () => _op('ban', '封禁'),
            icon: const Icon(Icons.block, size: 15),
            label: const Text('封禁'),
            style: _footStyle(fg: t.danger, bg: t.dangerSoft),
          )
        else
          OutlinedButton.icon(
            onPressed: _busy ? null : () => _op('unban', '解封'),
            icon: const Icon(Icons.lock_open, size: 15),
            label: const Text('解封'),
            style: _footStyle(fg: t.ink, border: t.border),
          ),
        if (c.machineHash.isNotEmpty) ...[
          const SizedBox(width: 8),
          OutlinedButton.icon(
            onPressed: _busy ? null : () => _op('unbind', '解绑'),
            icon: const Icon(Icons.link_off, size: 15),
            label: const Text('解绑'),
            style: _footStyle(fg: t.ink, border: t.border),
          ),
        ],
        const SizedBox(width: 8),
        TextButton(
          onPressed: () => Navigator.of(context).pop(),
          style: _footStyle(fg: t.dim),
          child: const Text('关闭'),
        ),
      ],
    ),
  );

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return AlertDialog(
      backgroundColor: t.surface,
      insetPadding: const EdgeInsets.symmetric(horizontal: 24, vertical: 24),
      titlePadding: EdgeInsets.zero,
      contentPadding: EdgeInsets.zero,
      actionsPadding: EdgeInsets.zero,
      content: SizedBox(
        width: 900,
        // 整块可滚动;不用 ListView,避免懒构建让滚出视口的节点不进树
        child: SingleChildScrollView(
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              _head(t),
              Container(height: 1, color: t.border.withValues(alpha: .7)),
              Padding(
                padding: const EdgeInsets.fromLTRB(24, 16, 24, 4),
                child: Row(
                  children: [
                    Expanded(
                      child: _metric(
                        t,
                        Icons.layers_outlined,
                        c.batch.isEmpty ? '-' : c.batch,
                        '批次',
                        accent: t.primary,
                        soft: t.primarySoft,
                        text: t.primaryInk,
                      ),
                    ),
                    const SizedBox(width: 12),
                    Expanded(
                      child: _metric(
                        t,
                        Icons.schedule,
                        '${c.validDays} 天',
                        '有效天数',
                        accent: t.success,
                        soft: t.successSoft,
                        text: _shade(t, t.success, .24),
                      ),
                    ),
                    const SizedBox(width: 12),
                    Expanded(
                      child: _metric(
                        t,
                        Icons.verified_outlined,
                        '${c.verifyCount} 次',
                        '验证',
                        accent: t.violet,
                        soft: t.violetSoft,
                        text: t.violet,
                      ),
                    ),
                    const SizedBox(width: 12),
                    Expanded(
                      child: _metric(
                        t,
                        Icons.link_off,
                        '${c.unbindCount} 次',
                        '解绑',
                        accent: t.warn,
                        soft: t.warnSoft,
                        text: t.warn,
                      ),
                    ),
                  ],
                ),
              ),
              Padding(
                padding: const EdgeInsets.fromLTRB(24, 16, 24, 8),
                child: Row(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Expanded(flex: 96, child: _detailColumn(t)),
                    const SizedBox(width: 24),
                    Expanded(flex: 104, child: _chainColumn(t)),
                  ],
                ),
              ),
              Container(height: 1, color: t.border.withValues(alpha: .7)),
              _foot(t),
            ],
          ),
        ),
      ),
    );
  }
}

/// 生命周期节点状态:已完成 / 当前 / 已失效 / 待发生。
enum _NodeState { done, current, danger, pending }

/// 竖轨分隔节点用的虚线圆环。
class _DashedRing extends CustomPainter {
  final Color color;
  const _DashedRing(this.color);

  @override
  void paint(Canvas canvas, Size size) {
    final paint = Paint()
      ..color = color
      ..style = PaintingStyle.stroke
      ..strokeWidth = 2;
    final path = Path()
      ..addOval(Rect.fromLTWH(1, 1, size.width - 2, size.height - 2));
    for (final metric in path.computeMetrics()) {
      var d = 0.0;
      const dash = 2.2;
      const gap = 2.0;
      while (d < metric.length) {
        canvas.drawPath(metric.extractPath(d, d + dash), paint);
        d += dash + gap;
      }
    }
  }

  @override
  bool shouldRepaint(covariant _DashedRing old) => old.color != color;
}

/// 封禁/解封/解绑二次确认:原因必填。
class ReasonConfirmDialog extends StatefulWidget {
  final String title;
  final String cardKey;
  final String? hint; // 操作后果提示(如解绑的密钥轮换说明)
  const ReasonConfirmDialog({
    super.key,
    required this.title,
    required this.cardKey,
    this.hint,
  });

  @override
  State<ReasonConfirmDialog> createState() => _ReasonConfirmDialogState();
}

class _ReasonConfirmDialogState extends State<ReasonConfirmDialog> {
  final _reason = TextEditingController();

  @override
  void dispose() {
    _reason.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return AlertDialog(
      backgroundColor: t.surface,
      title: Text(
        '${widget.title}确认',
        style: TextStyle(fontSize: 16, color: t.ink),
      ),
      content: SizedBox(
        width: 420,
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text(
              '将对授权码 ${widget.cardKey} 执行「${widget.title}」,此操作写审计。',
              style: TextStyle(fontSize: 12.5, color: t.dim),
            ),
            if (widget.hint != null) ...[
              const SizedBox(height: 8),
              Container(
                width: double.infinity,
                padding: const EdgeInsets.symmetric(
                  horizontal: 10,
                  vertical: 7,
                ),
                decoration: BoxDecoration(
                  color: t.warn.withValues(alpha: .12),
                  borderRadius: BorderRadius.circular(8),
                ),
                child: Text(
                  widget.hint!,
                  style: TextStyle(fontSize: 12, color: t.warn),
                ),
              ),
            ],
            const SizedBox(height: 14),
            TextField(
              controller: _reason,
              autofocus: true,
              style: TextStyle(fontSize: 13, color: t.ink),
              decoration: const InputDecoration(labelText: '原因(必填,写入审计)'),
              onChanged: (_) => setState(() {}),
            ),
          ],
        ),
      ),
      actions: [
        TextButton(
          onPressed: () => Navigator.of(context).pop(),
          child: const Text('取消'),
        ),
        FilledButton(
          onPressed: _reason.text.trim().isEmpty
              ? null
              : () => Navigator.of(context).pop(_reason.text.trim()),
          child: Text('确认${widget.title}'),
        ),
      ],
    );
  }
}

/// 生成授权码对话框:数量/有效天数/备注校验;批次由服务端静默自动累加分配,用户无需填写。
class GenerateDialog extends StatefulWidget {
  final AdminState state;
  const GenerateDialog({super.key, required this.state});

  @override
  State<GenerateDialog> createState() => _GenerateDialogState();
}

class _GenerateDialogState extends State<GenerateDialog> {
  final _count = TextEditingController(text: '1');
  final _days = TextEditingController(text: '365');
  final _note = TextEditingController();
  bool _busy = false;
  String _error = '';

  @override
  void dispose() {
    _count.dispose();
    _days.dispose();
    _note.dispose();
    super.dispose();
  }

  int get _countNum => int.tryParse(_count.text.trim()) ?? 0;
  int get _daysNum => int.tryParse(_days.text.trim()) ?? 0;

  String? get _countErr =>
      _countNum < 1 || _countNum > 1000 ? '数量须 1..1000' : null;
  String? get _daysErr => _daysNum < 1 ? '有效天数须 ≥1' : null;

  bool get _valid => _countErr == null && _daysErr == null;

  Future<void> _gen() async {
    if (!_valid || _busy) return;
    setState(() {
      _busy = true;
      _error = '';
    });
    try {
      final keys = await widget.state.api.generate(
        count: _countNum,
        batch: '',
        validDays: _daysNum,
        note: _note.text.trim(),
      );
      if (mounted) Navigator.of(context).pop(keys);
    } on ApiException catch (e) {
      if (!widget.state.handleUnauthorized(e) && mounted) {
        setState(
          () => _error = '${e.code.isEmpty ? '' : '[${e.code}] '}${e.message}',
        );
      }
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return AlertDialog(
      backgroundColor: t.surface,
      title: Text('生成授权码', style: TextStyle(fontSize: 16, color: t.ink)),
      content: SizedBox(
        width: 420,
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            Row(
              children: [
                Expanded(
                  child: TextField(
                    controller: _count,
                    keyboardType: TextInputType.number,
                    inputFormatters: [FilteringTextInputFormatter.digitsOnly],
                    decoration: InputDecoration(
                      labelText: '数量',
                      errorText: _countErr,
                    ),
                    onChanged: (_) => setState(() {}),
                  ),
                ),
                const SizedBox(width: 12),
                Expanded(
                  child: TextField(
                    controller: _days,
                    keyboardType: TextInputType.number,
                    inputFormatters: [FilteringTextInputFormatter.digitsOnly],
                    decoration: InputDecoration(
                      labelText: '有效天数(激活起算)',
                      errorText: _daysErr,
                    ),
                    onChanged: (_) => setState(() {}),
                  ),
                ),
              ],
            ),
            const SizedBox(height: 12),
            TextField(
              controller: _note,
              decoration: const InputDecoration(labelText: '备注(可选)'),
            ),
            if (_error.isNotEmpty) ...[
              const SizedBox(height: 12),
              Container(
                width: double.infinity,
                padding: const EdgeInsets.symmetric(
                  horizontal: 12,
                  vertical: 9,
                ),
                decoration: BoxDecoration(
                  color: t.dangerSoft,
                  borderRadius: BorderRadius.circular(8),
                ),
                child: Text(
                  _error,
                  style: TextStyle(fontSize: 12.5, color: t.danger),
                ),
              ),
            ],
          ],
        ),
      ),
      actions: [
        TextButton(
          onPressed: () => Navigator.of(context).pop(),
          child: const Text('取消'),
        ),
        FilledButton(
          onPressed: _valid && !_busy ? _gen : null,
          child: _busy
              ? const SizedBox(
                  width: 16,
                  height: 16,
                  child: CircularProgressIndicator(strokeWidth: 2),
                )
              : const Text('生成'),
        ),
      ],
    );
  }
}

/// 生成成功:明文清单(仅此一次可见),可复制/导出 txt。
class GenerateResultDialog extends StatelessWidget {
  final List<String> keys;
  const GenerateResultDialog({super.key, required this.keys});

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final text = keys.join('\n');
    return AlertDialog(
      backgroundColor: t.surface,
      title: Text(
        '已生成 ${keys.length} 张授权码',
        style: TextStyle(fontSize: 16, color: t.ink),
      ),
      content: SizedBox(
        width: 460,
        height: 320,
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Container(
              padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 7),
              decoration: BoxDecoration(
                color: t.warn.withValues(alpha: .12),
                borderRadius: BorderRadius.circular(8),
              ),
              child: Text(
                '明文仅此一次展示,请立即复制或导出保存',
                style: TextStyle(fontSize: 12, color: t.warn),
              ),
            ),
            const SizedBox(height: 10),
            Expanded(
              child: Container(
                width: double.infinity,
                padding: const EdgeInsets.all(10),
                decoration: BoxDecoration(
                  color: t.bg,
                  border: Border.all(color: t.border),
                  borderRadius: BorderRadius.circular(8),
                ),
                child: SingleChildScrollView(
                  child: SelectableText(
                    text,
                    style: TextStyle(
                      fontSize: 12.5,
                      fontFamily: AppConst.fontMono,
                      color: t.ink,
                      height: 1.7,
                    ),
                  ),
                ),
              ),
            ),
          ],
        ),
      ),
      actions: [
        OutlinedButton.icon(
          onPressed: () async {
            await Clipboard.setData(ClipboardData(text: text));
            if (context.mounted) {
              TopToast.show(context, '已复制 ${keys.length} 张授权码');
            }
          },
          icon: const Icon(Icons.copy, size: 15),
          label: const Text('复制全部'),
        ),
        OutlinedButton.icon(
          onPressed: () async {
            final msg = await exportTxt(
              'cardkeys-${DateTime.now().millisecondsSinceEpoch}.txt',
              text,
            );
            if (msg != null && context.mounted) TopToast.show(context, msg);
          },
          icon: const Icon(Icons.download, size: 15),
          label: const Text('导出 txt'),
        ),
        FilledButton(
          onPressed: () => Navigator.of(context).pop(),
          child: const Text('完成'),
        ),
      ],
    );
  }
}

/// 授权码复制小按钮(列表行与详情标题共用);内层手势拦截,不误触整行开详情。
class _CopyCodeBtn extends StatelessWidget {
  final String code;
  const _CopyCodeBtn(this.code);

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Tooltip(
      message: '复制授权码',
      child: InkWell(
        borderRadius: BorderRadius.circular(6),
        onTap: () async {
          await Clipboard.setData(ClipboardData(text: code));
          if (context.mounted) TopToast.show(context, '已复制授权码');
        },
        child: Padding(
          padding: const EdgeInsets.all(4),
          child: Icon(Icons.copy_all, size: 14, color: t.faint),
        ),
      ),
    );
  }
}
