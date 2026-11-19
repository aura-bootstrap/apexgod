import 'dart:async';
import 'dart:convert';

import 'package:flutter/material.dart';

import '../app_state.dart';
import '../models.dart';
import '../operations/assets.dart';
import '../operations/catalog.dart';
import '../theme.dart';
import '../widgets/common.dart';

class AssetsPage extends StatefulWidget {
  final AppState app;

  const AssetsPage({super.key, required this.app});

  @override
  State<AssetsPage> createState() => _AssetsPageState();
}

class _AssetsPageState extends State<AssetsPage> {
  late final TextEditingController _source;
  late final TextEditingController _root;
  late final TextEditingController _manifest;
  late final List<FocusNode> _focusNodes;
  bool _noClean = false;
  AssetsPreview? _preview;
  bool _previewing = false;

  AppState get app => widget.app;

  @override
  void initState() {
    super.initState();
    final settings = app.settings;
    _source = TextEditingController(text: resolveAssetsSource(settings));
    _root = TextEditingController(text: settings.assetsRoot);
    _manifest = TextEditingController(
        text: (settings.extras[kAssetsManifestKey] as String?) ?? '');
    _noClean = settings.extras[kAssetsNoCleanKey] == 'true';
    _focusNodes = List.generate(3, (_) => FocusNode());
    for (final node in _focusNodes) {
      node.addListener(() {
        if (!node.hasFocus) unawaited(_persist());
      });
    }
    app.addListener(_onApp);
  }

  @override
  void dispose() {
    app.removeListener(_onApp);
    for (final node in _focusNodes) {
      node.dispose();
    }
    _source.dispose();
    _root.dispose();
    _manifest.dispose();
    super.dispose();
  }

  void _onApp() {
    if (mounted) setState(() {});
  }

  String? get _manifestOverride {
    final text = _manifest.text.trim();
    return text.isEmpty ? null : text;
  }

  AppSettings _currentSettings() => withAssetsOptions(
        app.settings,
        assetsSource: _source.text.trim(),
        assetsRoot: _root.text.trim(),
        manifestOverride: _manifest.text.trim(),
        noClean: _noClean,
      );

  Future<void> _persist() async {
    final next = _currentSettings();
    if (jsonEncode(next.toJson()) == jsonEncode(app.settings.toJson())) {
      return;
    }
    await app.updateSettings(next);
  }

  void _snack(String message) {
    if (!mounted) return;
    ScaffoldMessenger.of(context)
        .showSnackBar(SnackBar(content: Text(message)));
  }

  Future<void> _runPreview() async {
    if (_previewing) return;
    setState(() => _previewing = true);
    try {
      await _persist();
      final preview = await AssetsPreview.inspect(
        app.settings,
        manifestOverride: _manifestOverride,
        noClean: _noClean,
      );
      if (!mounted) return;
      setState(() => _preview = preview);
      try {
        await app.tasks.start(
          operationById('assets.preview')!,
          OperationInput(params: {'root': preview.targetRoot}),
        );
      } catch (e) {
        _snack('预览任务启动失败: $e');
      }
    } finally {
      if (mounted) setState(() => _previewing = false);
    }
  }

  TaskRecord? get _latestInstall {
    for (final record in app.tasks.history) {
      if (record.operationId == 'assets.install') return record;
    }
    return null;
  }

  String _taskStatusText(TaskStatus status) => switch (status) {
        TaskStatus.queued => '排队中',
        TaskStatus.running => '运行中',
        TaskStatus.succeeded => '成功',
        TaskStatus.failed => '失败',
        TaskStatus.cancelled => '已取消',
      };

  Map<String, int> _countsOf(TaskRecord record) {
    for (final artifact in record.artifacts) {
      final counts = artifact.extras['categoryCounts'];
      if (counts is Map<String, Object?>) {
        return {
          for (final e in counts.entries)
            if (e.value is int) e.key: e.value as int,
        };
      }
    }
    return const {};
  }

  InputDecoration _decoration(String label) =>
      InputDecoration(labelText: label);

  @override
  Widget build(BuildContext context) {
    final tokens = context.tokens;
    final preview = _preview;
    final install = _latestInstall;
    final installSpec = operationById('assets.install')!;

    return ListView(
      padding: const EdgeInsets.all(16),
      children: [
        SectionCard(
          title: '路径设置',
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              TextField(
                controller: _source,
                focusNode: _focusNodes[0],
                decoration: _decoration('资源源目录 (Source)'),
                onSubmitted: (_) => unawaited(_persist()),
              ),
              const SizedBox(height: 10),
              TextField(
                controller: _root,
                focusNode: _focusNodes[1],
                decoration: _decoration('目标根目录 (Root,留空从清单读取)'),
                onSubmitted: (_) => unawaited(_persist()),
              ),
              const SizedBox(height: 10),
              TextField(
                controller: _manifest,
                focusNode: _focusNodes[2],
                decoration: _decoration('清单覆盖路径 (Manifest,可选,留空按脚本规则)'),
                onSubmitted: (_) => unawaited(_persist()),
              ),
              const SizedBox(height: 10),
              OutlinedButton(
                onPressed: () async {
                  await _persist();
                  _snack('路径设置已保存');
                },
                child: const Text('保存路径'),
              ),
            ],
          ),
        ),
        const SizedBox(height: 12),
        SectionCard(
          title: '清理模式',
          child: RadioGroup<bool>(
            groupValue: _noClean,
            onChanged: (value) {
              setState(() => _noClean = value ?? false);
              unawaited(_persist());
            },
            child: Column(
              children: [
                RadioListTile<bool>(
                  value: false,
                  title: const Text('清理重建(替换既有分类目录)'),
                  subtitle: const Text('安装前删除目标根下五个分类目录,陈旧文件不保留'),
                ),
                RadioListTile<bool>(
                  value: true,
                  title: const Text('保留多余文件 (NoClean)'),
                  subtitle: const Text('保留多余与陈旧文件,不宣称已清理'),
                ),
              ],
            ),
          ),
        ),
        const SizedBox(height: 12),
        SectionCard(
          title: '影响预览',
          trailing: OutlinedButton(
            onPressed: _previewing ? null : _runPreview,
            child: Text(_previewing ? '预览中…' : '预览'),
          ),
          child: preview == null
              ? Text('点击“预览”查看五类资源的源目录、文件数与目标目录。',
                  style: TextStyle(fontSize: 12, color: tokens.dim))
              : Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    SingleChildScrollView(
                      scrollDirection: Axis.horizontal,
                      child: DataTable(
                        columns: const [
                          DataColumn(label: Text('分类')),
                          DataColumn(label: Text('源目录')),
                          DataColumn(label: Text('存在')),
                          DataColumn(label: Text('文件数')),
                          DataColumn(label: Text('目标目录')),
                        ],
                        rows: [
                          for (final row in preview.rows)
                            DataRow(cells: [
                              DataCell(Text(row.category)),
                              DataCell(Text(row.sourcePath,
                                  style: const TextStyle(fontSize: 12))),
                              DataCell(Text(row.exists ? '是' : '缺失',
                                  style: TextStyle(
                                      fontSize: 12,
                                      color: row.exists
                                          ? tokens.success
                                          : tokens.danger))),
                              DataCell(Text('${row.fileCount}')),
                              DataCell(Text(row.targetDir,
                                  style: const TextStyle(fontSize: 12))),
                            ]),
                        ],
                      ),
                    ),
                    const SizedBox(height: 8),
                    Text('模式: ${preview.cleanMode}',
                        style: TextStyle(fontSize: 12, color: tokens.dim)),
                    Text('清单写入位置:',
                        style: TextStyle(fontSize: 12, color: tokens.dim)),
                    for (final path in preview.manifestPaths)
                      SelectableText(path,
                          style: const TextStyle(fontSize: 12)),
                  ],
                ),
        ),
        const SizedBox(height: 12),
        SectionCard(
          title: '安装',
          child: OperationButton(
            app: app,
            spec: installSpec,
            params: {'root': _root.text.trim()},
            label: '安装资源',
            summaryBuilder: () => assetsInstallSummary(
              AssetsPreview.previewSync(
                _currentSettings(),
                manifestOverride: _manifestOverride,
                noClean: _noClean,
              ),
            ),
          ),
        ),
        if (install != null) ...[
          const SizedBox(height: 12),
          SectionCard(
            title: '安装结果',
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  install.status == TaskStatus.succeeded
                      ? '安装成功'
                      : '状态: ${_taskStatusText(install.status)}',
                  style: TextStyle(
                    fontSize: 13,
                    color: install.status == TaskStatus.succeeded
                        ? tokens.success
                        : tokens.danger,
                  ),
                ),
                if (install.error.isNotEmpty)
                  Padding(
                    padding: const EdgeInsets.only(top: 4),
                    child: Text(install.error,
                        style:
                            TextStyle(fontSize: 12, color: tokens.danger)),
                  ),
                for (final entry in _countsOf(install).entries)
                  Padding(
                    padding: const EdgeInsets.only(top: 4),
                    child: Text('${entry.key}: ${entry.value} 个文件',
                        style: const TextStyle(fontSize: 12)),
                  ),
                for (final artifact in install.artifacts)
                  ArtifactTile(artifact: artifact),
              ],
            ),
          ),
        ],
      ],
    );
  }
}