import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:file_selector/file_selector.dart';
import 'package:flutter/material.dart';

import '../app_state.dart';
import '../models.dart';
import '../responsive.dart';
import '../theme.dart';
import '../widgets/top_toast.dart';

class TemplatesPage extends StatefulWidget {
  final AppState state;
  const TemplatesPage({super.key, required this.state});

  @override
  State<TemplatesPage> createState() => _TemplatesPageState();
}

class _TemplatesPageState extends State<TemplatesPage> {
  static const _maxImportBytes = 1024 * 1024;

  final _search = TextEditingController();
  final Set<String> _detailLoading = {};
  bool _busy = false;

  AppState get st => widget.state;

  @override
  void initState() {
    super.initState();
    _search.text = st.templateQuery;
    if (st.templates.isEmpty && !st.templatesLoading) {
      unawaited(st.refreshTemplates());
    }
  }

  @override
  void dispose() {
    _search.dispose();
    super.dispose();
  }

  void _toast(String message, {bool error = false}) {
    if (!mounted) return;
    TopToast.show(context, message, error: error);
  }

  String _errorMessage(Object error) {
    final text = error.toString().trim();
    return text.isEmpty ? '操作失败，请重试' : text;
  }

  Future<void> _refresh({int? page, String? query}) async {
    if (_busy || st.templatesLoading) return;
    await st.refreshTemplates(page: page, query: query);
  }

  Future<void> _searchTemplates() async {
    if (_busy || st.templatesLoading) return;
    await st.refreshTemplates(page: 1, query: _search.text.trim());
  }

  Future<TemplateDetail?> _loadDetail(TemplateSummary summary) async {
    if (_detailLoading.contains(summary.id)) return null;
    setState(() => _detailLoading.add(summary.id));
    try {
      return await st.templateDetail(summary.id, summary.version);
    } catch (error) {
      _toast('模板详情读取失败：${_errorMessage(error)}', error: true);
      return null;
    } finally {
      if (mounted) setState(() => _detailLoading.remove(summary.id));
    }
  }

  Future<void> _editTemplate([TemplateSummary? summary]) async {
    if (_busy) return;
    final detail = summary == null ? null : await _loadDetail(summary);
    if (summary != null && detail == null || !mounted) return;
    final input = await showDialog<Map<String, dynamic>>(
      context: context,
      builder: (context) => _TemplateDialog(
        detail: detail,
        existingIds: [for (final item in st.templates) item.id],
      ),
    );
    if (input == null || !mounted || _busy) return;
    setState(() => _busy = true);
    try {
      final saved = summary == null
          ? await st.createTemplate(input)
          : await st.updateTemplate(summary.id, input);
      _toast(summary == null
          ? '模板 ${saved.template.id} 已创建为 v${saved.template.version}'
          : '模板已保存为 v${saved.template.version}；旧任务仍使用原快照');
    } catch (error) {
      _toast('模板保存失败：${_errorMessage(error)}', error: true);
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Future<void> _deleteTemplate(TemplateSummary summary) async {
    if (_busy) return;
    final confirmed = await showDialog<bool>(
      context: context,
      builder: (context) => AlertDialog(
        title: Text('删除模板 ${summary.name}'),
        content: Text(
          '确定删除 ${summary.id} 吗？删除后不再出现在当前模板目录，'
          '但历史版本仍会保留，可在「版本管理」中按模板 ID 读取；'
          '已创建的旧任务继续使用原模板快照，不受删除影响。',
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(context, false),
            child: const Text('取消'),
          ),
          FilledButton(
            key: const Key('delete-template-confirm'),
            onPressed: () => Navigator.pop(context, true),
            child: const Text('确认删除'),
          ),
        ],
      ),
    );
    if (confirmed != true || !mounted || _busy) return;
    setState(() => _busy = true);
    try {
      await st.deleteTemplate(summary.id);
      _toast('模板已删除；历史版本和旧任务快照均已保留');
    } catch (error) {
      _toast('模板删除失败：${_errorMessage(error)}', error: true);
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  TemplateSummary? get _selectedSummary {
    for (final item in st.templates) {
      if (item.id == st.selectedTemplateId) return item;
    }
    return null;
  }

  Future<void> _exportSelected() async {
    if (_busy) return;
    final summary = _selectedSummary;
    if (summary == null) {
      _toast('请先选择当前页中的一个模板', error: true);
      return;
    }
    setState(() => _busy = true);
    try {
      final location = await getSaveLocation(
        suggestedName: '${summary.id}-v${summary.version}.json',
        acceptedTypeGroups: const [
          XTypeGroup(label: 'JSON 文件', extensions: ['json']),
        ],
      );
      if (location == null) return;
      final data = await st.exportTemplate(summary.id, summary.version);
      final content = const JsonEncoder.withIndent('  ').convert(data);
      await File(location.path).writeAsBytes(utf8.encode(content), flush: true);
      _toast('模板 v${summary.version} 已导出到 ${location.path}');
    } catch (error) {
      _toast('模板导出失败：${_errorMessage(error)}', error: true);
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Future<void> _importTemplate() async {
    if (_busy) return;
    setState(() => _busy = true);
    try {
      final file = await openFile(
        acceptedTypeGroups: const [
          XTypeGroup(label: 'JSON 文件', extensions: ['json']),
        ],
      );
      if (file == null) return;
      final size = await file.length();
      if (size > _maxImportBytes) {
        throw const FormatException('JSON 文件不能超过 1 MiB');
      }
      final bytes = await file.readAsBytes();
      if (bytes.length > _maxImportBytes) {
        throw const FormatException('JSON 文件不能超过 1 MiB');
      }
      final decoded = jsonDecode(utf8.decode(bytes));
      if (decoded is! Map) {
        throw const FormatException('JSON 顶层必须是 object');
      }
      final detail = await st.importTemplate(decoded.cast<String, dynamic>());
      _toast('模板 ${detail.template.id} 已导入为 v${detail.template.version}');
    } catch (error) {
      _toast('模板导入失败：${_errorMessage(error)}', error: true);
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return ListenableBuilder(
      listenable: st,
      builder: (context, _) {
        final totalPages = st.templateTotal == 0
            ? 1
            : (st.templateTotal + st.templatePageSize - 1) ~/ st.templatePageSize;
        return CenteredContent(
          child: ListView(
            padding: const EdgeInsets.fromLTRB(28, 24, 28, 28),
            children: [
              Wrap(
                alignment: WrapAlignment.spaceBetween,
                crossAxisAlignment: WrapCrossAlignment.center,
                spacing: 16,
                runSpacing: 12,
                children: [
                  Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text(
                        '模板管理',
                        style: TextStyle(
                          fontSize: 21,
                          fontWeight: FontWeight.w700,
                          color: t.ink,
                        ),
                      ),
                      const SizedBox(height: 4),
                      Text(
                        '模板在本地编辑和浏览，支持离线操作；每次保存都会追加不可变版本。',
                        style: TextStyle(fontSize: 12.5, color: t.dim),
                      ),
                    ],
                  ),
                  Wrap(
                    spacing: 8,
                    runSpacing: 8,
                    children: [
                      OutlinedButton.icon(
                        key: const Key('import-template-button'),
                        onPressed: _busy ? null : _importTemplate,
                        icon: const Icon(Icons.file_open_outlined, size: 17),
                        label: const Text('导入 JSON'),
                      ),
                      OutlinedButton.icon(
                        key: const Key('export-template-button'),
                        onPressed: _busy || _selectedSummary == null
                            ? null
                            : _exportSelected,
                        icon: const Icon(Icons.download_outlined, size: 17),
                        label: const Text('导出当前版本'),
                      ),
                      FilledButton.icon(
                        key: const Key('add-template-button'),
                        onPressed: _busy ? null : () => _editTemplate(),
                        icon: const Icon(Icons.add, size: 18),
                        label: const Text('新建模板'),
                      ),
                    ],
                  ),
                ],
              ),
              const SizedBox(height: 18),
              Card(
                child: Padding(
                  padding: const EdgeInsets.all(20),
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      LayoutBuilder(
                        builder: (context, constraints) {
                          final compact = constraints.maxWidth < 620;
                          final field = TextField(
                            key: const Key('template-search-field'),
                            controller: _search,
                            enabled: !_busy,
                            decoration: const InputDecoration(
                              labelText: '搜索模板',
                              hintText: '输入模板名称或 ID',
                              prefixIcon: Icon(Icons.search, size: 19),
                            ),
                            onSubmitted: (_) => _searchTemplates(),
                          );
                          final button = FilledButton.icon(
                            key: const Key('template-search-button'),
                            onPressed: _busy || st.templatesLoading
                                ? null
                                : _searchTemplates,
                            icon: const Icon(Icons.search, size: 17),
                            label: const Text('搜索'),
                          );
                          if (compact) {
                            return Column(
                              crossAxisAlignment: CrossAxisAlignment.stretch,
                              children: [
                                field,
                                const SizedBox(height: 10),
                                Align(alignment: Alignment.centerRight, child: button),
                              ],
                            );
                          }
                          return Row(children: [
                            Expanded(child: field),
                            const SizedBox(width: 10),
                            button,
                            const SizedBox(width: 4),
                            IconButton(
                              key: const Key('template-refresh-button'),
                              tooltip: '刷新当前页',
                              onPressed: _busy || st.templatesLoading
                                  ? null
                                  : () => _refresh(),
                              icon: const Icon(Icons.refresh, size: 20),
                            ),
                          ]);
                        },
                      ),
                      const SizedBox(height: 18),
                      if (st.templatesError.isNotEmpty)
                        _TemplateError(
                          message: st.templatesError,
                          onRetry: _busy ? null : () => _refresh(),
                        )
                      else if (st.templatesLoading && st.templates.isEmpty)
                        const Padding(
                          padding: EdgeInsets.symmetric(vertical: 36),
                          child: Center(child: CircularProgressIndicator()),
                        )
                      else if (st.templates.isEmpty)
                        Container(
                          width: double.infinity,
                          padding: const EdgeInsets.symmetric(vertical: 34),
                          decoration: BoxDecoration(
                            color: t.bg,
                            borderRadius: BorderRadius.circular(8),
                          ),
                          child: Text(
                            st.templateQuery.isEmpty
                                ? '暂无模板，点击“新建模板”开始配置'
                                : '没有符合搜索条件的模板',
                            textAlign: TextAlign.center,
                            style: TextStyle(fontSize: 12.5, color: t.faint),
                          ),
                        )
                      else
                        for (var index = 0; index < st.templates.length; index++) ...[
                          _TemplateRow(
                            summary: st.templates[index],
                            selected: st.selectedTemplateId == st.templates[index].id,
                            busy: _busy,
                            loading: _detailLoading.contains(st.templates[index].id),
                            onSelect: () => st.selectTemplate(st.templates[index].id),
                            onEdit: () => _editTemplate(st.templates[index]),
                            onDelete: () => _deleteTemplate(st.templates[index]),
                          ),
                          if (index + 1 < st.templates.length) const SizedBox(height: 8),
                        ],
                      if (st.templatesLoading && st.templates.isNotEmpty)
                        const Padding(
                          padding: EdgeInsets.only(top: 12),
                          child: LinearProgressIndicator(minHeight: 2),
                        ),
                      if (st.templateTotal > 0)
                        Padding(
                          padding: const EdgeInsets.only(top: 16),
                          child: Wrap(
                            alignment: WrapAlignment.spaceBetween,
                            crossAxisAlignment: WrapCrossAlignment.center,
                            spacing: 16,
                            runSpacing: 12,
                            children: [
                              Text(
                                '共 ${st.templateTotal} 个模板 · 每页 ${st.templatePageSize} 条',
                                style: TextStyle(fontSize: 12, color: t.dim),
                              ),
                              Row(
                                mainAxisSize: MainAxisSize.min,
                                children: [
                                  OutlinedButton(
                                    key: const Key('template-previous-page'),
                                    onPressed: _busy || st.templatesLoading || st.templatePage <= 1
                                        ? null
                                        : () => _refresh(page: st.templatePage - 1),
                                    child: const Text('上一页'),
                                  ),
                                  Padding(
                                    padding: const EdgeInsets.symmetric(horizontal: 12),
                                    child: Text(
                                      '第 ${st.templatePage} / $totalPages 页',
                                      style: TextStyle(fontSize: 12.5, color: t.dim),
                                    ),
                                  ),
                                  OutlinedButton(
                                    key: const Key('template-next-page'),
                                    onPressed: _busy ||
                                            st.templatesLoading ||
                                            st.templatePage >= totalPages
                                        ? null
                                        : () => _refresh(page: st.templatePage + 1),
                                    child: const Text('下一页'),
                                  ),
                                ],
                              ),
                            ],
                          ),
                        ),
                    ],
                  ),
                ),
              ),
            ],
          ),
        );
      },
    );
  }
}

class _TemplateError extends StatelessWidget {
  final String message;
  final VoidCallback? onRetry;
  const _TemplateError({required this.message, this.onRetry});

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Container(
      padding: const EdgeInsets.all(14),
      decoration: BoxDecoration(
        color: t.dangerSoft,
        borderRadius: BorderRadius.circular(8),
      ),
      child: Row(children: [
        Expanded(
          child: Text(
            '模板列表读取失败：$message',
            style: TextStyle(fontSize: 12.5, color: t.danger),
          ),
        ),
        TextButton(onPressed: onRetry, child: const Text('重试')),
      ]),
    );
  }
}

class _TemplateRow extends StatelessWidget {
  final TemplateSummary summary;
  final bool selected;
  final bool busy;
  final bool loading;
  final VoidCallback onSelect;
  final VoidCallback onEdit;
  final VoidCallback onDelete;

  const _TemplateRow({
    required this.summary,
    required this.selected,
    required this.busy,
    required this.loading,
    required this.onSelect,
    required this.onEdit,
    required this.onDelete,
  });

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Container(
      key: Key('template-row-${summary.id}'),
      decoration: BoxDecoration(
        color: selected ? t.primarySoft : t.bg,
        border: Border.all(color: selected ? t.primary : Colors.transparent),
        borderRadius: BorderRadius.circular(8),
      ),
      child: Row(children: [
        Expanded(
          child: InkWell(
            key: Key('select-template-${summary.id}'),
            onTap: busy ? null : onSelect,
            borderRadius: BorderRadius.circular(8),
            child: Padding(
              padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 12),
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Text(
                    summary.name,
                    style: TextStyle(
                      fontSize: 13.5,
                      fontWeight: FontWeight.w700,
                      color: selected ? t.primaryInk : t.ink,
                    ),
                  ),
                  const SizedBox(height: 4),
                  Text(
                    '${summary.id} · 当前 v${summary.version}'
                    '${summary.savedAt == null ? '' : ' · ${formatTaskTime(summary.savedAt!)}'}',
                    style: TextStyle(fontSize: 11.5, color: t.faint),
                  ),
                ],
              ),
            ),
          ),
        ),
        if (loading)
          const Padding(
            padding: EdgeInsets.symmetric(horizontal: 16),
            child: SizedBox(
              width: 20,
              height: 20,
              child: CircularProgressIndicator(strokeWidth: 2),
            ),
          )
        else ...[
          IconButton(
            key: Key('edit-template-${summary.id}'),
            onPressed: busy ? null : onEdit,
            tooltip: '编辑模板',
            icon: const Icon(Icons.edit_outlined, size: 19),
          ),
          IconButton(
            key: Key('delete-template-${summary.id}'),
            onPressed: busy ? null : onDelete,
            tooltip: '删除模板',
            icon: Icon(Icons.delete_outline, size: 19, color: t.danger),
          ),
          const SizedBox(width: 6),
        ],
      ]),
    );
  }
}

class _TemplateDialog extends StatefulWidget {
  final TemplateDetail? detail;
  final List<String> existingIds;
  const _TemplateDialog({required this.detail, required this.existingIds});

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

  bool get _editing => widget.detail != null;

  @override
  void initState() {
    super.initState();
    final template = widget.detail?.template;
    _id = TextEditingController(text: template?.id ?? '');
    _name = TextEditingController(text: template?.name ?? '');
    _visual = TextEditingController(text: template?.visualRequirement ?? '');
    _camera = TextEditingController(text: template?.cameraRequirement ?? '');
    _dialogue = TextEditingController(text: template?.dialogueText ?? '');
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
    final generation = widget.detail?.generation ?? const GenerationConfig();
    Navigator.pop(context, <String, dynamic>{
      'id': _id.text.trim(),
      'name': _name.text.trim(),
      'visual_requirement': _visual.text.trim(),
      'camera_requirement': _camera.text.trim(),
      'dialogue_text': _dialogue.text.trim(),
      'generation': generation.toJson(),
    });
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final version = widget.detail?.template.version ?? 0;
    return AlertDialog(
      title: Text(_editing ? '编辑模板' : '新建模板'),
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
                        style: TextStyle(color: _editing ? t.faint : t.ink),
                        decoration: InputDecoration(
                          labelText: '模板 ID',
                          filled: true,
                          fillColor: t.surface,
                          disabledBorder: OutlineInputBorder(
                            borderRadius: BorderRadius.circular(AppConst.radiusCtrl),
                            borderSide: BorderSide(color: t.border),
                          ),
                        ),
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
                const SizedBox(height: 12),
                Align(
                  alignment: Alignment.centerLeft,
                  child: Text(
                    _editing
                        ? '将携带当前生成配置保存，模板版本由 v$version 升至 v${version + 1}；旧任务不变。'
                        : '将携带默认生成配置创建模板，之后可在「生成配置」页调整。',
                    style: TextStyle(fontSize: 11.5, color: t.dim, height: 1.45),
                  ),
                ),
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
          child: Text(_editing ? '保存并追加版本' : '创建模板'),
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
