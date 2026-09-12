import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../api.dart';
import '../export_txt.dart';
import '../state.dart';
import '../theme.dart';
import '../util.dart';
import '../widgets/param_field.dart';
import '../widgets/top_toast.dart';

/// 授权码列表页:筛选 + 游标分页 + 行内徽标;
/// 点行进详情抽屉(全字段脱敏 + 封/解封/解绑 + 该授权码审计链)。
class CardsPage extends StatefulWidget {
  final AdminState state;
  const CardsPage({super.key, required this.state});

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

  Future<void> _nextPage() {
    final stack = [..._cursorStack, _nextCursor];
    return _load(cursor: _nextCursor, cursorStack: stack);
  }

  Future<void> _previousPage() {
    final stack = _cursorStack.take(_cursorStack.length - 1).toList();
    return _load(cursor: stack.isEmpty ? '' : stack.last, cursorStack: stack);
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
        Row(
          children: [
            Text(
              '授权码',
              style: TextStyle(
                fontSize: 21,
                fontWeight: FontWeight.w700,
                color: t.ink,
              ),
            ),
            const Spacer(),
            OutlinedButton.icon(
              onPressed: _loading ? null : _reload,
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
        const SizedBox(height: 14),
        // 筛选条
        Wrap(
          spacing: 10,
          runSpacing: 10,
          crossAxisAlignment: WrapCrossAlignment.center,
          children: [
            SizedBox(
              width: 130,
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
                // 胶囊触发(选定方案B):无边框白底圆头,与筛选输入框区分;仅本页生效
                // fillColor 不能用 t.bg:筛选条就躺在 t.bg 页底上,同色会隐形
                decoration: InputDecoration(
                  labelText: '状态',
                  isDense: true,
                  filled: true,
                  fillColor: t.surface,
                  contentPadding: const EdgeInsets.symmetric(
                    horizontal: 14,
                    vertical: 10,
                  ),
                  border: OutlineInputBorder(
                    borderSide: BorderSide.none,
                    borderRadius: BorderRadius.circular(99),
                  ),
                  enabledBorder: OutlineInputBorder(
                    borderSide: BorderSide.none,
                    borderRadius: BorderRadius.circular(99),
                  ),
                  focusedBorder: OutlineInputBorder(
                    borderSide: BorderSide(color: t.primary),
                    borderRadius: BorderRadius.circular(99),
                  ),
                ),
                onChanged: (v) => setState(() => _status = v ?? ''),
              ),
            ),
            _filterField(_batch, '批次', 130),
            _filterField(_prefix, '授权码前缀', 150),
            _filterField(_machine, '机器码', 190),
            OutlinedButton(
              onPressed: () => _pickDate(true),
              child: Text('始于 ${_dayLabel(_from)}'),
            ),
            OutlinedButton(
              onPressed: () => _pickDate(false),
              child: Text('止于 ${_dayLabel(_to)}'),
            ),
            FilledButton(onPressed: _reload, child: const Text('查询')),
            TextButton(
              onPressed: () => setState(() {
                _status = '';
                _batch.clear();
                _prefix.clear();
                _machine.clear();
                _from = _to = null;
                _reload();
              }),
              child: const Text('重置'),
            ),
          ],
        ),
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

  Widget _filterField(TextEditingController c, String label, double w) =>
      SizedBox(
        width: w,
        child: TextField(
          controller: c,
          style: const TextStyle(fontSize: 13),
          decoration: InputDecoration(labelText: label, isDense: true),
          onSubmitted: (_) => _reload(),
        ),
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
(Color, Color) _statusStyle(AppTokens t, AdminCard c) => switch (c.status) {
      'bound' when c.expired => (t.warn, t.warn.withValues(alpha: .12)),
      'bound' => (t.success, t.successSoft),
      'banned' => (t.danger, t.dangerSoft),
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
      builder: (_) => CardDetailDialog(state: st, card: c),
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
(Color, Color) _statusStyle(AppTokens t, AdminCard c) => switch (c.status) {
      'bound' when c.expired => (t.warn, t.warn.withValues(alpha: .12)),
      'bound' => (t.success, t.successSoft),
      'banned' => (t.danger, t.dangerSoft),
      _ => (t.dim, t.bg),
    };

/// 授权码详情抽屉(宽屏对话框形态):全字段脱敏 + 操作 + 审计链。
class CardDetailDialog extends StatefulWidget {
  final AdminState state;
  final AdminCard card;
  const CardDetailDialog({super.key, required this.state, required this.card});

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

  /// 审计明细兼容改写:服务端新行已是 XXXX-XXXX-XXXX-XXXX 分组明文,原样透传;
  /// 历史行有两种旧形态需重算——旧 ASCII「前4...后4」与线上曾部署过的分组打码
  /// 「XXXX-****-****-XXXX」——均用本卡全长机器码重算为分组明文,使新旧行一致。
  String _auditDetail(String detail) {
    var out = detail;
    // device= 与 machine= 同值属同机重复(激活审计两字段),在原文层去重,
    // 先于下方改写,否则改写后两段格式对不上
    final dup = RegExp(r'machine=(\S+)\s+device=\1(?=\s|$)').firstMatch(out);
    if (dup != null) {
      out = out.replaceFirst(' device=${dup.group(1)}', '');
    }
    // 旧 ASCII 形态:group(3) 有值而 group(4) 缺失 = 更旧的「前8」。两种 ASCII
    // 变体的可见信息里只有前 4 位可靠,故只校验前 4 位归属;不符则保留原文不猜。
    out = out.replaceAllMapped(
      RegExp(
        r'(^|\s)(machine|device)=([0-9A-Fa-f]{4})([0-9A-Fa-f]{4})?\.\.\.([0-9A-Fa-f]{4})?(?=\s|$)',
      ),
      (match) {
        final field = match.group(2)!;
        final full =
            (field == 'device' ? c.deviceId : c.machineHash).toUpperCase();
        if (full.length < 16 ||
            !full.startsWith(match.group(3)!.toUpperCase())) {
          return match.group(0)!;
        }
        return '${match.group(1)}$field=${groupMachine16(full)}';
      },
    );
    // 分组打码形态:可见信息是首 4 位与第 13-16 位,两者共同校验归属后重算。
    out = out.replaceAllMapped(
      RegExp(
        r'(^|\s)(machine|device)=([0-9A-Fa-f]{4})-\*\*\*\*-\*\*\*\*-([0-9A-Fa-f]{4})(?=\s|$)',
      ),
      (match) {
        final field = match.group(2)!;
        final full =
            (field == 'device' ? c.deviceId : c.machineHash).toUpperCase();
        if (full.length < 16 ||
            !full.startsWith(match.group(3)!.toUpperCase()) ||
            full.substring(12, 16) != match.group(4)!.toUpperCase()) {
          return match.group(0)!;
        }
        return '${match.group(1)}$field=${groupMachine16(full)}';
      },
    );
    return out;
  }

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
        // 解绑后果提示:旧机凭据即刻作废(param_key 已轮换),该授权码可在新机器激活
        hint: op == 'unbind' ? '解绑后:旧机器的本地授权立即失效(密钥已轮换),该授权码可在其他电脑重新激活。' : null,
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

  /// 信息小卡:描边白底卡,上小灰标签下取值;hl 关键字段浅蓝高亮;mono 用于码类/时间类取值。
  Widget _cell(
    AppTokens t,
    String label,
    String value, {
    bool mono = false,
    bool hl = false,
  }) =>
      Container(
        width: double.infinity,
        padding: const EdgeInsets.fromLTRB(11, 7, 11, 8),
        decoration: BoxDecoration(
          color: hl ? t.primarySoft.withValues(alpha: .4) : t.surface,
          border: Border.all(
            color: hl
                ? t.primary.withValues(alpha: .3)
                : t.border.withValues(alpha: .45),
          ),
          borderRadius: BorderRadius.circular(AppConst.radiusCtrl),
        ),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text(
              label,
              style: TextStyle(
                fontSize: 11,
                fontWeight: FontWeight.w500,
                color: t.faint,
              ),
            ),
            const SizedBox(height: 2),
            SelectableText(
              value,
              style: TextStyle(
                fontSize: 14,
                color: t.ink,
                fontFamily: mono ? AppConst.fontMono : null,
                fontWeight: FontWeight.w700,
              ),
            ),
          ],
        ),
      );

  /// 两列信息网格:列距/行距 8;奇数项末行右列留空。
  Widget _grid(List<Widget> cells) {
    final rows = <Widget>[];
    for (var i = 0; i < cells.length; i += 2) {
      rows.add(
        Padding(
          padding: const EdgeInsets.only(bottom: 8),
          child: Row(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Expanded(
                child: Padding(
                  padding: const EdgeInsets.only(right: 8),
                  child: cells[i],
                ),
              ),
              Expanded(
                child: i + 1 < cells.length ? cells[i + 1] : const SizedBox(),
              ),
            ],
          ),
        ),
      );
    }
    return Column(children: rows);
  }

  /// 分组标题:文字 + 发丝分隔线。
  Widget _section(AppTokens t, String title) => Padding(
    padding: const EdgeInsets.only(top: 2, bottom: 8),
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

  /// 审计单条:左色条卡(色随动作),动作/时间一行、原因与明细次行。
  /// 色条走 Stack 裁剪而非 Border.left:Flutter 禁止 borderRadius 配非均匀色 Border。
  Widget _auditItem(AppTokens t, AuditRow a, bool last) {
    final detail = [a.reason, _auditDetail(a.detail)]
        .where((s) => s.isNotEmpty)
        .join(' · ');
    return Container(
      margin: EdgeInsets.only(bottom: last ? 0 : 8),
      decoration: BoxDecoration(
        color: t.bg.withValues(alpha: .55),
        border: Border.all(color: t.border.withValues(alpha: .45)),
        borderRadius: BorderRadius.circular(AppConst.radiusCtrl),
      ),
      clipBehavior: Clip.antiAlias,
      child: Stack(
        children: [
          Positioned(
            left: 0,
            top: 0,
            bottom: 0,
            width: 3,
            child: ColoredBox(color: _auditDot(t, a.action)),
          ),
          Padding(
            padding: const EdgeInsets.fromLTRB(15, 8, 12, 8),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Row(
                  children: [
                    Text(
                      a.action,
                      style: TextStyle(
                        fontSize: 12.5,
                        fontWeight: FontWeight.w600,
                        color: t.ink,
                      ),
                    ),
                    const Spacer(),
                    Text(
                      fmtTs(a.ts),
                      style: TextStyle(fontSize: 11, color: t.faint),
                    ),
                  ],
                ),
                if (detail.isNotEmpty)
                  Padding(
                    padding: const EdgeInsets.only(top: 2),
                    child: Text(
                      detail,
                      style: TextStyle(fontSize: 12, color: t.dim),
                    ),
                  ),
              ],
            ),
          ),
        ],
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final (fg, bg) = _statusStyle(t, c);
    return AlertDialog(
      backgroundColor: t.surface,
      content: SizedBox(
        width: 560,
        // 不用 ListView:懒构建会让滚出视口的审计条目不进树(测试/无障碍都找不到)
        child: SingleChildScrollView(
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
            Container(
              padding: const EdgeInsets.fromLTRB(14, 10, 10, 10),
              decoration: BoxDecoration(
                color: bg,
                borderRadius: BorderRadius.circular(AppConst.radiusCard),
                border: Border.all(color: fg.withValues(alpha: .25)),
              ),
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Row(
                    children: [
                      Container(
                        padding: const EdgeInsets.symmetric(
                          horizontal: 9,
                          vertical: 3,
                        ),
                        decoration: BoxDecoration(
                          color: t.surface,
                          borderRadius: BorderRadius.circular(99),
                        ),
                        child: Text(
                          statusLabel(c.status, expired: c.expired),
                          style: TextStyle(
                            fontSize: 11,
                            fontWeight: FontWeight.w700,
                            color: fg,
                          ),
                        ),
                      ),
                      // 激活环境提示(服务端在激活时落卡记录;仅运营可见性,不作裁决)
                      if (c.degraded)
                        _flag(t, '降级采集', '激活时磁盘序列号缺失,机器码仅按网卡计算'),
                      if (c.vmHint)
                        _flag(t, '疑似虚拟机', '激活时检测到虚拟化网卡特征'),
                      const Spacer(),
                      _CopyCodeBtn(c.pk),
                    ],
                  ),
                  const SizedBox(height: 8),
                  SelectableText(
                    c.pk,
                    style: TextStyle(
                      fontSize: 17,
                      fontWeight: FontWeight.w700,
                      fontFamily: AppConst.fontMono,
                      letterSpacing: .5,
                      color: t.ink,
                    ),
                  ),
                ],
              ),
            ),
            const SizedBox(height: 10),
            _section(t, '基本信息'),
            _grid([
              _cell(t, '批次', c.batch.isEmpty ? '-' : c.batch),
              _cell(t, '有效天数', '${c.validDays} 天'),
              _cell(t, '备注', c.note.isEmpty ? '-' : c.note),
              _cell(
                t,
                '机器码',
                c.machineLabel.isEmpty ? '未绑定' : c.machineLabel,
                mono: true,
                hl: c.machineLabel.isNotEmpty,
              ),
            ]),
            _section(t, '时间'),
            _grid([
              _cell(t, '创建', fmtTs(c.createdAt), mono: true),
              _cell(t, '激活', fmtTs(c.activatedAt), mono: true),
              _cell(t, '到期', fmtTs(c.expiresAt), mono: true),
            ]),
            _section(t, '验证'),
            _grid([
              _cell(t, '次数', '${c.verifyCount} 次', hl: c.verifyCount > 0),
              _cell(t, '解绑次数', '${c.unbindCount} 次'),
              _cell(t, '首次', fmtTs(c.firstVerifyAt), mono: true),
              _cell(t, '最近', fmtTs(c.lastVerifyAt), mono: true),
            ]),
            _section(t, '操作'),
            Wrap(
              spacing: 8,
              children: [
                if (c.status != 'banned')
                  FilledButton.icon(
                    onPressed: _busy ? null : () => _op('ban', '封禁'),
                    icon: const Icon(Icons.block, size: 15),
                    label: const Text('封禁'),
                    style: FilledButton.styleFrom(
                      backgroundColor: t.dangerSoft,
                      foregroundColor: t.danger,
                    ),
                  ),
                if (c.status == 'banned')
                  OutlinedButton.icon(
                    onPressed: _busy ? null : () => _op('unban', '解封'),
                    icon: const Icon(Icons.lock_open, size: 15),
                    label: const Text('解封'),
                  ),
                if (c.machineHash.isNotEmpty)
                  OutlinedButton.icon(
                    onPressed: _busy ? null : () => _op('unbind', '解绑'),
                    icon: const Icon(Icons.link_off, size: 15),
                    label: const Text('解绑'),
                  ),
              ],
            ),
            const SizedBox(height: 6),
            _section(t, '审计'),
            if (_audit == null)
              const Padding(
                padding: EdgeInsets.all(12),
                child: Center(child: CircularProgressIndicator()),
              )
            else if (_audit!.isEmpty)
              Text('暂无审计记录', style: TextStyle(fontSize: 12, color: t.faint))
            else
              for (var i = 0; i < _audit!.length; i++)
                _auditItem(t, _audit![i], i == _audit!.length - 1),
            ],
          ),
        ),
      ),
      actions: [
        TextButton(
          onPressed: () => Navigator.of(context).pop(),
          child: const Text('关闭'),
        ),
      ],
    );
  }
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
