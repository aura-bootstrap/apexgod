import 'package:file_selector/file_selector.dart';
import 'package:flutter/material.dart';

import '../app_state.dart';
import '../models.dart';
import '../theme.dart';

Future<V3Job?> showTaskWizard(BuildContext context, AppState state) {
  return showDialog<V3Job>(
    context: context,
    barrierDismissible: false,
    builder: (_) => TaskWizardDialog(state: state),
  );
}

class TaskWizardDialog extends StatefulWidget {
  final AppState state;
  final List<LocalMaterial>? initialMaterials;
  const TaskWizardDialog({super.key, required this.state, this.initialMaterials});

  @override
  State<TaskWizardDialog> createState() => _TaskWizardDialogState();
}

class _TaskWizardDialogState extends State<TaskWizardDialog> {
  final _form = GlobalKey<FormState>();
  late final TextEditingController _name;
  late final TextEditingController _prompt;
  late List<LocalMaterial> _materials;
  int _step = 0;
  bool _runNow = true;
  bool _creating = false;
  String? _error;

  AppState get state => widget.state;

  @override
  void initState() {
    super.initState();
    _name = TextEditingController(text: '离线 V3 实验');
    _prompt = TextEditingController(text: state.config.generation.defaultPrompt);
    _materials = [...?widget.initialMaterials];
  }

  @override
  void dispose() {
    _name.dispose();
    _prompt.dispose();
    super.dispose();
  }

  Future<void> _pickMaterials() async {
    try {
      final files = await openFiles(acceptedTypeGroups: const [
        XTypeGroup(label: '本地视频材料', extensions: ['mp4', 'mov', 'mkv', 'webm', 'm4v']),
      ]);
      if (files.isEmpty || !mounted) return;
      final next = [..._materials];
      for (final file in files) {
        if (next.any((material) => material.path == file.path)) continue;
        if (next.length >= state.config.render.maxMaterials) break;
        next.add(LocalMaterial(
          id: 'material_${next.length + 1}',
          name: file.name,
          path: file.path,
          size: await file.length(),
        ));
      }
      if (mounted) setState(() => _materials = next);
    } catch (error) {
      if (mounted) setState(() => _error = '材料选择失败: $error');
    }
  }

  void _next() {
    if (!_form.currentState!.validate()) return;
    if (state.config.fake.artifactKind == 'slice_plan' && _materials.isEmpty) {
      setState(() => _error = 'slice_plan 至少需要一个本地材料；不会接受 Plan 提供的任意路径');
      return;
    }
    setState(() {
      _error = null;
      _step = 1;
    });
  }

  Future<void> _create() async {
    setState(() {
      _creating = true;
      _error = null;
    });
    try {
      final job = await state.createJob(
        name: _name.text.trim(),
        prompt: _prompt.text,
        materials: _materials,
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

  Widget _buildInput() => Form(
    key: _form,
    child: ListView(children: [
      TextFormField(
        key: const Key('wizard_task_name'),
        controller: _name,
        maxLength: 256,
        decoration: const InputDecoration(labelText: '任务名称'),
        validator: (value) => value == null || value.trim().isEmpty ? '请输入任务名称' : null,
      ),
      const SizedBox(height: 12),
      TextFormField(
        key: const Key('wizard_prompt'),
        controller: _prompt,
        minLines: 3,
        maxLines: 5,
        maxLength: 4096,
        decoration: const InputDecoration(
          labelText: '生成 prompt',
          helperText: 'prompt 会进入 fake Submit；本地材料路径不会进入 generation input 或 SlicePlan。',
        ),
        validator: (value) => value == null || value.isEmpty ? 'prompt 不能为空' : null,
      ),
      const SizedBox(height: 16),
      Row(children: [
        Expanded(
          child: Text('本地材料 (${_materials.length}/${state.config.render.maxMaterials})',
              style: TextStyle(fontSize: 13, fontWeight: FontWeight.w700, color: context.tokens.ink)),
        ),
        OutlinedButton.icon(
          key: const Key('wizard_add_materials'),
          onPressed: _pickMaterials,
          icon: const Icon(Icons.video_file_outlined, size: 17),
          label: const Text('选择本地视频'),
        ),
      ]),
      const SizedBox(height: 8),
      if (_materials.isEmpty)
        Container(
          padding: const EdgeInsets.all(14),
          decoration: BoxDecoration(
            color: context.tokens.bg,
            border: Border.all(color: context.tokens.border),
            borderRadius: BorderRadius.circular(8),
          ),
          child: Text(
            state.config.fake.artifactKind == 'slice_plan'
                ? 'slice_plan 必须选择材料；真实时长只由受控 ffprobe 测量。'
                : 'video 可直接交付 fake 字节，不选择材料也能验证完整 Artifact 链路。',
            style: TextStyle(fontSize: 12, color: context.tokens.dim),
          ),
        )
      else
        for (var index = 0; index < _materials.length; index++)
          ListTile(
            dense: true,
            contentPadding: EdgeInsets.zero,
            leading: const Icon(Icons.movie_outlined),
            title: Text(_materials[index].name),
            subtitle: Text(_materials[index].path, overflow: TextOverflow.ellipsis),
            trailing: IconButton(
              tooltip: '移除材料',
              onPressed: () => setState(() => _materials.removeAt(index)),
              icon: const Icon(Icons.close, size: 18),
            ),
          ),
    ]),
  );

  Widget _buildConfirm() {
    final fake = state.config.fake;
    return ListView(children: [
      Text('确认不可变任务快照', style: TextStyle(fontSize: 15, fontWeight: FontWeight.w700, color: context.tokens.ink)),
      const SizedBox(height: 6),
      Text('创建后修改配置不会影响此任务。Submit/Status/Cancel 使用同一个 fake Provider 实例。',
          style: TextStyle(fontSize: 12, color: context.tokens.dim)),
      const SizedBox(height: 16),
      _summaryRow('任务', _name.text.trim()),
      _summaryRow('提交模式', fake.submitMode),
      _summaryRow('Artifact', fake.artifactKind),
      _summaryRow('pending 次数', fake.submitMode == 'pending' ? '${fake.pendingPolls}' : 'immediate 不使用 Status pending'),
      _summaryRow('错误注入', 'submit=${fake.submitError} · status=${fake.statusError} · final=${fake.finalError}'),
      _summaryRow('取消行为', fake.cancelMode),
      _summaryRow('本地材料', '${_materials.length} 个'),
      _summaryRow('输出规格', '${state.config.generation.width}×${state.config.generation.height} @ ${state.config.generation.fps}fps'),
      const SizedBox(height: 12),
      if (fake.artifactKind == 'slice_plan' && !state.tools.ready)
        Container(
          padding: const EdgeInsets.all(12),
          decoration: BoxDecoration(color: context.tokens.dangerSoft, borderRadius: BorderRadius.circular(8)),
          child: Text('本地 ffmpeg/ffprobe 不可用；可以创建任务验证错误，但不会下载工具或成功渲染。',
              style: TextStyle(fontSize: 12, color: context.tokens.danger)),
        ),
      SwitchListTile(
        key: const Key('wizard_run_now'),
        contentPadding: EdgeInsets.zero,
        title: const Text('创建后立即提交'),
        subtitle: const Text('关闭则保存为 queued，可在任务页手动运行；没有断点续跑语义。'),
        value: _runNow,
        onChanged: (value) => setState(() => _runNow = value),
      ),
    ]);
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return AlertDialog(
      backgroundColor: t.surface,
      title: Text(_step == 0 ? '创建 V3 fake 任务 · 1/2' : '确认 fake 场景 · 2/2'),
      content: SizedBox(
        width: 620,
        height: 500,
        child: Column(children: [
          Expanded(child: _step == 0 ? _buildInput() : _buildConfirm()),
          if (_error != null) ...[
            const SizedBox(height: 8),
            Align(
              alignment: Alignment.centerLeft,
              child: Text(
                _error!,
                key: const Key('wizard_error'),
                style: TextStyle(fontSize: 12, color: t.danger),
              ),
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
              label: Text(_runNow ? '创建并提交' : '创建 queued 任务'),
            ),
        ]),
      ],
    );
  }
}
