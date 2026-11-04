import 'dart:async';

import 'package:flutter/material.dart';

import '../deps_check.dart';
import '../theme.dart';
import '../work_mode.dart';

/// 切换回调:成功返回 null,失败返回用户可见原因(进程内换根,不新建进程)。
/// 运行中任务/队列/严格刷新失败门禁在此回调内把关(需求 4.1),红字优先于依赖结论。
typedef WorkModeSwitchHandler = Future<String?> Function(WorkMode target);

/// 各模式一句话简介(对话框卡片用,需求 3.1:定位与适用场景各一条)。
const Map<WorkMode, String> _kModeIntro = {
  WorkMode.traditional: '母版拼接 · 重叠检测 · 批量切片',
  WorkMode.ai: '模板编排 · 素材生成 · 下载分发',
};

/// 右下角工作模式胶囊(需求 2:展示「传统模式/AI模式」,不再展示「产品版本 V2/V3」)。
///
/// 单击弹出对话框,进程内切换工作模式(单一引擎、单一窗口不换)。
class WorkModeCapsule extends StatelessWidget {
  final WorkMode currentMode;
  final WorkModeSwitchHandler onSwitch;

  /// 选定模式后触发依赖检查的引擎侧 SSE 流;为空则对话框不做依赖检查(仅按选定确认)。
  final DepsCheckHandler? onCheckDeps;

  const WorkModeCapsule({
    super.key,
    required this.currentMode,
    required this.onSwitch,
    this.onCheckDeps,
  });

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Material(
      key: const Key('work-mode-capsule'),
      color: t.primarySoft.withValues(alpha: .45),
      shape: const StadiumBorder(),
      clipBehavior: Clip.antiAlias,
      child: InkWell(
        key: const Key('work-mode-switch'),
        onTap: () => showWorkModeDialog(
          context,
          currentMode: currentMode,
          onSwitch: onSwitch,
          onCheckDeps: onCheckDeps,
        ),
        customBorder: const StadiumBorder(),
        hoverColor: t.primarySoft.withValues(alpha: .65),
        child: SizedBox(
          height: 26,
          child: Padding(
            padding: const EdgeInsets.only(left: 8, right: 7),
            child: Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                Container(
                  key: const Key('work-mode-badge'),
                  padding: const EdgeInsets.symmetric(
                    horizontal: 7,
                    vertical: 4,
                  ),
                  decoration: BoxDecoration(
                    color: t.primary,
                    borderRadius: BorderRadius.circular(99),
                  ),
                  child: Text(
                    currentMode.badge,
                    style: TextStyle(
                      fontSize: 10,
                      fontFamily: AppConst.fontMono,
                      fontWeight: FontWeight.w800,
                      height: 1,
                      color: t.surface,
                    ),
                  ),
                ),
                const SizedBox(width: 7),
                Text(
                  '工作模式',
                  style: TextStyle(
                    fontSize: 11.5,
                    fontWeight: FontWeight.w500,
                    color: t.primaryInk,
                  ),
                ),
                const SizedBox(width: 7),
                Icon(Icons.repeat, size: 13, color: t.faint),
              ],
            ),
          ),
        ),
      ),
    );
  }
}

void showWorkModeDialog(
  BuildContext context, {
  required WorkMode currentMode,
  required WorkModeSwitchHandler onSwitch,
  DepsCheckHandler? onCheckDeps,
}) {
  showDialog<void>(
    context: context,
    barrierDismissible: false,
    builder: (dialogContext) => _WorkModeDialog(
      currentMode: currentMode,
      onSwitch: onSwitch,
      onCheckDeps: onCheckDeps,
    ),
  );
}

/// 模式切换对话框(需求 3.1/3.2/3.7~3.12 + 需求 4.1)。
///
/// 流程:两模式简介卡片 → 选定一个(非当前)模式即对其依赖清单单趟并发检查 →
/// 详单每行独立刷新(检查中 → 通过打勾动画 / 降级可用 / 缺失)→ 门禁(任一必备项
/// fail、检查进行中、引擎未连接或传输错误均禁用确认)→ 确认触发进程内切换。
/// 运行中任务门禁在 [onSwitch] 内把关并以红字优先呈现(需求 4.1)。
class _WorkModeDialog extends StatefulWidget {
  final WorkMode currentMode;
  final WorkModeSwitchHandler onSwitch;
  final DepsCheckHandler? onCheckDeps;

  const _WorkModeDialog({
    required this.currentMode,
    required this.onSwitch,
    required this.onCheckDeps,
  });

  @override
  State<_WorkModeDialog> createState() => _WorkModeDialogState();
}

class _WorkModeDialogState extends State<_WorkModeDialog> {
  WorkMode? _selected;
  List<DepsRow> _rows = const [];
  bool _streaming = false;
  bool _engineDown = false;
  String? _depsError;
  String? _switchError;
  bool _switching = false;
  StreamSubscription<DepsFrame>? _sub;

  @override
  void dispose() {
    _sub?.cancel();
    super.dispose();
  }

  bool get _confirmDisabled =>
      _switching ||
      _selected == null ||
      _engineDown ||
      _streaming ||
      _depsError != null ||
      depsRowsBlock(_rows);

  /// 选定一个非当前模式:清红字并对该模式依赖清单发起单趟并发检查(需求 3.2)。
  void _select(WorkMode mode) {
    if (mode == widget.currentMode || _switching) return;
    setState(() {
      _selected = mode;
      _switchError = null;
    });
    _runCheck(mode);
  }

  /// 发起(或重检)一次依赖检查(需求 3.11:重检 = 重新单趟并发全部检查)。
  void _runCheck(WorkMode mode) {
    _sub?.cancel();
    _sub = null;
    final handler = widget.onCheckDeps;
    if (handler == null) {
      // 未接线依赖检查(如仅测胶囊外观):不展示详单,选定即可确认。
      setState(() {
        _rows = const [];
        _streaming = false;
        _engineDown = false;
        _depsError = null;
      });
      return;
    }
    setState(() {
      _rows = initialDepsRows(mode);
      _streaming = true;
      _engineDown = false;
      _depsError = null;
    });
    _sub = handler(mode).listen(
      (frame) {
        if (!mounted) return;
        setState(() => _applyFrame(frame));
      },
      onDone: () {
        if (!mounted) return;
        setState(() => _streaming = false);
      },
      onError: (Object error) {
        if (!mounted) return;
        setState(() {
          _depsError = '$error';
          _streaming = false;
        });
      },
      cancelOnError: true,
    );
  }

  /// 单帧落到详单:结果帧按 id 独立刷新对应行(不等其余,需求 3.8),
  /// 清单外 id(引擎 edition 判定差异)按到达追加;终止/错误/未连接改整体态。
  void _applyFrame(DepsFrame frame) {
    switch (frame.kind) {
      case DepsFrameKind.result:
        final index = _rows.indexWhere((row) => row.id == frame.id);
        final updated = DepsRow(
          frame.id,
          status: frame.status,
          detail: frame.detail,
        );
        if (index >= 0) {
          _rows = [..._rows]..[index] = updated;
        } else {
          _rows = [..._rows, updated];
        }
      case DepsFrameKind.done:
        _streaming = false;
      case DepsFrameKind.engineDown:
        _engineDown = true;
        _streaming = false;
      case DepsFrameKind.error:
        _depsError = frame.detail;
        _streaming = false;
    }
  }

  /// 确认切换:委托 [onSwitch](内含运行中任务门禁,需求 4.1)。成功关框,
  /// 失败以红字优先呈现原因并保留详单。
  Future<void> _confirm() async {
    final target = _selected;
    if (target == null || _confirmDisabled) return;
    setState(() {
      _switching = true;
      _switchError = null;
    });
    final failure = await widget.onSwitch(target);
    if (!mounted) return;
    if (failure == null) {
      Navigator.pop(context);
      return;
    }
    setState(() {
      _switching = false;
      _switchError = failure;
    });
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final selected = _selected;
    return AlertDialog(
      key: const Key('work-mode-dialog'),
      title: const Text('切换工作模式'),
      content: SizedBox(
        width: 520,
        child: SingleChildScrollView(
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              Row(
                children: [
                  for (final mode in WorkMode.values) ...[
                    if (mode != WorkMode.values.first) const SizedBox(width: 12),
                    Expanded(
                      child: _ModeCard(
                        mode: mode,
                        isCurrent: mode == widget.currentMode,
                        isSelected: mode == selected,
                        busy: _switching,
                        onTap: () => _select(mode),
                      ),
                    ),
                  ],
                ],
              ),
              if (_switchError != null) ...[
                const SizedBox(height: 14),
                Container(
                  key: const Key('work-mode-error'),
                  padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 8),
                  decoration: BoxDecoration(
                    color: t.dangerSoft,
                    borderRadius: BorderRadius.circular(8),
                    border: Border.all(color: t.danger.withValues(alpha: .35)),
                  ),
                  child: Row(
                    children: [
                      Icon(Icons.priority_high, size: 15, color: t.danger),
                      const SizedBox(width: 8),
                      Expanded(
                        child: Text(
                          _switchError!,
                          style: TextStyle(
                            fontSize: 12,
                            color: t.danger,
                            height: 1.35,
                          ),
                        ),
                      ),
                    ],
                  ),
                ),
              ],
              if (selected != null) ...[
                const SizedBox(height: 16),
                _DepsPanel(
                  mode: selected,
                  rows: _rows,
                  streaming: _streaming,
                  engineDown: _engineDown,
                  depsError: _depsError,
                  wired: widget.onCheckDeps != null,
                  onRecheck: () => _runCheck(selected),
                ),
              ],
            ],
          ),
        ),
      ),
      actions: [
        TextButton(
          key: const Key('work-mode-dialog-close'),
          onPressed: _switching ? null : () => Navigator.pop(context),
          child: const Text('关闭'),
        ),
        FilledButton(
          key: const Key('work-mode-confirm'),
          onPressed: _confirmDisabled ? null : _confirm,
          child: Text(selected == null ? '确认切换' : '切换到${selected.label}'),
        ),
      ],
    );
  }
}

/// 模式简介卡片(需求 3.1):当前模式标「当前使用」不可选;其余点击即选定并触发检查。
class _ModeCard extends StatelessWidget {
  final WorkMode mode;
  final bool isCurrent;
  final bool isSelected;
  final bool busy;
  final VoidCallback onTap;

  const _ModeCard({
    required this.mode,
    required this.isCurrent,
    required this.isSelected,
    required this.busy,
    required this.onTap,
  });

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final highlighted = isCurrent || isSelected;
    final footer = isCurrent
        ? '当前使用'
        : isSelected
            ? '已选定 · 见下方依赖检查'
            : '点击选择并检查依赖';
    return SizedBox(
      height: 140,
      child: Material(
        color: isCurrent ? t.primarySoft : t.surface,
        shape: RoundedRectangleBorder(
          borderRadius: BorderRadius.circular(12),
          side: BorderSide(
            color: highlighted ? t.primary : t.border,
            width: highlighted ? 1.5 : 1,
          ),
        ),
        child: InkWell(
          key: Key('work-mode-${mode.wire}'),
          borderRadius: BorderRadius.circular(12),
          onTap: (isCurrent || busy) ? null : onTap,
          child: Padding(
            padding: const EdgeInsets.all(16),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Row(
                  mainAxisAlignment: MainAxisAlignment.spaceBetween,
                  children: [
                    Text(
                      mode.label,
                      style: TextStyle(
                        fontSize: 18,
                        fontWeight: FontWeight.w800,
                        color: highlighted ? t.primaryInk : t.ink,
                      ),
                    ),
                    Icon(
                      isCurrent
                          ? Icons.check_circle
                          : isSelected
                              ? Icons.radio_button_checked
                              : Icons.circle_outlined,
                      size: 20,
                      color: highlighted ? t.primary : t.faint,
                    ),
                  ],
                ),
                const SizedBox(height: 8),
                Expanded(
                  child: Text(
                    _kModeIntro[mode] ?? '',
                    style: TextStyle(fontSize: 11.5, height: 1.4, color: t.dim),
                  ),
                ),
                Text(footer, style: TextStyle(fontSize: 12, color: t.dim)),
              ],
            ),
          ),
        ),
      ),
    );
  }
}

/// 依赖详单面板(需求 3.2/3.7/3.8/3.11/3.12):标题 + 重检 + 逐行状态。
/// 引擎未连接/传输错误走整表态并保留重检入口(需求 3.7)。
class _DepsPanel extends StatelessWidget {
  final WorkMode mode;
  final List<DepsRow> rows;
  final bool streaming;
  final bool engineDown;
  final String? depsError;
  final bool wired;
  final VoidCallback onRecheck;

  const _DepsPanel({
    required this.mode,
    required this.rows,
    required this.streaming,
    required this.engineDown,
    required this.depsError,
    required this.wired,
    required this.onRecheck,
  });

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      mainAxisSize: MainAxisSize.min,
      children: [
        Row(
          children: [
            Expanded(
              child: Text(
                '${mode.label}依赖检查',
                style: TextStyle(
                  fontSize: 13,
                  fontWeight: FontWeight.w700,
                  color: t.ink,
                ),
              ),
            ),
            if (streaming)
              Padding(
                padding: const EdgeInsets.only(right: 10),
                child: SizedBox(
                  width: 13,
                  height: 13,
                  child: CircularProgressIndicator(strokeWidth: 2, color: t.primary),
                ),
              ),
            TextButton.icon(
              key: const Key('work-mode-recheck'),
              onPressed: streaming ? null : onRecheck,
              icon: const Icon(Icons.refresh, size: 15),
              label: const Text('重检'),
              style: TextButton.styleFrom(
                foregroundColor: t.primaryInk,
                padding: const EdgeInsets.symmetric(horizontal: 8),
                minimumSize: Size.zero,
                tapTargetSize: MaterialTapTargetSize.shrinkWrap,
              ),
            ),
          ],
        ),
        const SizedBox(height: 6),
        if (!wired)
          Padding(
            padding: const EdgeInsets.symmetric(vertical: 12),
            child: Text(
              '依赖检查未接线',
              style: TextStyle(fontSize: 12, color: t.faint),
            ),
          )
        else if (engineDown)
          _DepsBanner(
            key: const Key('deps-engine-down'),
            icon: Icons.cloud_off,
            color: t.danger,
            background: t.dangerSoft,
            message: '引擎未连接,无法检查依赖;请恢复引擎连接后重检。',
          )
        else if (depsError != null)
          _DepsBanner(
            key: const Key('deps-error'),
            icon: Icons.error_outline,
            color: t.danger,
            background: t.dangerSoft,
            message: depsError!,
          )
        else
          ConstrainedBox(
            constraints: const BoxConstraints(maxHeight: 260),
            child: SingleChildScrollView(
              key: const Key('deps-list'),
              child: Column(
                mainAxisSize: MainAxisSize.min,
                children: [
                  for (final row in rows) _DepsRowWidget(row: row),
                ],
              ),
            ),
          ),
      ],
    );
  }
}

class _DepsBanner extends StatelessWidget {
  final IconData icon;
  final Color color;
  final Color background;
  final String message;

  const _DepsBanner({
    super.key,
    required this.icon,
    required this.color,
    required this.background,
    required this.message,
  });

  @override
  Widget build(BuildContext context) {
    return Container(
      margin: const EdgeInsets.symmetric(vertical: 6),
      padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 10),
      decoration: BoxDecoration(
        color: background,
        borderRadius: BorderRadius.circular(8),
        border: Border.all(color: color.withValues(alpha: .35)),
      ),
      child: Row(
        children: [
          Icon(icon, size: 16, color: color),
          const SizedBox(width: 8),
          Expanded(
            child: Text(
              message,
              style: TextStyle(fontSize: 12, color: color, height: 1.35),
            ),
          ),
        ],
      ),
    );
  }
}

/// 详单单行(需求 3.9/3.10/3.12):状态图标 + 标签 + 明细 + 状态标签。
/// 通过态播放打勾动画(缩放 + 淡入落定),不阻塞对话框关闭与其余交互。
class _DepsRowWidget extends StatefulWidget {
  final DepsRow row;
  const _DepsRowWidget({required this.row});

  @override
  State<_DepsRowWidget> createState() => _DepsRowWidgetState();
}

class _DepsRowWidgetState extends State<_DepsRowWidget>
    with SingleTickerProviderStateMixin {
  late final AnimationController _check;

  @override
  void initState() {
    super.initState();
    // 立即建控制器:late 惰性初始化若拖到 dispose 才首次触发,会在已失活元素上
    // 建 Ticker(向上查 TickerMode 祖先)而崩;非通过态行从不访问 _check,极易踩。
    _check = AnimationController(
      vsync: this,
      duration: const Duration(milliseconds: 340),
    );
    if (widget.row.status == DepsStatus.pass) _check.value = 1.0;
  }

  @override
  void didUpdateWidget(_DepsRowWidget oldWidget) {
    super.didUpdateWidget(oldWidget);
    // 由非通过翻到通过时重放打勾动画(行实例随帧替换,故状态变化可辨)。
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
    final tag = switch (status) {
      DepsStatus.pass => '通过',
      DepsStatus.degraded => '降级可用',
      DepsStatus.fail => '缺失',
      DepsStatus.checking => '检查中',
    };
    return Container(
      key: Key('deps-row-${widget.row.id}'),
      padding: const EdgeInsets.symmetric(vertical: 7, horizontal: 4),
      decoration: BoxDecoration(
        border: Border(
          bottom: BorderSide(color: t.border.withValues(alpha: .6)),
        ),
      ),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          SizedBox(width: 20, height: 20, child: _statusIcon(status, accent)),
          const SizedBox(width: 10),
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  widget.row.label,
                  style: TextStyle(
                    fontSize: 12.5,
                    fontWeight: FontWeight.w600,
                    color: t.ink,
                    height: 1.3,
                  ),
                ),
                if (widget.row.detail.isNotEmpty)
                  Padding(
                    padding: const EdgeInsets.only(top: 2),
                    child: Text(
                      widget.row.detail,
                      style: TextStyle(
                        fontSize: 11,
                        height: 1.3,
                        color: status == DepsStatus.fail ? t.danger : t.dim,
                      ),
                    ),
                  ),
              ],
            ),
          ),
          const SizedBox(width: 8),
          Container(
            padding: const EdgeInsets.symmetric(horizontal: 7, vertical: 3),
            decoration: BoxDecoration(
              color: accent.withValues(alpha: .12),
              borderRadius: BorderRadius.circular(99),
            ),
            child: Text(
              tag,
              style: TextStyle(
                fontSize: 10.5,
                fontWeight: FontWeight.w700,
                color: accent,
                height: 1,
              ),
            ),
          ),
        ],
      ),
    );
  }

  Widget _statusIcon(DepsStatus status, Color accent) {
    switch (status) {
      case DepsStatus.checking:
        return Padding(
          padding: const EdgeInsets.all(2),
          child: CircularProgressIndicator(strokeWidth: 2, color: accent),
        );
      case DepsStatus.pass:
        return ScaleTransition(
          scale: CurvedAnimation(parent: _check, curve: Curves.easeOutBack),
          child: FadeTransition(
            opacity: CurvedAnimation(
              parent: _check,
              curve: const Interval(0, .6, curve: Curves.easeOut),
            ),
            child: Icon(Icons.check_circle, size: 20, color: accent),
          ),
        );
      case DepsStatus.degraded:
        return Icon(Icons.verified_user_outlined, size: 20, color: accent);
      case DepsStatus.fail:
        return Icon(Icons.cancel, size: 20, color: accent);
    }
  }
}
