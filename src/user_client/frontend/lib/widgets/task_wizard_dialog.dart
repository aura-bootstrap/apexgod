import 'package:file_selector/file_selector.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../app_state.dart';
import '../models.dart';
import '../theme.dart';
import 'param_field.dart';

const generationResolutions = <String>['768P', '2K'];
const generationRatios = <String>['21:9', '16:9', '4:3', '1:1', '3:4', '9:16'];

/// 文生视频创建表单的结果，直接对应 V3 通用 input 与本地交付目录。
class TaskWizardResult {
  final String name;
  final String prompt;
  final String resolution;
  final int durationSeconds;
  final String ratio;
  final String outputDir;
  final bool runNow;

  const TaskWizardResult({
    required this.name,
    required this.prompt,
    required this.resolution,
    required this.durationSeconds,
    required this.ratio,
    required this.outputDir,
    required this.runNow,
  });
}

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
  final _formKey = GlobalKey<FormState>();
  final _name = TextEditingController();
  final _prompt = TextEditingController();
  final _duration = TextEditingController(text: '8');
  final _outputDir = TextEditingController();
  String _resolution = generationResolutions.first;
  String _ratio = '16:9';

  int get _promptLength => _prompt.text.trim().runes.length;

  @override
  void dispose() {
    _name.dispose();
    _prompt.dispose();
    _duration.dispose();
    _outputDir.dispose();
    super.dispose();
  }

  String? _validatePrompt(String? value) {
    final length = (value ?? '').trim().runes.length;
    if (length < 1) return '请输入视频描述（1～7000 字符）';
    if (length > 7000) return '视频描述不能超过 7000 字符';
    return null;
  }

  String? _validateDuration(String? value) {
    final seconds = int.tryParse((value ?? '').trim());
    if (seconds == null || seconds < 4 || seconds > 15) {
      return '时长必须是 4～15 秒的整数';
    }
    return null;
  }

  void _finish(bool runNow) {
    if (!(_formKey.currentState?.validate() ?? false)) return;
    Navigator.of(context).pop(TaskWizardResult(
      name: _name.text.trim(),
      prompt: _prompt.text.trim(),
      resolution: _resolution,
      durationSeconds: int.parse(_duration.text.trim()),
      ratio: _ratio,
      outputDir: _outputDir.text.trim(),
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
    final placeholder = getPath(widget.state.config, 'client.ui.prompt_placeholder');
    return AlertDialog(
      backgroundColor: t.surface,
      title: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        Text('创建文生视频任务',
            style: TextStyle(
                fontSize: 17, fontWeight: FontWeight.w700, color: t.ink)),
        const SizedBox(height: 5),
        Text('描述画面并选择官方支持的生成规格；产物将下载到本地输出目录。',
            style: TextStyle(fontSize: 12, color: t.dim)),
      ]),
      content: SizedBox(
        width: 600,
        height: 400,
        child: Form(
          key: _formKey,
          child: SingleChildScrollView(
            child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
              TextFormField(
                key: const ValueKey('task-name'),
                controller: _name,
                style: TextStyle(fontSize: 13, color: t.ink),
                decoration: const InputDecoration(
                  labelText: '任务名称（可选）',
                  hintText: '留空由引擎使用默认名称',
                ),
              ),
              const SizedBox(height: 14),
              TextFormField(
                key: const ValueKey('generation-prompt'),
                controller: _prompt,
                minLines: 4,
                maxLines: 7,
                validator: _validatePrompt,
                onChanged: (_) => setState(() {}),
                style: TextStyle(fontSize: 13, color: t.ink),
                decoration: InputDecoration(
                  labelText: '视频描述',
                  hintText: placeholder is String && placeholder.isNotEmpty
                      ? placeholder
                      : '例如：清晨的海边，镜头缓慢推近一艘白色帆船',
                  alignLabelWithHint: true,
                  helperText: '1～7000 字符（按 Unicode 字符计数）',
                ),
              ),
              Align(
                alignment: Alignment.centerRight,
                child: Text('$_promptLength / 7000',
                    style: TextStyle(
                        fontSize: 11.5,
                        color: _promptLength > 7000 ? t.danger : t.faint)),
              ),
              const SizedBox(height: 8),
              Row(crossAxisAlignment: CrossAxisAlignment.start, children: [
                Expanded(
                  child: StyledDropdown(
                    key: const ValueKey('resolution-dropdown'),
                    value: _resolution,
                    options: generationResolutions,
                    decoration: const InputDecoration(labelText: '分辨率'),
                    onChanged: (value) {
                      if (value != null) setState(() => _resolution = value);
                    },
                  ),
                ),
                const SizedBox(width: 12),
                Expanded(
                  child: StyledDropdown(
                    key: const ValueKey('ratio-dropdown'),
                    value: _ratio,
                    options: generationRatios,
                    decoration: const InputDecoration(labelText: '画面比例'),
                    onChanged: (value) {
                      if (value != null) setState(() => _ratio = value);
                    },
                  ),
                ),
                const SizedBox(width: 12),
                Expanded(
                  child: TextFormField(
                    key: const ValueKey('duration-seconds'),
                    controller: _duration,
                    keyboardType: TextInputType.number,
                    inputFormatters: [FilteringTextInputFormatter.digitsOnly],
                    validator: _validateDuration,
                    style: TextStyle(fontSize: 13, color: t.ink),
                    decoration: const InputDecoration(
                      labelText: '时长（秒）',
                      hintText: '4～15',
                    ),
                  ),
                ),
              ]),
              const SizedBox(height: 16),
              Row(crossAxisAlignment: CrossAxisAlignment.start, children: [
                Expanded(
                  child: TextFormField(
                    key: const ValueKey('output-dir'),
                    controller: _outputDir,
                    validator: (value) => (value ?? '').trim().isEmpty
                        ? '请选择或输入本地产物输出目录'
                        : null,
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
            ]),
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
            onPressed: () => _finish(false),
            child: const Text('仅创建'),
          ),
          const SizedBox(width: 10),
          FilledButton.icon(
            onPressed: () => _finish(true),
            icon: const Icon(Icons.play_arrow, size: 17),
            label: const Text('创建并运行'),
          ),
        ]),
      ],
    );
  }
}
