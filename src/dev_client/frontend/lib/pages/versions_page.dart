import 'dart:async';
import 'dart:convert';
import 'dart:math' as math;

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../app_state.dart';
import '../diff.dart';
import '../models.dart';
import '../responsive.dart';
import '../theme.dart';
import '../widgets/styled_dropdown.dart';
import '../widgets/top_toast.dart';

class VersionsPage extends StatefulWidget {
  final AppState state;
  const VersionsPage({super.key, required this.state});

  @override
  State<VersionsPage> createState() => _VersionsPageState();
}

class _VersionsPageState extends State<VersionsPage> {
  final _id = TextEditingController();

  String _activeId = '';
  List<TemplateSummary> _history = const [];
  String _historyError = '';
  bool _historyLoading = false;
  bool _busy = false;
  List<int> _picked = const [];
  final Map<int, TemplateDetail> _details = {};
  final Set<int> _detailLoading = {};
  final Map<int, String> _detailErrors = {};
  TemplateDiff? _diff;
  String _diffError = '';
  bool _diffLoading = false;
  int _historySerial = 0;
  int _diffSerial = 0;

  AppState get st => widget.state;
  bool get _comparing => _picked.length == 2;
  int get _base => _comparing ? math.min(_picked[0], _picked[1]) : -1;
  int get _target => _comparing ? math.max(_picked[0], _picked[1]) : -1;

  @override
  void initState() {
    super.initState();
    _activeId = st.selectedTemplateId;
    _id.text = _activeId;
    if (_activeId.isNotEmpty) unawaited(_loadHistory(id: _activeId));
  }

  @override
  void dispose() {
    _historySerial++;
    _diffSerial++;
    _id.dispose();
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

  Future<void> _loadHistory({String? id, int? preferredVersion}) async {
    final requestedId = (id ?? _id.text).trim();
    if (requestedId.isEmpty) {
      _toast('请输入或选择一个模板 ID', error: true);
      return;
    }
    final serial = ++_historySerial;
    _diffSerial++;
    setState(() {
      _activeId = requestedId;
      _id.text = requestedId;
      _history = const [];
      _historyError = '';
      _historyLoading = true;
      _picked = const [];
      _details.clear();
      _detailLoading.clear();
      _detailErrors.clear();
      _diff = null;
      _diffError = '';
      _diffLoading = false;
    });
    try {
      final items = await st.templateHistory(requestedId);
      if (!mounted || serial != _historySerial || _activeId != requestedId) return;
      final selected = preferredVersion != null &&
              items.any((item) => item.version == preferredVersion)
          ? preferredVersion
          : items.isEmpty
              ? null
              : items.first.version;
      setState(() {
        _history = items;
        _historyLoading = false;
        _picked = selected == null ? const [] : [selected];
      });
      if (selected != null) _ensureDetail(selected);
    } catch (error) {
      if (!mounted || serial != _historySerial || _activeId != requestedId) return;
      final message = _errorMessage(error);
      setState(() {
        _historyError = message;
        _historyLoading = false;
      });
      _toast('历史版本读取失败：$message', error: true);
    }
  }

  Future<void> _chooseTemplate(String? id) async {
    if (id == null || id.isEmpty || _busy) return;
    st.selectTemplate(id);
    await _loadHistory(id: id);
  }

  void _pick(int version, {bool additive = false}) {
    if (_busy) return;
    setState(() {
      if (!additive) {
        _picked = [version];
      } else if (_picked.contains(version)) {
        if (_picked.length > 1) {
          _picked = [for (final item in _picked) if (item != version) item];
        }
      } else {
        _picked = [..._picked, version];
        if (_picked.length > 2) _picked = _picked.sublist(_picked.length - 2);
      }
      _diffError = '';
    });
    _loadPickedContent();
  }

  void _loadPickedContent() {
    if (_picked.isEmpty || _activeId.isEmpty) return;
    if (_comparing) {
      unawaited(_loadDiff());
    } else {
      _diffSerial++;
      _ensureDetail(_picked.single);
    }
  }

  void _ensureDetail(int version) {
    if (_details.containsKey(version) || _detailLoading.contains(version)) return;
    final id = _activeId;
    setState(() {
      _detailLoading.add(version);
      _detailErrors.remove(version);
    });
    st.templateDetail(id, version).then((detail) {
      if (!mounted || _activeId != id) return;
      setState(() => _details[version] = detail);
    }).catchError((Object error) {
      if (!mounted || _activeId != id) return;
      final message = _errorMessage(error);
      setState(() => _detailErrors[version] = message);
      _toast('版本 v$version 读取失败：$message', error: true);
    }).whenComplete(() {
      if (mounted && _activeId == id) {
        setState(() => _detailLoading.remove(version));
      }
    });
  }

  Future<void> _loadDiff() async {
    if (!_comparing) return;
    final id = _activeId;
    final from = _base;
    final to = _target;
    final serial = ++_diffSerial;
    setState(() {
      _diff = null;
      _diffError = '';
      _diffLoading = true;
    });
    try {
      final diff = await st.templateDiff(id, from, to);
      if (!mounted || serial != _diffSerial || _activeId != id) return;
      setState(() {
        _diff = diff;
        _diffLoading = false;
      });
    } catch (error) {
      if (!mounted || serial != _diffSerial || _activeId != id) return;
      final message = _errorMessage(error);
      setState(() {
        _diffError = message;
        _diffLoading = false;
      });
      _toast('版本对比读取失败：$message', error: true);
    }
  }

  Future<void> _copyVersion(int version) async {
    if (_busy || _activeId.isEmpty) return;
    setState(() => _busy = true);
    try {
      final data = await st.exportTemplate(_activeId, version);
      final text = const JsonEncoder.withIndent('  ').convert(data);
      await Clipboard.setData(ClipboardData(text: text));
      _toast('已复制 $_activeId v$version 的导出 JSON');
    } catch (error) {
      _toast('版本 JSON 复制失败：${_errorMessage(error)}', error: true);
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Future<void> _duplicate() async {
    if (_busy || _activeId.isEmpty || _history.isEmpty) return;
    final version = _picked.length == 1 ? _picked.single : null;
    final newId = await showDialog<String>(
      context: context,
      builder: (context) => _NewIdDialog(
        sourceId: _activeId,
        version: version,
      ),
    );
    if (newId == null || !mounted || _busy) return;
    setState(() => _busy = true);
    try {
      final saved = await st.duplicateTemplate(_activeId, newId, version: version);
      await _loadHistory(id: saved.template.id, preferredVersion: saved.template.version);
      _toast(version == null
          ? '当前版本已复制为新模板 $newId'
          : 'v$version 已复制为新模板 $newId');
    } catch (error) {
      _toast('复制模板失败：${_errorMessage(error)}', error: true);
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Future<void> _rollback() async {
    if (_busy || _picked.length != 1 || _activeId.isEmpty) return;
    final version = _picked.single;
    final confirmed = await showDialog<bool>(
      context: context,
      builder: (context) => AlertDialog(
        title: Text('回滚到 $_activeId v$version'),
        content: Text(
          '将以 v$version 的完整内容追加一个新的不可变版本，不会覆盖或删除历史版本。'
          '已创建的旧任务继续使用原模板快照，不受回滚影响。确定继续吗？',
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(context, false),
            child: const Text('取消'),
          ),
          FilledButton(
            key: const Key('rollback-template-confirm'),
            onPressed: () => Navigator.pop(context, true),
            child: const Text('确认回滚'),
          ),
        ],
      ),
    );
    if (confirmed != true || !mounted || _busy) return;
    setState(() => _busy = true);
    try {
      final saved = await st.rollbackTemplate(_activeId, version);
      await _loadHistory(id: saved.template.id, preferredVersion: saved.template.version);
      _toast('已按 v$version 回滚并追加为 v${saved.template.version}');
    } catch (error) {
      _toast('模板回滚失败：${_errorMessage(error)}', error: true);
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Future<void> _pasteCreate() async {
    if (_busy) return;
    final request = await showDialog<_PasteCreateResult>(
      context: context,
      builder: (context) => const _PasteCreateDialog(),
    );
    if (request == null || !mounted || _busy) return;
    setState(() => _busy = true);
    try {
      final saved = await st.pasteTemplate(request.data, request.newId);
      await _loadHistory(id: saved.template.id, preferredVersion: saved.template.version);
      _toast('粘贴 JSON 已新建模板 ${saved.template.id} v${saved.template.version}');
    } catch (error) {
      _toast('粘贴新建失败：${_errorMessage(error)}', error: true);
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  String _templateLabel(String id) {
    for (final item in st.templates) {
      if (item.id == id) return '${item.name} · $id · v${item.version}';
    }
    if (id == _activeId && _history.isNotEmpty) {
      return '${_history.first.name} · $id（历史模板）';
    }
    return '$id（历史模板）';
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return ListenableBuilder(
      listenable: st,
      builder: (context, _) {
        final options = <String>[
          if (_activeId.isNotEmpty && !st.templates.any((item) => item.id == _activeId))
            _activeId,
          for (final item in st.templates) item.id,
        ];
        return CenteredContent(
          child: Padding(
            padding: const EdgeInsets.fromLTRB(24, 20, 24, 24),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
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
                          '本地历史与版本管理',
                          style: TextStyle(
                            fontSize: 21,
                            fontWeight: FontWeight.w700,
                            color: t.ink,
                          ),
                        ),
                        const SizedBox(height: 4),
                        Text(
                          '历史详情与对比在本地浏览，支持离线操作；版本不可变，旧任务快照不变。',
                          style: TextStyle(fontSize: 12.5, color: t.dim),
                        ),
                      ],
                    ),
                    Wrap(
                      spacing: 8,
                      runSpacing: 8,
                      children: [
                        OutlinedButton.icon(
                          key: const Key('copy-version-button'),
                          onPressed: !_busy && _picked.length == 1
                              ? () => _copyVersion(_picked.single)
                              : null,
                          icon: const Icon(Icons.copy_all, size: 16),
                          label: const Text('复制版本 JSON'),
                        ),
                        OutlinedButton.icon(
                          key: const Key('duplicate-template-button'),
                          onPressed: !_busy && _activeId.isNotEmpty && _history.isNotEmpty
                              ? _duplicate
                              : null,
                          icon: const Icon(Icons.content_copy, size: 16),
                          label: Text(_picked.length == 1 ? '复制此版本为新 ID' : '复制当前版本为新 ID'),
                        ),
                        OutlinedButton.icon(
                          key: const Key('rollback-template-button'),
                          onPressed: !_busy && _picked.length == 1 ? _rollback : null,
                          icon: const Icon(Icons.history, size: 16),
                          label: const Text('回滚到此版本'),
                        ),
                        FilledButton.icon(
                          key: const Key('paste-template-button'),
                          onPressed: _busy ? null : _pasteCreate,
                          icon: const Icon(Icons.content_paste_go, size: 16),
                          label: const Text('粘贴 JSON 新建'),
                        ),
                      ],
                    ),
                  ],
                ),
                const SizedBox(height: 16),
                Card(
                  child: Padding(
                    padding: const EdgeInsets.all(16),
                    child: LayoutBuilder(
                      builder: (context, constraints) {
                        final selector = StyledDropdown(
                          key: const Key('version-template-selector'),
                          value: _activeId.isEmpty ? null : _activeId,
                          options: options,
                          labelOf: _templateLabel,
                          showValue: _activeId.isNotEmpty,
                          decoration: const InputDecoration(
                            labelText: '当前模板',
                            hintText: '选择当前分页中的模板',
                          ),
                          onChanged: (id) => unawaited(_chooseTemplate(id)),
                        );
                        final direct = Row(
                          crossAxisAlignment: CrossAxisAlignment.start,
                          children: [
                            Expanded(
                              child: TextField(
                                key: const Key('version-template-id-field'),
                                controller: _id,
                                enabled: !_busy,
                                decoration: const InputDecoration(
                                  labelText: '按模板 ID 读取历史',
                                  hintText: '也可输入已删除模板的 ID',
                                ),
                                onSubmitted: (_) => _loadHistory(),
                              ),
                            ),
                            const SizedBox(width: 8),
                            Padding(
                              padding: const EdgeInsets.only(top: 3),
                              child: OutlinedButton(
                                key: const Key('load-template-history-button'),
                                onPressed: _busy || _historyLoading
                                    ? null
                                    : () => _loadHistory(),
                                child: const Text('读取历史'),
                              ),
                            ),
                          ],
                        );
                        if (constraints.maxWidth < 720) {
                          return Column(children: [
                            selector,
                            const SizedBox(height: 12),
                            direct,
                          ]);
                        }
                        return Row(
                          crossAxisAlignment: CrossAxisAlignment.start,
                          children: [
                            Expanded(child: selector),
                            const SizedBox(width: 18),
                            Expanded(child: direct),
                          ],
                        );
                      },
                    ),
                  ),
                ),
                const SizedBox(height: 8),
                Text(
                  '单击版本只读查看；按住 Ctrl 单击或勾选两个版本进行统一行级 diff。'
                  '红色为旧版本删除行，绿色为新版本新增行。',
                  style: TextStyle(fontSize: 11.5, color: t.faint, height: 1.45),
                ),
                const SizedBox(height: 12),
                Expanded(
                  child: LayoutBuilder(
                    builder: (context, constraints) {
                      if (constraints.maxWidth < 720) {
                        return Column(children: [
                          SizedBox(height: 210, child: _historyPanel()),
                          const SizedBox(height: 12),
                          Expanded(child: _content()),
                        ]);
                      }
                      return Row(children: [
                        SizedBox(width: 300, child: _historyPanel()),
                        const SizedBox(width: 14),
                        Expanded(child: _content()),
                      ]);
                    },
                  ),
                ),
              ],
            ),
          ),
        );
      },
    );
  }

  Widget _historyPanel() {
    final t = context.tokens;
    Widget child;
    if (_activeId.isEmpty) {
      child = Center(
        child: Text(
          '选择模板或输入模板 ID 后读取历史',
          textAlign: TextAlign.center,
          style: TextStyle(fontSize: 12, color: t.faint),
        ),
      );
    } else if (_historyLoading) {
      child = const Center(child: CircularProgressIndicator());
    } else if (_historyError.isNotEmpty) {
      child = _PanelMessage(
        message: '历史版本读取失败：$_historyError',
        error: true,
        retryLabel: '重试',
        onRetry: () => _loadHistory(id: _activeId),
      );
    } else if (_history.isEmpty) {
      child = Center(
        child: Text(
          '该模板没有可读取的历史版本',
          textAlign: TextAlign.center,
          style: TextStyle(fontSize: 12, color: t.faint),
        ),
      );
    } else {
      child = ListView.builder(
        padding: const EdgeInsets.all(8),
        itemCount: _history.length,
        itemBuilder: (context, index) {
          final item = _history[index];
          final selected = _picked.contains(item.version);
          final background = !selected
              ? Colors.transparent
              : !_comparing
                  ? t.primarySoft
                  : item.version == _base
                      ? t.dangerSoft
                      : t.successSoft;
          return Padding(
            padding: const EdgeInsets.symmetric(vertical: 2),
            child: Material(
              color: background,
              borderRadius: BorderRadius.circular(8),
              child: InkWell(
                key: Key('version-item-${item.version}'),
                borderRadius: BorderRadius.circular(8),
                onTap: _busy
                    ? null
                    : () => _pick(
                          item.version,
                          additive: HardwareKeyboard.instance.isControlPressed,
                        ),
                child: Padding(
                  padding: const EdgeInsets.symmetric(horizontal: 6, vertical: 8),
                  child: Row(children: [
                    SizedBox(
                      width: 32,
                      height: 32,
                      child: Checkbox(
                        key: Key('version-compare-${item.version}'),
                        value: selected,
                        onChanged: _busy
                            ? null
                            : (_) => _pick(item.version, additive: true),
                      ),
                    ),
                    Expanded(
                      child: Column(
                        crossAxisAlignment: CrossAxisAlignment.start,
                        children: [
                          Text(
                            'v${item.version} · ${item.name}',
                            overflow: TextOverflow.ellipsis,
                            style: TextStyle(
                              fontSize: 12.5,
                              fontWeight: FontWeight.w700,
                              color: selected ? t.primaryInk : t.ink,
                            ),
                          ),
                          const SizedBox(height: 3),
                          Text(
                            item.savedAt == null ? '保存时间未知' : formatTaskTime(item.savedAt!),
                            style: TextStyle(fontSize: 10.5, color: t.faint),
                          ),
                        ],
                      ),
                    ),
                    IconButton(
                      key: Key('copy-version-${item.version}'),
                      onPressed: _busy ? null : () => _copyVersion(item.version),
                      tooltip: '复制此版本导出 JSON',
                      icon: Icon(Icons.copy_all, size: 16, color: t.faint),
                      visualDensity: VisualDensity.compact,
                    ),
                  ]),
                ),
              ),
            ),
          );
        },
      );
    }
    return Container(
      decoration: BoxDecoration(
        color: t.surface,
        border: Border.all(color: t.border),
        borderRadius: BorderRadius.circular(AppConst.radiusCard),
      ),
      clipBehavior: Clip.antiAlias,
      child: child,
    );
  }

  Widget _content() {
    if (_activeId.isEmpty) {
      return const _PanelMessage(message: '读取历史后，在这里查看单版本详情或双版本对比');
    }
    if (_historyLoading) return const _PanelMessage(message: '正在读取历史版本…');
    if (_historyError.isNotEmpty) {
      return _PanelMessage(
        message: _historyError,
        error: true,
        retryLabel: '重试',
        onRetry: () => _loadHistory(id: _activeId),
      );
    }
    if (_picked.isEmpty) {
      return const _PanelMessage(message: '选择一个历史版本查看只读详情');
    }
    if (_comparing) {
      if (_diffLoading) return const _PanelMessage(message: '正在计算版本差异…');
      if (_diffError.isNotEmpty) {
        return _PanelMessage(
          message: '版本对比读取失败：$_diffError',
          error: true,
          retryLabel: '重试',
          onRetry: _loadDiff,
        );
      }
      final diff = _diff;
      if (diff == null) return const _PanelMessage(message: '暂无对比内容');
      return _DiffPanel(from: _base, to: _target, diff: diff);
    }
    final version = _picked.single;
    final error = _detailErrors[version];
    if (error != null) {
      return _PanelMessage(
        message: '版本 v$version 读取失败：$error',
        error: true,
        retryLabel: '重试',
        onRetry: () {
          _details.remove(version);
          _ensureDetail(version);
        },
      );
    }
    final detail = _details[version];
    if (detail == null || _detailLoading.contains(version)) {
      return _PanelMessage(message: '正在读取版本 v$version…');
    }
    return _SingleVersionPanel(version: version, detail: detail);
  }
}

class _SingleVersionPanel extends StatelessWidget {
  final int version;
  final TemplateDetail detail;
  const _SingleVersionPanel({required this.version, required this.detail});

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final lines = const JsonEncoder.withIndent('  ')
        .convert(detail.toInputJson())
        .split('\n');
    return Card(
      child: Padding(
        padding: const EdgeInsets.all(16),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text(
              '${detail.template.name} · v$version',
              style: TextStyle(fontSize: 14, fontWeight: FontWeight.w700, color: t.ink),
            ),
            const SizedBox(height: 4),
            Text(
              '${detail.template.id} · 单版本只读详情，包含文本字段与完整生成配置',
              style: TextStyle(fontSize: 11.5, color: t.dim),
            ),
            const SizedBox(height: 12),
            Expanded(child: _CodeLines(lines: lines)),
          ],
        ),
      ),
    );
  }
}

class _DiffPanel extends StatelessWidget {
  final int from;
  final int to;
  final TemplateDiff diff;
  const _DiffPanel({required this.from, required this.to, required this.diff});

  List<String> _lines(TemplateDetail detail) =>
      const JsonEncoder.withIndent('  ').convert(detail.toInputJson()).split('\n');

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final rows = diffLines(_lines(diff.from), _lines(diff.to));
    return Card(
      child: Padding(
        padding: const EdgeInsets.all(16),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text(
              '统一行级 diff · v$from → v$to',
              style: TextStyle(fontSize: 14, fontWeight: FontWeight.w700, color: t.ink),
            ),
            const SizedBox(height: 4),
            Row(children: [
              Text('− v$from 删除', style: TextStyle(fontSize: 11.5, color: t.danger)),
              const SizedBox(width: 16),
              Text('+ v$to 新增', style: TextStyle(fontSize: 11.5, color: t.success)),
            ]),
            const SizedBox(height: 12),
            Expanded(child: _DiffLines(rows: rows)),
          ],
        ),
      ),
    );
  }
}

class _CodeLines extends StatelessWidget {
  final List<String> lines;
  const _CodeLines({required this.lines});

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return LayoutBuilder(
      builder: (context, constraints) {
        var maxLength = 0;
        for (final line in lines) {
          maxLength = math.max(maxLength, line.length);
        }
        final width = math.max(constraints.maxWidth, 76 + maxLength * 7.3).ceilToDouble();
        return Container(
          decoration: BoxDecoration(
            color: t.bg,
            border: Border.all(color: t.border),
            borderRadius: BorderRadius.circular(8),
          ),
          clipBehavior: Clip.antiAlias,
          child: SingleChildScrollView(
            scrollDirection: Axis.horizontal,
            child: SizedBox(
              width: width,
              child: ListView.builder(
                itemCount: lines.length,
                itemExtent: 21,
                itemBuilder: (context, index) => Row(children: [
                  SizedBox(
                    width: 44,
                    child: Text(
                      '${index + 1}',
                      textAlign: TextAlign.right,
                      style: TextStyle(
                        fontSize: 10.5,
                        fontFamily: AppConst.fontMono,
                        color: t.faint,
                      ),
                    ),
                  ),
                  const SizedBox(width: 16),
                  Expanded(
                    child: Text(
                      lines[index],
                      softWrap: false,
                      overflow: TextOverflow.clip,
                      style: TextStyle(
                        fontSize: 12,
                        height: 1.45,
                        fontFamily: AppConst.fontMono,
                        color: t.ink,
                      ),
                    ),
                  ),
                ]),
              ),
            ),
          ),
        );
      },
    );
  }
}

class _DiffLines extends StatelessWidget {
  final List<DiffRow> rows;
  const _DiffLines({required this.rows});

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return LayoutBuilder(
      builder: (context, constraints) {
        var maxLength = 0;
        for (final row in rows) {
          maxLength = math.max(maxLength, row.text.length);
        }
        final width = math.max(constraints.maxWidth, 119 + maxLength * 7.3).ceilToDouble();
        return Container(
          decoration: BoxDecoration(
            color: t.bg,
            border: Border.all(color: t.border),
            borderRadius: BorderRadius.circular(8),
          ),
          clipBehavior: Clip.antiAlias,
          child: SingleChildScrollView(
            scrollDirection: Axis.horizontal,
            child: SizedBox(
              width: width,
              child: ListView.builder(
                itemCount: rows.length,
                itemExtent: 21,
                itemBuilder: (context, index) {
                  final row = rows[index];
                  final background = switch (row.kind) {
                    DiffKind.removed => t.dangerSoft,
                    DiffKind.added => t.successSoft,
                    DiffKind.context => Colors.transparent,
                  };
                  final foreground = switch (row.kind) {
                    DiffKind.removed => t.danger,
                    DiffKind.added => t.success,
                    DiffKind.context => t.ink,
                  };
                  return Container(
                    color: background,
                    child: Row(children: [
                      _LineNumber(value: row.oldLine),
                      _LineNumber(value: row.newLine),
                      SizedBox(
                        width: 19,
                        child: Text(
                          switch (row.kind) {
                            DiffKind.removed => '−',
                            DiffKind.added => '+',
                            DiffKind.context => '',
                          },
                          textAlign: TextAlign.center,
                          style: TextStyle(
                            fontSize: 12,
                            fontWeight: FontWeight.w700,
                            fontFamily: AppConst.fontMono,
                            color: foreground,
                          ),
                        ),
                      ),
                      Expanded(
                        child: Text(
                          row.text,
                          softWrap: false,
                          overflow: TextOverflow.clip,
                          style: TextStyle(
                            fontSize: 12,
                            height: 1.45,
                            fontFamily: AppConst.fontMono,
                            color: foreground,
                          ),
                        ),
                      ),
                    ]),
                  );
                },
              ),
            ),
          ),
        );
      },
    );
  }
}

class _LineNumber extends StatelessWidget {
  final int? value;
  const _LineNumber({required this.value});

  @override
  Widget build(BuildContext context) {
    return SizedBox(
      width: 44,
      child: Text(
        value == null ? '' : '$value',
        textAlign: TextAlign.right,
        style: TextStyle(
          fontSize: 10.5,
          fontFamily: AppConst.fontMono,
          color: context.tokens.faint,
        ),
      ),
    );
  }
}

class _PanelMessage extends StatelessWidget {
  final String message;
  final bool error;
  final String? retryLabel;
  final VoidCallback? onRetry;
  const _PanelMessage({
    required this.message,
    this.error = false,
    this.retryLabel,
    this.onRetry,
  });

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Card(
      child: Center(
        child: Padding(
          padding: const EdgeInsets.all(20),
          child: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              Text(
                message,
                textAlign: TextAlign.center,
                style: TextStyle(fontSize: 12.5, color: error ? t.danger : t.faint),
              ),
              if (retryLabel != null) ...[
                const SizedBox(height: 10),
                OutlinedButton(onPressed: onRetry, child: Text(retryLabel!)),
              ],
            ],
          ),
        ),
      ),
    );
  }
}

class _NewIdDialog extends StatefulWidget {
  final String sourceId;
  final int? version;
  const _NewIdDialog({required this.sourceId, required this.version});

  @override
  State<_NewIdDialog> createState() => _NewIdDialogState();
}

class _NewIdDialogState extends State<_NewIdDialog> {
  final _formKey = GlobalKey<FormState>();
  final _controller = TextEditingController();

  @override
  void dispose() {
    _controller.dispose();
    super.dispose();
  }

  void _confirm() {
    if (!(_formKey.currentState?.validate() ?? false)) return;
    Navigator.pop(context, _controller.text.trim());
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return AlertDialog(
      title: const Text('复制为新模板 ID'),
      content: SizedBox(
        width: 440,
        child: Form(
          key: _formKey,
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Text(
                widget.version == null
                    ? '来源：${widget.sourceId} 的当前版本。复制后创建一个独立模板，来源历史不变。'
                    : '来源：${widget.sourceId} v${widget.version}。复制后创建一个独立模板，来源历史不变。',
                style: TextStyle(fontSize: 12, color: t.dim, height: 1.45),
              ),
              const SizedBox(height: 14),
              TextFormField(
                key: const Key('duplicate-new-id-field'),
                controller: _controller,
                autofocus: true,
                decoration: const InputDecoration(labelText: '新模板 ID'),
                validator: (value) {
                  final id = value?.trim() ?? '';
                  if (id.isEmpty) return '请输入新模板 ID';
                  if (!RegExp(r'^[A-Za-z0-9_-]{1,64}$').hasMatch(id)) {
                    return '仅限 1–64 位字母、数字、下划线或连字符';
                  }
                  if (id == widget.sourceId) return '新模板 ID 不能与来源相同';
                  return null;
                },
                onFieldSubmitted: (_) => _confirm(),
              ),
            ],
          ),
        ),
      ),
      actions: [
        TextButton(onPressed: () => Navigator.pop(context), child: const Text('取消')),
        FilledButton(
          key: const Key('duplicate-template-confirm'),
          onPressed: _confirm,
          child: const Text('复制为新模板'),
        ),
      ],
    );
  }
}

class _PasteCreateResult {
  final String newId;
  final Map<String, dynamic> data;
  const _PasteCreateResult(this.newId, this.data);
}

class _PasteCreateDialog extends StatefulWidget {
  const _PasteCreateDialog();

  @override
  State<_PasteCreateDialog> createState() => _PasteCreateDialogState();
}

class _PasteCreateDialogState extends State<_PasteCreateDialog> {
  final _newId = TextEditingController();
  final _json = TextEditingController();
  String _error = '';

  @override
  void dispose() {
    _newId.dispose();
    _json.dispose();
    super.dispose();
  }

  void _confirm() {
    final id = _newId.text.trim();
    if (!RegExp(r'^[A-Za-z0-9_-]{1,64}$').hasMatch(id)) {
      setState(() => _error = '新模板 ID 仅限 1–64 位字母、数字、下划线或连字符');
      return;
    }
    try {
      final decoded = jsonDecode(_json.text);
      if (decoded is! Map) {
        setState(() => _error = 'JSON 顶层必须是 object');
        return;
      }
      Navigator.pop(
        context,
        _PasteCreateResult(id, decoded.cast<String, dynamic>()),
      );
    } catch (_) {
      setState(() => _error = 'JSON 语法错误，请检查后重试');
    }
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return AlertDialog(
      title: const Text('粘贴 JSON 新建模板'),
      content: SizedBox(
        width: 560,
        child: SingleChildScrollView(
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Text(
                '粘贴与“复制版本 JSON”输出同构的完整对象，并指定一个新的模板 ID。'
                '保存后会建立独立模板与历史，不修改来源版本。',
                style: TextStyle(fontSize: 12, color: t.dim, height: 1.45),
              ),
              const SizedBox(height: 14),
              TextField(
                key: const Key('paste-new-id-field'),
                controller: _newId,
                decoration: const InputDecoration(labelText: '新模板 ID（new_id）'),
              ),
              const SizedBox(height: 12),
              TextField(
                key: const Key('paste-json-field'),
                controller: _json,
                minLines: 10,
                maxLines: 16,
                style: const TextStyle(fontSize: 12, fontFamily: AppConst.fontMono),
                decoration: const InputDecoration(
                  labelText: '模板导出 JSON',
                  alignLabelWithHint: true,
                  hintText: '在此粘贴 JSON object…',
                ),
              ),
              if (_error.isNotEmpty) ...[
                const SizedBox(height: 8),
                Text(_error, style: TextStyle(fontSize: 12, color: t.danger)),
              ],
            ],
          ),
        ),
      ),
      actions: [
        TextButton(onPressed: () => Navigator.pop(context), child: const Text('取消')),
        FilledButton(
          key: const Key('paste-template-confirm'),
          onPressed: _confirm,
          child: const Text('新建模板'),
        ),
      ],
    );
  }
}
