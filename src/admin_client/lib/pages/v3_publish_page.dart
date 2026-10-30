import 'package:flutter/material.dart';

import '../config_def.dart';
import '../params_store.dart';
import '../responsive.dart';
import '../state.dart';
import '../theme.dart';
import '../widgets/top_toast.dart';
import 'config_form_page.dart';
import 'versions_page.dart';

class V3PublishPage extends StatefulWidget {
  final AdminState state;
  final ConfigStore store;

  const V3PublishPage({
    super.key,
    required this.state,
    required this.store,
  });

  @override
  State<V3PublishPage> createState() => _V3PublishPageState();
}

class _V3PublishPageState extends State<V3PublishPage> {
  bool _historyExpanded = false;

  ConfigStore get store => widget.store;

  @override
  void initState() {
    super.initState();
    // ignore: discarded_futures
    store.ensureLoaded();
  }

  List<Map<String, dynamic>> get _templates {
    final raw = getPath(store.data, 'server.templates');
    if (raw is! List) return const [];
    return [
      for (final item in raw)
        if (item is Map) Map<String, dynamic>.from(item),
    ];
  }

  List<String> get _resolutions {
    final raw = getPath(store.data, 'server.allowed_resolutions');
    if (raw is! List) return const ['768P', '2K'];
    return [for (final item in raw) if (item is String) item];
  }

  Future<void> _editTemplate([Map<String, dynamic>? template]) async {
    final result = await showDialog<Map<String, dynamic>>(
      context: context,
      builder: (context) => _TemplateDialog(
        template: template,
        existingIds: [for (final item in _templates) item['id'] as String],
      ),
    );
    if (result == null || !mounted) return;
    final templates = _templates;
    final index = templates.indexWhere((item) => item['id'] == result['id']);
    if (index < 0) {
      templates.add(result);
    } else {
      templates[index] = result;
    }
    store.editFromForm('server.templates', templates);
  }

  Future<void> _deleteTemplate(Map<String, dynamic> template) async {
    final id = template['id'] as String;
    final ok = await showDialog<bool>(
      context: context,
      builder: (context) => AlertDialog(
        title: Text('删除模板 ${template['name']}'),
        content: const Text('删除后会自动发布新版本；已创建任务仍使用原配置快照。'),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(context, false),
            child: const Text('取消'),
          ),
          FilledButton(
            key: const Key('delete-template-confirm'),
            onPressed: () => Navigator.pop(context, true),
            child: const Text('删除'),
          ),
        ],
      ),
    );
    if (ok != true || !mounted) return;
    store.editFromForm('server.templates', [
      for (final item in _templates)
        if (item['id'] != id) item,
    ]);
    TopToast.show(context, '模板已删除，正在自动发布');
  }

  void _toggleResolution(String resolution, bool selected) {
    final current = _resolutions;
    if (!selected && current.length == 1 && current.contains(resolution)) {
      TopToast.show(context, '至少保留一种可用分辨率', error: true);
      return;
    }
    final next = <String>[
      for (final item in const ['768P', '2K'])
        if (item == resolution ? selected : current.contains(item)) item,
    ];
    store.editFromForm('server.allowed_resolutions', next);
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return ListenableBuilder(
      listenable: store,
      builder: (context, _) => CenteredContent(
        child: ListView(
          padding: const EdgeInsets.fromLTRB(28, 24, 28, 24),
          children: [
            Row(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text(
                        '用户版配置发布',
                        style: TextStyle(
                          fontSize: 21,
                          fontWeight: FontWeight.w700,
                          color: t.ink,
                        ),
                      ),
                      const SizedBox(height: 4),
                      Text(
                        '维护文本模板和可用分辨率；每次修改自动发布为不可变快照。',
                        style: TextStyle(fontSize: 12.5, color: t.dim),
                      ),
                    ],
                  ),
                ),
                SaveStateText(store: store),
              ],
            ),
            const SizedBox(height: 18),
            if (store.jsonError.isNotEmpty ||
                store.loadFailed ||
                (store.savePhase == SavePhase.failed &&
                    store.saveError.isNotEmpty))
              Container(
                margin: const EdgeInsets.only(bottom: 12),
                padding: const EdgeInsets.symmetric(
                  horizontal: 12,
                  vertical: 9,
                ),
                decoration: BoxDecoration(
                  color: t.dangerSoft,
                  borderRadius: BorderRadius.circular(8),
                ),
                child: Text(
                  store.jsonError.isNotEmpty
                      ? store.jsonError
                      : store.loadFailed
                          ? '参数加载失败，禁止自动发布：${store.saveError}'
                          : store.saveError,
                  style: TextStyle(fontSize: 12.5, color: t.danger),
                ),
              ),
            if (store.loading && store.data.isEmpty)
              const Padding(
                padding: EdgeInsets.all(40),
                child: Center(child: CircularProgressIndicator()),
              )
            else ...[
              _TemplateCard(
                templates: _templates,
                onAdd: _editTemplate,
                onEdit: _editTemplate,
                onDelete: _deleteTemplate,
              ),
              const SizedBox(height: 16),
              _ResolutionCard(
                selected: _resolutions,
                onChanged: _toggleResolution,
              ),
              const SizedBox(height: 16),
              Card(
                clipBehavior: Clip.antiAlias,
                child: ExpansionTile(
                  key: const Key('publish-history-toggle'),
                  initiallyExpanded: _historyExpanded,
                  onExpansionChanged: (expanded) {
                    setState(() => _historyExpanded = expanded);
                  },
                  leading: Icon(Icons.history, color: t.dim),
                  title: const Text('发布记录与回滚'),
                  subtitle: Text(
                    store.version > 0 ? '当前发布版本 v${store.version}' : '尚未发布',
                  ),
                  children: [
                    if (_historyExpanded)
                      SizedBox(
                        height: 560,
                        child: VersionsPage(
                          key: const ValueKey('v3:publish-history'),
                          state: widget.state,
                          store: store,
                          embedded: true,
                        ),
                      ),
                  ],
                ),
              ),
            ],
          ],
        ),
      ),
    );
  }
}

class _TemplateCard extends StatelessWidget {
  final List<Map<String, dynamic>> templates;
  final Future<void> Function([Map<String, dynamic>? template]) onAdd;
  final Future<void> Function(Map<String, dynamic> template) onEdit;
  final Future<void> Function(Map<String, dynamic> template) onDelete;

  const _TemplateCard({
    required this.templates,
    required this.onAdd,
    required this.onEdit,
    required this.onDelete,
  });

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Card(
      child: Padding(
        padding: const EdgeInsets.all(20),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Row(
              children: [
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text(
                        '文本模板',
                        style: TextStyle(
                          fontSize: 15,
                          fontWeight: FontWeight.w700,
                          color: t.ink,
                        ),
                      ),
                      const SizedBox(height: 4),
                      Text(
                        '编辑已有模板会递增模板版本，运行中的任务不受影响。',
                        style: TextStyle(fontSize: 12, color: t.dim),
                      ),
                    ],
                  ),
                ),
                FilledButton.icon(
                  key: const Key('add-template-button'),
                  onPressed: () => onAdd(),
                  icon: const Icon(Icons.add, size: 18),
                  label: const Text('添加模板'),
                ),
              ],
            ),
            const SizedBox(height: 16),
            if (templates.isEmpty)
              Container(
                width: double.infinity,
                padding: const EdgeInsets.symmetric(vertical: 28),
                decoration: BoxDecoration(
                  color: t.bg,
                  borderRadius: BorderRadius.circular(8),
                ),
                child: Text(
                  '暂无模板，点击“添加模板”开始配置',
                  textAlign: TextAlign.center,
                  style: TextStyle(fontSize: 12.5, color: t.faint),
                ),
              )
            else
              for (final template in templates) ...[
                _TemplateRow(
                  template: template,
                  onEdit: () => onEdit(template),
                  onDelete: () => onDelete(template),
                ),
                if (template != templates.last) const SizedBox(height: 8),
              ],
          ],
        ),
      ),
    );
  }
}

class _TemplateRow extends StatelessWidget {
  final Map<String, dynamic> template;
  final VoidCallback onEdit;
  final VoidCallback onDelete;

  const _TemplateRow({
    required this.template,
    required this.onEdit,
    required this.onDelete,
  });

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Container(
      key: Key('template-row-${template['id']}'),
      padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 12),
      decoration: BoxDecoration(
        color: t.bg,
        borderRadius: BorderRadius.circular(8),
      ),
      child: Row(
        children: [
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  template['name'] as String,
                  style: TextStyle(
                    fontSize: 13.5,
                    fontWeight: FontWeight.w700,
                    color: t.ink,
                  ),
                ),
                const SizedBox(height: 4),
                Text(
                  '${template['id']} · 模板 v${template['version']}',
                  style: TextStyle(fontSize: 11.5, color: t.faint),
                ),
              ],
            ),
          ),
          IconButton(
            key: Key('edit-template-${template['id']}'),
            onPressed: onEdit,
            tooltip: '编辑模板',
            icon: const Icon(Icons.edit_outlined, size: 19),
          ),
          IconButton(
            key: Key('delete-template-${template['id']}'),
            onPressed: onDelete,
            tooltip: '删除模板',
            icon: Icon(Icons.delete_outline, size: 19, color: t.danger),
          ),
        ],
      ),
    );
  }
}

class _ResolutionCard extends StatelessWidget {
  final List<String> selected;
  final void Function(String resolution, bool selected) onChanged;

  const _ResolutionCard({required this.selected, required this.onChanged});

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Card(
      child: Padding(
        padding: const EdgeInsets.all(20),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text(
              '可用分辨率',
              style: TextStyle(
                fontSize: 15,
                fontWeight: FontWeight.w700,
                color: t.ink,
              ),
            ),
            const SizedBox(height: 4),
            Text(
              '至少保留一种；新建任务只能选择这里开放的分辨率。',
              style: TextStyle(fontSize: 12, color: t.dim),
            ),
            const SizedBox(height: 10),
            for (final resolution in const ['768P', '2K'])
              CheckboxListTile(
                key: Key('resolution-$resolution'),
                value: selected.contains(resolution),
                onChanged: (value) => onChanged(resolution, value ?? false),
                title: Text(resolution),
                controlAffinity: ListTileControlAffinity.leading,
                contentPadding: EdgeInsets.zero,
              ),
          ],
        ),
      ),
    );
  }
}

class _TemplateDialog extends StatefulWidget {
  final Map<String, dynamic>? template;
  final List<String> existingIds;

  const _TemplateDialog({required this.template, required this.existingIds});

  @override
  State<_TemplateDialog> createState() => _TemplateDialogState();
}

class _TemplateDialogState extends State<_TemplateDialog> {
  final _formKey = GlobalKey<FormState>();
  late final TextEditingController _id;
  late final TextEditingController _name;
  late final TextEditingController _visual;
  late final TextEditingController _camera;
  late final TextEditingController _dialogue;

  bool get _editing => widget.template != null;

  @override
  void initState() {
    super.initState();
    String text(String key) => widget.template?[key] as String? ?? '';
    _id = TextEditingController(text: text('id'));
    _name = TextEditingController(text: text('name'));
    _visual = TextEditingController(text: text('visual_requirement'));
    _camera = TextEditingController(text: text('camera_requirement'));
    _dialogue = TextEditingController(text: text('dialogue_text'));
  }

  @override
  void dispose() {
    for (final controller in [_id, _name, _visual, _camera, _dialogue]) {
      controller.dispose();
    }
    super.dispose();
  }

  String? _required(String? value) {
    if (value == null || value.trim().isEmpty) return '此项不能为空';
    return null;
  }

  void _save() {
    if (!(_formKey.currentState?.validate() ?? false)) return;
    final previousVersion = widget.template?['version'] as int? ?? 0;
    Navigator.pop(context, <String, dynamic>{
      'id': _id.text.trim(),
      'version': _editing ? previousVersion + 1 : 1,
      'name': _name.text.trim(),
      'visual_requirement': _visual.text.trim(),
      'camera_requirement': _camera.text.trim(),
      'dialogue_text': _dialogue.text.trim(),
    });
  }

  @override
  Widget build(BuildContext context) {
    return AlertDialog(
      title: Text(_editing ? '编辑模板' : '添加模板'),
      content: SizedBox(
        width: 620,
        child: Form(
          key: _formKey,
          child: SingleChildScrollView(
            child: Column(
              mainAxisSize: MainAxisSize.min,
              children: [
                Row(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Expanded(
                      child: TextFormField(
                        key: const Key('template-id-field'),
                        controller: _id,
                        enabled: !_editing,
                        decoration: const InputDecoration(labelText: '模板 ID'),
                        validator: (value) {
                          final required = _required(value);
                          if (required != null) return required;
                          final id = value!.trim();
                          if (!RegExp(r'^[A-Za-z0-9_-]{1,64}$').hasMatch(id)) {
                            return '仅限 1–64 位字母、数字、下划线或连字符';
                          }
                          if (!_editing && widget.existingIds.contains(id)) {
                            return '模板 ID 已存在';
                          }
                          return null;
                        },
                      ),
                    ),
                    const SizedBox(width: 16),
                    Expanded(
                      child: TextFormField(
                        key: const Key('template-name-field'),
                        controller: _name,
                        decoration: const InputDecoration(labelText: '模板名称'),
                        validator: _required,
                      ),
                    ),
                  ],
                ),
                const SizedBox(height: 14),
                _TemplateTextField(
                  fieldKey: const Key('template-visual-field'),
                  controller: _visual,
                  label: '画面需求',
                  validator: _required,
                ),
                const SizedBox(height: 14),
                _TemplateTextField(
                  fieldKey: const Key('template-camera-field'),
                  controller: _camera,
                  label: '运镜需求',
                  validator: _required,
                ),
                const SizedBox(height: 14),
                _TemplateTextField(
                  fieldKey: const Key('template-dialogue-field'),
                  controller: _dialogue,
                  label: '人物台词',
                  validator: _required,
                ),
                if (_editing) ...[
                  const SizedBox(height: 12),
                  Align(
                    alignment: Alignment.centerLeft,
                    child: Text(
                      '保存后模板版本由 v${widget.template!['version']} 升至 v${(widget.template!['version'] as int) + 1}',
                      style: Theme.of(context).textTheme.bodySmall,
                    ),
                  ),
                ],
              ],
            ),
          ),
        ),
      ),
      actions: [
        TextButton(
          onPressed: () => Navigator.pop(context),
          child: const Text('取消'),
        ),
        FilledButton(
          key: const Key('save-template-button'),
          onPressed: _save,
          child: Text(_editing ? '保存并递增版本' : '添加模板'),
        ),
      ],
    );
  }
}

class _TemplateTextField extends StatelessWidget {
  final Key? fieldKey;
  final TextEditingController controller;
  final String label;
  final String? Function(String?) validator;

  const _TemplateTextField({
    this.fieldKey,
    required this.controller,
    required this.label,
    required this.validator,
  });

  @override
  Widget build(BuildContext context) {
    return TextFormField(
      key: fieldKey,
      controller: controller,
      minLines: 2,
      maxLines: 4,
      decoration: InputDecoration(labelText: label, alignLabelWithHint: true),
      validator: validator,
    );
  }
}
