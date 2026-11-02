import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../api.dart';
import '../config_def.dart';
import '../params_store.dart';
import '../responsive.dart';
import '../state.dart';
import '../theme.dart';
import '../widgets/param_field.dart';
import '../widgets/top_toast.dart';
import 'config_form_page.dart';

enum V3PublishSection { templates, generation }

class V3PublishPage extends StatefulWidget {
  final AdminState state;
  final ConfigStore store;
  final V3PublishSection section;

  const V3PublishPage({
    super.key,
    required this.state,
    required this.store,
    required this.section,
  });

  @override
  State<V3PublishPage> createState() => _V3PublishPageState();
}

class _V3PublishPageState extends State<V3PublishPage> {
  static const _pageSize = 50;

  List<Map<String, dynamic>> _summaries = const [];
  final Map<String, Map<String, dynamic>> _details = {};
  final Set<String> _detailLoading = {};
  int _summaryVersion = -1;
  int _page = 1;
  int _total = 0;
  int _totalPages = 1;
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

  Future<void> _loadSummaries([int? requestedPage]) async {
    if (_summaryLoading || !mounted) return;
    final version = store.version;
    final page = requestedPage ?? _page;
    setState(() {
      _summaryLoading = true;
      _summaryError = '';
      if (_summaryVersion != version) _details.clear();
    });
    try {
      final result = version == 0
          ? null
          : await widget.state.api.v3TemplateSummaries(
              version: version,
              page: page,
              pageSize: _pageSize,
            );
      if (!mounted) return;
      setState(() {
        _summaries = result?.templates ?? const [];
        _summaryVersion = version;
        _page = result?.page ?? 1;
        _total = result?.total ?? 0;
        _totalPages = result?.totalPages ?? 1;
      });
    } on ApiException catch (error) {
      if (!mounted) return;
      setState(() {
        _summaryVersion = version;
        _summaries = version == 0 ? const [] : _summaries;
        _summaryError = error.code == 'NO_PARAMS' ? '' : error.message;
        if (error.code == 'NO_PARAMS') {
          _summaries = const [];
          _page = 1;
          _total = 0;
          _totalPages = 1;
        }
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

  Future<void> _goToPage(int page) async {
    if (_summaryLoading || _busy || page < 1 || page > _totalPages || page == _page) return;
    await _loadSummaries(page);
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

  List<String> get _configuredTemplateIds {
    final raw = getPath(store.data, 'server.templates');
    if (raw is List) {
      return [
        for (final item in raw)
          if (item is String)
            item
          else if (item is Map && item['id'] is String)
            item['id'] as String,
      ];
    }
    return [for (final item in _summaries) item['id'] as String];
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
        existingIds: _configuredTemplateIds,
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

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return ListenableBuilder(
      listenable: store,
      builder: (context, _) => CenteredContent(
        child: Column(
          children: [
            Padding(
              padding: const EdgeInsets.fromLTRB(28, 24, 28, 0),
              child: Column(
                children: [
                  Row(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Expanded(
                        child: Column(
                          crossAxisAlignment: CrossAxisAlignment.start,
                          children: [
                            Text(
                              widget.section == V3PublishSection.templates
                                  ? '模板管理'
                                  : '生成配置',
                              style: TextStyle(
                                fontSize: 21,
                                fontWeight: FontWeight.w700,
                                color: t.ink,
                              ),
                            ),
                            const SizedBox(height: 4),
                            Text(
                              '模板与生成参数均随配置版本发布；已创建任务继续使用原快照。',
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
                ],
              ),
            ),
            Expanded(
              child: store.loading && store.data.isEmpty
                  ? const Center(child: CircularProgressIndicator())
                  : widget.section == V3PublishSection.templates
                      ? ListView(
                          padding: const EdgeInsets.all(28),
                          children: [
                            _TemplateCard(
                              templates: _summaries,
                              loading: _summaryLoading,
                              error: _summaryError,
                              busy: _busy,
                              detailLoading: _detailLoading,
                              page: _page,
                              pageSize: _pageSize,
                              total: _total,
                              totalPages: _totalPages,
                              onPage: _goToPage,
                              onRetry: _loadSummaries,
                              onAdd: _editTemplate,
                              onView: _viewTemplate,
                              onEdit: _editTemplate,
                              onDelete: _deleteTemplate,
                            ),
                          ],
                        )
                      : ListView(
                          padding: const EdgeInsets.all(28),
                          children: [_GenerationConfigCard(store: store)],
                        ),
            ),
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
  final int page;
  final int pageSize;
  final int total;
  final int totalPages;
  final Future<void> Function(int page) onPage;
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
    required this.page,
    required this.pageSize,
    required this.total,
    required this.totalPages,
    required this.onPage,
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
                        '分页显示标题与索引；编辑已有模板会递增模板版本。',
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
            if (error.isEmpty && total > 0)
              Padding(
                padding: const EdgeInsets.only(top: 16),
                child: Wrap(
                  alignment: WrapAlignment.spaceBetween,
                  crossAxisAlignment: WrapCrossAlignment.center,
                  spacing: 16,
                  runSpacing: 12,
                  children: [
                    Text('共 $total 个模板 · 每页 $pageSize 条', style: TextStyle(fontSize: 12, color: t.dim)),
                    Row(
                      mainAxisSize: MainAxisSize.min,
                      children: [
                        OutlinedButton(
                          key: const Key('template-previous-page'),
                          onPressed: loading || busy || page <= 1 ? null : () => onPage(page - 1),
                          child: const Text('上一页'),
                        ),
                        Padding(
                          padding: const EdgeInsets.symmetric(horizontal: 12),
                          child: Text('第 $page / $totalPages 页', style: TextStyle(fontSize: 12.5, color: t.dim)),
                        ),
                        OutlinedButton(
                          key: const Key('template-next-page'),
                          onPressed: loading || busy || page >= totalPages ? null : () => onPage(page + 1),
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

const _generationResolutions = ['480p', '768P', '1080p', '2K'];
const _generationRatios = ['adaptive', '21:9', '16:9', '4:3', '1:1', '3:4', '9:16'];

class _GenerationConfigCard extends StatelessWidget {
  final ConfigStore store;

  const _GenerationConfigCard({required this.store});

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
    final resolution = _generationResolutions.where((item) => !current.contains(item)).firstOrNull;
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

  Widget _section(BuildContext context, String title, String subtitle, List<Widget> children) {
    final t = context.tokens;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Text(
          title,
          style: TextStyle(fontSize: 15, fontWeight: FontWeight.w700, color: t.ink),
        ),
        const SizedBox(height: 4),
        Text(subtitle, style: TextStyle(fontSize: 12, color: t.dim)),
        const SizedBox(height: 12),
        ...children,
      ],
    );
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final resolutions = _options('server.allowed_resolutions', _generationResolutions);
    final ratios = _options('server.allowed_ratios', _generationRatios);
    final outputs = _options(
      'server.allowed_output_resolutions',
      const ['original', '720P', '1080P', '2K', '4K'],
    );
    final duration = _duration;
    final minimum = duration['min'] is num ? (duration['min'] as num).toInt() : 4;
    final maximum = duration['max'] is num ? (duration['max'] as num).toInt() : 30;
    final defaultDuration = duration['default'] is num ? (duration['default'] as num).toInt() : 8;
    final defaultOutput = getPath(store.data, 'server.default_output_resolution') as String? ?? 'original';

    return Card(
      child: Padding(
        padding: const EdgeInsets.all(20),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            _section(
              context,
              'AI生成分辨率（按秒计费）',
              '任务费用 = 每秒 credit × 生成时长；分辨率单价在创建任务时由服务端校验并冻结。',
              [
                for (final resolution in resolutions)
                  Padding(
                    padding: const EdgeInsets.only(bottom: 12),
                    child: Container(
                      key: Key('resolution-row-$resolution'),
                      padding: const EdgeInsets.all(12),
                      decoration: BoxDecoration(
                        color: t.bg,
                        border: Border.all(color: t.border),
                        borderRadius: BorderRadius.circular(12),
                      ),
                      child: Row(
                        crossAxisAlignment: CrossAxisAlignment.start,
                        children: [
                          SizedBox(
                            width: 240,
                            child: StyledDropdown(
                              key: Key('resolution-$resolution'),
                              value: resolution,
                              options: [
                                resolution,
                                for (final item in _generationResolutions)
                                  if (item != resolution && !resolutions.contains(item)) item,
                              ],
                              onChanged: (value) => _changeResolution(resolution, value),
                            ),
                          ),
                          const SizedBox(width: 16),
                          SizedBox(
                            width: 220,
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
                          const SizedBox(width: 16),
                          Padding(
                            padding: const EdgeInsets.only(top: 8),
                            child: OutlinedButton(
                              key: Key('remove-resolution-$resolution'),
                              onPressed: () => _removeResolution(context, resolution),
                              child: const Text('移除'),
                            ),
                          ),
                        ],
                      ),
                    ),
                  ),
                Row(
                  children: [
                    OutlinedButton(
                      key: const Key('add-resolution'),
                      onPressed: () => _addResolution(context),
                      child: const Text('添加分辨率'),
                    ),
                    const SizedBox(width: 16),
                    Text(
                      '已添加 ${resolutions.length}/${_generationResolutions.length} 种',
                      style: TextStyle(fontSize: 12, color: t.faint),
                    ),
                  ],
                ),
              ],
            ),
            const SizedBox(height: 14),
            Divider(color: t.border),
            const SizedBox(height: 14),
            _section(context, '时长', '用户版只能在最小与最大时长之间选择，默认时长也必须落在范围内。', [
              Wrap(
                spacing: 16,
                runSpacing: 12,
                children: [
                  for (final field in [
                    ('min', '最短时长（秒）', minimum, 4, defaultDuration),
                    ('default', '默认时长（秒）', defaultDuration, minimum, maximum),
                    ('max', '最长时长（秒）', maximum, defaultDuration, 30),
                  ])
                    SizedBox(
                      width: 180,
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
              ),
            ]),
            const SizedBox(height: 14),
            Divider(color: t.border),
            const SizedBox(height: 14),
            _section(context, '画面比例', '至少开放一种；新建任务只能选择这里允许的比例。', [
              Wrap(
                spacing: 8,
                children: [
                  for (final ratio in _generationRatios)
                    SizedBox(
                      width: 136,
                      child: CheckboxListTile(
                        key: Key('ratio-$ratio'),
                        value: ratios.contains(ratio),
                        onChanged: (value) => _toggleRatio(context, ratio, value ?? false),
                        title: Text(ratio == 'adaptive' ? '自动' : ratio),
                        controlAffinity: ListTileControlAffinity.leading,
                        contentPadding: EdgeInsets.zero,
                      ),
                    ),
                ],
              ),
            ]),
            const SizedBox(height: 14),
            Divider(color: t.border),
            const SizedBox(height: 14),
            _section(context, '成品分辨率（本地转换）', '仅在下载后由用户版本地转换，不进入上游请求，也不改变 credit；已创建任务沿用原设置。', [
              Wrap(
                spacing: 8,
                children: [
                  for (final resolution in const ['original', '720P', '1080P', '2K', '4K'])
                    SizedBox(
                      width: 180,
                      child: CheckboxListTile(
                        key: Key('output-$resolution'),
                        value: outputs.contains(resolution),
                        onChanged: (value) => _toggleOutput(context, resolution, value ?? false),
                        title: Text(_outputLabel(resolution)),
                        controlAffinity: ListTileControlAffinity.leading,
                        contentPadding: EdgeInsets.zero,
                      ),
                    ),
                ],
              ),
              const SizedBox(height: 8),
              SizedBox(
                width: 240,
                child: StyledDropdown(
                  key: const Key('default-output-resolution'),
                  value: defaultOutput,
                  options: outputs,
                  labelOf: _outputLabel,
                  decoration: const InputDecoration(labelText: '默认成品分辨率'),
                  onChanged: (value) {
                    if (value != null) store.editFromForm('server.default_output_resolution', value);
                  },
                ),
              ),
            ]),
          ],
        ),
      ),
    );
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
    return TextFormField(
      key: widget.fieldKey,
      controller: _controller,
      keyboardType: TextInputType.number,
      inputFormatters: [FilteringTextInputFormatter.digitsOnly],
      autovalidateMode: AutovalidateMode.onUserInteraction,
      style: TextStyle(fontSize: 13, color: t.ink),
      decoration: InputDecoration(
        labelText: widget.label,
        helperText: maximum == null ? null : '${widget.minimum}–$maximum',
        helperMaxLines: 1,
        helperStyle: TextStyle(fontSize: 11, color: t.faint),
        errorMaxLines: 1,
        errorStyle: const TextStyle(fontSize: 11),
      ),
      validator: (text) {
        if (int.tryParse(text ?? '') == null) return '请输入整数';
        if (_validValue(text ?? '') == null) {
          return maximum == null ? '请输入自然数' : '请输入 ${widget.minimum}–$maximum 的整数';
        }
        return null;
      },
      onChanged: (text) {
        final value = _validValue(text);
        if (value != null && value != widget.value) widget.onChanged(value);
      },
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
