import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../config_def.dart';
import '../params_store.dart';
import '../theme.dart';
import '../widgets/config_workspace.dart';
import '../widgets/param_field.dart';
import '../widgets/top_toast.dart';

const _generationResolutions = ['480p', '768P', '1080p', '2K'];
const _generationRatios = ['adaptive', '21:9', '16:9', '4:3', '1:1', '3:4', '9:16'];

List<ConfigWorkspaceSection> buildV3GenerationSections(ConfigStore store) =>
    _GenerationSectionBuilder(store).build();

class _GenerationSectionBuilder {
  final ConfigStore store;

  const _GenerationSectionBuilder(this.store);

  List<String> _options(String path, List<String> fallback) {
    final raw = getPath(store.data, path);
    if (raw is! List) return fallback;
    return [for (final item in raw) if (item is String) item];
  }

  int _number(String path, int fallback) {
    final raw = getPath(store.data, path);
    return raw is num ? raw.toInt() : fallback;
  }

  Map<String, dynamic> get _duration {
    final raw = getPath(store.data, 'server.duration_seconds');
    if (raw is Map) return Map<String, dynamic>.from(raw);
    return const {'min': 4, 'max': 30, 'default': 8};
  }

  void _addResolution(BuildContext context) {
    final current = _options('server.allowed_resolutions', _generationResolutions);
    final resolution = _generationResolutions
        .where((item) => !current.contains(item))
        .firstOrNull;
    if (resolution == null) {
      TopToast.show(context, '四种分辨率均已添加，请先移除一行', error: true);
      return;
    }
    store.editFromForm('server.allowed_resolutions', [...current, resolution]);
  }

  void _changeResolution(String resolution, String? next) {
    if (next == null || next == resolution) return;
    final current = _options('server.allowed_resolutions', _generationResolutions);
    store.editFromForm('server.allowed_resolutions', <String>[
      for (final item in current)
        if (item == resolution) next else item,
    ]);
  }

  void _removeResolution(BuildContext context, String resolution) {
    final current = _options('server.allowed_resolutions', _generationResolutions);
    if (current.length == 1 && current.contains(resolution)) {
      TopToast.show(context, '至少保留一种生成分辨率', error: true);
      return;
    }
    store.editFromForm('server.allowed_resolutions', <String>[
      for (final item in current)
        if (item != resolution) item,
    ]);
  }

  void _toggleRatio(BuildContext context, String ratio, bool selected) {
    final current = _options('server.allowed_ratios', _generationRatios);
    if (!selected && current.length == 1 && current.contains(ratio)) {
      TopToast.show(context, '至少保留一种画面比例', error: true);
      return;
    }
    store.editFromForm('server.allowed_ratios', <String>[
      for (final item in _generationRatios)
        if (item == ratio ? selected : current.contains(item)) item,
    ]);
  }

  void _toggleOutput(BuildContext context, String resolution, bool selected) {
    const order = ['original', '720P', '1080P', '2K', '4K'];
    final current = _options('server.allowed_output_resolutions', order);
    if (!selected && current.length == 1 && current.contains(resolution)) {
      TopToast.show(context, '至少保留一种成品分辨率', error: true);
      return;
    }
    final next = <String>[
      for (final item in order)
        if (item == resolution ? selected : current.contains(item)) item,
    ];
    store.editFromForm('server.allowed_output_resolutions', next);
    final defaultResolution = getPath(store.data, 'server.default_output_resolution');
    if (!next.contains(defaultResolution)) {
      store.editFromForm('server.default_output_resolution', next.first);
    }
  }

  String _outputLabel(String resolution) => switch (resolution) {
        'original' => '原始（不转换）',
        _ => resolution,
      };

  List<ConfigWorkspaceSection> build() {
    final resolutions = _options('server.allowed_resolutions', _generationResolutions);
    final ratios = _options('server.allowed_ratios', _generationRatios);
    final outputs = _options(
      'server.allowed_output_resolutions',
      const ['original', '720P', '1080P', '2K', '4K'],
    );
    final duration = _duration;
    final minimum = duration['min'] is num ? (duration['min'] as num).toInt() : 4;
    final maximum = duration['max'] is num ? (duration['max'] as num).toInt() : 30;
    final defaultDuration =
        duration['default'] is num ? (duration['default'] as num).toInt() : 8;
    final defaultOutput =
        getPath(store.data, 'server.default_output_resolution') as String? ?? 'original';

    return [
      ConfigWorkspaceSection(
        id: 'generation-resolutions',
        title: 'AI生成分辨率（按秒计费）',
        navTitle: 'AI 生成分辨率',
        caption: '${resolutions.length} 种分辨率 · 按秒计费 · 创建任务时冻结单价',
        icon: Icons.view_module_outlined,
        child: Builder(
          builder: (context) {
            final t = context.tokens;
            return Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                for (final (index, resolution) in resolutions.indexed)
                  Padding(
                    padding: const EdgeInsets.only(bottom: 12),
                    child: Container(
                      key: Key('resolution-row-$resolution'),
                      padding: const EdgeInsets.all(12),
                      decoration: BoxDecoration(
                        color: t.surface,
                        border: Border.all(color: t.border),
                        borderRadius: BorderRadius.circular(12),
                      ),
                      child: Row(
                        crossAxisAlignment: CrossAxisAlignment.start,
                        children: [
                          Padding(
                            padding: const EdgeInsets.only(top: 32),
                            child: SizedBox(
                              width: 22,
                              child: Text(
                                '${index + 1}',
                                style: TextStyle(fontSize: 12, color: t.faint),
                              ),
                            ),
                          ),
                          Expanded(
                            child: Column(
                              crossAxisAlignment: CrossAxisAlignment.start,
                              children: [
                                Text(
                                  '分辨率',
                                  style: TextStyle(
                                    fontSize: 13,
                                    fontWeight: FontWeight.w600,
                                    color: t.ink,
                                  ),
                                ),
                                const SizedBox(height: 9),
                                StyledDropdown(
                                  key: Key('resolution-$resolution'),
                                  value: resolution,
                                  options: [
                                    resolution,
                                    for (final item in _generationResolutions)
                                      if (item != resolution &&
                                          !resolutions.contains(item))
                                        item,
                                  ],
                                  onChanged: (value) =>
                                      _changeResolution(resolution, value),
                                ),
                              ],
                            ),
                          ),
                          const SizedBox(width: 16),
                          Expanded(
                            child: _IntegerConfigField(
                              fieldKey: Key('credit-$resolution'),
                              label: 'credit/秒',
                              value: _number(
                                'server.resolution_credits.$resolution',
                                resolution == '1080p' || resolution == '2K' ? 2 : 1,
                              ),
                              minimum: 1,
                              onChanged: (value) => store.editFromForm(
                                'server.resolution_credits.$resolution',
                                value,
                              ),
                            ),
                          ),
                          const SizedBox(width: 12),
                          Padding(
                            padding: const EdgeInsets.only(top: 28),
                            child: OutlinedButton(
                              key: Key('remove-resolution-$resolution'),
                              onPressed: () =>
                                  _removeResolution(context, resolution),
                              child: const Text('移除'),
                            ),
                          ),
                        ],
                      ),
                    ),
                  ),
                Row(
                  children: [
                    TextButton.icon(
                      key: const Key('add-resolution'),
                      onPressed: () => _addResolution(context),
                      icon: const Icon(Icons.add, size: 18),
                      label: const Text('添加分辨率'),
                    ),
                    const Spacer(),
                    Text(
                      '已添加 ${resolutions.length}/${_generationResolutions.length} 种',
                      style: TextStyle(fontSize: 12, color: t.faint),
                    ),
                  ],
                ),
                const SizedBox(height: 8),
                Text(
                  '任务费用 = 每秒 credit × 生成时长。同一分辨率不可重复，至少保留一种；credit 仅接受自然数。',
                  style: TextStyle(fontSize: 12, color: t.dim),
                ),
              ],
            );
          },
        ),
      ),
      ConfigWorkspaceSection(
        id: 'generation-duration',
        title: '时长',
        caption: '新建任务仅可选择范围内时长，默认时长也必须落在范围内',
        icon: Icons.schedule_outlined,
        child: LayoutBuilder(
          builder: (context, constraints) {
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
                    child: _IntegerConfigField(
                      fieldKey: Key('duration-${field.$1}'),
                      label: field.$2,
                      value: field.$3,
                      minimum: field.$4,
                      maximum: field.$5,
                      onChanged: (value) {
                        final next = Map<String, dynamic>.from(duration);
                        next[field.$1] = value;
                        store.editFromForm('server.duration_seconds', next);
                      },
                    ),
                  ),
              ],
            );
          },
        ),
      ),
      ConfigWorkspaceSection(
        id: 'generation-ratios',
        title: '画面比例',
        caption: '已开放 ${ratios.length} 种比例 · 新建任务只能选择这里允许的比例',
        icon: Icons.crop_outlined,
        child: Builder(
          builder: (context) {
            final t = context.tokens;
            return Wrap(
              spacing: 8,
              runSpacing: 8,
              children: [
                for (final ratio in _generationRatios)
                  SizedBox(
                    width: 136,
                    child: Material(
                      color: ratios.contains(ratio) ? t.primarySoft : t.surface,
                      shape: RoundedRectangleBorder(
                        side: BorderSide(
                          color: ratios.contains(ratio) ? t.primary : t.border,
                        ),
                        borderRadius: BorderRadius.circular(10),
                      ),
                      clipBehavior: Clip.antiAlias,
                      child: CheckboxListTile(
                      key: Key('ratio-$ratio'),
                      value: ratios.contains(ratio),
                      onChanged: (value) =>
                          _toggleRatio(context, ratio, value ?? false),
                      title: Text(
                        ratio == 'adaptive' ? '自动' : ratio,
                        style: TextStyle(
                          fontSize: 12.5,
                          fontWeight: FontWeight.w600,
                          color: ratios.contains(ratio) ? t.primaryInk : t.dim,
                        ),
                      ),
                        controlAffinity: ListTileControlAffinity.leading,
                        contentPadding: const EdgeInsets.only(right: 8),
                        dense: true,
                      ),
                    ),
                  ),
              ],
            );
          },
        ),
      ),
      ConfigWorkspaceSection(
        id: 'generation-output',
        title: '成品分辨率（本地转换）',
        navTitle: '成品分辨率',
        caption: '下载后由用户版本地转换 · 不进入上游请求 · 不改变 credit',
        icon: Icons.download_outlined,
        child: Builder(
          builder: (context) {
            final t = context.tokens;
            return Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Wrap(
                  spacing: 8,
                  runSpacing: 8,
                  children: [
                    for (final resolution in const [
                      'original',
                      '720P',
                      '1080P',
                      '2K',
                      '4K',
                    ])
                      SizedBox(
                        width: 180,
                        child: Material(
                          color: outputs.contains(resolution)
                              ? t.primarySoft
                              : t.surface,
                          shape: RoundedRectangleBorder(
                            side: BorderSide(
                              color: outputs.contains(resolution)
                                  ? t.primary
                                  : t.border,
                            ),
                            borderRadius: BorderRadius.circular(10),
                          ),
                          clipBehavior: Clip.antiAlias,
                          child: CheckboxListTile(
                          key: Key('output-$resolution'),
                          value: outputs.contains(resolution),
                          onChanged: (value) =>
                              _toggleOutput(context, resolution, value ?? false),
                          title: Text(
                            _outputLabel(resolution),
                            style: TextStyle(
                              fontSize: 12.5,
                              fontWeight: FontWeight.w600,
                              color: outputs.contains(resolution)
                                  ? t.primaryInk
                                  : t.dim,
                            ),
                          ),
                            controlAffinity: ListTileControlAffinity.leading,
                            contentPadding: const EdgeInsets.only(right: 8),
                            dense: true,
                          ),
                        ),
                      ),
                  ],
                ),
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
                        value: defaultOutput,
                        options: outputs,
                        labelOf: _outputLabel,
                        onChanged: (value) {
                          if (value != null) {
                            store.editFromForm(
                              'server.default_output_resolution',
                              value,
                            );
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
            );
          },
        ),
      ),
    ];
  }
}

class _IntegerConfigField extends StatefulWidget {
  final Key fieldKey;
  final String label;
  final int value;
  final int minimum;
  final int? maximum;
  final ValueChanged<int> onChanged;

  const _IntegerConfigField({
    required this.fieldKey,
    required this.label,
    required this.value,
    required this.minimum,
    this.maximum,
    required this.onChanged,
  });

  @override
  State<_IntegerConfigField> createState() => _IntegerConfigFieldState();
}

class _IntegerConfigFieldState extends State<_IntegerConfigField> {
  late final TextEditingController _controller;

  @override
  void initState() {
    super.initState();
    _controller = TextEditingController(text: '${widget.value}');
  }

  @override
  void didUpdateWidget(covariant _IntegerConfigField oldWidget) {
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
        Text(
          widget.label,
          style: TextStyle(
            fontSize: 13,
            fontWeight: FontWeight.w600,
            color: t.ink,
          ),
        ),
        const SizedBox(height: 9),
        TextFormField(
          key: widget.fieldKey,
          controller: _controller,
          keyboardType: TextInputType.number,
          inputFormatters: [FilteringTextInputFormatter.digitsOnly],
          autovalidateMode: AutovalidateMode.onUserInteraction,
          style: TextStyle(fontSize: 13, color: t.ink),
          decoration: InputDecoration(
            helperText: maximum == null ? null : '${widget.minimum}–$maximum',
            helperMaxLines: 1,
            helperStyle: TextStyle(fontSize: 11, color: t.faint),
            errorMaxLines: 1,
            errorStyle: const TextStyle(fontSize: 11),
          ),
          validator: (text) {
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
