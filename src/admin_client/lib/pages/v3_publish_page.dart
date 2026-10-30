import 'package:flutter/material.dart';

import '../api.dart';
import '../config_def.dart';
import '../params_store.dart';
import '../responsive.dart';
import '../state.dart';
import '../theme.dart';
import '../widgets/top_toast.dart';
import 'config_form_page.dart';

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
  List<Map<String, dynamic>> _summaries = const [];
  final Map<String, Map<String, dynamic>> _details = {};
  final Set<String> _detailLoading = {};
  int _summaryVersion = -1;
  bool _summaryLoading = false;
  bool _busy = false;
  String _summaryError = '';

  ConfigStore get store => widget.store;

  @override
  void initState() {
    super.initState();
    store.addListener(_onStore);
    // ignore: discarded_futures
    _initialize();
  }

  @override
  void dispose() {
    store.removeListener(_onStore);
    super.dispose();
  }

  Future<void> _initialize() async {
    await store.ensureLoaded();
    if (mounted) await _loadSummaries();
  }

  void _onStore() {
    if (!store.loading &&
        !store.loadFailed &&
        store.version != _summaryVersion &&
        !_summaryLoading) {
      // ignore: discarded_futures
      _loadSummaries();
    }
  }

  Future<void> _loadSummaries() async {
    if (_summaryLoading || !mounted) return;
    final version = store.version;
    setState(() {
      _summaryLoading = true;
      _summaryError = '';
      if (_summaryVersion != version) _details.clear();
    });
    try {
      final items = version == 0
          ? <Map<String, dynamic>>[]
          : await widget.state.api.v3TemplateSummaries(version: version);
      if (!mounted) return;
      setState(() {
        _summaries = items;
        _summaryVersion = version;
      });
    } on ApiException catch (error) {
      if (!mounted) return;
      setState(() {
        _summaryVersion = version;
        _summaries = version == 0 ? const [] : _summaries;
        _summaryError = error.code == 'NO_PARAMS' ? '' : error.message;
        if (error.code == 'NO_PARAMS') _summaries = const [];
      });
    } catch (error) {
      if (!mounted) return;
      setState(() {
        _summaryVersion = version;
        _summaryError = '$error';
      });
    } finally {
      if (mounted) {
        setState(() => _summaryLoading = false);
        if (_summaryVersion != store.version && !store.loading) {
          // ignore: discarded_futures
          _loadSummaries();
        }
      }
    }
  }

  Future<Map<String, dynamic>?> _templateDetail(String id) async {
    final cached = _details[id];
    if (cached != null) return cached;
    if (_detailLoading.contains(id)) return null;
    final version = store.version;
    setState(() => _detailLoading.add(id));
    try {
      final detail = await widget.state.api.v3TemplateDetail(
        id,
        version: version,
      );
      if (!mounted) return null;
      if (version != store.version) {
        TopToast.show(context, '配置版本已更新，请重新打开模板详情', error: true);
        return null;
      }
      setState(() => _details[id] = detail);
      return detail;
    } on ApiException catch (error) {
      if (mounted) {
        TopToast.show(
          context,
          '模板详情加载失败[${error.code}]: ${error.message}',
          error: true,
        );
      }
      return null;
    } catch (error) {
      if (mounted) TopToast.show(context, '模板详情加载失败:$error', error: true);
      return null;
    } finally {
      if (mounted) setState(() => _detailLoading.remove(id));
    }
  }

  Future<void> _viewTemplate(Map<String, dynamic> summary) async {
    final detail = await _templateDetail(summary['id'] as String);
    if (detail == null || !mounted) return;
    await showDialog<void>(
      context: context,
      builder: (context) => _TemplateDetailDialog(template: detail),
    );
  }

  Future<void> _editTemplate([Map<String, dynamic>? summary]) async {
    if (_busy) return;
    final detail = summary == null
        ? null
        : await _templateDetail(summary['id'] as String);
    if (summary != null && detail == null || !mounted) return;
    final result = await showDialog<Map<String, dynamic>>(
      context: context,
      builder: (context) => _TemplateDialog(
        template: detail,
        existingIds: [for (final item in _summaries) item['id'] as String],
      ),
    );
    if (result == null || !mounted) return;
    setState(() => _busy = true);
    try {
      final version = await widget.state.api.putV3Template(
        result,
        baseVersion: store.version,
      );
      if (!mounted) return;
      await store.load();
      if (!mounted) return;
      await _loadSummaries();
      if (mounted) TopToast.show(context, '模板已保存并发布为配置 v$version');
    } on ApiException catch (error) {
      if (mounted) {
        TopToast.show(
          context,
          '模板保存失败[${error.code}]: ${error.message}',
          error: true,
        );
      }
    } catch (error) {
      if (mounted) TopToast.show(context, '模板保存失败:$error', error: true);
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Future<void> _deleteTemplate(Map<String, dynamic> summary) async {
    if (_busy) return;
    final id = summary['id'] as String;
    final ok = await showDialog<bool>(
      context: context,
      builder: (context) => AlertDialog(
        title: Text('删除模板 ${summary['name']}'),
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
    setState(() => _busy = true);
    try {
      final version = await widget.state.api.deleteV3Template(
        id,
        baseVersion: store.version,
      );
      if (!mounted) return;
      await store.load();
      if (!mounted) return;
      await _loadSummaries();
      if (mounted) TopToast.show(context, '模板已删除并发布为配置 v$version');
    } on ApiException catch (error) {
      if (mounted) {
        TopToast.show(
          context,
          '模板删除失败[${error.code}]: ${error.message}',
          error: true,
        );
      }
    } catch (error) {
      if (mounted) TopToast.show(context, '模板删除失败:$error', error: true);
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  List<String> get _resolutions {
    final raw = getPath(store.data, 'server.allowed_resolutions');
    if (raw is! List) return const ['768P', '2K'];
    return [for (final item in raw) if (item is String) item];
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
                        '配置只保存模板索引；标题批量加载，完整内容在查看或编辑时读取。',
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
                templates: _summaries,
                loading: _summaryLoading,
                error: _summaryError,
                busy: _busy,
                detailLoading: _detailLoading,
                onRetry: _loadSummaries,
                onAdd: _editTemplate,
                onView: _viewTemplate,
                onEdit: _editTemplate,
                onDelete: _deleteTemplate,
              ),
              const SizedBox(height: 16),
              _ResolutionCard(
                selected: _resolutions,
                onChanged: _toggleResolution,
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
  final bool loading;
  final bool busy;
  final String error;
  final Set<String> detailLoading;
  final Future<void> Function() onRetry;
  final Future<void> Function([Map<String, dynamic>? template]) onAdd;
  final Future<void> Function(Map<String, dynamic> template) onView;
  final Future<void> Function(Map<String, dynamic> template) onEdit;
  final Future<void> Function(Map<String, dynamic> template) onDelete;

  const _TemplateCard({
    required this.templates,
    required this.loading,
    required this.busy,
    required this.error,
    required this.detailLoading,
    required this.onRetry,
    required this.onAdd,
    required this.onView,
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
                        '日常列表仅显示标题与索引；编辑已有模板会递增模板版本。',
                        style: TextStyle(fontSize: 12, color: t.dim),
                      ),
                    ],
                  ),
                ),
                FilledButton.icon(
                  key: const Key('add-template-button'),
                  onPressed: busy ? null : () => onAdd(),
                  icon: const Icon(Icons.add, size: 18),
                  label: const Text('添加模板'),
                ),
              ],
            ),
            const SizedBox(height: 16),
            if (error.isNotEmpty)
              Container(
                width: double.infinity,
                padding: const EdgeInsets.all(14),
                decoration: BoxDecoration(
                  color: t.dangerSoft,
                  borderRadius: BorderRadius.circular(8),
                ),
                child: Row(
                  children: [
                    Expanded(
                      child: Text(
                        '模板标题加载失败：$error',
                        style: TextStyle(fontSize: 12.5, color: t.danger),
                      ),
                    ),
                    TextButton(onPressed: onRetry, child: const Text('重试')),
                  ],
                ),
              )
            else if (loading && templates.isEmpty)
              const Padding(
                padding: EdgeInsets.symmetric(vertical: 28),
                child: Center(child: CircularProgressIndicator()),
              )
            else if (templates.isEmpty)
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
                  busy: busy,
                  loading: detailLoading.contains(template['id']),
                  onView: () => onView(template),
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
  final bool busy;
  final bool loading;
  final VoidCallback onView;
  final VoidCallback onEdit;
  final VoidCallback onDelete;

  const _TemplateRow({
    required this.template,
    required this.busy,
    required this.loading,
    required this.onView,
    required this.onEdit,
    required this.onDelete,
  });

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final id = template['id'] as String;
    return Container(
      key: Key('template-row-$id'),
      padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 8),
      decoration: BoxDecoration(
        color: t.bg,
        borderRadius: BorderRadius.circular(8),
      ),
      child: Row(
        children: [
          Expanded(
            child: InkWell(
              key: Key('view-template-$id'),
              onTap: busy || loading ? null : onView,
              borderRadius: BorderRadius.circular(6),
              child: Padding(
                padding: const EdgeInsets.symmetric(vertical: 5),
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
                      '$id · 模板 v${template['version']}',
                      style: TextStyle(fontSize: 11.5, color: t.faint),
                    ),
                  ],
                ),
              ),
            ),
          ),
          if (loading)
            const SizedBox(
              width: 20,
              height: 20,
              child: CircularProgressIndicator(strokeWidth: 2),
            )
          else ...[
            IconButton(
              key: Key('edit-template-$id'),
              onPressed: busy ? null : onEdit,
              tooltip: '编辑模板',
              icon: const Icon(Icons.edit_outlined, size: 19),
            ),
            IconButton(
              key: Key('delete-template-$id'),
              onPressed: busy ? null : onDelete,
              tooltip: '删除模板',
              icon: Icon(Icons.delete_outline, size: 19, color: t.danger),
            ),
          ],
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

class _TemplateDetailDialog extends StatelessWidget {
  final Map<String, dynamic> template;

  const _TemplateDetailDialog({required this.template});

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return AlertDialog(
      key: const Key('template-detail-dialog'),
      title: Text(template['name'] as String),
      content: SizedBox(
        width: 620,
        child: SingleChildScrollView(
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Text(
                '${template['id']} · 模板 v${template['version']}',
                style: TextStyle(fontSize: 12, color: t.faint),
              ),
              const SizedBox(height: 18),
              _TemplateDetailText(
                label: '画面需求',
                value: template['visual_requirement'] as String,
              ),
              const SizedBox(height: 14),
              _TemplateDetailText(
                label: '运镜需求',
                value: template['camera_requirement'] as String,
              ),
              const SizedBox(height: 14),
              _TemplateDetailText(
                label: '人物台词',
                value: template['dialogue_text'] as String,
              ),
            ],
          ),
        ),
      ),
      actions: [
        FilledButton(
          onPressed: () => Navigator.pop(context),
          child: const Text('关闭'),
        ),
      ],
    );
  }
}

class _TemplateDetailText extends StatelessWidget {
  final String label;
  final String value;

  const _TemplateDetailText({required this.label, required this.value});

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Text(
          label,
          style: TextStyle(
            fontSize: 12.5,
            fontWeight: FontWeight.w700,
            color: t.ink,
          ),
        ),
        const SizedBox(height: 6),
        Container(
          width: double.infinity,
          padding: const EdgeInsets.all(12),
          decoration: BoxDecoration(
            color: t.bg,
            borderRadius: BorderRadius.circular(8),
          ),
          child: SelectableText(
            value,
            style: TextStyle(fontSize: 12.5, height: 1.55, color: t.ink),
          ),
        ),
      ],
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
    Navigator.pop(context, <String, dynamic>{
      'id': _id.text.trim(),
      'name': _name.text.trim(),
      'visual_requirement': _visual.text.trim(),
      'camera_requirement': _camera.text.trim(),
      'dialogue_text': _dialogue.text.trim(),
    });
  }

  @override
  Widget build(BuildContext context) {
    final version = widget.template?['version'] as int? ?? 0;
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
                      '保存后模板版本由 v$version 升至 v${version + 1}',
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
