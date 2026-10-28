import 'package:file_selector/file_selector.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../app_state.dart';
import '../models.dart';
import '../theme.dart';
import 'styled_dropdown.dart';

const generationResolutions = <String>['768P', '2K'];
const generationRatios = <String>['16:9', '9:16'];

typedef PortraitImagePicker = Future<XFile?> Function();

Future<V3Job?> showTaskWizard(BuildContext context, AppState state) {
  return showDialog<V3Job>(
    context: context,
    barrierDismissible: false,
    builder: (_) => TaskWizardDialog(state: state),
  );
}

class TaskWizardDialog extends StatefulWidget {
  final AppState state;
  final PortraitImagePicker? imagePicker;
  const TaskWizardDialog({super.key, required this.state, this.imagePicker});

  @override
  State<TaskWizardDialog> createState() => _TaskWizardDialogState();
}

class _TaskWizardDialogState extends State<TaskWizardDialog> {
  final _form = GlobalKey<FormState>();
  late final TextEditingController _name;
  late final TextEditingController _duration;
  late final List<TextTemplate> _templates;
  late String _selectedTemplateKey;
  late String _resolution;
  late String _ratio;
  Uint8List? _imageBytes;
  String _imagePath = '';
  String? _imageError;
  bool _readingImage = false;
  int _step = 0;
  bool _runNow = true;
  bool _creating = false;
  String? _error;

  AppState get state => widget.state;

  @override
  void initState() {
    super.initState();
    _name = TextEditingController(text: '离线正脸视频实验');
    _duration = TextEditingController(text: '${state.config.generation.durationSeconds}');
    _templates = state.config.templates;
    _selectedTemplateKey = _templates.isEmpty ? '' : _keyOf(_templates.first);
    _resolution = state.config.generation.resolution;
    _ratio = state.config.generation.ratio;
  }

  @override
  void dispose() {
    _name.dispose();
    _duration.dispose();
    super.dispose();
  }

  String _keyOf(TextTemplate template) => '${template.id}@${template.version}';

  TextTemplate? get _selectedTemplate {
    for (final template in _templates) {
      if (_keyOf(template) == _selectedTemplateKey) return template;
    }
    return null;
  }

  bool _supportedImage(Uint8List bytes) {
    final png = bytes.length >= 8 &&
        bytes[0] == 0x89 && bytes[1] == 0x50 && bytes[2] == 0x4e && bytes[3] == 0x47 &&
        bytes[4] == 0x0d && bytes[5] == 0x0a && bytes[6] == 0x1a && bytes[7] == 0x0a;
    final jpeg = bytes.length >= 3 && bytes[0] == 0xff && bytes[1] == 0xd8 && bytes[2] == 0xff;
    return png || jpeg;
  }

  Future<void> _pickImage() async {
    try {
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
      final size = await file.length();
      if (size <= 0 || size > state.config.render.maxImageBytes) {
        throw const FormatException('截图必须非空且不超过本地配置上限');
      }
      final bytes = await file.readAsBytes();
      if (bytes.length != size || !_supportedImage(bytes)) {
        throw const FormatException('请选择有效的 PNG/JPEG 截图');
      }
      if (!mounted) return;
      setState(() {
        _imagePath = file.path;
        _imageBytes = bytes;
        _imageError = null;
      });
    } on FormatException catch (error) {
      if (!mounted) return;
      setState(() {
        _imagePath = '';
        _imageBytes = null;
        _imageError = error.message;
      });
    } catch (_) {
      if (!mounted) return;
      setState(() {
        _imagePath = '';
        _imageBytes = null;
        _imageError = '截图读取失败，请重新选择';
      });
    } finally {
      if (mounted) setState(() => _readingImage = false);
    }
  }

  String? _validateDuration(String? value) {
    final seconds = int.tryParse((value ?? '').trim());
    if (seconds == null || seconds < 4 || seconds > 15) return '时长必须是 4～15 秒的整数';
    return null;
  }

  void _next() {
    final valid = _form.currentState!.validate();
    setState(() {
      _error = null;
      if (_imagePath.isEmpty && !_readingImage) _imageError = '请选择一张 PNG/JPEG 正脸截图';
      if (_selectedTemplate == null) _error = '请选择一个本地文本模板';
    });
    if (!valid || _imagePath.isEmpty || _readingImage || _selectedTemplate == null) return;
    setState(() => _step = 1);
  }

  Future<void> _create() async {
    final template = _selectedTemplate;
    if (template == null) return;
    setState(() {
      _creating = true;
      _error = null;
    });
    try {
      final job = await state.createJob(
        name: _name.text.trim(),
        imagePath: _imagePath,
        templateId: template.id,
        templateVersion: template.version,
        resolution: _resolution,
        durationSeconds: int.parse(_duration.text.trim()),
        ratio: _ratio,
        runNow: _runNow,
      );
      if (mounted) Navigator.of(context).pop(job);
    } catch (error) {
      if (mounted) {
        setState(() {
          _creating = false;
          _error = '$error';
        });
      }
    }
  }

  Widget _summaryRow(String label, String value) => Padding(
    padding: const EdgeInsets.symmetric(vertical: 4),
    child: Row(crossAxisAlignment: CrossAxisAlignment.start, children: [
      SizedBox(width: 112, child: Text(label, style: TextStyle(fontSize: 12, color: context.tokens.dim))),
      Expanded(child: Text(value, style: TextStyle(fontSize: 12.5, color: context.tokens.ink))),
    ]),
  );

  Widget _templateText(String label, String value) => Column(
    crossAxisAlignment: CrossAxisAlignment.start,
    children: [
      Text(label, style: TextStyle(fontSize: 11.5, fontWeight: FontWeight.w700, color: context.tokens.primaryInk)),
      const SizedBox(height: 3),
      Text(value, style: TextStyle(fontSize: 12, color: context.tokens.dim, height: 1.45)),
    ],
  );

  Widget _buildInput() {
    final template = _selectedTemplate;
    return Form(
      key: _form,
      child: ListView(
        key: const Key('task-wizard-scroll'),
        children: [
          TextFormField(
            key: const Key('wizard_task_name'),
            controller: _name,
            maxLength: 256,
            decoration: const InputDecoration(labelText: '任务名称'),
            validator: (value) => value == null || value.trim().isEmpty ? '请输入任务名称' : null,
          ),
          const SizedBox(height: 12),
          Row(children: [
            Expanded(
              child: Text('单张正脸截图',
                  style: TextStyle(fontSize: 13, fontWeight: FontWeight.w700, color: context.tokens.ink)),
            ),
            OutlinedButton.icon(
              key: const Key('wizard_add_image'),
              onPressed: _readingImage ? null : _pickImage,
              icon: const Icon(Icons.add_photo_alternate_outlined, size: 17),
              label: Text(_imagePath.isEmpty ? '选择截图' : '更换截图'),
            ),
          ]),
          const SizedBox(height: 8),
          if (_imageBytes == null)
            Container(
              padding: const EdgeInsets.all(14),
              decoration: BoxDecoration(
                color: context.tokens.bg,
                border: Border.all(color: context.tokens.border),
                borderRadius: BorderRadius.circular(8),
              ),
              child: Text(
                _readingImage ? '正在读取本地截图…' : '仅支持单张 PNG/JPEG；正脸结果由离线 fake 故障政策演示。',
                style: TextStyle(fontSize: 12, color: context.tokens.dim),
              ),
            )
          else ...[
            Container(
              key: const Key('wizard_image_preview'),
              height: 160,
              width: double.infinity,
              decoration: BoxDecoration(
                color: context.tokens.bg,
                border: Border.all(color: context.tokens.border),
                borderRadius: BorderRadius.circular(8),
              ),
              clipBehavior: Clip.antiAlias,
              child: Image.memory(_imageBytes!, fit: BoxFit.contain),
            ),
            const SizedBox(height: 6),
            Text(_imagePath, overflow: TextOverflow.ellipsis,
                style: TextStyle(fontSize: 11, color: context.tokens.faint)),
          ],
          if (_imageError != null) ...[
            const SizedBox(height: 7),
            Text(_imageError!, key: const Key('wizard_image_error'),
                style: TextStyle(fontSize: 12, color: context.tokens.danger)),
          ],
          const SizedBox(height: 18),
          StyledDropdown(
            key: const Key('wizard_template'),
            value: _selectedTemplateKey.isEmpty ? null : _selectedTemplateKey,
            options: [for (final item in _templates) _keyOf(item)],
            labelOf: (key) {
              for (final item in _templates) {
                if (_keyOf(item) == key) return '${item.name} · v${item.version}';
              }
              return key;
            },
            showValue: template != null,
            decoration: const InputDecoration(labelText: '文本模板'),
            onChanged: (value) {
              if (value != null) setState(() => _selectedTemplateKey = value);
            },
          ),
          if (_templates.isEmpty)
            Padding(
              padding: const EdgeInsets.only(top: 8),
              child: Text('本地配置没有可用模板，无法创建任务',
                  style: TextStyle(fontSize: 12, color: context.tokens.danger)),
            ),
          if (template != null) ...[
            const SizedBox(height: 10),
            Container(
              key: const Key('wizard_template_details'),
              width: double.infinity,
              padding: const EdgeInsets.all(13),
              decoration: BoxDecoration(
                color: context.tokens.bg,
                border: Border.all(color: context.tokens.border),
                borderRadius: BorderRadius.circular(10),
              ),
              child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
                Text('${template.name} · ${template.id} · v${template.version}',
                    style: TextStyle(fontSize: 12.5, fontWeight: FontWeight.w700, color: context.tokens.ink)),
                const SizedBox(height: 10),
                _templateText('画面需求', template.visualRequirement),
                const SizedBox(height: 9),
                _templateText('运镜需求（原文保留）', template.cameraRequirement),
                const SizedBox(height: 9),
                _templateText('人物台词', template.dialogueText),
              ]),
            ),
          ],
          const SizedBox(height: 18),
          LayoutBuilder(builder: (context, constraints) {
            final width = constraints.maxWidth >= 540
                ? (constraints.maxWidth - 24) / 3
                : constraints.maxWidth;
            return Wrap(spacing: 12, runSpacing: 12, children: [
              SizedBox(
                width: width,
                child: StyledDropdown(
                  key: const Key('wizard_resolution'),
                  value: _resolution,
                  options: generationResolutions,
                  decoration: const InputDecoration(labelText: '分辨率'),
                  onChanged: (value) {
                    if (value != null) setState(() => _resolution = value);
                  },
                ),
              ),
              SizedBox(
                width: width,
                child: StyledDropdown(
                  key: const Key('wizard_ratio'),
                  value: _ratio,
                  options: generationRatios,
                  decoration: const InputDecoration(labelText: '画面比例'),
                  onChanged: (value) {
                    if (value != null) setState(() => _ratio = value);
                  },
                ),
              ),
              SizedBox(
                width: width,
                child: TextFormField(
                  key: const Key('wizard_duration_seconds'),
                  controller: _duration,
                  keyboardType: TextInputType.number,
                  inputFormatters: [FilteringTextInputFormatter.digitsOnly],
                  validator: _validateDuration,
                  decoration: const InputDecoration(labelText: '时长（秒）', hintText: '4～15'),
                ),
              ),
            ]);
          }),
        ],
      ),
    );
  }

  Widget _buildConfirm() {
    final fake = state.config.fake;
    final template = _selectedTemplate!;
    return ListView(children: [
      Text('确认离线 fake 任务快照',
          style: TextStyle(fontSize: 15, fontWeight: FontWeight.w700, color: context.tokens.ink)),
      const SizedBox(height: 6),
      Text('模板由本地配置按 ID/版本解析并冻结；fake 只演示状态与失败，不连接真实 Provider，不计真实链验收。',
          style: TextStyle(fontSize: 12, color: context.tokens.dim)),
      const SizedBox(height: 16),
      _summaryRow('任务', _name.text.trim()),
      _summaryRow('本地截图', _imagePath),
      _summaryRow('模板', '${template.name} · ${template.id} · v${template.version}'),
      _summaryRow('提交模式', fake.submitMode),
      _summaryRow('图片/正脸注入', fake.imageError),
      _summaryRow('文本微调注入', fake.refineError),
      _summaryRow('视频错误注入', 'submit=${fake.submitError} · status=${fake.statusError} · final=${fake.finalError}'),
      _summaryRow('取消行为', fake.cancelMode),
      _summaryRow('输出规格', '$_resolution · $_ratio · ${_duration.text.trim()} 秒 · video'),
      const SizedBox(height: 12),
      SwitchListTile(
        key: const Key('wizard_run_now'),
        contentPadding: EdgeInsets.zero,
        title: const Text('创建后立即运行'),
        subtitle: const Text('关闭则保存为 queued，可在任务页手动运行；重启中的任务进入人工核对。'),
        value: _runNow,
        onChanged: (value) => setState(() => _runNow = value),
      ),
    ]);
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final screen = MediaQuery.sizeOf(context);
    final width = (screen.width - 80).clamp(320.0, 680.0).toDouble();
    final height = (screen.height - 160).clamp(320.0, 650.0).toDouble();
    return AlertDialog(
      backgroundColor: t.surface,
      title: Text(_step == 0 ? '创建离线正脸视频任务 · 1/2' : '确认 fake 场景 · 2/2'),
      content: SizedBox(
        width: width,
        height: height,
        child: Column(children: [
          Expanded(child: _step == 0 ? _buildInput() : _buildConfirm()),
          if (_error != null) ...[
            const SizedBox(height: 8),
            Align(
              alignment: Alignment.centerLeft,
              child: Text(_error!, key: const Key('wizard_error'),
                  style: TextStyle(fontSize: 12, color: t.danger)),
            ),
          ],
        ]),
      ),
      actionsAlignment: MainAxisAlignment.spaceBetween,
      actions: [
        TextButton(
          onPressed: _creating ? null : () => Navigator.of(context).pop(),
          child: const Text('取消'),
        ),
        Row(mainAxisSize: MainAxisSize.min, children: [
          if (_step == 1)
            OutlinedButton(
              onPressed: _creating ? null : () => setState(() => _step = 0),
              child: const Text('上一步'),
            ),
          const SizedBox(width: 8),
          if (_step == 0)
            FilledButton(
              key: const Key('wizard_next'),
              onPressed: _next,
              child: const Text('确认场景'),
            )
          else
            FilledButton.icon(
              key: const Key('create_v3_job'),
              onPressed: _creating ? null : _create,
              icon: const Icon(Icons.play_arrow, size: 17),
              label: Text(_runNow ? '创建并运行' : '创建 queued 任务'),
            ),
        ]),
      ],
    );
  }
}
