import 'dart:typed_data';

import 'package:crypto/crypto.dart';
import 'package:file_selector/file_selector.dart';
import 'package:flutter/material.dart';

import '../app_state.dart';
import '../models.dart';
import '../../../theme.dart';
import '../../../widgets/top_toast.dart';

const generationResolutions = <String>['480p', '768P', '1080p', '2K'];
const generationRatios = <String>['adaptive', '21:9', '16:9', '4:3', '1:1', '3:4', '9:16'];
const maxPortraitImageBytes = 15 * 1024 * 1024;

typedef PortraitImagePicker = Future<XFile?> Function();

Future<PortraitVideoDraft?> showTaskWizard(
  BuildContext context,
  AppState state, {
  PortraitImagePicker? imagePicker,
}) {
  return showDialog<PortraitVideoDraft>(
    context: context,
    barrierDismissible: false,
    builder: (_) => _TaskWizardDialog(state: state, imagePicker: imagePicker),
  );
}

class _TaskWizardDialog extends StatefulWidget {
  final AppState state;
  final PortraitImagePicker? imagePicker;

  const _TaskWizardDialog({required this.state, this.imagePicker});

  @override
  State<_TaskWizardDialog> createState() => _TaskWizardDialogState();
}

class _TaskWizardDialogState extends State<_TaskWizardDialog> {
  static const _stepNames = ['正脸截图', '选择模板', '填写信息', '确认创建'];

  final _name = TextEditingController();
  final _outputDir = TextEditingController();
  TemplateSummary? _selected;
  TemplateDetail? _detail;
  String _templateError = '';
  var _loadingTemplate = false;
  var _requestSerial = 0;
  String _imagePath = '';
  String _imageSHA256 = '';
  Uint8List? _imageBytes;
  String _imageError = '';
  var _readingImage = false;
  var _step = 0;
  String _nextTaskName = '';
  var _loadingNextTaskName = false;
  var _nextTaskNameRequestSerial = 0;

  @override
  void initState() {
    super.initState();
    for (final item in widget.state.templates) {
      if (item.id == widget.state.selectedTemplateId) _selected = item;
    }
    _selected ??= widget.state.templates.isEmpty ? null : widget.state.templates.first;
    if (_selected != null) _loadTemplate(_selected!);
  }

  @override
  void dispose() {
    _name.dispose();
    _outputDir.dispose();
    super.dispose();
  }

  bool get _canNext => switch (_step) {
        0 => _imageSHA256.isNotEmpty && !_readingImage,
        1 => _detail != null && !_loadingTemplate,
        2 => _outputDir.text.trim().isNotEmpty,
        _ => false,
      };

  void _next() {
    if (!_canNext) return;
    setState(() => _step++);
    if (_step == 3 && _name.text.trim().isEmpty) _loadNextTaskName();
  }

  Future<void> _loadNextTaskName() async {
    final serial = ++_nextTaskNameRequestSerial;
    setState(() {
      _nextTaskName = '';
      _loadingNextTaskName = true;
    });
    try {
      final name = await widget.state.client.nextTaskName();
      if (!mounted || serial != _nextTaskNameRequestSerial) return;
      setState(() => _nextTaskName = name);
    } catch (_) {
      if (!mounted || serial != _nextTaskNameRequestSerial) return;
      setState(() => _nextTaskName = '');
    } finally {
      if (mounted && serial == _nextTaskNameRequestSerial) {
        setState(() => _loadingNextTaskName = false);
      }
    }
  }

  Future<void> _loadTemplate(TemplateSummary summary) async {
    final serial = ++_requestSerial;
    setState(() {
      _selected = summary;
      _detail = null;
      _templateError = '';
      _loadingTemplate = true;
    });
    try {
      final detail = await widget.state.templateDetail(summary.id, summary.version);
      if (!mounted || serial != _requestSerial) return;
      setState(() => _detail = detail);
    } catch (_) {
      if (!mounted || serial != _requestSerial) return;
      setState(() => _templateError = '模板版本读取失败，请重新选择');
    } finally {
      if (mounted && serial == _requestSerial) setState(() => _loadingTemplate = false);
    }
  }

  Future<void> _pickTemplate() async {
    final selected = await showDialog<TemplateSummary>(
      context: context,
      builder: (_) => _TemplatePickerDialog(state: widget.state),
    );
    if (selected != null && mounted) await _loadTemplate(selected);
  }

  bool _supportedImage(Uint8List bytes) {
    final png = bytes.length >= 8 &&
        bytes[0] == 0x89 &&
        bytes[1] == 0x50 &&
        bytes[2] == 0x4e &&
        bytes[3] == 0x47 &&
        bytes[4] == 0x0d &&
        bytes[5] == 0x0a &&
        bytes[6] == 0x1a &&
        bytes[7] == 0x0a;
    final jpeg = bytes.length >= 3 && bytes[0] == 0xff && bytes[1] == 0xd8 && bytes[2] == 0xff;
    return png || jpeg;
  }

  Future<void> _pickImage() async {
    final file = widget.imagePicker == null
        ? await openFile(
            acceptedTypeGroups: const [
              XTypeGroup(label: '正脸截图', extensions: ['png', 'jpg', 'jpeg']),
            ],
            confirmButtonText: '选择正脸截图',
          )
        : await widget.imagePicker!();
    if (file == null || !mounted) return;
    setState(() {
      _readingImage = true;
      _imageError = '';
    });
    try {
      final size = await file.length();
      if (size <= 0 || size > maxPortraitImageBytes) {
        throw const FormatException('截图必须非空且不超过 15 MiB');
      }
      final bytes = await file.readAsBytes();
      if (bytes.length != size || !_supportedImage(bytes)) {
        throw const FormatException('请选择有效的 PNG/JPEG 截图');
      }
      final digest = sha256.convert(bytes).toString();
      if (!mounted) return;
      setState(() {
        _imagePath = file.path;
        _imageSHA256 = digest;
        _imageBytes = bytes;
      });
    } on FormatException catch (error) {
      if (!mounted) return;
      setState(() {
        _imagePath = '';
        _imageSHA256 = '';
        _imageBytes = null;
        _imageError = error.message;
      });
    } catch (_) {
      if (!mounted) return;
      setState(() {
        _imagePath = '';
        _imageSHA256 = '';
        _imageBytes = null;
        _imageError = '截图读取失败，请重新选择';
      });
    } finally {
      if (mounted) setState(() => _readingImage = false);
    }
  }

  Future<void> _pickOutputDir() async {
    final dir = await getDirectoryPath(confirmButtonText: '选择输出目录');
    if (dir == null || !mounted) return;
    setState(() => _outputDir.text = dir);
  }

  void _finish(bool runNow) {
    final detail = _detail;
    setState(() {
      _templateError = detail == null ? '请选择并读取一个本地模板版本' : '';
      if (_imageSHA256.isEmpty) _imageError = '请选择一张 PNG/JPEG 正脸截图';
    });
    if (detail == null ||
        _imageSHA256.isEmpty ||
        _outputDir.text.trim().isEmpty ||
        _readingImage ||
        _loadingTemplate) {
      return;
    }
    final generation = detail.generation;
    Navigator.of(context).pop(PortraitVideoDraft(
      name: _name.text.trim(),
      localImagePath: _imagePath,
      imageSHA256: _imageSHA256,
      templateId: detail.template.id,
      templateVersion: detail.template.version,
      resolution: generation.resolution,
      durationSeconds: generation.durationSeconds,
      ratio: generation.ratio,
      outputDir: _outputDir.text.trim(),
      outputResolution: generation.outputResolution,
      runNow: runNow,
    ));
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final screen = MediaQuery.sizeOf(context);
    final width = (screen.width - 96).clamp(320.0, 560.0).toDouble();
    final maxHeight = (screen.height - 220).clamp(280.0, 560.0).toDouble();
    return AlertDialog(
      backgroundColor: t.surface,
      titlePadding: const EdgeInsets.fromLTRB(24, 18, 24, 0),
      title: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        Wrap(spacing: 10, runSpacing: 4, crossAxisAlignment: WrapCrossAlignment.center, children: [
          Text('创建正脸截图视频任务', style: TextStyle(fontSize: 17, fontWeight: FontWeight.w700, color: t.ink)),
          Text('第 ${_step + 1} 步 / 共 4 步 · ${_stepNames[_step]}',
              style: TextStyle(fontSize: 12, color: t.faint)),
        ]),
        const SizedBox(height: 12),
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
      content: ConstrainedBox(
        constraints: BoxConstraints(maxHeight: maxHeight),
        child: SizedBox(
          width: width,
          child: ScrollConfiguration(
            behavior: ScrollConfiguration.of(context).copyWith(scrollbars: false),
            child: switch (_step) {
              0 => _stepImage(t),
              1 => _stepTemplate(t),
              2 => _stepInfo(t),
              _ => _stepConfirm(t),
            },
          ),
        ),
      ),
      actionsPadding: const EdgeInsets.fromLTRB(24, 8, 24, 16),
      actionsAlignment: MainAxisAlignment.spaceBetween,
      actions: [
        TextButton(onPressed: () => Navigator.of(context).pop(), child: const Text('取消')),
        Row(mainAxisSize: MainAxisSize.min, children: [
          if (_step > 0) ...[
            OutlinedButton(
              key: const ValueKey('wizard-back'),
              onPressed: () => setState(() => _step--),
              child: const Text('上一步'),
            ),
            const SizedBox(width: 10),
          ],
          if (_step < 3)
            FilledButton(
              key: const ValueKey('wizard-next'),
              onPressed: _canNext ? _next : null,
              child: const Text('下一步'),
            )
          else ...[
            OutlinedButton(
              key: const ValueKey('create-draft'),
              onPressed: _loadingTemplate ? null : () => _finish(false),
              child: const Text('暂不运行，仅创建'),
            ),
            const SizedBox(width: 10),
            FilledButton.icon(
              key: const ValueKey('create-and-run'),
              onPressed: _loadingTemplate ? null : () => _finish(true),
              icon: const Icon(Icons.play_arrow, size: 17),
              label: const Text('创建并运行'),
            ),
          ],
        ]),
      ],
    );
  }

  Widget _stepImage(AppTokens t) {
    return SingleChildScrollView(
      child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        Text('先选择一张正脸截图。图片只在本地读取和预览，运行任务时才提交服务端正脸校验。',
            style: TextStyle(fontSize: 12.5, color: t.dim, height: 1.45)),
        const SizedBox(height: 18),
        Row(children: [
          OutlinedButton.icon(
            key: const ValueKey('portrait-image-picker'),
            onPressed: _readingImage ? null : _pickImage,
            icon: const Icon(Icons.add_photo_alternate_outlined, size: 17),
            label: Text(_imagePath.isEmpty ? '选择截图' : '更换截图'),
          ),
          const SizedBox(width: 12),
          Expanded(
            child: Text(
              _readingImage
                  ? '正在读取截图并计算 SHA-256…'
                  : _imagePath.isEmpty
                      ? '尚未选择截图'
                      : '图片已在本地读取，待服务端正脸校验',
              key: const ValueKey('portrait-image-status'),
              style: TextStyle(fontSize: 12, color: _imagePath.isEmpty ? t.faint : t.primaryInk),
            ),
          ),
        ]),
        if (_imageError.isNotEmpty) ...[
          const SizedBox(height: 7),
          Text(_imageError, style: TextStyle(fontSize: 12, color: t.danger)),
        ],
        if (_imageBytes != null) ...[
          const SizedBox(height: 14),
          Container(
            key: const ValueKey('portrait-image-preview'),
            height: 220,
            width: double.infinity,
            decoration: BoxDecoration(
              color: t.bg,
              border: Border.all(color: t.border),
              borderRadius: BorderRadius.circular(10),
            ),
            clipBehavior: Clip.antiAlias,
            child: Image.memory(
              _imageBytes!,
              fit: BoxFit.contain,
              errorBuilder: (_, __, ___) => Center(
                child: Text('截图预览失败', style: TextStyle(fontSize: 12, color: t.danger)),
              ),
            ),
          ),
          const SizedBox(height: 7),
          Text(_imagePath, overflow: TextOverflow.ellipsis, style: TextStyle(fontSize: 11, color: t.faint)),
        ],
      ]),
    );
  }

  Widget _stepTemplate(AppTokens t) {
    final detail = _detail;
    return SingleChildScrollView(
      child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        Text('选择一个本地模板版本。任务会冻结该版本的模板正文和生成参数，后续修改不会影响此任务。',
            style: TextStyle(fontSize: 12.5, color: t.dim, height: 1.45)),
        const SizedBox(height: 18),
        Row(children: [
          Expanded(
            child: InputDecorator(
              key: const ValueKey('template-dropdown'),
              decoration: const InputDecoration(labelText: '本地模板版本'),
              child: Text(
                _selected == null ? '请选择' : '${_selected!.name} · v${_selected!.version}',
                overflow: TextOverflow.ellipsis,
              ),
            ),
          ),
          const SizedBox(width: 10),
          Padding(
            padding: const EdgeInsets.only(top: 4),
            child: OutlinedButton.icon(
              key: const ValueKey('template-picker-button'),
              onPressed: _pickTemplate,
              icon: const Icon(Icons.search, size: 16),
              label: const Text('搜索选择'),
            ),
          ),
        ]),
        if (_templateError.isNotEmpty) ...[
          const SizedBox(height: 7),
          Text(_templateError, style: TextStyle(fontSize: 12, color: t.danger)),
        ],
        if (_selected == null)
          Padding(
            padding: const EdgeInsets.only(top: 8),
            child: Text('请先在「模板管理」创建本地模板', style: TextStyle(fontSize: 12, color: t.danger)),
          ),
        if (_loadingTemplate) ...[
          const SizedBox(height: 12),
          const LinearProgressIndicator(minHeight: 3),
        ],
        if (detail != null) ...[
          const SizedBox(height: 14),
          Container(
            key: const ValueKey('template-summary'),
            width: double.infinity,
            padding: const EdgeInsets.all(13),
            decoration: BoxDecoration(
              color: t.bg,
              border: Border.all(color: t.border),
              borderRadius: BorderRadius.circular(10),
            ),
            child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
              Text('${detail.template.id} · v${detail.template.version}',
                  style: TextStyle(fontSize: 11.5, color: t.faint)),
              const SizedBox(height: 10),
              Wrap(spacing: 7, runSpacing: 7, children: [
                _badge('AI ${detail.generation.resolution.toUpperCase()} · ${detail.generation.credits} credits', t),
                _badge('${detail.generation.durationSeconds} 秒 · 24 帧', t),
                _badge(detail.generation.ratio, t),
                _badge('成品 ${detail.generation.outputResolution}', t),
                _badge(detail.generation.autoDownload ? '自动下载' : '手动下载', t),
              ]),
              const SizedBox(height: 12),
              _templateText('画面需求', detail.template.visualRequirement, t),
              const SizedBox(height: 9),
              _templateText('运镜需求', detail.template.cameraRequirement, t),
              const SizedBox(height: 9),
              _templateText('人物台词', detail.template.dialogueText, t),
            ]),
          ),
        ],
      ]),
    );
  }

  Widget _stepInfo(AppTokens t) {
    return SingleChildScrollView(
      child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        Text('填写任务名称和本地产物目录。任务名称可留空，输出目录用于保存已交付视频。',
            style: TextStyle(fontSize: 12.5, color: t.dim, height: 1.45)),
        const SizedBox(height: 18),
        TextField(
          key: const ValueKey('task-name'),
          controller: _name,
          decoration: const InputDecoration(
            labelText: '任务名称（可选）',
            hintText: '留空按本地顺序命名为任务1、任务2…',
          ),
        ),
        const SizedBox(height: 18),
        Row(crossAxisAlignment: CrossAxisAlignment.start, children: [
          Expanded(
            child: TextField(
              key: const ValueKey('output-dir'),
              controller: _outputDir,
              onChanged: (_) => setState(() {}),
              decoration: InputDecoration(
                labelText: '输出目录',
                hintText: '已交付视频保存到此目录',
                errorText: _outputDir.text.trim().isEmpty ? '请选择或输入本地产物输出目录' : null,
              ),
            ),
          ),
          const SizedBox(width: 10),
          Padding(
            padding: const EdgeInsets.only(top: 4),
            child: OutlinedButton.icon(
              onPressed: _pickOutputDir,
              icon: const Icon(Icons.folder_open, size: 16),
              label: const Text('浏览'),
            ),
          ),
        ]),
      ]),
    );
  }

  String get _confirmedTaskName {
    final customName = _name.text.trim();
    if (customName.isNotEmpty) return customName;
    if (_loadingNextTaskName) return '正在读取…';
    return _nextTaskName.isEmpty ? '默认名称读取失败' : _nextTaskName;
  }

  Widget _stepConfirm(AppTokens t) {
    final detail = _detail!;
    final generation = detail.generation;
    return SingleChildScrollView(
      child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        Text('确认本次任务快照，然后选择仅离线创建，或创建并立即运行。',
            style: TextStyle(fontSize: 12.5, color: t.dim, height: 1.45)),
        const SizedBox(height: 16),
        _summaryRow(t, '任务名称', _confirmedTaskName),
        _summaryRow(t, '正脸截图', _imagePath),
        _summaryRow(t, '模板版本', '${detail.template.name} · ${detail.template.id} · v${detail.template.version}'),
        _summaryRow(t, 'AI 生成', '${generation.resolution.toUpperCase()} · ${generation.credits} credits · ${generation.durationSeconds} 秒 · 24 帧 · ${generation.ratio}'),
        _summaryRow(t, '计费', '${generation.credits * generation.durationSeconds} credits = ${generation.credits} credits / 秒 * ${generation.durationSeconds} 秒'),
        _summaryRow(t, '成品设置', '${generation.outputResolution} · ${generation.autoDownload ? '自动下载' : '手动下载'}'),
        _summaryRow(t, '输出目录', _outputDir.text.trim()),
      ]),
    );
  }

  Widget _summaryRow(AppTokens t, String label, String value) {
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 5),
      child: Row(crossAxisAlignment: CrossAxisAlignment.start, children: [
        SizedBox(
          width: 76,
          child: Text(label, style: TextStyle(fontSize: 12.5, fontWeight: FontWeight.w600, color: t.dim)),
        ),
        Expanded(
          child: Text(value, maxLines: 2, overflow: TextOverflow.ellipsis, style: TextStyle(fontSize: 12.5, color: t.ink)),
        ),
      ]),
    );
  }

  Widget _badge(String text, AppTokens t) => Container(
        padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 4),
        decoration: BoxDecoration(color: t.primarySoft, borderRadius: BorderRadius.circular(99)),
        child: Text(text, style: TextStyle(fontSize: 11, color: t.primaryInk)),
      );

  Widget _templateText(String label, String value, AppTokens t) => Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Text(label, style: TextStyle(fontSize: 11.5, fontWeight: FontWeight.w700, color: t.primaryInk)),
          const SizedBox(height: 3),
          Text(value, maxLines: 4, overflow: TextOverflow.ellipsis,
              style: TextStyle(fontSize: 12, color: t.dim, height: 1.4)),
        ],
      );
}

class _TemplatePickerDialog extends StatefulWidget {
  final AppState state;

  const _TemplatePickerDialog({required this.state});

  @override
  State<_TemplatePickerDialog> createState() => _TemplatePickerDialogState();
}

class _TemplatePickerDialogState extends State<_TemplatePickerDialog> {
  final _query = TextEditingController();
  TemplatePage _result = const TemplatePage();
  var _loading = true;
  String _error = '';

  @override
  void initState() {
    super.initState();
    _load();
  }

  @override
  void dispose() {
    _query.dispose();
    super.dispose();
  }

  Future<void> _load({int page = 1}) async {
    setState(() {
      _loading = true;
      _error = '';
    });
    try {
      final result = await widget.state.client.templates(
        query: _query.text.trim(),
        page: page,
        pageSize: 20,
      );
      if (!mounted) return;
      setState(() => _result = result);
    } catch (error) {
      if (!mounted) return;
      setState(() => _error = '$error');
      TopToast.show(context, _error, error: true);
    } finally {
      if (mounted) setState(() => _loading = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final pages = _result.total == 0 ? 1 : (_result.total + _result.pageSize - 1) ~/ _result.pageSize;
    return AlertDialog(
      title: const Text('搜索本地模板'),
      content: SizedBox(
        width: 600,
        height: 520,
        child: Column(children: [
          Row(children: [
            Expanded(
              child: TextField(
                controller: _query,
                autofocus: true,
                decoration: const InputDecoration(labelText: '模板标题或 ID'),
                onSubmitted: (_) => _load(),
              ),
            ),
            const SizedBox(width: 8),
            IconButton(onPressed: _loading ? null : () => _load(), icon: const Icon(Icons.search)),
          ]),
          const SizedBox(height: 12),
          Expanded(
            child: _loading
                ? const Center(child: CircularProgressIndicator())
                : _error.isNotEmpty
                    ? Center(child: Text(_error))
                    : _result.templates.isEmpty
                        ? const Center(child: Text('没有匹配的本地模板'))
                        : ListView.builder(
                            itemCount: _result.templates.length,
                            itemBuilder: (context, index) {
                              final item = _result.templates[index];
                              return ListTile(
                                title: Text(item.name),
                                subtitle: Text('${item.id} · v${item.version}'),
                                trailing: const Icon(Icons.chevron_right),
                                onTap: () => Navigator.of(context).pop(item),
                              );
                            },
                          ),
          ),
          Row(children: [
            Text('共 ${_result.total} 个 · 第 ${_result.page}/$pages 页'),
            const Spacer(),
            IconButton(
              onPressed: !_loading && _result.page > 1 ? () => _load(page: _result.page - 1) : null,
              icon: const Icon(Icons.chevron_left),
            ),
            IconButton(
              onPressed: !_loading && _result.page < pages ? () => _load(page: _result.page + 1) : null,
              icon: const Icon(Icons.chevron_right),
            ),
          ]),
        ]),
      ),
      actions: [TextButton(onPressed: () => Navigator.of(context).pop(), child: const Text('取消'))],
    );
  }
}
