import 'package:flutter/material.dart';

import '../app_state.dart';
import '../models.dart';
import '../responsive.dart';
import '../theme.dart';
import '../widgets/styled_dropdown.dart';
import '../widgets/task_wizard_dialog.dart' show generationRatios, generationResolutions;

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
  late String _resolution;
  late String _ratio;

  static const _numericFields = {
    'pending_polls': 'pending 状态轮询次数',
    'duration_seconds': '默认输出时长（秒）',
    'poll_interval_ms': '轮询间隔 (ms)',
    'max_polls': '最大轮询次数',
    'max_image_bytes': '截图最大字节数',
    'max_artifact_bytes': 'video Artifact 最大字节数',
  };

  @override
  void initState() {
    super.initState();
    final config = widget.state.config;
    _fake = config.fake;
    _resolution = config.generation.resolution;
    _ratio = config.generation.ratio;
    final values = <String, int>{
      'pending_polls': config.fake.pendingPolls,
      'duration_seconds': config.generation.durationSeconds,
      'poll_interval_ms': config.render.pollIntervalMS,
      'max_polls': config.render.maxPolls,
      'max_image_bytes': config.render.maxImageBytes,
      'max_artifact_bytes': config.render.maxArtifactBytes,
    };
    values.forEach((key, value) {
      _controllers[key] = TextEditingController(text: '$value');
    });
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
    contractVersion: 2,
    fake: _fake.copyWith(pendingPolls: _number('pending_polls')),
    templates: widget.state.config.templates,
    generation: GenerationConfig(
      resolution: _resolution,
      durationSeconds: _number('duration_seconds'),
      ratio: _ratio,
    ),
    render: RenderConfig(
      pollIntervalMS: _number('poll_interval_ms'),
      maxPolls: _number('max_polls'),
      maxImageBytes: _number('max_image_bytes'),
      maxArtifactBytes: _number('max_artifact_bytes'),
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
  ) => StyledDropdown(
    key: Key('config_$key'),
    value: value,
    options: options.keys.toList(),
    labelOf: (option) => options[option] ?? option,
    decoration: InputDecoration(labelText: label),
    onChanged: (selected) {
      if (selected == null) return;
      setState(() {
        _fake = switch (key) {
          'submit_mode' => _fake.copyWith(submitMode: selected),
          'image_error' => _fake.copyWith(imageError: selected),
          'refine_error' => _fake.copyWith(refineError: selected),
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
                  Text('仅本地模板、输出规格和 fake 故障政策。创建任务时保存不可变快照，不包含任何上游秘密。',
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
            _section('fake 场景与故障矩阵', '固定交付 video；可分别演示图片/正脸、DeepSeek 文本微调、MiniMax 提交轮询与取消结果。', [
              _dropdown('submit_mode', '提交模式', _fake.submitMode, const {
                'immediate': 'immediate · Submit 直接返回 video',
                'pending': 'pending · Status 有界轮询',
              }),
              _numberField('pending_polls', allowZero: true),
              _dropdown('image_error', '图片/正脸错误注入', _fake.imageError, const {
                'none': 'none · 本地图片与正脸校验通过',
                'failure': 'failure · 正脸校验失败并短路',
              }),
              _dropdown('refine_error', '文本微调错误注入', _fake.refineError, const {
                'none': 'none · fake 改写画面与台词',
                'failure': 'failure · 微调失败，不创建视频任务',
              }),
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
            _section('默认视频输出', '只生成 4～15 秒 video；截图和微调后的三段指令进入同一个离线 fake Provider。', [
              StyledDropdown(
                key: const Key('config_resolution'),
                value: _resolution,
                options: generationResolutions,
                decoration: const InputDecoration(labelText: '分辨率'),
                onChanged: (value) {
                  if (value != null) setState(() => _resolution = value);
                },
              ),
              StyledDropdown(
                key: const Key('config_ratio'),
                value: _ratio,
                options: generationRatios,
                decoration: const InputDecoration(labelText: '画面比例'),
                onChanged: (value) {
                  if (value != null) setState(() => _ratio = value);
                },
              ),
              _numberField('duration_seconds'),
            ]),
            const SizedBox(height: 16),
            _section('本地读取与有界轮询限制', '图片和 Artifact 均限量读取并核对 SHA-256；不调用 SlicePlan、ffmpeg 或 V2 出片链。', [
              _numberField('poll_interval_ms'),
              _numberField('max_polls'),
              _numberField('max_image_bytes'),
              _numberField('max_artifact_bytes'),
            ]),
            const SizedBox(height: 16),
            Card(
              child: Padding(
                padding: const EdgeInsets.all(20),
                child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
                  Text('本地文本模板 (${widget.state.config.templates.length})',
                      style: TextStyle(fontSize: 15, fontWeight: FontWeight.w700, color: t.ink)),
                  const SizedBox(height: 4),
                  Text('模板在此只读展示并随配置原样保存；任务创建时按 ID/版本冻结权威快照。',
                      style: TextStyle(fontSize: 12, color: t.dim)),
                  const SizedBox(height: 10),
                  for (final template in widget.state.config.templates)
                    ListTile(
                      dense: true,
                      contentPadding: EdgeInsets.zero,
                      leading: const Icon(Icons.description_outlined),
                      title: Text(template.name),
                      subtitle: Text('${template.id} · v${template.version}'),
                    ),
                ]),
              ),
            ),
            const SizedBox(height: 16),
            Card(
              child: ListTile(
                leading: Icon(Icons.offline_bolt, color: t.success),
                title: const Text('严格离线开发版边界'),
                subtitle: const Text('不连接 billing、generation、DeepSeek 或 MiniMax；无 URL、ARN、Key，也不自动下载工具。'),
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
