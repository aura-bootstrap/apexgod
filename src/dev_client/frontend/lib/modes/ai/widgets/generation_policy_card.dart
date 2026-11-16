import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../../../theme.dart';
import '../../../widgets/top_toast.dart';
import '../engine_client.dart';
import 'styled_dropdown.dart';

const _policyResolutions = ['480p', '768P', '1080p', '2K'];
const _policyRatios = ['adaptive', '21:9', '16:9', '4:3', '1:1', '3:4', '9:16'];
const _policyOutputs = ['original', '720P', '1080P', '2K', '4K'];

/// 本地生成策略：LocalGenerationConfig 六键，交互逐条镜像管理版
/// v3_generation_config；编辑只改本地草稿，保存整包 PUT（空 api_key 保留原密钥）。
class GenerationPolicyCard extends StatefulWidget {
  final EngineClient client;
  const GenerationPolicyCard({super.key, required this.client});

  @override
  State<GenerationPolicyCard> createState() => _GenerationPolicyCardState();
}

class _GenerationPolicyCardState extends State<GenerationPolicyCard> {
  Map<String, dynamic> _config = {};
  bool _loading = false;
  bool _busy = false;
  bool _loaded = false;
  String _error = '';
  String _message = '';
  int _serial = 0;

  @override
  void initState() {
    super.initState();
    unawaited(_load());
  }

  @override
  void dispose() {
    _serial++;
    super.dispose();
  }

  Future<void> _load() async {
    final serial = ++_serial;
    setState(() {
      _loading = true;
      _error = '';
      _message = '';
    });
    try {
      final envelope = await widget.client.getGenerationConfig();
      if (!mounted || serial != _serial) return;
      final config = envelope['config'];
      if (config is! Map) {
        throw const FormatException('生成策略响应缺少 config');
      }
      setState(() {
        _config = config.cast<String, dynamic>();
        _loaded = true;
        _loading = false;
      });
    } catch (error) {
      if (!mounted || serial != _serial) return;
      setState(() {
        _loading = false;
        _error = '本地生成策略读取失败：$error';
      });
      _toast(_error, error: true);
    }
  }

  void _toast(String message, {bool error = false}) {
    if (!mounted) return;
    TopToast.show(context, message, error: error);
  }

  List<String> _strings(String key, List<String> fallback) {
    final raw = _config[key];
    if (raw is! List) return fallback;
    return [for (final item in raw) if (item is String) item];
  }

  List<String> get _resolutions => _strings('resolutions', _policyResolutions);
  List<String> get _ratios => _strings('allowed_ratios', _policyRatios);
  List<String> get _outputs =>
      _strings('allowed_output_resolutions', _policyOutputs);

  Map<String, dynamic> get _duration {
    final raw = _config['duration_seconds'];
    if (raw is Map) return Map<String, dynamic>.from(raw);
    return {'min': 4, 'max': 30, 'default': 8};
  }

  int _durationInt(String key, int fallback) {
    final raw = _duration[key];
    return raw is num ? raw.toInt() : fallback;
  }

  int _credit(String resolution) {
    final credits = _config['resolution_credits'];
    if (credits is Map) {
      final raw = credits[resolution];
      if (raw is num) return raw.toInt();
    }
    return resolution == '1080p' || resolution == '2K' ? 2 : 1;
  }

  String get _defaultOutput {
    final raw = _config['default_output_resolution'];
    return raw is String && raw.isNotEmpty ? raw : 'original';
  }

  void _addResolution() {
    final current = _resolutions;
    final resolution = _policyResolutions
        .where((item) => !current.contains(item))
        .firstOrNull;
    if (resolution == null) {
      _toast('四种分辨率均已添加，请先移除一行', error: true);
      return;
    }
    setState(() => _config['resolutions'] = [...current, resolution]);
  }

  void _changeResolution(String resolution, String? next) {
    if (next == null || next == resolution) return;
    setState(() => _config['resolutions'] = <String>[
          for (final item in _resolutions)
            if (item == resolution) next else item,
        ]);
  }

  void _removeResolution(String resolution) {
    final current = _resolutions;
    if (current.length == 1 && current.contains(resolution)) {
      _toast('至少保留一种生成分辨率', error: true);
      return;
    }
    setState(() => _config['resolutions'] = <String>[
          for (final item in current)
            if (item != resolution) item,
        ]);
  }

  void _setCredit(String resolution, int value) {
    final credits = _config['resolution_credits'];
    setState(() => _config['resolution_credits'] = {
          if (credits is Map) ...credits.cast<String, dynamic>(),
          resolution: value,
        });
  }

  void _setDuration(String field, int value) {
    setState(() => _config['duration_seconds'] = {
          ..._duration,
          field: value,
        });
  }

  void _toggleRatio(String ratio, bool selected) {
    final current = _ratios;
    if (!selected && current.length == 1 && current.contains(ratio)) {
      _toast('至少保留一种画面比例', error: true);
      return;
    }
    setState(() => _config['allowed_ratios'] = <String>[
          for (final item in _policyRatios)
            if (item == ratio ? selected : current.contains(item)) item,
        ]);
  }

  void _toggleOutput(String resolution, bool selected) {
    final current = _outputs;
    if (!selected && current.length == 1 && current.contains(resolution)) {
      _toast('至少保留一种成品分辨率', error: true);
      return;
    }
    final next = <String>[
      for (final item in _policyOutputs)
        if (item == resolution ? selected : current.contains(item)) item,
    ];
    setState(() {
      _config['allowed_output_resolutions'] = next;
      if (!next.contains(_defaultOutput)) {
        _config['default_output_resolution'] = next.first;
      }
    });
  }

  String _outputLabel(String resolution) => switch (resolution) {
        'original' => '原始（不转换）',
        _ => resolution,
      };

  Future<void> _save() async {
    if (_busy || !_loaded) return;
    setState(() {
      _busy = true;
      _error = '';
      _message = '';
    });
    try {
      final envelope = await widget.client.putGenerationConfig(_config);
      if (!mounted) return;
      final config = envelope['config'];
      setState(() {
        if (config is Map) _config = config.cast<String, dynamic>();
        _busy = false;
        _message =
            '本地生成策略已保存为 v${_config['version']}；模板校验与新建任务立即使用新范围，已创建任务沿用原快照。';
      });
    } catch (error) {
      if (!mounted) return;
      setState(() {
        _busy = false;
        _error = '本地生成策略保存失败：$error';
      });
      _toast(_error, error: true);
    }
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Card(
      key: const Key('generation-policy-card'),
      child: Padding(
        padding: const EdgeInsets.fromLTRB(18, 14, 20, 18),
        child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          Row(children: [
            Container(
              width: 34,
              height: 34,
              decoration: BoxDecoration(
                color: t.primarySoft,
                borderRadius: BorderRadius.circular(9),
              ),
              child: Icon(Icons.rule, size: 17, color: t.primaryInk),
            ),
            const SizedBox(width: 12),
            Expanded(
              child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(
                      '本地生成策略',
                      style: TextStyle(
                        fontSize: 15,
                        fontWeight: FontWeight.w700,
                        color: t.ink,
                      ),
                    ),
                    const SizedBox(height: 4),
                    Text(
                      '生成允许范围保存在本机 generation-config.json；保存后模板校验与新建任务立即使用新范围。',
                      style:
                          TextStyle(fontSize: 12, color: t.dim, height: 1.45),
                    ),
                  ]),
            ),
          ]),
          if (_loading) ...[
            const SizedBox(height: 12),
            const LinearProgressIndicator(minHeight: 2),
          ],
          if (_error.isNotEmpty) ...[
            const SizedBox(height: 12),
            Row(children: [
              Expanded(
                child: Text(
                  _error,
                  key: const Key('generation-policy-error'),
                  style: TextStyle(fontSize: 12, color: t.danger),
                ),
              ),
              TextButton(
                onPressed: _loading ? null : _load,
                child: const Text('重新读取'),
              ),
            ]),
          ],
          if (_loaded) ...[
            const SizedBox(height: 16),
            _blockTitle('生成分辨率'),
            Text(
              '${_resolutions.length} 种分辨率 · 按秒计费 · 创建任务时冻结单价',
              style: TextStyle(fontSize: 12, color: t.faint),
            ),
            const SizedBox(height: 10),
            for (final (index, resolution) in _resolutions.indexed)
              Padding(
                padding: const EdgeInsets.only(bottom: 12),
                child: Container(
                  key: Key('resolution-row-$resolution'),
                  padding: const EdgeInsets.all(12),
                  child: Row(
                    crossAxisAlignment: CrossAxisAlignment.center,
                    children: [
                      SizedBox(
                        width: 22,
                        child: Text(
                          '${index + 1}',
                          style: TextStyle(fontSize: 12, color: t.faint),
                        ),
                      ),
                      Expanded(
                        child: StyledDropdown(
                          key: Key('resolution-$resolution'),
                          value: resolution,
                          decoration:
                              const InputDecoration(labelText: '分辨率'),
                          labelOf: (value) => value.toUpperCase(),
                          options: [
                            resolution,
                            for (final item in _policyResolutions)
                              if (item != resolution &&
                                  !_resolutions.contains(item))
                                item,
                          ],
                          onChanged: (value) {
                            if (!_busy) _changeResolution(resolution, value);
                          },
                        ),
                      ),
                      const SizedBox(width: 16),
                      Expanded(
                        child: _PolicyIntField(
                          fieldKey: Key('credit-$resolution'),
                          label: 'credit/秒',
                          showLabel: false,
                          showErrorText: false,
                          value: _credit(resolution),
                          minimum: 1,
                          enabled: !_busy,
                          onChanged: (value) =>
                              _setCredit(resolution, value),
                        ),
                      ),
                      const SizedBox(width: 12),
                      OutlinedButton(
                        key: Key('remove-resolution-$resolution'),
                        onPressed:
                            _busy ? null : () => _removeResolution(resolution),
                        child: const Text('移除'),
                      ),
                    ],
                  ),
                ),
              ),
            Row(children: [
              TextButton.icon(
                key: const Key('add-resolution'),
                onPressed: _busy ? null : _addResolution,
                icon: const Icon(Icons.add, size: 18),
                label: const Text('添加分辨率'),
              ),
              const Spacer(),
              Text(
                '已添加 ${_resolutions.length}/${_policyResolutions.length} 种',
                style: TextStyle(fontSize: 12, color: t.faint),
              ),
            ]),
            const SizedBox(height: 8),
            Text(
              '任务费用 = 每秒 credit × 生成时长。同一分辨率不可重复，至少保留一种；credit 仅接受自然数。',
              style: TextStyle(fontSize: 12, color: t.dim),
            ),
            const SizedBox(height: 18),
            _blockTitle('时长'),
            Text(
              '新建任务仅可选择范围内时长，默认时长也必须落在范围内',
              style: TextStyle(fontSize: 12, color: t.faint),
            ),
            const SizedBox(height: 10),
            LayoutBuilder(builder: (context, constraints) {
              final minimum = _durationInt('min', 4);
              final maximum = _durationInt('max', 30);
              final defaultDuration = _durationInt('default', 8);
              final fields = [
                ('min', '最短时长（秒）', minimum, 4, defaultDuration),
                ('default', '默认时长（秒）', defaultDuration, minimum, maximum),
                ('max', '最长时长（秒）', maximum, defaultDuration, 30),
              ];
              final width = constraints.maxWidth >= 560
                  ? (constraints.maxWidth - 32) / 3
                  : 180.0;
              return Wrap(
                spacing: 16,
                runSpacing: 12,
                children: [
                  for (final field in fields)
                    SizedBox(
                      width: width,
                      child: _PolicyIntField(
                        fieldKey: Key('duration-${field.$1}'),
                        label: field.$2,
                        value: field.$3,
                        minimum: field.$4,
                        maximum: field.$5,
                        enabled: !_busy,
                        onChanged: (value) => _setDuration(field.$1, value),
                      ),
                    ),
                ],
              );
            }),
            const SizedBox(height: 18),
            _blockTitle('画面比例'),
            Text(
              '已开放 ${_ratios.length} 种比例 · 新建任务只能选择这里允许的比例',
              style: TextStyle(fontSize: 12, color: t.faint),
            ),
            const SizedBox(height: 10),
            Wrap(spacing: 8, runSpacing: 8, children: [
              for (final ratio in _policyRatios)
                _toggleTile(
                  key: Key('ratio-$ratio'),
                  label: ratio == 'adaptive' ? '自动' : ratio,
                  selected: _ratios.contains(ratio),
                  width: 136,
                  onChanged: _busy
                      ? null
                      : (value) => _toggleRatio(ratio, value ?? false),
                ),
            ]),
            const SizedBox(height: 18),
            _blockTitle('成品分辨率'),
            Text(
              '下载后由用户版本地转换 · 不进入上游请求 · 不改变 credit',
              style: TextStyle(fontSize: 12, color: t.faint),
            ),
            const SizedBox(height: 10),
            Wrap(spacing: 8, runSpacing: 8, children: [
              for (final resolution in _policyOutputs)
                _toggleTile(
                  key: Key('output-$resolution'),
                  label: _outputLabel(resolution),
                  selected: _outputs.contains(resolution),
                  width: 180,
                  onChanged: _busy
                      ? null
                      : (value) => _toggleOutput(resolution, value ?? false),
                ),
            ]),
            const SizedBox(height: 20),
            SizedBox(
              width: 280,
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Text(
                    '默认成品分辨率',
                    style: TextStyle(
                      fontSize: 13,
                      fontWeight: FontWeight.w600,
                      color: t.ink,
                    ),
                  ),
                  const SizedBox(height: 9),
                  StyledDropdown(
                    key: const Key('default-output-resolution'),
                    value: _defaultOutput,
                    options: _outputs,
                    labelOf: _outputLabel,
                    onChanged: (value) {
                      if (!_busy && value != null) {
                        setState(
                            () => _config['default_output_resolution'] = value);
                      }
                    },
                  ),
                ],
              ),
            ),
            const SizedBox(height: 8),
            Text(
              '已创建任务沿用原设置',
              style: TextStyle(fontSize: 12, color: t.faint),
            ),
          ],
          if (_message.isNotEmpty)
            Padding(
              padding: const EdgeInsets.only(top: 12),
              child: Text(
                _message,
                key: const Key('generation-policy-message'),
                style: TextStyle(fontSize: 12, color: t.success),
              ),
            ),
          const SizedBox(height: 14),
          Row(children: [
            const Spacer(),
            FilledButton.icon(
              key: const Key('save-generation-policy'),
              onPressed: _busy || _loading || !_loaded ? null : _save,
              icon: _busy
                  ? const SizedBox(
                      width: 16,
                      height: 16,
                      child: CircularProgressIndicator(strokeWidth: 2))
                  : const Icon(Icons.save_outlined, size: 17),
              label: Text(_busy ? '保存中…' : '保存生成策略'),
            ),
          ]),
        ]),
      ),
    );
  }

  Widget _blockTitle(String title) => Padding(
        padding: const EdgeInsets.only(bottom: 4),
        child: Text(
          title,
          style: TextStyle(
            fontSize: 13,
            fontWeight: FontWeight.w600,
            color: context.tokens.ink,
          ),
        ),
      );

  Widget _toggleTile({
    required Key key,
    required String label,
    required bool selected,
    required double width,
    required ValueChanged<bool?>? onChanged,
  }) {
    final t = context.tokens;
    return SizedBox(
      width: width,
      child: Material(
        color: selected ? t.primarySoft : t.surface,
        shape: RoundedRectangleBorder(
          side: BorderSide(color: selected ? t.primary : t.border),
          borderRadius: BorderRadius.circular(10),
        ),
        clipBehavior: Clip.antiAlias,
        child: CheckboxListTile(
          key: key,
          value: selected,
          onChanged: onChanged,
          title: Text(
            label,
            style: TextStyle(
              fontSize: 12.5,
              fontWeight: FontWeight.w600,
              color: selected ? t.primaryInk : t.dim,
            ),
          ),
          controlAffinity: ListTileControlAffinity.leading,
          contentPadding: const EdgeInsets.only(right: 8),
          dense: true,
        ),
      ),
    );
  }
}

/// 与管理版 _IntegerConfigField 同一交互：仅提交范围内整数，外部值变化才回冲控制器。
class _PolicyIntField extends StatefulWidget {
  final Key fieldKey;
  final String label;
  final bool showLabel;
  final bool showErrorText;
  final int value;
  final int minimum;
  final int? maximum;
  final bool enabled;
  final ValueChanged<int> onChanged;

  const _PolicyIntField({
    required this.fieldKey,
    required this.label,
    this.showLabel = true,
    this.showErrorText = true,
    required this.value,
    required this.minimum,
    this.maximum,
    this.enabled = true,
    required this.onChanged,
  });

  @override
  State<_PolicyIntField> createState() => _PolicyIntFieldState();
}

class _PolicyIntFieldState extends State<_PolicyIntField> {
  late final TextEditingController _controller;

  @override
  void initState() {
    super.initState();
    _controller = TextEditingController(text: '${widget.value}');
  }

  @override
  void didUpdateWidget(covariant _PolicyIntField oldWidget) {
    super.didUpdateWidget(oldWidget);
    final text = '${widget.value}';
    if (oldWidget.value != widget.value && _controller.text != text) {
      _controller.value = TextEditingValue(
        text: text,
        selection: TextSelection.collapsed(offset: text.length),
      );
    }
  }

  @override
  void dispose() {
    _controller.dispose();
    super.dispose();
  }

  int? _validValue(String text) {
    final value = int.tryParse(text);
    if (value == null || value < widget.minimum) return null;
    final maximum = widget.maximum;
    if (maximum != null && value > maximum) return null;
    return value;
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final maximum = widget.maximum;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        if (widget.showLabel) ...[
          Text(
            widget.label,
            style: TextStyle(
              fontSize: 13,
              fontWeight: FontWeight.w600,
              color: t.ink,
            ),
          ),
          const SizedBox(height: 9),
        ],
        TextFormField(
          key: widget.fieldKey,
          controller: _controller,
          enabled: widget.enabled,
          keyboardType: TextInputType.number,
          inputFormatters: [FilteringTextInputFormatter.digitsOnly],
          autovalidateMode: AutovalidateMode.onUserInteraction,
          style: TextStyle(fontSize: 13, color: t.ink),
          decoration: InputDecoration(
            labelText: widget.showLabel ? null : widget.label,
            helperText: maximum == null ? null : '${widget.minimum}–$maximum',
            helperMaxLines: 1,
            helperStyle: TextStyle(fontSize: 11, color: t.faint),
            errorMaxLines: 1,
            errorStyle: TextStyle(fontSize: widget.showErrorText ? 11 : 0),
          ),
          validator: (text) {
            if (!widget.showErrorText && _validValue(text ?? '') == null) {
              return '';
            }
            if (int.tryParse(text ?? '') == null) return '请输入整数';
            if (_validValue(text ?? '') == null) {
              return maximum == null
                  ? '请输入自然数'
                  : '请输入 ${widget.minimum}–$maximum 的整数';
            }
            return null;
          },
          onChanged: (text) {
            final value = _validValue(text);
            if (value != null && value != widget.value) widget.onChanged(value);
          },
        ),
      ],
    );
  }
}