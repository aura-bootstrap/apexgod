import 'package:file_selector/file_selector.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../app_state.dart';
import '../models.dart';
import '../theme.dart';
import 'episode_picker_dialog.dart';
import 'scan_dialog.dart';

/// 取目录 basename(正反斜杠/尾斜杠均可);根目录等取不到时返回 null。
String? basenameOf(String dir) {
  final parts = dir.split(RegExp(r'[\\/]')).where((s) => s.isNotEmpty).toList();
  if (parts.isEmpty) return null;
  return parts.last;
}

/// 与引擎 config.SanitizeFilePart 一致:剔除 Windows 文件名非法字符
/// (\/:*?"<>| 及控制字符),并修剪首尾的空格与点。摘要页命名预览用。
String sanitizeFilePart(String s) {
  var t = s.replaceAll(RegExp(r'[\\/:*?"<>|\x00-\x1F]'), '');
  t = t.replaceFirst(RegExp(r'^[ .]+'), '').replaceFirst(RegExp(r'[ .]+$'), '');
  return t;
}

/// 向导收集的创建任务参数。
class TaskWizardResult {
  final String name;
  final String srcDir;
  final String episodeRegex; // 自动识别模式
  final List<String> episodeFiles; // 手动指定模式
  final String outDir;
  final int target; // 总切片数(>0)
  final bool band; // 是否带色带(默认 true;服务端按此形态下发参数)
  final bool runNow;
  const TaskWizardResult({
    required this.name,
    required this.srcDir,
    this.episodeRegex = '',
    this.episodeFiles = const [],
    required this.outDir,
    required this.target,
    this.band = true,
    required this.runNow,
  });
}

/// 创建任务四步向导:① 选取目录 ② 选择剧集方法(自动识别/手动选取)
/// ③ 填写项目名/切片目录/总切片数(切片文件名=项目名-批次号+序号,引擎派生,仅 mp4)
/// ④ 确认并选择是否立即运行。
/// 取消返回 null。
Future<TaskWizardResult?> showTaskWizard(BuildContext context, AppState state) {
  return showDialog<TaskWizardResult>(
    context: context,
    builder: (_) => _TaskWizardDialog(state: state),
  );
}

class _TaskWizardDialog extends StatefulWidget {
  final AppState state;
  const _TaskWizardDialog({required this.state});

  @override
  State<_TaskWizardDialog> createState() => _TaskWizardDialogState();
}

class _TaskWizardDialogState extends State<_TaskWizardDialog> {
  static const stepNames = ['选取目录', '选择剧集', '填写信息', '确认运行'];

  int _step = 0;
  final _dir = TextEditingController();
  final _name = TextEditingController();
  final _outDir = TextEditingController();
  final _target = TextEditingController();

  // 第二步选择结果(二选一)
  ScanCandidate? _picked;
  List<String>? _pickedFiles;
  String _episodesForDir = ''; // 选择结果所属的目录,目录变了要重选
  String _prefilledForDir = ''; // 第三步默认值已按哪个目录预填
  bool _band = true; // 色带(默认有;第三步勾选,摘要页体现)

  AppState get st => widget.state;

  /// 已填的总切片数(解析失败为 0)。
  int get _targetNum => int.tryParse(_target.text.trim()) ?? 0;

  @override
  void dispose() {
    _dir.dispose();
    _name.dispose();
    _outDir.dispose();
    _target.dispose();
    super.dispose();
  }

  bool get _canNext => switch (_step) {
        0 => _dir.text.trim().isNotEmpty,
        1 => _picked != null || (_pickedFiles?.isNotEmpty ?? false),
        2 =>
          _name.text.trim().isNotEmpty &&
              _outDir.text.trim().isNotEmpty &&
              _targetNum >= 1,
        _ => false,
      };

  void _next() {
    if (!_canNext) return;
    if (_step == 0) {
      final dir = _dir.text.trim();
      if (dir != _episodesForDir) {
        // 目录变了:剧集选择结果作废
        _picked = null;
        _pickedFiles = null;
        _episodesForDir = '';
      }
    }
    if (_step == 1) _prefillStep3();
    setState(() => _step++);
  }

  /// 进入第三步时按目录预填默认值(目录未变则保留用户手改);
  /// 总切片数与目录无关,仅在未填时预填一次(默认取全局配置,出厂 30)。
  void _prefillStep3() {
    if (_target.text.isEmpty) {
      _target.text =
          (getPath(st.config, 'versions_per_process')?.toString()) ?? '30';
    }
    final dir = _dir.text.trim();
    if (dir == _prefilledForDir) return;
    _prefilledForDir = dir;
    _name.text = basenameOf(dir) ?? '';
    _outDir.text = '$dir\\切片';
  }

  Future<void> _pickAuto() async {
    final dir = _dir.text.trim();
    final picked = await showScanChooser(context, st, dir);
    if (picked == null || !mounted) return;
    setState(() {
      _picked = picked;
      _pickedFiles = null;
      _episodesForDir = dir;
    });
  }

  Future<void> _pickManual() async {
    final dir = _dir.text.trim();
    final files = await showEpisodePickerDialog(context, st, dir);
    if (files == null || files.isEmpty || !mounted) return;
    setState(() {
      _pickedFiles = files;
      _picked = null;
      _episodesForDir = dir;
    });
  }

  void _finish(bool runNow) {
    Navigator.of(context).pop(TaskWizardResult(
      name: _name.text.trim(),
      srcDir: _dir.text.trim(),
      episodeRegex: _picked?.regex ?? '',
      episodeFiles: _pickedFiles ?? const [],
      outDir: _outDir.text.trim(),
      target: _targetNum,
      band: _band,
      runNow: runNow,
    ));
  }

  @override
  Widget build(BuildContext context) {
    // 监听全局状态:ffmpeg 状态机迁移时第四步的状态行与完成按钮门禁随之刷新
    return AnimatedBuilder(
      animation: st,
      builder: (context, _) => _buildDialog(context),
    );
  }

  Widget _buildDialog(BuildContext context) {
    final t = context.tokens;
    return AlertDialog(
      backgroundColor: t.surface,
      titlePadding: const EdgeInsets.fromLTRB(24, 18, 24, 0),
      title: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        Row(children: [
          Text('创建任务',
              style: TextStyle(
                  fontSize: 16, fontWeight: FontWeight.w700, color: t.ink)),
          const SizedBox(width: 10),
          Text('第 ${_step + 1} 步 / 共 4 步 · ${stepNames[_step]}',
              style: TextStyle(fontSize: 12, color: t.faint)),
        ]),
        const SizedBox(height: 12),
        // 四段进度指示
        Row(children: [
          for (var i = 0; i < 4; i++) ...[
            Expanded(
              child: Container(
                height: 4,
                decoration: BoxDecoration(
                  color: i <= _step ? t.primary : t.border,
                  borderRadius: BorderRadius.circular(2),
                ),
              ),
            ),
            if (i < 3) const SizedBox(width: 6),
          ],
        ]),
      ]),
      content: SizedBox(
        width: 560,
        height: 320,
        child: switch (_step) {
          0 => _stepDir(t),
          1 => _stepEpisodes(t),
          2 => _stepInfo(t),
          _ => _stepConfirm(t),
        },
      ),
      actionsPadding: const EdgeInsets.fromLTRB(24, 8, 24, 16),
      // AlertDialog.actions 走 OverflowBar(非 Flex),不能放 Spacer:
      // 用 spaceBetween + 右侧 Row(min) 实现「取消居左,操作居右」。
      actionsAlignment: MainAxisAlignment.spaceBetween,
      actions: [
        TextButton(
          onPressed: () => Navigator.of(context).pop(),
          child: const Text('取消'),
        ),
        Row(mainAxisSize: MainAxisSize.min, children: [
          if (_step > 0) ...[
            OutlinedButton(
              onPressed: () => setState(() => _step--),
              child: const Text('上一步'),
            ),
            const SizedBox(width: 10),
          ],
          if (_step < 3)
            FilledButton(
              onPressed: _canNext ? _next : null,
              child: const Text('下一步'),
            )
          else ...[
            // ffmpeg 未就绪时阻塞创建(状态行见第四步摘要;就绪后自动解禁)
            OutlinedButton(
              onPressed: st.ffmpegReady ? () => _finish(false) : null,
              child: const Text('暂不运行,仅创建'),
            ),
            const SizedBox(width: 10),
            FilledButton.icon(
              onPressed: st.ffmpegReady ? () => _finish(true) : null,
              icon: const Icon(Icons.play_arrow, size: 17),
              label: const Text('立即开始运行'),
            ),
          ],
        ]),
      ],
    );
  }

  // ---- ① 选取目录 ----
  Widget _stepDir(AppTokens t) {
    return Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
      Text('选择素材所在的目录,引擎将从中读取剧集视频(支持 mp4 / mkv / mov / ts 四种格式,母带创建时统一转码为 mp4)。',
          style: TextStyle(fontSize: 12.5, color: t.dim)),
      const SizedBox(height: 18),
      Row(children: [
        Expanded(
          child: TextField(
            controller: _dir,
            autofocus: true,
            style: TextStyle(fontSize: 13, color: t.ink),
            decoration: const InputDecoration(labelText: '素材目录'),
            onChanged: (_) => setState(() {}),
          ),
        ),
        const SizedBox(width: 10),
        OutlinedButton.icon(
          onPressed: () async {
            final dir = await getDirectoryPath(confirmButtonText: '选择素材目录');
            if (dir != null) setState(() => _dir.text = dir);
          },
          icon: const Icon(Icons.folder_open, size: 15),
          label: const Text('浏览'),
        ),
      ]),
    ]);
  }

  // ---- ② 选择剧集方法 ----
  Widget _stepEpisodes(AppTokens t) {
    return Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
      Text('选择剧集的确定方式:智能识别整部连续剧,或手动勾选文件。',
          style: TextStyle(fontSize: 12.5, color: t.dim)),
      const SizedBox(height: 16),
      Row(children: [
        Expanded(
          child: _modeBtn(t,
              icon: Icons.auto_awesome,
              title: '自动识别',
              desc: '智能扫描目录,识别成组剧集',
              on: _picked != null,
              onTap: _pickAuto),
        ),
        const SizedBox(width: 12),
        Expanded(
          child: _modeBtn(t,
              icon: Icons.checklist,
              title: '手动选取',
              desc: '列出全部视频,自行勾选',
              on: _pickedFiles != null,
              onTap: _pickManual),
        ),
      ]),
      const SizedBox(height: 16),
      if (_picked != null)
        _selectionBanner(t,
            '已识别「${_picked!.name}」共 ${_picked!.count} 集'
            '(第 ${_picked!.first} ~ ${_picked!.last} 集)')
      else if (_pickedFiles != null)
        _selectionBanner(t, '已手动选取 ${_pickedFiles!.length} 个剧集文件')
      else
        Text('尚未选择——点上方任一方式',
            style: TextStyle(fontSize: 12, color: t.faint)),
    ]);
  }

  Widget _selectionBanner(AppTokens t, String text) {
    return Container(
      width: double.infinity,
      padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 10),
      decoration: BoxDecoration(
        color: t.successSoft,
        borderRadius: BorderRadius.circular(8),
      ),
      child: Row(children: [
        Icon(Icons.check_circle, size: 15, color: t.success),
        const SizedBox(width: 8),
        Expanded(
          child: Text(text,
              style: TextStyle(
                  fontSize: 12.5, fontWeight: FontWeight.w600, color: t.success)),
        ),
      ]),
    );
  }

  Widget _modeBtn(AppTokens t,
      {required IconData icon,
      required String title,
      required String desc,
      required bool on,
      required VoidCallback onTap}) {
    return InkWell(
      borderRadius: BorderRadius.circular(10),
      onTap: onTap,
      child: Container(
        padding: const EdgeInsets.all(14),
        decoration: BoxDecoration(
          color: on ? t.primarySoft : t.bg,
          border: Border.all(
              color: on ? t.primary : t.border, width: on ? 1.5 : 1),
          borderRadius: BorderRadius.circular(10),
        ),
        child: Row(children: [
          Icon(icon, size: 20, color: on ? t.primaryInk : t.faint),
          const SizedBox(width: 10),
          Expanded(
            child:
                Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
              Text(title,
                  style: TextStyle(
                      fontSize: 13.5,
                      fontWeight: FontWeight.w700,
                      color: on ? t.primaryInk : t.ink)),
              Text(desc, style: TextStyle(fontSize: 11, color: t.faint)),
            ]),
          ),
        ]),
      ),
    );
  }

  // ---- ③ 填写信息 ----
  Widget _stepInfo(AppTokens t) {
    final nameOk = _name.text.trim().isNotEmpty;
    final targetOk = _targetNum >= 1;
    return Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
      _field(t, _name, '项目名字',
          hint: '切片命名为 项目名-批次号-001.mp4 形式,输出仅支持 mp4 格式',
          error: nameOk ? null : '项目名不能为空'),
      const SizedBox(height: 14),
      Row(children: [
        Expanded(child: _field(t, _outDir, '切片目录')),
        const SizedBox(width: 10),
        OutlinedButton.icon(
          onPressed: () async {
            final dir = await getDirectoryPath(confirmButtonText: '选择切片目录');
            if (dir != null) setState(() => _outDir.text = dir);
          },
          icon: const Icon(Icons.folder_open, size: 15),
          label: const Text('浏览'),
        ),
      ]),
      const SizedBox(height: 14),
      _field(t, _target, '总切片数',
          hint: '默认 30',
          digitsOnly: true,
          error: targetOk ? null : '总切片数至少为 1'),
      const SizedBox(height: 10),
      // 色带勾选(默认有):无色带版去顶部色带与文字,服务端按此形态下发参数
      SwitchListTile(
        value: _band,
        onChanged: (v) => setState(() => _band = v),
        contentPadding: EdgeInsets.zero,
        title: Text('带色带(顶部文字条)',
            style: TextStyle(fontSize: 13, color: t.ink)),
        subtitle: Text('关闭后产出无色带与顶部文字;参数由服务器按此选择下发',
            style: TextStyle(fontSize: 11, color: t.faint)),
      ),
    ]);
  }

  Widget _field(AppTokens t, TextEditingController c, String label,
      {String? hint, String? error, bool digitsOnly = false}) {
    return TextField(
      controller: c,
      keyboardType: digitsOnly ? TextInputType.number : null,
      inputFormatters:
          digitsOnly ? [FilteringTextInputFormatter.digitsOnly] : null,
      style: TextStyle(fontSize: 13, color: t.ink),
      decoration: InputDecoration(
        labelText: label,
        hintText: hint,
        errorText: error,
      ),
      onChanged: (_) => setState(() {}),
    );
  }

  // ---- ④ 确认与运行 ----
  Widget _stepConfirm(AppTokens t) {
    final episodes = _picked != null
        ? '自动识别 · ${_picked!.name} 共 ${_picked!.count} 集'
        : '手动选取 · ${_pickedFiles!.length} 个文件';
    return Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
      Text('确认任务信息,选择创建方式:', style: TextStyle(fontSize: 12.5, color: t.dim)),
      const SizedBox(height: 14),
      _summaryRow(t, '项目名字', _name.text.trim()),
      _summaryRow(t, '素材目录', _dir.text.trim()),
      _summaryRow(t, '剧集', episodes),
      _summaryRow(t, '切片目录', _outDir.text.trim()),
      _summaryRow(t, '切片命名', '${sanitizeFilePart(_name.text.trim())}-批次号-001.mp4'),
      _summaryRow(t, '总切片数', '${_target.text.trim()} 版本'),
      _summaryRow(t, '色带', _band ? '带色带(顶部文字条)' : '无色带'),
      const SizedBox(height: 10),
      // ffmpeg 状态(需求:最后一步显示;未就绪时阻塞创建,就绪后自动解禁)
      Row(crossAxisAlignment: CrossAxisAlignment.start, children: [
        SizedBox(
          width: 76,
          child: Text('ffmpeg',
              style: TextStyle(
                  fontSize: 12.5, fontWeight: FontWeight.w600, color: t.dim)),
        ),
        Expanded(
          child: Row(children: [
            Icon(
              st.ffmpegReady
                  ? Icons.check_circle
                  : (st.ffmpegPhase == 'failed'
                      ? Icons.error_outline
                      : Icons.hourglass_top),
              size: 14,
              color: st.ffmpegReady
                  ? t.success
                  : (st.ffmpegPhase == 'failed' ? t.danger : t.warn),
            ),
            const SizedBox(width: 6),
            Flexible(
              child: Text(
                st.ffmpegReady
                    ? 'ffmpeg 已就绪(${st.ffmpegSource}),可以创建任务'
                    : '${st.ffmpegInfo},就绪前不能创建任务',
                style: TextStyle(
                    fontSize: 12.5,
                    color: st.ffmpegReady ? t.success : t.danger),
              ),
            ),
          ]),
        ),
      ]),
      const Spacer(),
      Text('「立即开始运行」将创建任务并马上开跑(引擎忙则自动排队);「仅创建」加入任务列表稍后再跑。',
          style: TextStyle(fontSize: 11.5, color: t.faint)),
    ]);
  }

  Widget _summaryRow(AppTokens t, String label, String value) {
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 4),
      child: Row(crossAxisAlignment: CrossAxisAlignment.start, children: [
        SizedBox(
          width: 76,
          child: Text(label,
              style: TextStyle(
                  fontSize: 12.5, fontWeight: FontWeight.w600, color: t.dim)),
        ),
        Expanded(
          child: Text(value,
              style: TextStyle(fontSize: 12.5, color: t.ink),
              overflow: TextOverflow.ellipsis),
        ),
      ]),
    );
  }
}
