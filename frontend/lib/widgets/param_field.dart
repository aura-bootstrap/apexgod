import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../models.dart';
import '../theme.dart';

/// 字段控件族:全部控件改动经 onChanged(key, value) 上报(字符串/数字/列表原样回写 JSON)。

String _fmtNum(double v) {
  if (v == v.roundToDouble() && v.abs() >= 1) return v.toStringAsFixed(0);
  return v.toString();
}

/// 字段外壳:标签 + 控件 + 提示,供网格布局。
class FieldShell extends StatelessWidget {
  final FieldDef def;
  final Widget child;
  final Widget? trailing; // 右上角当前值
  const FieldShell({super.key, required this.def, required this.child, this.trailing});

  @override
  Widget build(BuildContext context) {
    return Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
      Row(children: [
        Expanded(
          child: Text(def.label,
              style: const TextStyle(
                  fontSize: 13, fontWeight: FontWeight.w600, color: AppTokens.ink),
              overflow: TextOverflow.ellipsis),
        ),
        if (trailing != null) trailing!,
      ]),
      const SizedBox(height: 9),
      child,
      if (def.hint != null) ...[
        const SizedBox(height: 6),
        Text(def.hint!,
            style: const TextStyle(fontSize: 11, color: AppTokens.faint)),
      ],
    ]);
  }
}

class ValueBadge extends StatelessWidget {
  final String text;
  const ValueBadge(this.text, {super.key});
  @override
  Widget build(BuildContext context) => Text(text,
      style: const TextStyle(
          fontSize: 13, fontWeight: FontWeight.w700, color: AppTokens.primaryInk));
}

// ---- 文本 / 数字 ----

class TextFieldWidget extends StatefulWidget {
  final FieldDef def;
  final Object? value;
  final ValueChanged<String> onChanged;
  final bool multiline;
  const TextFieldWidget({super.key, required this.def, required this.value,
      required this.onChanged, this.multiline = false});

  @override
  State<TextFieldWidget> createState() => _TextFieldWidgetState();
}

class _TextFieldWidgetState extends State<TextFieldWidget> {
  late final TextEditingController _c;

  @override
  void initState() {
    super.initState();
    final v = widget.value;
    String text;
    if (v is List) {
      text = v.join(widget.multiline ? '\n' : ',');
    } else {
      text = v?.toString() ?? '';
    }
    _c = TextEditingController(text: text);
  }

  @override
  void dispose() {
    _c.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    return TextField(
      controller: _c,
      maxLines: widget.multiline ? 7 : 1,
      style: const TextStyle(fontSize: 13, color: AppTokens.ink),
      decoration: const InputDecoration(),
      onChanged: widget.onChanged,
    );
  }
}

// ---- 滑杆 + 数值联动 ----

class SliderNumberField extends StatefulWidget {
  final FieldDef def;
  final double value;
  final ValueChanged<double> onChanged;
  const SliderNumberField({super.key, required this.def, required this.value,
      required this.onChanged});

  @override
  State<SliderNumberField> createState() => _SliderNumberFieldState();
}

class _SliderNumberFieldState extends State<SliderNumberField> {
  late double _v;
  late final TextEditingController _c;
  bool _editing = false;

  @override
  void initState() {
    super.initState();
    _v = widget.value.clamp(widget.def.sliderMin, widget.def.sliderMax);
    _c = TextEditingController(text: _fmtNum(widget.value));
  }

  @override
  void didUpdateWidget(SliderNumberField old) {
    super.didUpdateWidget(old);
    if (!_editing && old.value != widget.value) {
      _v = widget.value.clamp(widget.def.sliderMin, widget.def.sliderMax);
      _c.text = _fmtNum(widget.value);
    }
  }

  @override
  void dispose() {
    _c.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final d = widget.def;
    return Row(children: [
      Expanded(
        child: Slider(
          value: _v,
          min: d.sliderMin,
          max: d.sliderMax,
          onChanged: (v) {
            setState(() {
              _v = v;
              _editing = true;
              _c.text = _fmtNum(v);
            });
            widget.onChanged(v);
          },
          onChangeEnd: (_) => _editing = false,
        ),
      ),
      SizedBox(
        width: 92,
        child: TextField(
          controller: _c,
          textAlign: TextAlign.center,
          style: const TextStyle(
              fontSize: 13, fontWeight: FontWeight.w700, color: AppTokens.primaryInk),
          inputFormatters: [
            FilteringTextInputFormatter.allow(RegExp(r'[\d.\-]'))
          ],
          decoration: InputDecoration(
            suffixText: d.unit,
            suffixStyle: const TextStyle(fontSize: 11, color: AppTokens.faint),
          ),
          onChanged: (s) {
            final v = double.tryParse(s);
            if (v != null) {
              setState(() => _v = v.clamp(d.sliderMin, d.sliderMax));
              widget.onChanged(v);
            }
          },
        ),
      ),
    ]);
  }
}

// ---- 范围 min~max 双输入 ----

class RangeField extends StatefulWidget {
  final FieldDef def;
  final Object? value; // {min, max}
  final void Function(double min, double max) onChanged;
  const RangeField({super.key, required this.def, required this.value,
      required this.onChanged});

  @override
  State<RangeField> createState() => _RangeFieldState();
}

class _RangeFieldState extends State<RangeField> {
  late final TextEditingController _min, _max;
  String? _error;

  @override
  void initState() {
    super.initState();
    final v = widget.value;
    double lo = 0, hi = 0;
    if (v is Map) {
      lo = asDouble(v['min']) ?? 0;
      hi = asDouble(v['max']) ?? 0;
    }
    _min = TextEditingController(text: _fmtNum(lo));
    _max = TextEditingController(text: _fmtNum(hi));
  }

  @override
  void dispose() {
    _min.dispose();
    _max.dispose();
    super.dispose();
  }

  void _emit() {
    final lo = double.tryParse(_min.text);
    final hi = double.tryParse(_max.text);
    setState(() {
      _error = (lo != null && hi != null && lo > hi) ? 'min 不能大于 max' : null;
    });
    if (lo != null && hi != null) widget.onChanged(lo, hi);
  }

  @override
  Widget build(BuildContext context) {
    Widget box(TextEditingController c, String ph) => Expanded(
          child: TextField(
            controller: c,
            textAlign: TextAlign.center,
            style: const TextStyle(fontSize: 13, color: AppTokens.ink),
            inputFormatters: [
              FilteringTextInputFormatter.allow(RegExp(r'[\d.\-]'))
            ],
            decoration: InputDecoration(hintText: ph,
                errorText: null),
            onChanged: (_) => _emit(),
          ),
        );
    return Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
      Row(children: [
        box(_min, 'min'),
        Padding(
          padding: const EdgeInsets.symmetric(horizontal: 10),
          child: Text('~',
              style: const TextStyle(color: AppTokens.faint, fontSize: 14)),
        ),
        box(_max, 'max'),
        if (widget.def.unit != null)
          Padding(
            padding: const EdgeInsets.only(left: 8),
            child: Text(widget.def.unit!,
                style: const TextStyle(fontSize: 12, color: AppTokens.faint)),
          ),
      ]),
      if (_error != null)
        Padding(
          padding: const EdgeInsets.only(top: 6),
          child: Text(_error!,
              style: const TextStyle(fontSize: 11, color: AppTokens.danger)),
        ),
    ]);
  }
}

// ---- chips 多选 ----

class ChipsField extends StatelessWidget {
  final FieldDef def;
  final List<String> selected;
  final ValueChanged<List<String>> onChanged;
  const ChipsField({super.key, required this.def, required this.selected,
      required this.onChanged});

  @override
  Widget build(BuildContext context) {
    return Wrap(spacing: 8, runSpacing: 8, children: [
      for (final opt in def.options)
        _Chip(
          label: opt,
          on: selected.contains(opt),
          onTap: () {
            final next = List<String>.from(selected);
            next.contains(opt) ? next.remove(opt) : next.add(opt);
            onChanged(next);
          },
        ),
    ]);
  }
}

class _Chip extends StatelessWidget {
  final String label;
  final bool on;
  final VoidCallback onTap;
  const _Chip({required this.label, required this.on, required this.onTap});

  @override
  Widget build(BuildContext context) {
    return InkWell(
      borderRadius: BorderRadius.circular(AppTokens.radiusCtrl),
      onTap: onTap,
      child: AnimatedContainer(
        duration: const Duration(milliseconds: 120),
        padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 7),
        decoration: BoxDecoration(
          color: on ? AppTokens.primarySoft : AppTokens.surface,
          borderRadius: BorderRadius.circular(AppTokens.radiusCtrl),
          border: Border.all(
              color: on ? const Color(0xFFC3CFFB) : AppTokens.border),
        ),
        child: Text(label,
            style: TextStyle(
                fontSize: 12.5,
                fontWeight: FontWeight.w600,
                color: on ? AppTokens.primaryInk : AppTokens.dim)),
      ),
    );
  }
}

// ---- 下拉 ----

class DropdownField extends StatelessWidget {
  final FieldDef def;
  final String value;
  final ValueChanged<String> onChanged;
  const DropdownField({super.key, required this.def, required this.value,
      required this.onChanged});

  @override
  Widget build(BuildContext context) {
    return DropdownButtonFormField<String>(
      initialValue: def.options.contains(value) ? value : null,
      decoration: const InputDecoration(),
      style: const TextStyle(fontSize: 13, color: AppTokens.ink),
      items: [
        for (final o in def.options)
          DropdownMenuItem(value: o, child: Text(o)),
      ],
      onChanged: (v) {
        if (v != null) onChanged(v);
      },
    );
  }
}

// ---- 目录选择(经文本输入 + 浏览按钮,浏览由父级处理) ----

class PathField extends StatelessWidget {
  final FieldDef def;
  final Object? value;
  final ValueChanged<String> onChanged;
  final VoidCallback onBrowse;
  const PathField({super.key, required this.def, required this.value,
      required this.onChanged, required this.onBrowse});

  @override
  Widget build(BuildContext context) {
    return Row(children: [
      Expanded(
        child: TextFieldWidget(def: def, value: value, onChanged: onChanged),
      ),
      const SizedBox(width: 8),
      OutlinedButton.icon(
        onPressed: onBrowse,
        icon: const Icon(Icons.folder_open, size: 16),
        label: const Text('浏览'),
      ),
    ]);
  }
}

/// 按字段类型分发控件。
Widget buildFieldControl({
  required FieldDef def,
  required Object? value,
  required void Function(String key, Object? value) onChanged,
  VoidCallback? onBrowse,
}) {
  switch (def.kind) {
    case FieldKind.slider:
      return FieldShell(
        def: def,
        trailing: ValueBadge(_fmtNum(asDouble(value) ?? 0)),
        child: SliderNumberField(
          def: def,
          value: asDouble(value) ?? 0,
          onChanged: (v) => onChanged(def.key, v),
        ),
      );
    case FieldKind.range:
      final v = value;
      return FieldShell(
        def: def,
        trailing: v is Map
            ? ValueBadge('${_fmtNum(asDouble(v['min']) ?? 0)} ~ ${_fmtNum(asDouble(v['max']) ?? 0)}${def.unit != null ? ' ${def.unit}' : ''}')
            : null,
        child: RangeField(
          def: def,
          value: value,
          onChanged: (lo, hi) =>
              onChanged(def.key, {'min': lo, 'max': hi}),
        ),
      );
    case FieldKind.chips:
      final sel = value is List
          ? value.map((e) => e.toString()).toList()
          : <String>[];
      return FieldShell(
        def: def,
        child: ChipsField(
          def: def,
          selected: sel,
          onChanged: (next) {
            // crf_choices 是 []int,其余 choices 是 []string
            if (def.key.contains('crf_choices')) {
              onChanged(def.key,
                  next.map((e) => int.tryParse(e) ?? 0).toList());
            } else {
              onChanged(def.key, next);
            }
          },
        ),
      );
    case FieldKind.dropdown:
      return FieldShell(
        def: def,
        child: DropdownField(
          def: def,
          value: value?.toString() ?? '',
          onChanged: (v) => onChanged(def.key, v),
        ),
      );
    case FieldKind.multiline:
      return FieldShell(
        def: def,
        child: TextFieldWidget(
            def: def, value: value, multiline: true,
            onChanged: (s) => onChanged(def.key,
                s.split('\n').where((l) => l.trim().isNotEmpty).toList())),
      );
    case FieldKind.path:
      return FieldShell(
        def: def,
        child: PathField(
          def: def,
          value: value,
          onChanged: (s) => onChanged(def.key, s),
          onBrowse: onBrowse ?? () {},
        ),
      );
    case FieldKind.integer:
    case FieldKind.decimal:
    case FieldKind.text:
      return FieldShell(
        def: def,
        child: TextFieldWidget(
          def: def,
          value: value,
          onChanged: (s) {
            if (def.kind == FieldKind.integer) {
              onChanged(def.key, int.tryParse(s) ?? s);
            } else if (def.kind == FieldKind.decimal) {
              onChanged(def.key, double.tryParse(s) ?? s);
            } else {
              onChanged(def.key, s);
            }
          },
        ),
      );
  }
}
