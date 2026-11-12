import 'package:flutter/material.dart';

import '../highlight_export_store.dart';
import '../state.dart';
import '../theme.dart';
import '../widgets/primary_action_button.dart';

class HighlightExportSection extends StatefulWidget {
  const HighlightExportSection({super.key, this.store, this.adminState})
      : assert(store != null || adminState != null);
  final HighlightExportStore? store;
  final AdminState? adminState;

  @override
  State<HighlightExportSection> createState() => _HighlightExportSectionState();
}

class _HighlightExportSectionState extends State<HighlightExportSection> {
  late HighlightExportStore store;
  final _controllers = <String, TextEditingController>{
    for (final key in ['min', 'max']) key: TextEditingController(),
  };

  @override
  void initState() {
    super.initState();
    _attach();
  }

  void _attach() {
    store = widget.store ?? HighlightExportStore(widget.adminState!);
    store.addListener(_changed);
    store.ensureLoaded();
    _sync();
  }

  void _detach(HighlightExportSection source) {
    store.removeListener(_changed);
    if (source.store == null) store.dispose();
  }

  @override
  void didUpdateWidget(HighlightExportSection oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.store != widget.store || oldWidget.adminState != widget.adminState) {
      _detach(oldWidget);
      _attach();
    }
  }

  void _sync() {
    for (final entry in _controllers.entries) {
      final text = store.draft[entry.key] ?? '';
      if (entry.value.text != text) {
        entry.value.value = TextEditingValue(text: text,
            selection: TextSelection.collapsed(offset: text.length));
      }
    }
  }

  void _changed() {
    if (!mounted) return;
    _sync();
    setState(() {});
  }

  @override
  void dispose() {
    _detach(widget);
    for (final controller in _controllers.values) { controller.dispose(); }
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Padding(
      key: const Key('highlight-export-section'),
      padding: const EdgeInsets.symmetric(vertical: 4),
      child: Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
        if (store.loading) const LinearProgressIndicator(),
        if (store.draft.isNotEmpty) ...[
          Wrap(spacing: 20, runSpacing: 16, children: [
            for (final entry in {'min': '最小成片时长（秒）', 'max': '最大成片时长（秒）'}.entries)
              SizedBox(width: 240, child: TextFormField(
                key: Key('highlight-export-${entry.key}'),
                controller: _controllers[entry.key],
                enabled: !store.busy,
                keyboardType: TextInputType.number,
                textInputAction: entry.key == 'max' ? TextInputAction.done : TextInputAction.next,
                decoration: InputDecoration(labelText: entry.value),
                onChanged: (raw) => store.edit(entry.key, raw),
              )),
          ]),
          const SizedBox(height: 8),
          Text('整数秒：3 ≤ 最小 ≤ 最大 ≤ 60；按内容自动选长，每条仅取单集连续区间',
              style: TextStyle(color: t.dim, fontSize: 12)),
        ],
        if (store.error.isNotEmpty) Padding(padding: const EdgeInsets.only(top: 12),
          child: Semantics(liveRegion: true, child: Text(store.error,
              key: const Key('highlight-export-error'), style: TextStyle(color: t.danger)))),
        if (store.missing && store.draft.isEmpty) ...[
          const SizedBox(height: 12),
          Align(
            alignment: Alignment.centerLeft,
            child: PrimaryActionButton(key: const Key('highlight-export-create'), icon: Icons.add,
              label: '新建策略', onPressed: store.busy ? null : store.createDraft),
          ),
        ],
      ]),
    );
  }
}
