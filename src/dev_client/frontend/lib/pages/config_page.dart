import 'package:flutter/material.dart';

import '../app_state.dart';
import '../models.dart';
import '../responsive.dart';
import '../theme.dart';

class ConfigPage extends StatefulWidget {
  final AppState state;
  const ConfigPage({super.key, required this.state});

  @override
  State<ConfigPage> createState() => _ConfigPageState();
}

class _ConfigPageState extends State<ConfigPage> {
  final _form = GlobalKey<FormState>();
  final Map<String, TextEditingController> _controllers = {};
  late FakePolicy _fake;

  static const _numericFields = {
    'pending_polls': 'pending 状态轮询次数',
    'width': '输出宽度',
    'height': '输出高度',
    'fps': '输出 FPS',
    'poll_interval_ms': '轮询间隔 (ms)',
    'max_polls': '最大轮询次数',
    'max_artifact_bytes': 'Artifact 最大字节数',
    'max_materials': '最大材料数',
    'max_source_duration_ms': '源材料最大时长 (ms)',
    'max_plan_segments': '最大 Plan 段数',
    'max_output_duration_ms': '输出最大时长 (ms)',
    'max_width': '最大输出宽度',
    'max_height': '最大输出高度',
    'max_fps': '最大输出 FPS',
  };

  @override
  void initState() {
    super.initState();
    final config = widget.state.config;
    _fake = config.fake;
    final values = <String, int>{
      'pending_polls': config.fake.pendingPolls,
      'width': config.generation.width,
      'height': config.generation.height,
      'fps': config.generation.fps,
      'poll_interval_ms': config.render.pollIntervalMS,
      'max_polls': config.render.maxPolls,
      'max_artifact_bytes': config.render.maxArtifactBytes,
      'max_materials': config.render.maxMaterials,
      'max_source_duration_ms': config.render.maxSourceDurationMS,
      'max_plan_segments': config.render.maxPlanSegments,
      'max_output_duration_ms': config.render.maxOutputDurationMS,
      'max_width': config.render.maxWidth,
      'max_height': config.render.maxHeight,
      'max_fps': config.render.maxFPS,
    };
    values.forEach((key, value) {
      _controllers[key] = TextEditingController(text: '$value');
    });
    _controllers['default_prompt'] = TextEditingController(text: config.generation.defaultPrompt);
  }

  @override
  void dispose() {
    for (final controller in _controllers.values) {
      controller.dispose();
    }
    super.dispose();
  }

  int _number(String key) => int.parse(_controllers[key]!.text.trim());

  V3Config _currentConfig() => V3Config(
    contractVersion: 1,
    fake: _fake.copyWith(pendingPolls: _number('pending_polls')),
    generation: GenerationConfig(
      defaultPrompt: _controllers['default_prompt']!.text,
      width: _number('width'),
      height: _number('height'),
      fps: _number('fps'),
    ),
    render: RenderConfig(
      pollIntervalMS: _number('poll_interval_ms'),
      maxPolls: _number('max_polls'),
      maxArtifactBytes: _number('max_artifact_bytes'),
      maxMaterials: _number('max_materials'),
      maxSourceDurationMS: _number('max_source_duration_ms'),
      maxPlanSegments: _number('max_plan_segments'),
      maxOutputDurationMS: _number('max_output_duration_ms'),
      maxWidth: _number('max_width'),
      maxHeight: _number('max_height'),
      maxFPS: _number('max_fps'),
    ),
  );

  Future<void> _save() async {
    if (!_form.currentState!.validate()) return;
    try {
      await widget.state.saveConfig(_currentConfig());
      if (!mounted) return;
      ScaffoldMessenger.of(context).showSnackBar(
        const SnackBar(content: Text('V3 本地配置已严格校验并保存；旧任务仍使用原快照')),
      );
    } catch (_) {}
  }

  String? _validateNumber(String? value, {bool allowZero = false}) {
    final parsed = int.tryParse(value?.trim() ?? '');
    if (parsed == null || (allowZero ? parsed < 0 : parsed <= 0)) {
      return allowZero ? '请输入大于或等于 0 的整数' : '请输入正整数';
    }
    return null;
  }

  Widget _numberField(String key, {bool allowZero = false}) => TextFormField(
    key: Key('config_$key'),
    controller: _controllers[key],
    keyboardType: TextInputType.number,
    decoration: InputDecoration(labelText: _numericFields[key]),
    validator: (value) => _validateNumber(value, allowZero: allowZero),
  );

  Widget _dropdown(
    String key,
    String label,
    String value,
    Map<String, String> options,
  ) => DropdownButtonFormField<String>(
    key: Key('config_$key'),
    initialValue: value,
    decoration: InputDecoration(labelText: label),
    items: options.entries
        .map((entry) => DropdownMenuItem(value: entry.key, child: Text(entry.value)))
        .toList(),
    onChanged: (selected) {
      if (selected == null) return;
      setState(() {
        _fake = switch (key) {
          'submit_mode' => _fake.copyWith(submitMode: selected),
          'artifact_kind' => _fake.copyWith(artifactKind: selected),
          'submit_error' => _fake.copyWith(submitError: selected),
          'status_error' => _fake.copyWith(statusError: selected),
          'final_error' => _fake.copyWith(finalError: selected),
          'cancel_mode' => _fake.copyWith(cancelMode: selected),
          _ => _fake,
        };
      });
    },
  );

  Widget _section(String title, String subtitle, List<Widget> fields) => Card(
    child: Padding(
      padding: const EdgeInsets.all(20),
      child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        Text(title, style: TextStyle(fontSize: 15, fontWeight: FontWeight.w700, color: context.tokens.ink)),
        const SizedBox(height: 4),
        Text(subtitle, style: TextStyle(fontSize: 12, color: context.tokens.dim)),
        const SizedBox(height: 18),
        LayoutBuilder(builder: (context, constraints) {
          final columns = constraints.maxWidth >= 760 ? 2 : 1;
          final width = (constraints.maxWidth - (columns - 1) * 24) / columns;
          return Wrap(
            spacing: 24,
            runSpacing: 16,
            children: fields.map((field) => SizedBox(width: width, child: field)).toList(),
          );
        }),
      ]),
    ),
  );

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Form(
      key: _form,
      child: CenteredContent(
        child: ListView(
          padding: const EdgeInsets.all(24),
          children: [
            Row(children: [
              Expanded(
                child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
                  Text('离线 V3 实验配置',
                      style: TextStyle(fontSize: 22, fontWeight: FontWeight.w700, color: t.ink)),
                  const SizedBox(height: 4),
                  Text('仅本地 fake 政策、通用生成参数与受控渲染限制。创建任务时保存不可变快照。',
                      style: TextStyle(fontSize: 12.5, color: t.dim)),
                ]),
              ),
              FilledButton.icon(
                key: const Key('save_v3_config'),
                onPressed: widget.state.busy ? null : _save,
                icon: const Icon(Icons.save_outlined, size: 18),
                label: const Text('保存完整配置'),
              ),
            ]),
            const SizedBox(height: 18),
            _section('fake 场景', 'immediate/pending 与 video/slice_plan 可自由组合；失败和取消均来自本地注入。', [
              _dropdown('submit_mode', '提交模式', _fake.submitMode, const {
                'immediate': 'immediate · Submit 直接返回 Artifact',
                'pending': 'pending · Status 有界轮询',
              }),
              _dropdown('artifact_kind', 'Artifact 类型', _fake.artifactKind, const {
                'video': 'video · 校验后直接交付',
                'slice_plan': 'slice_plan · 白名单校验后受控渲染',
              }),
              _numberField('pending_polls', allowZero: true),
              _dropdown('submit_error', '提交错误注入', _fake.submitError, const {
                'none': 'none · 正常提交',
                'failure': 'failure · 明确未接受',
                'unknown': 'unknown · 结果未知 / needs_review',
              }),
              _dropdown('status_error', 'Status 错误注入', _fake.statusError, const {
                'none': 'none · 不注入',
                'failure': 'failure · 非临时失败',
                'temporary': 'temporary · 上限内恢复',
              }),
              _dropdown('final_error', '异步最终错误', _fake.finalError, const {
                'none': 'none · 正常完成',
                'failure': 'failure · 异步失败',
                'temporary': 'temporary · 终态错误仍不重试',
              }),
              _dropdown('cancel_mode', '取消行为', _fake.cancelMode, const {
                'supported': 'supported · 确认取消',
                'unsupported': 'unsupported · 不支持并继续',
                'error': 'error · 取消错误并继续',
              }),
            ]),
            const SizedBox(height: 16),
            _section('通用生成参数', '这些参数进入 fake 提交输入和 SlicePlan 输出声明，不包含任何上游连接信息。', [
              TextFormField(
                key: const Key('config_default_prompt'),
                controller: _controllers['default_prompt'],
                decoration: const InputDecoration(labelText: '默认 prompt'),
                maxLength: 4096,
              ),
              _numberField('width'),
              _numberField('height'),
              _numberField('fps'),
            ]),
            const SizedBox(height: 16),
            _section('有界轮询与本地渲染限制', 'Artifact 限量读取；Plan 只接受 trim/copy 和 mp4，实际时长由本地 ffprobe 测量。', [
              _numberField('poll_interval_ms'),
              _numberField('max_polls'),
              _numberField('max_artifact_bytes'),
              _numberField('max_materials'),
              _numberField('max_source_duration_ms'),
              _numberField('max_plan_segments'),
              _numberField('max_output_duration_ms'),
              _numberField('max_width'),
              _numberField('max_height'),
              _numberField('max_fps'),
            ]),
            const SizedBox(height: 16),
            Card(
              child: ListTile(
                leading: Icon(widget.state.tools.ready ? Icons.check_circle : Icons.info_outline,
                    color: widget.state.tools.ready ? t.success : t.warn),
                title: Text(widget.state.tools.ready ? '受控本地 ffmpeg/ffprobe 已发现' : '本地工具不可用'),
                subtitle: Text('${widget.state.tools.message}\n只检查显式注入、程序 bin 或 PATH；绝不自动下载。'),
                trailing: IconButton(
                  tooltip: '重新读取状态',
                  onPressed: () => widget.state.refreshTools().catchError((_) {}),
                  icon: const Icon(Icons.refresh),
                ),
              ),
            ),
            if (widget.state.lastError != null) ...[
              const SizedBox(height: 12),
              Text(widget.state.lastError!, style: TextStyle(color: t.danger)),
            ],
          ],
        ),
      ),
    );
  }
}
