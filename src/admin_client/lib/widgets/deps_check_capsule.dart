import 'dart:async';
import 'dart:math' as math;

import 'package:flutter/material.dart';

import '../deps_check.dart';
import '../theme.dart';
import '../work_mode.dart';

Color _centerColor(AppTokens t, DepsCenter center) => switch (center) {
      DepsCenter.resource => t.info,
      DepsCenter.model => t.violet,
      DepsCenter.license => t.primary,
    };

Color _centerSoft(AppTokens t, DepsCenter center) => switch (center) {
      DepsCenter.resource => t.infoSoft,
      DepsCenter.model => t.violetSoft,
      DepsCenter.license => t.primarySoft,
    };

IconData _centerIcon(DepsCenter center) => switch (center) {
      DepsCenter.resource => Icons.inventory_2_outlined,
      DepsCenter.model => Icons.auto_awesome_outlined,
      DepsCenter.license => Icons.shield_outlined,
    };

const Map<DepsCenter, String> _kCenterSubtitles = {
  DepsCenter.resource: '运行时 · 媒体资源',
  DepsCenter.model: '中心 · 组件 · 权重',
  DepsCenter.license: '凭据 · 设备 · 会话',
};

const Map<DepsCenter, String> _kCenterDescriptions = {
  DepsCenter.resource: '资源清单 · 媒体工具链 · 蒙版 / 音色 / 字体',
  DepsCenter.model: '中心连接 · 交付组件 · 权重盘点 · 本地模型环境',
  DepsCenter.license: '授权凭据 · 设备绑定 · 会话状态',
};

/// 方案 C 几何:加宽弹窗 + 三中心卡片横排。卡内各段高度固定,三卡按最长清单
/// 对齐等高;窄屏(<700)退化为纵向堆叠,卡片内部结构不变。
const double _kDialogWidth = 830;
const double _kCardGap = 14;
const double _kCompactRowHeight = 52;
const double _kCardActionHeight = 49;

class DepsCheckCapsule extends StatelessWidget {
  final WorkMode currentMode;
  final DepsCheckHandler onCheckDeps;
  final Future<void> Function()? onOpenModelCenter;
  final VoidCallback? onManageLicense;

  const DepsCheckCapsule({
    super.key,
    required this.currentMode,
    required this.onCheckDeps,
    this.onOpenModelCenter,
    this.onManageLicense,
  });

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Material(
      key: const Key('deps-check-capsule'),
      color: t.primarySoft.withValues(alpha: .45),
      shape: const StadiumBorder(),
      clipBehavior: Clip.antiAlias,
      child: InkWell(
        key: const Key('deps-check-switch'),
        onTap: () => showDepsCheckDialog(
          context,
          currentMode: currentMode,
          onCheckDeps: onCheckDeps,
          onOpenModelCenter: onOpenModelCenter,
          onManageLicense: onManageLicense,
        ),
        customBorder: const StadiumBorder(),
        hoverColor: t.primarySoft.withValues(alpha: .65),
        child: SizedBox(
          height: 26,
          child: Padding(
            padding: const EdgeInsets.symmetric(horizontal: 10),
            child: Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                Icon(Icons.fact_check_outlined, size: 14, color: t.primaryInk),
                const SizedBox(width: 7),
                Text(
                  '依赖检查',
                  style: TextStyle(
                    fontSize: 11.5,
                    fontWeight: FontWeight.w500,
                    color: t.primaryInk,
                  ),
                ),
              ],
            ),
          ),
        ),
      ),
    );
  }
}

void showDepsCheckDialog(
  BuildContext context, {
  required WorkMode currentMode,
  required DepsCheckHandler onCheckDeps,
  Future<void> Function()? onOpenModelCenter,
  VoidCallback? onManageLicense,
}) {
  showDialog<void>(
    context: context,
    builder: (_) => _DepsCheckDialog(
      currentMode: currentMode,
      onCheckDeps: onCheckDeps,
      onOpenModelCenter: onOpenModelCenter,
      onManageLicense: onManageLicense,
    ),
  );
}

class _DepsCheckDialog extends StatefulWidget {
  final WorkMode currentMode;
  final DepsCheckHandler onCheckDeps;
  final Future<void> Function()? onOpenModelCenter;
  final VoidCallback? onManageLicense;

  const _DepsCheckDialog({
    required this.currentMode,
    required this.onCheckDeps,
    this.onOpenModelCenter,
    this.onManageLicense,
  });

  @override
  State<_DepsCheckDialog> createState() => _DepsCheckDialogState();
}

class _DepsCheckDialogState extends State<_DepsCheckDialog> {
  List<DepsRow> _rows = const [];
  bool _streaming = false;
  bool _engineDown = false;
  String? _depsError;
  StreamSubscription<DepsFrame>? _sub;

  /// 资源明细副弹窗不持有订阅,靠本计数器与主弹窗同帧投影。
  final ValueNotifier<int> _rev = ValueNotifier<int>(0);

  @override
  void initState() {
    super.initState();
    _rows = initialDepsRows(widget.currentMode);
    _runCheck();
  }

  @override
  void dispose() {
    _sub?.cancel();
    _rev.dispose();
    super.dispose();
  }

  void _runCheck() {
    _sub?.cancel();
    _sub = null;
    setState(() {
      _rows = initialDepsRows(widget.currentMode);
      _streaming = true;
      _engineDown = false;
      _depsError = null;
      _rev.value++;
    });
    _sub = widget.onCheckDeps(widget.currentMode).listen(
      (frame) {
        if (!mounted) return;
        setState(() => _applyFrame(frame));
      },
      onDone: () {
        if (!mounted) return;
        setState(() {
          _streaming = false;
          _rev.value++;
        });
      },
      onError: (Object error) {
        if (!mounted) return;
        setState(() {
          _depsError = '$error';
          _streaming = false;
          _rev.value++;
        });
      },
      cancelOnError: true,
    );
  }

  void _applyFrame(DepsFrame frame) {
    switch (frame.kind) {
      case DepsFrameKind.result:
        final index = _rows.indexWhere((row) => row.id == frame.id);
        if (index < 0) return;
        final current = _rows[index];
        _rows = [..._rows]..[index] = DepsRow(
            frame.id,
            label: current.label,
            description: current.description,
            status: frame.status,
            detail: frame.detail,
          );
        _rev.value++;
      case DepsFrameKind.done:
        _streaming = false;
        _rev.value++;
      case DepsFrameKind.engineDown:
        _engineDown = true;
        _streaming = false;
        _rev.value++;
      case DepsFrameKind.error:
        _depsError = frame.detail;
        _streaming = false;
        _rev.value++;
    }
  }

  List<DepsRow> _centerRows(DepsCenter center) {
    final ids = depsGroupsFor(widget.currentMode)[center]!;
    return [
      for (final id in ids) _rows.firstWhere((row) => row.id == id),
    ];
  }

  String get _footerNote {
    final degraded = _rows.where((row) => row.status == DepsStatus.degraded).length;
    final waiting = _rows.where((row) => row.status == DepsStatus.checking).length;
    if (_engineDown) return '引擎未连接 · 检查已中断';
    if (_depsError != null) return '检查失败 · 可重新检查';
    if (_streaming) return '正在检查 ${_rows.length} 项依赖能力…';
    if (degraded > 0) return '$degraded 项降级可用 · 不影响开始任务';
    if (waiting > 0) return '$waiting 项待完成';
    return '共 ${_rows.length} 项依赖能力 · 全部就绪';
  }

  void _showResourceDetail(BuildContext context) {
    showDialog<void>(
      context: context,
      builder: (_) => _DepsResourceDetailDialog(
        rev: _rev,
        rows: () => _centerRows(DepsCenter.resource),
        streaming: () => _streaming,
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final maxRows = DepsCenter.values
        .map((center) => _centerRows(center).length)
        .reduce(math.max);
    return Dialog(
      key: const Key('deps-check-dialog'),
      backgroundColor: t.surface,
      surfaceTintColor: Colors.transparent,
      insetPadding: const EdgeInsets.symmetric(horizontal: 24, vertical: 24),
      clipBehavior: Clip.antiAlias,
      shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(18)),
      child: ConstrainedBox(
        constraints: BoxConstraints(
          maxWidth: _kDialogWidth,
          maxHeight: MediaQuery.sizeOf(context).height - 48,
        ),
        child: LayoutBuilder(
          builder: (context, cons) {
            final wide = cons.maxWidth >= 700;
            final cards = [
              for (final center in DepsCenter.values)
                _DepsCenterCard(
                  center: center,
                  rows: _centerRows(center),
                  streaming: _streaming,
                  maxRows: maxRows,
                  onOpenResourceDetail: () => _showResourceDetail(context),
                  onOpenModelCenter: widget.onOpenModelCenter,
                  onManageLicense: widget.onManageLicense,
                ),
            ];
            return SizedBox(
              width: cons.maxWidth,
              child: Column(
                mainAxisSize: MainAxisSize.min,
                children: [
                  _DepsHeader(mode: widget.currentMode, rows: _rows),
                  Flexible(
                    fit: FlexFit.loose,
                    child: SingleChildScrollView(
                      key: const Key('deps-list'),
                      padding: const EdgeInsets.all(16),
                      child: wide
                          ? Row(
                              key: const Key('deps-cards'),
                              crossAxisAlignment: CrossAxisAlignment.start,
                              children: [
                                for (var i = 0; i < cards.length; i++) ...[
                                  if (i > 0) const SizedBox(width: _kCardGap),
                                  Expanded(child: cards[i]),
                                ],
                              ],
                            )
                          : Column(
                              key: const Key('deps-cards'),
                              mainAxisSize: MainAxisSize.min,
                              children: [
                                for (var i = 0; i < cards.length; i++) ...[
                                  if (i > 0) const SizedBox(height: _kCardGap),
                                  cards[i],
                                ],
                              ],
                            ),
                    ),
                  ),
                  _DepsNotice(engineDown: _engineDown, depsError: _depsError),
                  _DepsFooter(onRecheck: _runCheck, note: _footerNote),
                ],
              ),
            );
          },
        ),
      ),
    );
  }
}

class _DepsHeader extends StatelessWidget {
  final WorkMode mode;
  final List<DepsRow> rows;
  const _DepsHeader({required this.mode, required this.rows});

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final passed = rows.where((row) => row.status == DepsStatus.pass).length;
    final degraded = rows.where((row) => row.status == DepsStatus.degraded).length;
    final failed = rows.where((row) => row.status == DepsStatus.fail).length;
    final summary = StringBuffer('${mode.label} · $passed/${rows.length} 通过');
    if (degraded > 0) summary.write(' · $degraded 降级');
    if (failed > 0) summary.write(' · $failed 缺失');
    return SizedBox(
      key: const Key('deps-check-header'),
      width: double.infinity,
      height: 72,
      child: Stack(
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(24, 8, 64, 8),
            child: Column(
              mainAxisAlignment: MainAxisAlignment.center,
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  '依赖检查',
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: (Theme.of(context).dialogTheme.titleTextStyle ??
                          Theme.of(context).textTheme.headlineSmall)
                      ?.copyWith(color: t.ink),
                ),
                const SizedBox(height: 3),
                Text(
                  summary.toString(),
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(fontSize: 11, color: t.faint),
                ),
              ],
            ),
          ),
          Positioned(
            top: 8,
            right: 8,
            child: IconButton(
              key: const Key('deps-check-dialog-x'),
              onPressed: () => Navigator.pop(context),
              icon: const Icon(Icons.close, size: 19),
              color: t.faint,
              splashRadius: 16,
            ),
          ),
        ],
      ),
    );
  }
}

class _DepsCenterCard extends StatefulWidget {
  final DepsCenter center;
  final List<DepsRow> rows;
  final bool streaming;
  final int maxRows;
  final VoidCallback onOpenResourceDetail;
  final Future<void> Function()? onOpenModelCenter;
  final VoidCallback? onManageLicense;

  const _DepsCenterCard({
    required this.center,
    required this.rows,
    required this.streaming,
    required this.maxRows,
    required this.onOpenResourceDetail,
    this.onOpenModelCenter,
    this.onManageLicense,
  });

  @override
  State<_DepsCenterCard> createState() => _DepsCenterCardState();
}

class _DepsCenterCardState extends State<_DepsCenterCard> {
  bool _hovered = false;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final center = widget.center;
    final rows = widget.rows;
    final color = _centerColor(t, center);
    final passed = rows.where((row) => row.status == DepsStatus.pass).length;
    final degraded = rows.where((row) => row.status == DepsStatus.degraded).length;
    final failed = rows.where((row) => row.status == DepsStatus.fail).length;
    final waiting = rows.where((row) => row.status == DepsStatus.checking).length;
    final idle = Color.lerp(t.surface, t.faint, .40)!;
    final degradedNames = rows
        .where((row) => row.status == DepsStatus.degraded)
        .map((row) => row.label)
        .join(' · ');
    final failedNames = rows
        .where((row) => row.status == DepsStatus.fail)
        .map((row) => row.label)
        .join(' · ');
    final stateTag = failed > 0
        ? '$failed 缺失'
        : degraded > 0
            ? '$degraded 项降级'
            : widget.streaming
                ? '检查中'
                : waiting > 0
                    ? '$waiting 待完成'
                    : center == DepsCenter.license
                        ? '授权有效'
                        : '全部通过';
    final stateColor = failed > 0
        ? t.danger
        : degraded > 0
            ? t.warn
            : widget.streaming || waiting > 0
                ? t.faint
                : t.success;
    final note = failed > 0
        ? failedNames
        : degraded > 0
            ? degradedNames
            : widget.streaming || waiting > 0
                ? '等待检查结果'
                : rows.first.detail.isNotEmpty
                    ? rows.first.detail
                    : '全部就绪';
    final attention = failed > 0
        ? t.danger.withValues(alpha: .45)
        : degraded > 0
            ? color.withValues(alpha: .35)
            : t.border;
    final dark = Theme.of(context).brightness == Brightness.dark;
    final shadow = dark ? const Color(0x66000000) : const Color(0x12161C28);
    final action = switch (center) {
      DepsCenter.resource => _cardButton(
          context,
          key: const Key('deps-resource-detail'),
          label: '查看资源明细',
          onPressed: widget.onOpenResourceDetail,
        ),
      DepsCenter.model => widget.onOpenModelCenter == null
          ? null
          : _cardButton(
              context,
              key: const Key('deps-open-model-center'),
              label: '打开模型中心 ↗',
              onPressed: () => widget.onOpenModelCenter!(),
              filled: true,
            ),
      DepsCenter.license => widget.onManageLicense == null
          ? null
          : _cardButton(
              context,
              key: const Key('deps-manage-license'),
              label: '管理授权',
              onPressed: widget.onManageLicense!,
            ),
    };
    // 无动作条的卡片把该段高度并入清单区,保证三卡始终等高。
    final bodyHeight = 1 +
        widget.maxRows * _kCompactRowHeight +
        (action == null ? _kCardActionHeight : 0);
    final spareRows = widget.maxRows - rows.length;
    return MouseRegion(
      onEnter: (_) => setState(() => _hovered = true),
      onExit: (_) => setState(() => _hovered = false),
      child: AnimatedContainer(
        duration: const Duration(milliseconds: 150),
        curve: Curves.easeOut,
        clipBehavior: Clip.antiAlias,
        decoration: BoxDecoration(
          color: t.surface,
          borderRadius: BorderRadius.circular(12),
          border: Border.all(
            color: _hovered ? Color.lerp(attention, t.ink, .14)! : attention,
          ),
          boxShadow: [
            BoxShadow(
              color: shadow,
              blurRadius: _hovered ? 4 : 2,
              offset: Offset(0, _hovered ? 2 : 1),
            ),
            BoxShadow(
              color: shadow,
              blurRadius: _hovered ? 20 : 12,
              offset: Offset(0, _hovered ? 8 : 4),
            ),
          ],
        ),
        child: Material(
          key: Key('deps-card-${center.name}'),
          color: t.surface,
          child: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              Padding(
                padding: const EdgeInsets.fromLTRB(14, 14, 14, 10),
                child: SizedBox(
                  height: 38,
                  child: Row(
                    children: [
                      Container(
                        width: 34,
                        height: 34,
                        decoration: BoxDecoration(
                          color: _centerSoft(t, center).withValues(alpha: .55),
                          borderRadius: BorderRadius.circular(9),
                        ),
                        child: Icon(_centerIcon(center), size: 18, color: color),
                      ),
                      const SizedBox(width: 10),
                      Expanded(
                        child: Column(
                          mainAxisAlignment: MainAxisAlignment.center,
                          crossAxisAlignment: CrossAxisAlignment.start,
                          children: [
                            Text(
                              kDepsCenterLabels[center]!,
                              maxLines: 1,
                              overflow: TextOverflow.ellipsis,
                              style: TextStyle(
                                fontSize: 14,
                                fontWeight: FontWeight.w700,
                                height: 1.25,
                                color: t.ink,
                              ),
                            ),
                            const SizedBox(height: 2),
                            Text(
                              _kCenterSubtitles[center]!,
                              maxLines: 1,
                              overflow: TextOverflow.ellipsis,
                              style: TextStyle(
                                fontSize: 11,
                                height: 1.2,
                                color: t.faint,
                              ),
                            ),
                          ],
                        ),
                      ),
                    ],
                  ),
                ),
              ),
              Padding(
                padding: const EdgeInsets.fromLTRB(14, 2, 14, 12),
                child: SizedBox(
                  height: 64,
                  child: Row(
                    children: [
                      SizedBox(
                        width: 64,
                        height: 64,
                        child: Stack(
                          alignment: Alignment.center,
                          children: [
                            Positioned.fill(
                              child: CustomPaint(
                                key: Key('deps-ring-${center.name}'),
                                painter: _DepsRingPainter(
                                  total: rows.length,
                                  passed: passed,
                                  degraded: degraded,
                                  failed: failed,
                                  passColor: t.success,
                                  warnColor: t.warn,
                                  failColor: t.danger,
                                  idleColor: idle,
                                  stroke: 9,
                                ),
                              ),
                            ),
                            Text(
                              '$passed/${rows.length}',
                              key: Key('deps-ring-total-${center.name}'),
                              style: TextStyle(
                                fontSize: 13,
                                height: 1,
                                fontWeight: FontWeight.w700,
                                letterSpacing: -.3,
                                color: t.ink,
                              ),
                            ),
                          ],
                        ),
                      ),
                      const SizedBox(width: 12),
                      Expanded(
                        child: Column(
                          mainAxisAlignment: MainAxisAlignment.center,
                          crossAxisAlignment: CrossAxisAlignment.start,
                          children: [
                            Text(
                              stateTag,
                              key: Key('deps-state-${center.name}'),
                              maxLines: 1,
                              overflow: TextOverflow.ellipsis,
                              style: TextStyle(
                                fontSize: 12,
                                fontWeight: FontWeight.w700,
                                height: 1.25,
                                color: stateColor,
                              ),
                            ),
                            const SizedBox(height: 4),
                            Text(
                              note,
                              key: Key('deps-card-note-${center.name}'),
                              maxLines: 2,
                              overflow: TextOverflow.ellipsis,
                              style: TextStyle(
                                fontSize: 10.5,
                                height: 1.5,
                                color: t.dim,
                              ),
                            ),
                          ],
                        ),
                      ),
                    ],
                  ),
                ),
              ),
              SizedBox(
                height: bodyHeight,
                child: Column(
                  mainAxisSize: MainAxisSize.min,
                  children: [
                    Container(height: 1, color: t.border),
                    for (var i = 0; i < rows.length; i++)
                      _DepsCompactRow(
                        key: ValueKey(rows[i].id),
                        row: rows[i],
                        depsLoading: widget.streaming,
                        last: i == rows.length - 1,
                      ),
                    // 余量不足两行时不放占位说明,避免图标+两行文字溢出。
                    if (spareRows >= 2)
                      Expanded(
                        child: Padding(
                          padding: const EdgeInsets.symmetric(
                            horizontal: 14,
                            vertical: 14,
                          ),
                          child: Center(
                            child: Column(
                              mainAxisSize: MainAxisSize.min,
                              children: [
                                Icon(
                                  _centerIcon(center),
                                  size: 22,
                                  color: t.faint.withValues(alpha: .8),
                                ),
                                const SizedBox(height: 6),
                                Text(
                                  _kCenterDescriptions[center]!,
                                  textAlign: TextAlign.center,
                                  maxLines: 2,
                                  overflow: TextOverflow.ellipsis,
                                  style: TextStyle(
                                    fontSize: 10.5,
                                    height: 1.6,
                                    color: t.faint,
                                  ),
                                ),
                              ],
                            ),
                          ),
                        ),
                      ),
                  ],
                ),
              ),
              if (action != null)
                Column(
                  mainAxisSize: MainAxisSize.min,
                  children: [
                    Container(height: 1, color: t.border),
                    Padding(
                      padding: const EdgeInsets.symmetric(
                        horizontal: 12,
                        vertical: 10,
                      ),
                      child: SizedBox(
                        width: double.infinity,
                        height: 28,
                        child: action,
                      ),
                    ),
                  ],
                ),
            ],
          ),
        ),
      ),
    );
  }

  Widget _cardButton(
    BuildContext context, {
    required Key key,
    required String label,
    required VoidCallback onPressed,
    bool filled = false,
  }) {
    final t = context.tokens;
    const textStyle = TextStyle(fontSize: 11.5, fontWeight: FontWeight.w600);
    final shape = RoundedRectangleBorder(borderRadius: BorderRadius.circular(8));
    if (filled) {
      return FilledButton(
        key: key,
        onPressed: onPressed,
        style: FilledButton.styleFrom(
          padding: const EdgeInsets.symmetric(horizontal: 10),
          minimumSize: const Size(0, 28),
          tapTargetSize: MaterialTapTargetSize.shrinkWrap,
          textStyle: textStyle,
          shape: shape,
        ),
        child: Text(label),
      );
    }
    return OutlinedButton(
      key: key,
      onPressed: onPressed,
      style: OutlinedButton.styleFrom(
        padding: const EdgeInsets.symmetric(horizontal: 10),
        minimumSize: const Size(0, 28),
        tapTargetSize: MaterialTapTargetSize.shrinkWrap,
        foregroundColor: t.ink,
        side: BorderSide(color: t.border),
        textStyle: textStyle,
        shape: shape,
      ),
      child: Text(label),
    );
  }
}

class _DepsCompactRow extends StatefulWidget {
  final DepsRow row;
  final bool depsLoading;
  final bool last;
  const _DepsCompactRow({
    super.key,
    required this.row,
    required this.depsLoading,
    required this.last,
  });

  @override
  State<_DepsCompactRow> createState() => _DepsCompactRowState();
}

class _DepsCompactRowState extends State<_DepsCompactRow>
    with SingleTickerProviderStateMixin {
  late final AnimationController _check;

  @override
  void initState() {
    super.initState();
    _check = AnimationController(
      vsync: this,
      duration: const Duration(milliseconds: 340),
    );
    if (widget.row.status == DepsStatus.pass) _check.value = 1.0;
  }

  @override
  void didUpdateWidget(_DepsCompactRow oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.row.status != DepsStatus.pass &&
        widget.row.status == DepsStatus.pass) {
      _check.forward(from: 0);
    }
  }

  @override
  void dispose() {
    _check.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final status = widget.row.status;
    final accent = switch (status) {
      DepsStatus.pass => t.success,
      DepsStatus.degraded => t.warn,
      DepsStatus.fail => t.danger,
      DepsStatus.checking => t.faint,
    };
    final background = switch (status) {
      DepsStatus.pass => t.surface,
      DepsStatus.degraded => Color.lerp(t.surface, t.warnSoft, .20)!,
      DepsStatus.fail => Color.lerp(t.surface, t.dangerSoft, .22)!,
      DepsStatus.checking => t.faint.withValues(alpha: .025),
    };
    final second = status == DepsStatus.checking
        ? (widget.depsLoading
            ? '正在检查，结果将在此处显示…'
            : '检查已暂停，可重新检查')
        : widget.row.detail.isNotEmpty
            ? widget.row.detail
            : widget.row.description;
    final secondColor = switch (status) {
      DepsStatus.pass => Color.lerp(t.dim, t.success, .35)!,
      DepsStatus.degraded => t.warn,
      DepsStatus.fail => t.danger,
      DepsStatus.checking => t.dim,
    };
    return Container(
      key: Key('deps-row-${widget.row.id}'),
      height: _kCompactRowHeight,
      padding: const EdgeInsets.symmetric(horizontal: 12),
      decoration: BoxDecoration(
        color: background,
        border: widget.last
            ? null
            : Border(
                bottom: BorderSide(color: Color.lerp(t.border, t.surface, .35)!),
              ),
      ),
      child: Row(
        children: [
          Expanded(
            child: Column(
              mainAxisAlignment: MainAxisAlignment.center,
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                SizedBox(
                  height: 17,
                  child: Align(
                    alignment: Alignment.centerLeft,
                    child: Text(
                      widget.row.label,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(
                        fontSize: 12.5,
                        fontWeight: FontWeight.w700,
                        height: 1.2,
                        color: t.ink,
                      ),
                    ),
                  ),
                ),
                const SizedBox(height: 2),
                SizedBox(
                  height: 14,
                  child: Align(
                    alignment: Alignment.centerLeft,
                    child: Text(
                      second,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(
                        fontSize: 10.5,
                        height: 1.2,
                        color: secondColor,
                      ),
                    ),
                  ),
                ),
              ],
            ),
          ),
          const SizedBox(width: 8),
          _StatusBadge(
            status: status,
            accent: accent,
            check: _check,
            depsLoading: widget.depsLoading,
          ),
        ],
      ),
    );
  }
}

/// 资源中心明细副弹窗:三行完整详单(标签/说明/结果),实时投影主弹窗状态。
class _DepsResourceDetailDialog extends StatelessWidget {
  final ValueNotifier<int> rev;
  final List<DepsRow> Function() rows;
  final bool Function() streaming;
  const _DepsResourceDetailDialog({
    required this.rev,
    required this.rows,
    required this.streaming,
  });

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Dialog(
      key: const Key('deps-resource-detail-dialog'),
      backgroundColor: t.surface,
      surfaceTintColor: Colors.transparent,
      insetPadding: const EdgeInsets.symmetric(horizontal: 24, vertical: 24),
      clipBehavior: Clip.antiAlias,
      shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(18)),
      child: ConstrainedBox(
        constraints: BoxConstraints(
          maxWidth: 672,
          maxHeight: MediaQuery.sizeOf(context).height - 48,
        ),
        child: SizedBox(
          width: 672,
          child: ValueListenableBuilder<int>(
            valueListenable: rev,
            builder: (context, _, _) {
              final list = rows();
              final loading = streaming();
              return Column(
                mainAxisSize: MainAxisSize.min,
                children: [
                  SizedBox(
                    height: 64,
                    width: double.infinity,
                    child: Stack(
                      children: [
                        Padding(
                          padding: const EdgeInsets.fromLTRB(24, 8, 64, 8),
                          child: Column(
                            mainAxisAlignment: MainAxisAlignment.center,
                            crossAxisAlignment: CrossAxisAlignment.start,
                            children: [
                              Text(
                                '资源中心 · 明细',
                                maxLines: 1,
                                overflow: TextOverflow.ellipsis,
                                style: TextStyle(
                                  fontSize: 16,
                                  fontWeight: FontWeight.w700,
                                  color: t.ink,
                                ),
                              ),
                              const SizedBox(height: 3),
                              Text(
                                '${list.length} 项 · 与主弹窗同步更新',
                                maxLines: 1,
                                overflow: TextOverflow.ellipsis,
                                style: TextStyle(fontSize: 11, color: t.faint),
                              ),
                            ],
                          ),
                        ),
                        Positioned(
                          top: 8,
                          right: 8,
                          child: IconButton(
                            key: const Key('deps-resource-detail-x'),
                            onPressed: () => Navigator.pop(context),
                            icon: const Icon(Icons.close, size: 19),
                            color: t.faint,
                            splashRadius: 16,
                          ),
                        ),
                      ],
                    ),
                  ),
                  Flexible(
                    fit: FlexFit.loose,
                    child: SingleChildScrollView(
                      padding: const EdgeInsets.fromLTRB(24, 12, 24, 0),
                      child: Column(
                        mainAxisSize: MainAxisSize.min,
                        children: [
                          for (final row in list)
                            _DepsRowWidget(
                              key: ValueKey(row.id),
                              row: row,
                              depsLoading: loading,
                              centerColor: t.info,
                            ),
                        ],
                      ),
                    ),
                  ),
                  Container(
                    height: 56,
                    padding: const EdgeInsets.symmetric(horizontal: 24),
                    decoration: BoxDecoration(
                      border: Border(top: BorderSide(color: t.border)),
                    ),
                    child: Row(
                      children: [
                        Expanded(
                          child: Text(
                            '明细为实时投影 · 关闭后以主弹窗为准',
                            maxLines: 1,
                            overflow: TextOverflow.ellipsis,
                            style: TextStyle(fontSize: 11, color: t.faint),
                          ),
                        ),
                        TextButton(
                          key: const Key('deps-resource-detail-close'),
                          onPressed: () => Navigator.pop(context),
                          child: const Text('关闭'),
                        ),
                      ],
                    ),
                  ),
                ],
              );
            },
          ),
        ),
      ),
    );
  }
}

class _DepsRingPainter extends CustomPainter {
  final int total;
  final int passed;
  final int degraded;
  final int failed;
  final Color passColor;
  final Color warnColor;
  final Color failColor;
  final Color idleColor;
  final double stroke;

  const _DepsRingPainter({
    required this.total,
    required this.passed,
    required this.degraded,
    required this.failed,
    required this.passColor,
    required this.warnColor,
    required this.failColor,
    required this.idleColor,
    this.stroke = 19.0,
  });

  @override
  void paint(Canvas canvas, Size size) {
    final center = size.center(Offset.zero);
    final rect = Rect.fromCircle(
      center: center,
      radius: (size.shortestSide - stroke) / 2,
    );
    canvas.drawCircle(
      center,
      rect.width / 2,
      Paint()
        ..style = PaintingStyle.stroke
        ..strokeWidth = stroke
        ..color = idleColor,
    );
    if (total <= 0) return;
    var start = -math.pi / 2;
    void segment(int count, Color color) {
      if (count <= 0) return;
      final sweep = 2 * math.pi * count / total;
      canvas.drawArc(
        rect,
        start,
        sweep,
        false,
        Paint()
          ..style = PaintingStyle.stroke
          ..strokeWidth = stroke
          ..color = color,
      );
      start += sweep;
    }

    segment(passed, passColor);
    segment(degraded, warnColor);
    segment(failed, failColor);
  }

  @override
  bool shouldRepaint(_DepsRingPainter old) =>
      old.total != total ||
      old.passed != passed ||
      old.degraded != degraded ||
      old.failed != failed ||
      old.passColor != passColor ||
      old.warnColor != warnColor ||
      old.failColor != failColor ||
      old.idleColor != idleColor ||
      old.stroke != stroke;
}

class _DepsNotice extends StatelessWidget {
  final bool engineDown;
  final String? depsError;
  const _DepsNotice({required this.engineDown, required this.depsError});

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    if (!engineDown && depsError == null) {
      return const SizedBox.shrink(key: Key('deps-notice'));
    }
    final message =
        engineDown ? '引擎未连接，无法检查依赖；请恢复引擎连接后重检。' : depsError!;
    return SizedBox(
      key: engineDown ? const Key('deps-engine-down') : const Key('deps-error'),
      height: 38,
      child: Padding(
        padding: const EdgeInsets.fromLTRB(25, 8, 24, 6),
        child: Row(
          children: [
            Container(
              width: 5,
              height: 5,
              decoration: BoxDecoration(
                shape: BoxShape.circle,
                color: t.danger,
              ),
            ),
            const SizedBox(width: 8),
            Expanded(
              child: Text(
                message,
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: TextStyle(fontSize: 10.5, color: t.danger),
              ),
            ),
          ],
        ),
      ),
    );
  }
}

class _DepsFooter extends StatelessWidget {
  final VoidCallback onRecheck;
  final String note;
  const _DepsFooter({required this.onRecheck, required this.note});

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Container(
      height: 64,
      padding: const EdgeInsets.symmetric(horizontal: 24, vertical: 12),
      decoration: BoxDecoration(
        color: t.surface,
        border: Border(top: BorderSide(color: t.border)),
      ),
      child: Row(
        children: [
          Expanded(
            child: Text(
              note,
              key: const Key('deps-check-footer-note'),
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
              style: TextStyle(fontSize: 11, color: t.faint),
            ),
          ),
          const SizedBox(width: 12),
          TextButton(
            key: const Key('deps-check-dialog-close'),
            onPressed: () => Navigator.pop(context),
            child: const Text('关闭'),
          ),
          const SizedBox(width: 8),
          SizedBox(
            height: 34,
            child: FilledButton(
              key: const Key('deps-check-recheck'),
              onPressed: onRecheck,
              style: FilledButton.styleFrom(
                padding: const EdgeInsets.symmetric(horizontal: 14),
                shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(9)),
              ),
              child: const Text('重新检查'),
            ),
          ),
        ],
      ),
    );
  }
}

class _DepsRowWidget extends StatefulWidget {
  final DepsRow row;
  final bool depsLoading;
  final Color centerColor;
  const _DepsRowWidget({
    super.key,
    required this.row,
    required this.depsLoading,
    required this.centerColor,
  });

  @override
  State<_DepsRowWidget> createState() => _DepsRowWidgetState();
}

class _DepsRowWidgetState extends State<_DepsRowWidget>
    with SingleTickerProviderStateMixin {
  late final AnimationController _check;

  @override
  void initState() {
    super.initState();
    _check = AnimationController(
      vsync: this,
      duration: const Duration(milliseconds: 340),
    );
    if (widget.row.status == DepsStatus.pass) _check.value = 1.0;
  }

  @override
  void didUpdateWidget(_DepsRowWidget oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.row.status != DepsStatus.pass &&
        widget.row.status == DepsStatus.pass) {
      _check.forward(from: 0);
    }
  }

  @override
  void dispose() {
    _check.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final status = widget.row.status;
    final accent = switch (status) {
      DepsStatus.pass => t.success,
      DepsStatus.degraded => t.warn,
      DepsStatus.fail => t.danger,
      DepsStatus.checking => t.faint,
    };
    final background = switch (status) {
      DepsStatus.pass => t.surface,
      DepsStatus.degraded => Color.lerp(t.surface, t.warnSoft, .20)!,
      DepsStatus.fail => Color.lerp(t.surface, t.dangerSoft, .22)!,
      DepsStatus.checking => t.faint.withValues(alpha: .025),
    };
    final border = switch (status) {
      DepsStatus.pass => Color.lerp(t.border, t.success, .14)!,
      DepsStatus.degraded => Color.lerp(t.border, t.warn, .22)!,
      DepsStatus.fail => Color.lerp(t.border, t.danger, .26)!,
      DepsStatus.checking => t.border,
    };
    final detail = switch (status) {
      DepsStatus.checking => widget.depsLoading
          ? '正在检查，结果将在此处显示…'
          : '检查已暂停，可重新检查',
      _ when widget.row.detail.isNotEmpty => widget.row.detail,
      DepsStatus.pass => '检查通过',
      DepsStatus.degraded => '当前能力可降级使用',
      DepsStatus.fail => '检查未通过，请处理后重新检查',
    };
    return Container(
      key: Key('deps-detail-row-${widget.row.id}'),
      height: 70,
      margin: const EdgeInsets.only(bottom: 6),
      padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 9),
      decoration: BoxDecoration(
        color: background,
        border: Border.all(color: border),
        borderRadius: BorderRadius.circular(11),
      ),
      child: Row(
        children: [
          Container(
            width: 36,
            height: 36,
            decoration: BoxDecoration(
              color: status == DepsStatus.checking
                  ? t.faint.withValues(alpha: .08)
                  : widget.centerColor.withValues(alpha: .12),
              borderRadius: BorderRadius.circular(10),
            ),
            child: Icon(
              _dependencyIcon(widget.row.id),
              size: 19,
              color: status == DepsStatus.checking ? t.faint : widget.centerColor,
            ),
          ),
          const SizedBox(width: 12),
          Expanded(
            child: Column(
              mainAxisAlignment: MainAxisAlignment.center,
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                SizedBox(
                  height: 18,
                  child: Align(
                    alignment: Alignment.centerLeft,
                    child: Text(
                      widget.row.label,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(
                        fontSize: 13,
                        fontWeight: FontWeight.w700,
                        color: t.ink,
                      ),
                    ),
                  ),
                ),
                SizedBox(
                  height: 16,
                  child: Align(
                    alignment: Alignment.centerLeft,
                    child: Text(
                      widget.row.description,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(fontSize: 11, color: t.dim),
                    ),
                  ),
                ),
                SizedBox(
                  height: 16,
                  child: Align(
                    alignment: Alignment.centerLeft,
                    child: Text(
                      detail,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(
                        fontSize: 11,
                        color: status == DepsStatus.fail
                            ? t.danger
                            : status == DepsStatus.degraded
                                ? t.warn
                                : status == DepsStatus.pass
                                    ? Color.lerp(t.dim, t.success, .35)
                                    : t.dim,
                      ),
                    ),
                  ),
                ),
              ],
            ),
          ),
          const SizedBox(width: 12),
          _StatusBadge(
            status: status,
            accent: accent,
            check: _check,
            depsLoading: widget.depsLoading,
            wide: true,
          ),
        ],
      ),
    );
  }

  IconData _dependencyIcon(String id) => switch (id) {
        'assets' => Icons.description_outlined,
        'ffmpeg' => Icons.play_circle_outline,
        'opencl' => Icons.memory_outlined,
        'mask' => Icons.layers_outlined,
        'sidemodel' => Icons.inventory_2_outlined,
        'voices' => Icons.graphic_eq,
        'fonts' => Icons.text_fields,
        'cardkey' || 'localauth' => Icons.vpn_key_outlined,
        'generation' => Icons.cloud_outlined,
        'facedetect' => Icons.face_outlined,
        'modelconfig' => Icons.tune,
        'modelcenter' => Icons.hub_outlined,
        'modelcomponents' => Icons.extension_outlined,
        'modelweights' => Icons.storage_outlined,
        'session' => Icons.badge_outlined,
        'engine' => Icons.dns_outlined,
        _ => Icons.fact_check_outlined,
      };
}

class _StatusBadge extends StatelessWidget {
  final DepsStatus status;
  final Color accent;
  final AnimationController check;
  final bool depsLoading;
  final bool wide;
  const _StatusBadge({
    required this.status,
    required this.accent,
    required this.check,
    required this.depsLoading,
    this.wide = false,
  });

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final tag = switch (status) {
      DepsStatus.pass => '通过',
      DepsStatus.degraded => '降级可用',
      DepsStatus.fail => '缺失',
      DepsStatus.checking => depsLoading ? '检查中' : '待检查',
    };
    final background = switch (status) {
      DepsStatus.pass => t.successSoft,
      DepsStatus.degraded => t.warnSoft,
      DepsStatus.fail => t.dangerSoft,
      DepsStatus.checking => t.faint.withValues(alpha: .10),
    };
    final iconSize = wide ? 13.0 : 12.0;
    return Container(
      width: wide ? 82 : 64,
      height: wide ? 25 : 22,
      decoration: BoxDecoration(
        color: background,
        borderRadius: BorderRadius.circular(7),
      ),
      child: Row(
        mainAxisAlignment: MainAxisAlignment.center,
        children: [
          SizedBox(width: iconSize, height: iconSize, child: _statusIcon(iconSize)),
          SizedBox(width: wide ? 4 : 3),
          Text(
            tag,
            style: TextStyle(
              fontSize: wide ? 10.5 : 10,
              fontWeight: FontWeight.w700,
              color: accent,
              height: 1,
            ),
          ),
        ],
      ),
    );
  }

  Widget _statusIcon(double size) {
    switch (status) {
      case DepsStatus.checking:
        return depsLoading
            ? CircularProgressIndicator(strokeWidth: 1.6, color: accent)
            : Icon(Icons.remove, size: size, color: accent);
      case DepsStatus.pass:
        return ScaleTransition(
          scale: CurvedAnimation(parent: check, curve: Curves.easeOutBack),
          child: FadeTransition(
            opacity: CurvedAnimation(
              parent: check,
              curve: const Interval(0, .6, curve: Curves.easeOut),
            ),
            child: Icon(Icons.check_circle, size: size, color: accent),
          ),
        );
      case DepsStatus.degraded:
        return Icon(Icons.verified_user_outlined, size: size, color: accent);
      case DepsStatus.fail:
        return Icon(Icons.cancel, size: size, color: accent);
    }
  }
}