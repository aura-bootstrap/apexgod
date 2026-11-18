import 'dart:async';

import 'package:crypto/crypto.dart';
import 'package:file_selector/file_selector.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../app_state.dart';
import '../models.dart';
import '../../../theme.dart';
import 'styled_dropdown.dart';

const generationResolutions = <String>['480p', '768P', '1080p', '2K'];
const generationRatios = <String>['adaptive', '21:9', '16:9', '4:3', '1:1', '3:4', '9:16'];
const maxPortraitImageBytes = 15 * 1024 * 1024;

typedef PortraitImagePicker = Future<XFile?> Function();

Future<PortraitVideoDraft?> showTaskWizard(BuildContext context, AppState state,
    {PortraitImagePicker? imagePicker}) {
  return showDialog<PortraitVideoDraft>(
    context: context,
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
  final _formKey = GlobalKey<FormState>();
  final _name = TextEditingController();
  late final TextEditingController _duration;
  final _outputDir = TextEditingController();
  late final List<TemplateSummary> _templates;
  late List<String> _resolutions;
  late Map<String, int> _resolutionCredits;
  late GenerationDurationConfig _durationConfig;
  late List<String> _ratios;
  late List<String> _outputResolutions;
  String? _selectedTemplateKey;
  String? _templateError;
  late String _resolution;
  late String _ratio;
  late String _outputResolution;
  String _imagePath = '';
  String _imageSHA256 = '';
  Uint8List? _imageBytes;
  String? _imageError;
  String? _templateDetailError;
  bool _readingImage = false;
  bool _loadingTemplateDetail = false;
  bool _policyLoading = true;
  String _policyError = '';

  @override
  void initState() {
    super.initState();
    _templates = List.of(widget.state.templates);
    _duration = TextEditingController();
    _applyConfig(const {});
    if (_templates.isNotEmpty) _selectedTemplateKey = _templates.first.selectionKey;
    unawaited(_loadPolicy());
  }

  // 生成允许范围取自开发版本地 generation-config(与用户版读服务端下发同构),
  // 读取期间表单不展示,避免默认值被异步结果回冲。
  void _applyConfig(Map<String, dynamic> config) {
    _resolutions = resolutionsFromConfig(config);
    _resolutionCredits = resolutionCreditsFromConfig(config);
    _durationConfig = durationFromConfig(config);
    _duration.text = _durationConfig.defaultSeconds.toString();
    _ratios = ratiosFromConfig(config);
    _outputResolutions = outputResolutionsFromConfig(config);
    _resolution = _resolutions.contains('768P') ? '768P' : _resolutions.first;
    _ratio = _ratios.contains('16:9') ? '16:9' : _ratios.first;
    _outputResolution = defaultOutputResolutionFromConfig(config);
  }

  Future<void> _loadPolicy() async {
    try {
      final envelope = await widget.state.client.getGenerationConfig();
      if (!mounted) return;
      final config = envelope['config'];
      setState(() {
        _policyLoading = false;
        if (config is Map) {
          _applyConfig(config.cast<String, dynamic>());
        } else {
          _policyError = '本地生成策略读取失败，已使用默认范围';
        }
      });
    } catch (_) {
      if (!mounted) return;
      setState(() {
        _policyLoading = false;
        _policyError = '本地生成策略读取失败，已使用默认范围';
      });
    }
  }

  @override
  void dispose() {
    _name.dispose();
    _duration.dispose();
    _outputDir.dispose();
    super.dispose();
  }

  TemplateSummary? get _selectedTemplate {
    for (final template in _templates) {
      if (template.selectionKey == _selectedTemplateKey) return template;
    }
    return null;
  }

  String? _validateDuration(String? value) {
    final seconds = int.tryParse((value ?? '').trim());
    if (seconds == null || seconds < _durationConfig.min || seconds > _durationConfig.max) {
      return '时长必须是 ${_durationConfig.min}～${_durationConfig.max} 秒的整数';
    }
    return null;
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
      _imageError = null;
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
        _imageError = null;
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

  Future<void> _showTemplateDetail() async {
    final template = _selectedTemplate;
    if (template == null || _loadingTemplateDetail) return;
    setState(() {
      _loadingTemplateDetail = true;
      _templateDetailError = null;
    });
    try {
      final detail =
          (await widget.state.templateDetail(template.id, template.version)).template;
      if (!mounted) return;
      setState(() => _loadingTemplateDetail = false);
      await showDialog<void>(
        context: context,
        builder: (dialogContext) {
          final t = dialogContext.tokens;
          return AlertDialog(
            title: Text(detail.name),
            content: SizedBox(
              width: 560,
              child: SingleChildScrollView(
                child: SizedBox(
                  key: const ValueKey('template-details'),
                  width: double.infinity,
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text('${detail.id} · v${detail.version}',
                          style: TextStyle(fontSize: 11.5, color: t.faint)),
                      const SizedBox(height: 14),
                      _templateText('画面需求', detail.visualRequirement, t),
                      const SizedBox(height: 12),
                      _templateText(
                          '运镜需求（原文保留）', detail.cameraRequirement, t),
                      const SizedBox(height: 12),
                      _templateText('人物台词', detail.dialogueText, t),
                    ],
                  ),
                ),
              ),
            ),
            actions: [
              FilledButton(
                onPressed: () => Navigator.of(dialogContext).pop(),
                child: const Text('关闭'),
              ),
            ],
          );
        },
      );
    } catch (_) {
      if (mounted) {
        setState(() => _templateDetailError = '模板详情加载失败，请重试');
      }
    } finally {
      if (mounted) setState(() => _loadingTemplateDetail = false);
    }
  }

  void _finish(bool runNow) {
    final valid = _formKey.currentState?.validate() ?? false;
    final template = _selectedTemplate;
    setState(() {
      _templateError = template == null ? '请选择一个文本模板' : null;
      _imageError = _imageSHA256.isEmpty ? '请选择一张 PNG/JPEG 正脸截图' : _imageError;
    });
    if (!valid || template == null || _imageSHA256.isEmpty || _readingImage) return;
    Navigator.of(context).pop(PortraitVideoDraft(
      name: _name.text.trim(),
      localImagePath: _imagePath,
      imageSHA256: _imageSHA256,
      templateId: template.id,
      templateVersion: template.version,
      resolution: _resolution,
      durationSeconds: int.parse(_duration.text.trim()),
      ratio: _ratio,
      outputDir: _outputDir.text.trim(),
      outputResolution: _outputResolution,
      runNow: runNow,
    ));
  }

  Future<void> _pickOutputDir() async {
    final dir = await getDirectoryPath(confirmButtonText: '选择输出目录');
    if (dir == null || !mounted) return;
    setState(() => _outputDir.text = dir);
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final screen = MediaQuery.sizeOf(context);
    final width = (screen.width - 96).clamp(320.0, 680.0).toDouble();
    final height = (screen.height - 180).clamp(300.0, 640.0).toDouble();
    final template = _selectedTemplate;
    return AlertDialog(
      backgroundColor: t.surface,
      title: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        Text('创建正脸截图视频任务',
            style: TextStyle(fontSize: 17, fontWeight: FontWeight.w700, color: t.ink)),
        const SizedBox(height: 5),
        Text('选择一张截图和一个文本模板；本机通过正脸预检后才会创建生成任务。',
            style: TextStyle(fontSize: 12, color: t.dim)),
      ]),
      content: SizedBox(
        width: width,
        height: height,
        child: _policyLoading
            ? const Center(child: CircularProgressIndicator())
            : Form(
                key: _formKey,
                child: ListView(
                  key: const ValueKey('task-wizard-scroll'),
                  children: [
                    if (_policyError.isNotEmpty) ...[
                      Text(_policyError,
                          style: TextStyle(fontSize: 12, color: t.danger)),
                      const SizedBox(height: 12),
                    ],
                    TextFormField(
                      key: const ValueKey('task-name'),
                      controller: _name,
                      style: TextStyle(fontSize: 13, color: t.ink),
                      decoration: const InputDecoration(
                        labelText: '任务名称（可选）',
                        hintText: '留空按本地顺序命名为任务1、任务2…',
                      ),
                    ),
                    const SizedBox(height: 18),
                    Text('正脸截图',
                        style: TextStyle(fontSize: 13, fontWeight: FontWeight.w700, color: t.ink)),
                    const SizedBox(height: 8),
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
                                  : '待本机正脸校验',
                          key: const ValueKey('portrait-image-status'),
                          style: TextStyle(fontSize: 12, color: _imagePath.isEmpty ? t.faint : t.primaryInk),
                        ),
                      ),
                    ]),
                    if (_imageError != null) ...[
                      const SizedBox(height: 7),
                      Text(_imageError!, style: TextStyle(fontSize: 12, color: t.danger)),
                    ],
                    if (_imageBytes != null) ...[
                      const SizedBox(height: 10),
                      Container(
                        key: const ValueKey('portrait-image-preview'),
                        height: 180,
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
                      Text(_imagePath,
                          overflow: TextOverflow.ellipsis,
                          style: TextStyle(fontSize: 11, color: t.faint)),
                    ],
                    const SizedBox(height: 6),
                    Text('仅支持单张 PNG/JPEG，最大 15 MiB；本地预览不代表正脸校验通过，未通过不会创建任务。',
                        style: TextStyle(fontSize: 11.5, color: t.faint, height: 1.4)),
                    const SizedBox(height: 18),
                    StyledDropdown(
                      key: const ValueKey('template-dropdown'),
                      value: _selectedTemplateKey,
                      options: [for (final item in _templates) item.selectionKey],
                      labelOf: (key) {
                        for (final item in _templates) {
                          if (item.selectionKey == key) return '${item.name} · v${item.version}';
                        }
                        return key;
                      },
                      showValue: template != null,
                      decoration: const InputDecoration(labelText: '文本模板'),
                      onChanged: (value) => setState(() {
                        _selectedTemplateKey = value;
                        _templateError = null;
                        _templateDetailError = null;
                      }),
                    ),
                    if (_templateError != null) ...[
                      const SizedBox(height: 7),
                      Text(_templateError!, style: TextStyle(fontSize: 12, color: t.danger)),
                    ],
                    if (_templates.isEmpty)
                      Padding(
                        padding: const EdgeInsets.only(top: 8),
                        child: Text(
                            widget.state.templatesLoading
                                ? '正在加载模板标题…'
                                : widget.state.templatesError.isNotEmpty
                                    ? widget.state.templatesError
                                    : '请先在「模板管理」创建本地模板',
                            style: TextStyle(fontSize: 12, color: t.danger)),
                      ),
                    if (template != null) ...[
                      const SizedBox(height: 10),
                      Container(
                        key: const ValueKey('template-summary'),
                        width: double.infinity,
                        padding: const EdgeInsets.all(13),
                        decoration: BoxDecoration(
                          color: t.bg,
                          border: Border.all(color: t.border),
                          borderRadius: BorderRadius.circular(10),
                        ),
                        child: Row(children: [
                          Expanded(
                            child: Column(
                                crossAxisAlignment: CrossAxisAlignment.start,
                                children: [
                                  Text(template.name,
                                      style: TextStyle(
                                          fontSize: 12.5,
                                          fontWeight: FontWeight.w700,
                                          color: t.ink)),
                                  const SizedBox(height: 4),
                                  Text('${template.id} · v${template.version}',
                                      style:
                                          TextStyle(fontSize: 11.5, color: t.faint)),
                                ]),
                          ),
                          const SizedBox(width: 12),
                          OutlinedButton.icon(
                            key: const ValueKey('template-detail-button'),
                            onPressed:
                                _loadingTemplateDetail ? null : _showTemplateDetail,
                            icon: _loadingTemplateDetail
                                ? const SizedBox(
                                    width: 15,
                                    height: 15,
                                    child:
                                        CircularProgressIndicator(strokeWidth: 2),
                                  )
                                : const Icon(Icons.article_outlined, size: 16),
                            label: const Text('查看完整模板'),
                          ),
                        ]),
                      ),
                      if (_templateDetailError != null) ...[
                        const SizedBox(height: 7),
                        Text(_templateDetailError!,
                            style: TextStyle(fontSize: 12, color: t.danger)),
                      ],
                    ],
                    const SizedBox(height: 18),
                    LayoutBuilder(builder: (context, constraints) {
                      final fieldWidth = constraints.maxWidth >= 540
                          ? (constraints.maxWidth - 24) / 3
                          : constraints.maxWidth;
                      return Wrap(spacing: 12, runSpacing: 12, children: [
                        SizedBox(
                          width: fieldWidth,
                          child: StyledDropdown(
                            key: const ValueKey('resolution-dropdown'),
                            value: _resolution,
                            options: _resolutions,
                            labelOf: (resolution) =>
                                '${resolution.toUpperCase()} · ${_resolutionCredits[resolution] ?? 1} credits',
                            decoration: const InputDecoration(labelText: 'AI生成分辨率'),
                            onChanged: (value) {
                              if (value != null) setState(() => _resolution = value);
                            },
                          ),
                        ),
                        SizedBox(
                          width: fieldWidth,
                          child: StyledDropdown(
                            key: const ValueKey('ratio-dropdown'),
                            value: _ratio,
                            options: _ratios,
                            labelOf: (ratio) => ratio == 'adaptive' ? '自动' : ratio,
                            decoration: const InputDecoration(labelText: '画面比例'),
                            onChanged: (value) {
                              if (value != null) setState(() => _ratio = value);
                            },
                          ),
                        ),
                        SizedBox(
                          width: fieldWidth,
                          child: TextFormField(
                            key: const ValueKey('duration-seconds'),
                            controller: _duration,
                            keyboardType: TextInputType.number,
                            inputFormatters: [FilteringTextInputFormatter.digitsOnly],
                            validator: _validateDuration,
                            style: TextStyle(fontSize: 13, color: t.ink),
                            decoration: InputDecoration(
                                labelText: '时长（秒）',
                                hintText: '${_durationConfig.min}～${_durationConfig.max}'),
                          ),
                        ),
                        SizedBox(
                          width: fieldWidth,
                          child: StyledDropdown(
                            key: const ValueKey('output-resolution-dropdown'),
                            value: _outputResolution,
                            options: _outputResolutions,
                            labelOf: (output) => output == 'original' ? '原始尺寸' : output,
                            decoration: const InputDecoration(labelText: '成品分辨率'),
                            onChanged: (value) {
                              if (value != null) setState(() => _outputResolution = value);
                            },
                          ),
                        ),
                      ]);
                    }),
                    const SizedBox(height: 8),
                    Text('AI生成分辨率（影响 credit 计费）',
                        style: TextStyle(fontSize: 11.5, color: t.faint, height: 1.4)),
                    const SizedBox(height: 4),
                    Text('成品分辨率只影响下载后的本地转换，不进入上游生成请求，也不改变 credit。',
                        style: TextStyle(fontSize: 11.5, color: t.faint, height: 1.4)),
                    const SizedBox(height: 16),
                    Row(crossAxisAlignment: CrossAxisAlignment.start, children: [
                      Expanded(
                        child: TextFormField(
                          key: const ValueKey('output-dir'),
                          controller: _outputDir,
                          validator: (value) => (value ?? '').trim().isEmpty ? '请选择或输入本地产物输出目录' : null,
                          style: TextStyle(fontSize: 13, color: t.ink),
                          decoration: const InputDecoration(
                            labelText: '输出目录',
                            hintText: '已交付视频保存到此目录',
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
                  ],
                ),
              ),
      ),
      actionsPadding: const EdgeInsets.fromLTRB(24, 8, 24, 16),
      actionsAlignment: MainAxisAlignment.spaceBetween,
      actions: [
        TextButton(
          onPressed: () => Navigator.of(context).pop(),
          child: const Text('取消'),
        ),
        Row(mainAxisSize: MainAxisSize.min, children: [
          OutlinedButton(
            onPressed: _policyLoading ? null : () => _finish(false),
            child: const Text('仅创建'),
          ),
          const SizedBox(width: 10),
          FilledButton.icon(
            onPressed: _policyLoading ? null : () => _finish(true),
            icon: const Icon(Icons.play_arrow, size: 17),
            label: const Text('创建并运行'),
          ),
        ]),
      ],
    );
  }

  Widget _templateText(String label, String value, AppTokens t) {
    return Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
      Text(label, style: TextStyle(fontSize: 11.5, fontWeight: FontWeight.w700, color: t.primaryInk)),
      const SizedBox(height: 3),
      Text(value, key: ValueKey('template-$label'), style: TextStyle(fontSize: 12, color: t.dim, height: 1.45)),
    ]);
  }
}