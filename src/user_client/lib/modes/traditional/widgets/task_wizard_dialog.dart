import 'package:file_selector/file_selector.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../app_state.dart';
import '../engine_client.dart';
import '../highlight_diagnostics.dart';
import '../models.dart';
import '../../../theme.dart';
import 'episode_picker_dialog.dart';
import 'param_field.dart';
import 'scan_dialog.dart';

/// 取目录 basename(正反斜杠/尾斜杠均可);根目录等取不到时返回 null。
String? basenameOf(String dir) {
  final parts = dir.split(RegExp(r'[\\/]')).where((s) => s.isNotEmpty).toList();
  if (parts.isEmpty) return null;
  return parts.last;
}

/// 取路径的目录部分(正反斜杠均可);无分隔符时返回 null。
/// 盘符根(C:)补回分隔符,免得被当成驱动器相对路径。
String? dirnameOf(String path) {
  final t = path.replaceAll('/', '\\');
  final i = t.lastIndexOf('\\');
  if (i <= 0) return null;
  final dir = t.substring(0, i);
  return dir.endsWith(':') ? '$dir\\' : dir;
}

/// 取文件名主干(去目录、去扩展名);取不到时返回 null。
String? baseNameNoExt(String path) {
  final base = basenameOf(path);
  if (base == null || base.isEmpty) return null;
  final dot = base.lastIndexOf('.');
  return dot > 0 ? base.substring(0, dot) : base;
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
  final String taskMode;
  final String name;
  final String srcDir;
  final String episodeRegex; // 自动识别模式
  final List<String> episodeFiles; // 手动指定模式
  final String masterFile; // 自定义母版(非空则跳过拼接与重叠检测)
  final String outDir;
  final int target; // 总切片数(>0)
  final bool runNow;
  final String modelExecution;
  final int? exportDurationSec;
  final HighlightExportPolicyRef? exportPolicyRef;
  final SubtitleTaskOptions subtitle;
  const TaskWizardResult({
    this.taskMode = 'standard',
    this.modelExecution = '',
    this.exportDurationSec,
    this.exportPolicyRef,
    this.subtitle = SubtitleTaskOptions.off,
    required this.name,
    required this.srcDir,
    this.episodeRegex = '',
    this.episodeFiles = const [],
    this.masterFile = '',
    required this.outDir,
    required this.target,
    required this.runNow,
  });
}

/// 创建任务向导:① 选取目录 ② 选择剧集方法(自动识别/手动选取)
/// ③ 填写项目名/切片目录/总切片数 ④ 字幕处理 ⑤ 确认并选择是否立即运行。
/// 第一步改选「自定义母版」时跳过剧集相关步骤,其余步骤保持不变。
/// 取消返回 null。
Future<TaskWizardResult?> showTaskWizard(BuildContext context, AppState state,
    {Future<void> Function(TaskWizardResult)? onSubmit}) {
  return showDialog<TaskWizardResult>(
    context: context,
    barrierDismissible: false,
    builder: (_) => _TaskWizardDialog(state: state, onSubmit: onSubmit),
  );
}

class _TaskWizardDialog extends StatefulWidget {
  final AppState state;
  final Future<void> Function(TaskWizardResult)? onSubmit;
  const _TaskWizardDialog({required this.state, this.onSubmit});

  @override
  State<_TaskWizardDialog> createState() => _TaskWizardDialogState();
}

class _TaskWizardDialogState extends State<_TaskWizardDialog> {
  /// 自定义母版跳过「选择剧集」；两种来源都包含字幕处理步骤。
  List<String> get _stepNames => _customMaster
      ? const ['选取母版', '填写信息', '字幕处理', '确认运行']
      : const ['选取目录', '选择剧集', '填写信息', '字幕处理', '确认运行'];

  int get _total => _customMaster ? 4 : 5;

  /// 「填写信息」所在步(预填时机)。
  int get _infoStep => _customMaster ? 1 : 2;
  int get _subtitleStep => _infoStep + 1;

  int _step = 0;
  String _taskMode = 'standard';
  bool get _highlight => _taskMode == 'highlight';
  final _dir = TextEditingController();
  final _masterFile = TextEditingController();
  final _name = TextEditingController();
  final _outDir = TextEditingController();
  final _target = TextEditingController();
  String _standardTarget = '', _highlightTarget = '';
  HighlightExportPolicyResponse? _policy;
  bool _policyLoading = false;
  bool _submitting = false;
  String _submitError = '';
  int _policyGeneration = 0;

  String _subtitleMode = 'off';
  String _subtitleConversion = 'none';
  bool _subtitleRewrite = false;
  bool _subtitleOverrideFont = false;
  String _subtitleFontFile = SubtitleTaskOptions.defaultFontFile;
  List<String> _subtitleFonts = const [];
  bool _subtitleFontsLoading = false;
  String _subtitleFontsStatus = '';
  int _subtitleFontsGeneration = 0;

  bool get _subtitleRemaster => _subtitleMode == 'remaster';
  bool get _subtitleOk =>
      !_subtitleRemaster ||
      !_subtitleOverrideFont ||
      (!_subtitleFontsLoading && _subtitleFonts.contains(_subtitleFontFile));
  SubtitleTaskOptions get _subtitleOptions => SubtitleTaskOptions(
        mode: _subtitleMode,
        conversion: _subtitleConversion,
        rewrite: _subtitleRewrite,
        overrideFont: _subtitleOverrideFont,
        fontFile: _subtitleFontFile,
      );

  bool get _exportOk => !_highlight || (!_policyLoading && _policy != null);

  void _applyPolicy(HighlightExportPolicyResponse policy) {
    _policy = policy;
  }

  Future<void> _loadPolicy() async {
    final generation = ++_policyGeneration;
    setState(() { _policyLoading = true; });
    try {
      final policy = await st.client.highlightExportPolicy();
      if (!mounted || generation != _policyGeneration || !_highlight) return;
      setState(() => _applyPolicy(policy));
    } catch (_) {
      if (!mounted || generation != _policyGeneration || !_highlight) return;
      setState(() => _policy = null);
    } finally {
      if (mounted && generation == _policyGeneration && _highlight) {
        setState(() => _policyLoading = false);
      }
    }
  }

  Future<void> _loadSubtitleFonts() async {
    final generation = ++_subtitleFontsGeneration;
    setState(() {
      _subtitleFontsLoading = true;
      _subtitleFontsStatus = '正在加载字体清单…';
    });
    try {
      final loaded = (await st.client.fonts())
          .where(SubtitleTaskOptions.validFontID)
          .toSet()
          .toList();
      if (!mounted || generation != _subtitleFontsGeneration) return;
      setState(() {
        _subtitleFonts = loaded;
        if (loaded.isEmpty) {
          _subtitleFontsStatus = '字体清单为空，无法覆盖字体；请关闭字体覆盖或稍后重试';
        } else if (!loaded.contains(_subtitleFontFile)) {
          _subtitleFontsStatus =
              '当前字体 $_subtitleFontFile 已缺失，请改选有效文件，不能静默回退';
        } else {
          _subtitleFontsStatus = '';
        }
      });
    } catch (_) {
      if (!mounted || generation != _subtitleFontsGeneration) return;
      setState(() {
        _subtitleFonts = const [];
        _subtitleFontsStatus = '字体清单加载失败，无法覆盖字体；请重试或关闭字体覆盖';
      });
    } finally {
      if (mounted && generation == _subtitleFontsGeneration) {
        setState(() => _subtitleFontsLoading = false);
      }
    }
  }

  void _setSubtitleMode(String mode) {
    if (mode == _subtitleMode) return;
    setState(() {
      _subtitleMode = mode;
      if (mode != 'remaster') {
        // 禁用不等于丢失显式值：wire 始终写 none/false/false，且 remove/off
        // 不会因重制页的暂存选择而调用文本模型或覆盖字体。
        _subtitleConversion = 'none';
        _subtitleRewrite = false;
        _subtitleOverrideFont = false;
        _subtitleFontFile = SubtitleTaskOptions.defaultFontFile;
        _subtitleFontsGeneration++;
        _subtitleFontsLoading = false;
        _subtitleFontsStatus = '';
      }
    });
    if (_subtitleRemaster && _subtitleOverrideFont) _loadSubtitleFonts();
  }

  bool _customMaster = false; // 母版来源:true=用户自备母版,false=引擎拼接剧集
  // 第二步选择结果(二选一)
  ScanCandidate? _picked;
  List<String>? _pickedFiles;
  String _episodesForDir = ''; // 选择结果所属的目录,目录变了要重选
  String _prefilledForDir = ''; // 信息步默认值已按哪个目录预填

  AppState get st => widget.state;

  /// 已填的总切片数(解析失败为 0)。
  int get _targetNum => int.tryParse(_target.text.trim()) ?? 0;

  @override
  void dispose() {
    _dir.dispose();
    _masterFile.dispose();
    _name.dispose();
    _outDir.dispose();
    _target.dispose();
    _policyGeneration++;
    _subtitleFontsGeneration++;
    super.dispose();
  }

  /// 信息步是否填齐(项目名/切片目录/总切片数)。
  bool get _infoOk =>
      _name.text.trim().isNotEmpty &&
      _outDir.text.trim().isNotEmpty &&
      _targetNum >= 1 && _exportOk;

  bool get _canNext => switch (_step) {
        0 => _customMaster
            ? _masterFile.text.trim().isNotEmpty
            : _dir.text.trim().isNotEmpty,
        1 => _customMaster
            ? _infoOk
            : _picked != null || (_pickedFiles?.isNotEmpty ?? false),
        2 => _customMaster ? _subtitleOk : _infoOk,
        3 => !_customMaster && _subtitleOk,
        _ => false,
      };

  void _next() {
    if (!_canNext) return;
    if (_step == 0 && !_customMaster) {
      final dir = _dir.text.trim();
      if (dir != _episodesForDir) {
        // 目录变了:剧集选择结果作废
        _picked = null;
        _pickedFiles = null;
        _episodesForDir = '';
      }
    }
    final next = _step + 1;
    if (next == _infoStep) _prefillInfo();
    setState(() => _step = next);
    if (next == _subtitleStep && _subtitleRemaster && _subtitleOverrideFont) {
      _loadSubtitleFonts();
    }
  }

  /// 进入信息步时按目录预填默认值(目录未变则保留用户手改);
  /// 总切片数与目录无关,仅在未填时预填一次(默认取全局配置,出厂 30)。
  /// 自定义母版:目录基准取母版所在目录,项目名取母版文件名(去扩展名)。
  void _prefillInfo() {
    if (_target.text.isEmpty) {
      _target.text =
          _highlight ? '1' : (getPath(st.config, 'versions_per_process')?.toString()) ?? '30';
    }
    final dir = _customMaster
        ? dirnameOf(_masterFile.text.trim()) ?? ''
        : _dir.text.trim();
    if (dir.isEmpty || dir == _prefilledForDir) return;
    _prefilledForDir = dir;
    _name.text = _customMaster
        ? baseNameNoExt(_masterFile.text.trim()) ?? ''
        : basenameOf(dir) ?? '';
    _outDir.text = dir.endsWith('\\') ? '$dir切片' : '$dir\\切片';
  }

  /// 任务级模式互斥。切到高光立即清理自定义母版及其暂存状态，
  /// 往返切换也不会把旧母版带进高光创建请求。
  void _setTaskMode(String mode) {
    if (mode == _taskMode) return;
    setState(() {
      _policyGeneration++;
      _policyLoading = false;
      _policy = null;
      _submitError = '';
      if (_highlight) {
        _highlightTarget = _target.text;
      } else {
        _standardTarget = _target.text;
      }
      _target.text = mode == 'highlight' ? _highlightTarget : _standardTarget;
      _taskMode = mode;
      _step = 0;
      if (_highlight) {
        _customMaster = false;
        _masterFile.clear();
        _prefilledForDir = '';
      }
    });
    if (_highlight) _loadPolicy();
  }

  /// 切换母版来源:两侧选择互斥清空,信息步默认值重新预填。
  void _setMasterMode(bool custom) {
    if (custom == _customMaster) return;
    setState(() {
      _customMaster = custom;
      _step = 0;
      _prefilledForDir = '';
      if (custom) {
        _picked = null;
        _pickedFiles = null;
        _episodesForDir = '';
      } else {
        _masterFile.clear();
      }
    });
  }

  Future<void> _pickMasterFile() async {
    const groups = [
      XTypeGroup(label: '视频', extensions: <String>['mp4', 'mkv', 'mov', 'ts']),
    ];
    final file = await openFile(
        acceptedTypeGroups: groups, confirmButtonText: '选择母版视频');
    if (file == null) return;
    setState(() {
      _masterFile.text = file.path;
      _prefilledForDir = ''; // 母版换了目录:信息步重新预填
    });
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

  Future<void> _finish(bool runNow) async {
    if (_submitting || !_infoOk || !_subtitleOk || !st.ffmpegReady) return;
    final custom = !_highlight && _customMaster;
    final mf = custom ? _masterFile.text.trim() : '';
    final result = TaskWizardResult(
      taskMode: _taskMode,
      name: _name.text.trim(),
      // 自定义母版没有素材目录:以母版所在目录为根(相对切片目录据此解析)
      srcDir: custom ? dirnameOf(mf) ?? '' : _dir.text.trim(),
      episodeRegex: custom ? '' : _picked?.regex ?? '',
      episodeFiles: custom ? const [] : _pickedFiles ?? const [],
      masterFile: mf,
      outDir: _outDir.text.trim(),
      target: _targetNum,
      runNow: runNow,
      modelExecution: 'center',
      exportPolicyRef: _highlight ? _policy!.policyRef : null,
      subtitle: _subtitleOptions,
    );
    if (widget.onSubmit == null) {
      Navigator.of(context).pop(result);
      return;
    }
    setState(() { _submitting = true; _submitError = ''; });
    try {
      await widget.onSubmit!(result);
      if (mounted) Navigator.of(context).pop(result);
    } on HighlightExportPolicyChangedException catch (e) {
      if (!mounted) return;
      _policyGeneration++;
      setState(() {
        _policyLoading = false;
        _submitError = '策略已更新，请核对新范围和原输入后再次按创建按钮';
        if (e.currentPolicy != null) {
          _applyPolicy(e.currentPolicy!);
        } else {
          _policy = null;
        }
        _step = _infoStep;
      });
    } catch (e) {
      if (!mounted) return;
      setState(() => _submitError = _creationError(e));
    } finally {
      if (mounted) setState(() => _submitting = false);
    }
  }

  String _creationError(Object error) {
    if (_subtitleMode != 'off') {
      final subtitleMessage = subtitleDiagnostic(error);
      if (subtitleMessage != null) return '$subtitleMessage 输入已保留。';
    }
    if (!_highlight) return error is ApiException ? error.message : '创建失败，请检查连接后重试';
    if (error is ApiException) {
      final hint = switch (error.code) {
        'highlight_export_policy_missing' => '服务器导出策略不可用，请重试加载策略',
        'highlight_export_duration_invalid' => '服务器导出策略范围不合法，请刷新策略后重试',
        'center_missing' => '模型中心二进制未交付，请检查本机模型中心安装后重试',
        'center_binding_missing' || 'center_binding_stale' => '中心模型绑定缺失或已变化，请在管理版检查本机绑定',
        'center_component_missing' || 'center_protocol_unsupported' => '中心运行组件缺失或协议不支持，请检查组件交付',
        'center_model_incompatible' => '中心模型与组件不兼容，请检查本机绑定',
        'center_identity_unconfirmed' => '模型中心身份尚未确认，请检查中心后重试',
        'center_runtime_unavailable' => '中心运行能力暂不可用，请检查中心后重试',
        _ => '',
      };
      if (hint.isNotEmpty) return '$hint；输入已保留，不会自动切换云端。';
    }
    return highlightDiagnostic(error);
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
    return PopScope(
      canPop: !_submitting,
      child: AlertDialog(
      backgroundColor: t.surface,
      titlePadding: const EdgeInsets.fromLTRB(24, 18, 24, 0),
      title: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        Row(children: [
          Text('创建任务',
              style: TextStyle(
                  fontSize: 16, fontWeight: FontWeight.w700, color: t.ink)),
          const SizedBox(width: 10),
          Flexible(child: Text('第 ${_step + 1} 步 / 共 $_total 步 · ${_stepNames[_step]}',
              style: TextStyle(fontSize: 12, color: t.faint))),
        ]),
        const SizedBox(height: 12),
        // 分段进度指示(段数随母版来源为 4 或 5)
        Row(children: [
          for (var i = 0; i < _total; i++) ...[
            Expanded(
              child: Container(
                height: 4,
                decoration: BoxDecoration(
                  color: i <= _step ? t.primary : t.border,
                  borderRadius: BorderRadius.circular(2),
                ),
              ),
            ),
            if (i < _total - 1) const SizedBox(width: 6),
          ],
        ]),
      ]),
      content: SizedBox(
        width: 560,
        height: 390,
        child: SingleChildScrollView(
          child: AbsorbPointer(
            absorbing: _submitting,
            child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
              if (_submitError.isNotEmpty) ...[
                Text(_submitError, style: TextStyle(color: t.danger)),
                const SizedBox(height: 10),
              ],
              // 提交进度条只可能出现在最后一步:该步常占位预留槽,仅提交时
              // 可见;空闲以等高静态条替代动画条(无 ticker),出现/消失不引起
              // 内容位移或对话框尺寸变化。
              if (_step == _total - 1)
                Opacity(
                  opacity: _submitting ? 1 : 0,
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      _submitting
                          ? const LinearProgressIndicator(minHeight: 4)
                          : const SizedBox(height: 4),
                      const SizedBox(height: 10),
                      const Text('正在创建任务，请稍候'),
                    ],
                  ),
                ),
              switch (_step) {
                0 => _stepDir(t),
                1 => _customMaster ? _stepInfo(t) : _stepEpisodes(t),
                2 => _customMaster ? _stepSubtitle(t) : _stepInfo(t),
                3 => _customMaster ? _stepConfirm(t) : _stepSubtitle(t),
                _ => _stepConfirm(t),
              },
            ]),
          ),
        ),
      ),
      actionsPadding: const EdgeInsets.fromLTRB(24, 8, 24, 16),
      // AlertDialog.actions 走 OverflowBar(非 Flex),不能放 Spacer:
      // 用 spaceBetween + 右侧 Row(min) 实现「取消居左,操作居右」。
      actionsAlignment: MainAxisAlignment.spaceBetween,
      actions: [
        TextButton(
          onPressed: _submitting ? null : () => Navigator.of(context).pop(),
          child: const Text('取消'),
        ),
        Wrap(spacing: 10, runSpacing: 8, alignment: WrapAlignment.end, children: [
          if (_step > 0) ...[
            OutlinedButton(
              onPressed: _submitting ? null : () => setState(() => _step--),
              child: const Text('上一步'),
            ),
          ],
          if (_step < _total - 1)
            FilledButton(
              onPressed: _canNext ? _next : null,
              child: const Text('下一步'),
            )
          else ...[
            // ffmpeg 未就绪时阻塞创建(状态行见第四步摘要;就绪后自动解禁)
            OutlinedButton(
              onPressed: st.ffmpegReady && _exportOk && _subtitleOk && !_submitting
                  ? () => _finish(false)
                  : null,
              child: const Text('暂不运行,仅创建'),
            ),
            FilledButton.icon(
              onPressed: st.ffmpegReady && _exportOk && _subtitleOk && !_submitting
                  ? () => _finish(true)
                  : null,
              icon: const Icon(Icons.play_arrow, size: 17),
              label: const Text('立即开始运行'),
            ),
          ],
        ]),
      ],
    ));
  }

  // ---- ① 母版来源(拼接:选素材目录 / 自定义:选母版文件) ----
  Widget _stepDir(AppTokens t) {
    return Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
      Text('选择任务模式', style: TextStyle(fontSize: 12.5, color: t.dim)),
      const SizedBox(height: 8),
      Row(children: [
        Expanded(
          child: _modeBtn(t,
              icon: Icons.content_cut,
              title: '前段切片',
              desc: '从母带按规则批量出多条去重切片',
              on: !_highlight,
              onTap: () => _setTaskMode('standard')),
        ),
        const SizedBox(width: 12),
        Expanded(
          child: _modeBtn(t,
              icon: Icons.auto_awesome,
              title: '高光切片',
              desc: '经本机模型中心分析，再传统出片',
              on: _highlight,
              onTap: () => _setTaskMode('highlight')),
        ),
      ]),
      const SizedBox(height: 12),
      if (!_highlight) ...[
        Text('选择母版来源:由引擎扫描剧集拼接成母带,或直接用你自备的母版视频。',
            style: TextStyle(fontSize: 12.5, color: t.dim)),
        const SizedBox(height: 10),
        Row(children: [
        Expanded(
          child: _modeBtn(t,
              icon: Icons.movie_filter,
              title: '引擎拼接',
              desc: '选剧集目录,拼接并检测重叠',
              on: !_customMaster,
              onTap: () => _setMasterMode(false)),
        ),
        const SizedBox(width: 12),
        Expanded(
          child: _modeBtn(t,
              icon: Icons.video_file,
              title: '自定义母版',
              desc: '自备母带视频,跳过拼接与重叠',
              on: _customMaster,
              onTap: () => _setMasterMode(true)),
        ),
        ]),
        const SizedBox(height: 12),
      ],
      if (_customMaster) ...[
        Text('选择母版视频文件(mp4 / mkv / mov / ts),引擎直接以它为母带出片;原文件不会被修改或删除。',
            style: TextStyle(fontSize: 12.5, color: t.dim)),
        const SizedBox(height: 12),
        Row(children: [
          Expanded(
            child: TextField(
              controller: _masterFile,
              autofocus: true,
              style: TextStyle(fontSize: 13, color: t.ink),
              decoration: const InputDecoration(labelText: '母版文件'),
              onChanged: (_) => setState(() {}),
            ),
          ),
          const SizedBox(width: 10),
          OutlinedButton.icon(
            onPressed: _pickMasterFile,
            icon: const Icon(Icons.folder_open, size: 15),
            label: const Text('浏览'),
          ),
        ]),
      ] else ...[
        Text(_highlight
                ? '选择剧集素材目录;高光只接受剧集输入,不使用自定义母版。'
                : '选择素材所在的目录,引擎将从中读取剧集视频(支持 mp4 / mkv / mov / ts 四种格式,母带创建时统一转码为 mp4)。',
            style: TextStyle(fontSize: 12.5, color: t.dim)),
        const SizedBox(height: 12),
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
      ],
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
        color: t.accent1Soft,
        borderRadius: BorderRadius.circular(8),
      ),
      child: Row(children: [
        Icon(Icons.check_circle, size: 15, color: t.accent1),
        const SizedBox(width: 8),
        Expanded(
          child: Text(text,
              style: TextStyle(
                  fontSize: 12.5, fontWeight: FontWeight.w600, color: t.accent1)),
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
      _field(t, _target, _highlight ? '期望成片总数' : '总切片数',
          hint: _highlight ? '默认 1' : '默认 30',
          digitsOnly: true,
          error: targetOk
              ? null
              : (_highlight ? '期望成片总数至少为 1' : '总切片数至少为 1')),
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

  // ---- 字幕处理(普通与高光共用同一五叶任务 Overlay) ----
  Widget _stepSubtitle(AppTokens t) {
    return Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
      Text('选择本任务的字幕处理方式；默认关闭，不改变既有出片行为。',
          style: TextStyle(fontSize: 12.5, color: t.dim)),
      const SizedBox(height: 12),
      Row(children: [
        Expanded(
          child: _modeBtn(t,
              icon: Icons.subtitles_off_outlined,
              title: '关闭',
              desc: '保留原片，不新增字幕处理',
              on: _subtitleMode == 'off',
              onTap: () => _setSubtitleMode('off')),
        ),
        const SizedBox(width: 8),
        Expanded(
          child: _modeBtn(t,
              icon: Icons.cleaning_services_outlined,
              title: '仅去字幕',
              desc: '移除画面与软字幕，不生成台词',
              on: _subtitleMode == 'remove',
              onTap: () => _setSubtitleMode('remove')),
        ),
        const SizedBox(width: 8),
        Expanded(
          child: _modeBtn(t,
              icon: Icons.subtitles_outlined,
              title: '重做字幕',
              desc: '去字幕后生成并烧录新字幕',
              on: _subtitleRemaster,
              onTap: () => _setSubtitleMode('remaster')),
        ),
      ]),
      const SizedBox(height: 14),
      StyledDropdown(
        key: const Key('subtitle-conversion'),
        value: _subtitleConversion,
        options: const ['none', 's2t', 't2s'],
        enabled: _subtitleRemaster,
        labelOf: (value) => switch (value) {
          's2t' => '简体转繁体',
          't2s' => '繁体转简体',
          _ => '不转换',
        },
        decoration: const InputDecoration(labelText: '简繁转换'),
        onChanged: (value) {
          if (value != null) setState(() => _subtitleConversion = value);
        },
      ),
      SwitchListTile(
        key: const Key('subtitle-rewrite'),
        value: _subtitleRewrite,
        onChanged: _subtitleRemaster
            ? (value) => setState(() => _subtitleRewrite = value)
            : null,
        contentPadding: EdgeInsets.zero,
        dense: true,
        title: const Text('台词微改'),
        subtitle: Text(_subtitleRemaster ? '经模型中心保守调整措辞；失败时本版本明确失败' : '仅重做字幕模式可用'),
      ),
      SwitchListTile(
        key: const Key('subtitle-override-font'),
        value: _subtitleOverrideFont,
        onChanged: _subtitleRemaster
            ? (value) {
                setState(() => _subtitleOverrideFont = value);
                if (value) {
                  _loadSubtitleFonts();
                } else {
                  _subtitleFontsGeneration++;
                  _subtitleFontsLoading = false;
                  _subtitleFontsStatus = '';
                }
              }
            : null,
        contentPadding: EdgeInsets.zero,
        dense: true,
        title: const Text('覆盖字幕字体'),
        subtitle: const Text('仅从引擎已分发的字体清单选择，不能填写本机路径'),
      ),
      if (_subtitleOverrideFont) ...[
        StyledDropdown(
          key: const Key('subtitle-font'),
          value: _subtitleFonts.contains(_subtitleFontFile) ? _subtitleFontFile : null,
          options: _subtitleFonts,
          enabled: _subtitleRemaster && !_subtitleFontsLoading && _subtitleFonts.isNotEmpty,
          decoration: const InputDecoration(labelText: '字幕字体'),
          onChanged: (value) {
            if (value != null && _subtitleFonts.contains(value)) {
              setState(() {
                _subtitleFontFile = value;
                _subtitleFontsStatus = '';
              });
            }
          },
        ),
        if (_subtitleFontsStatus.isNotEmpty)
          Padding(
            padding: const EdgeInsets.only(top: 8),
            child: Row(children: [
              Expanded(
                child: Text(_subtitleFontsStatus,
                    style: TextStyle(fontSize: 12, color: t.danger)),
              ),
              if (!_subtitleFontsLoading)
                TextButton(
                  onPressed: _loadSubtitleFonts,
                  child: const Text('重试'),
                ),
            ]),
          ),
      ],
    ]);
  }

  // ---- 确认与运行 ----
  Widget _stepConfirm(AppTokens t) {
    // 自定义母版:无剧集与素材目录,改列母版文件(其所在目录即提交的素材根)
    final episodes = _customMaster
        ? '自定义母版(跳过拼接与重叠)'
        : _picked != null
            ? '自动识别 · ${_picked!.name} 共 ${_picked!.count} 集'
            : '手动选取 · ${_pickedFiles!.length} 个文件';
    return Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
      Text('确认任务信息,选择创建方式:', style: TextStyle(fontSize: 12.5, color: t.dim)),
      const SizedBox(height: 14),
      if (_highlight) _summaryRow(t, '任务模式', '高光切片'),
      _summaryRow(t, '项目名字', _name.text.trim()),
      if (_customMaster)
        _summaryRow(t, '母版', _masterFile.text.trim())
      else
        _summaryRow(t, '素材目录', _dir.text.trim()),
      _summaryRow(t, '剧集', episodes),
      _summaryRow(t, '切片目录', _outDir.text.trim()),
      _summaryRow(t, '切片命名', '${sanitizeFilePart(_name.text.trim())}-批次号-001.mp4'),
      _summaryRow(t, _highlight ? '目标上限' : '总切片数',
          _highlight ? '最多 ${_target.text.trim()} 个高光成片' : '${_target.text.trim()} 版本'),
      _summaryRow(t, '字幕处理', _subtitleOptions.modeLabel),
      _summaryRow(t, '简繁转换', _subtitleOptions.conversionLabel),
      _summaryRow(t, '台词微改', _subtitleRewrite ? '开启' : '关闭'),
      _summaryRow(t, '字幕字体', _subtitleOptions.fontLabel),
      const SizedBox(height: 10),
      // 就绪状态由依赖检查统一展示;未就绪时仍提示并阻塞创建
      if (!st.ffmpegReady)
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
                st.ffmpegPhase == 'failed'
                    ? Icons.error_outline
                    : Icons.hourglass_top,
                size: 14,
                color: st.ffmpegPhase == 'failed' ? t.danger : t.accent2,
              ),
              const SizedBox(width: 6),
              Flexible(
                child: Text(
                  '${st.ffmpegInfo},就绪前不能创建任务',
                  style: TextStyle(fontSize: 12.5, color: t.danger),
                ),
              ),
            ]),
          ),
        ]),
      const SizedBox(height: 14),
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
              style: TextStyle(fontSize: 12.5, color: t.ink)),
        ),
      ]),
    );
  }
}
