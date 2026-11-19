import 'dart:async';
import 'dart:io';

import 'package:flutter/material.dart';

import '../app_state.dart';
import '../models.dart';
import '../operations/catalog.dart';
import '../operations/release.dart';
import '../theme.dart';
import '../widgets/common.dart';

class ReleasePage extends StatefulWidget {
  final AppState app;

  const ReleasePage({super.key, required this.app});

  @override
  State<ReleasePage> createState() => _ReleasePageState();
}

class _ReleasePageState extends State<ReleasePage> {
  final ReleaseOptions _options = ReleaseOptions();
  final ReleaseGates _gates = ReleaseGates();
  GateReport? _report;
  bool _evaluating = false;
  bool _skip = false;

  AppState get app => widget.app;

  @override
  void initState() {
    super.initState();
    // 页面持有启动选项与门禁探针;重复注册是幂等的,保证复选框驱动适配器。
    registerReleaseAdapters(app, options: _options, gates: _gates);
    app.addListener(_onChanged);
    unawaited(_refreshGates());
  }

  @override
  void dispose() {
    app.removeListener(_onChanged);
    super.dispose();
  }

  void _onChanged() {
    if (mounted) setState(() {});
  }

  Future<void> _refreshGates() async {
    if (_evaluating) return;
    setState(() => _evaluating = true);
    final report = await _gates.evaluate(app);
    if (!mounted) return;
    setState(() {
      _report = report;
      _evaluating = false;
    });
  }

  TaskRecord? get _running => app.tasks.activeTasks
      .where((r) => r.operationId == 'release.formal')
      .firstOrNull;

  TaskRecord? get _latest => app.tasks.history
      .where((r) => r.operationId == 'release.formal')
      .firstOrNull;

  bool get _canStart =>
      !_evaluating &&
      (_report?.ok ?? false) &&
      _running == null &&
      app.locks.holders.isEmpty;

  String _summary() {
    final r = _report;
    final head = r?.head ?? '';
    final dir = r == null || head.isEmpty
        ? '(未知)'
        : '${app.repoRoot}\\release\\v3\\${releaseFinalDirName(r.version, r.build, head)}';
    return [
      '版本: v${r?.full ?? '(未知)'}',
      '分支: ${r?.branch ?? '(未知)'}(要求 r3)',
      'HEAD: ${head.isEmpty ? '(未知)' : head}',
      'SkipComponents: ${_skip ? '是,复用 ${kReleaseSkipComponents.join(', ')}' : '否,全量构建'}',
      if (_skip) '风险提示: 复用既有组件产物,须确保与当前 HEAD 一致;装配仍会逐件复核哈希与 source_commit。',
      '输出目录: $dir',
      '合集 ZIP: ${r == null ? '(未知)' : releaseZipName(r.version, r.build)}',
      '本次发布不提交、不推送、不打 tag、不上传、不对外分发。',
    ].join('\n');
  }

  Future<void> _openDir(String dir) async {
    await Process.run('explorer.exe', [dir], runInShell: false);
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final running = _running;
    final latest = _latest;
    return SingleChildScrollView(
      padding: const EdgeInsets.all(20),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Text(
            '正式 V3 发布',
            style: TextStyle(
              fontSize: 20,
              fontWeight: FontWeight.w700,
              color: t.ink,
            ),
          ),
          const SizedBox(height: 4),
          Text(
            '复用 installer/make_all.ps1 权威流程;发布前后独立复核门禁、清单与 ZIP 哈希。',
            style: TextStyle(fontSize: 13, color: t.dim),
          ),
          const SizedBox(height: 16),
          _gateCard(t),
          const SizedBox(height: 16),
          _optionsCard(t),
          const SizedBox(height: 16),
          if (running != null)
            _runningCard(t, running)
          else ...[
            _startArea(t),
            if (latest != null) ...[
              const SizedBox(height: 16),
              _resultCard(t, latest),
            ],
          ],
        ],
      ),
    );
  }

  Widget _gateCard(AppTokens t) {
    final r = _report;
    return SectionCard(
      title: '发布门禁',
      trailing: TextButton.icon(
        onPressed: _evaluating ? null : _refreshGates,
        icon: const Icon(Icons.refresh, size: 18),
        label: const Text('刷新门禁'),
      ),
      child: r == null
          ? Padding(
              padding: const EdgeInsets.symmetric(vertical: 8),
              child: Text(
                _evaluating ? '门禁评估中…' : '门禁尚未评估',
                style: TextStyle(fontSize: 13, color: t.dim),
              ),
            )
          : Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                _gateRow(t, '版本', r.version.isEmpty ? '未知' : r.version,
                    r.versionOk),
                _gateRow(t, '构建号', '${r.build}', r.versionOk),
                _gateRow(t, '分支', '${r.branch.isEmpty ? '未知' : r.branch}(要求 r3)',
                    r.branchOk),
                _gateRow(t, 'HEAD', r.head.isEmpty ? '未知' : r.head,
                    isHexCommit(r.head)),
                _gateRow(
                    t,
                    '工作区干净',
                    r.cleanOk
                        ? '干净(含未跟踪文件)'
                        : '${r.dirtyLines.length} 项变更',
                    r.cleanOk),
                _gateRow(t, '最新 v3 tag', r.latestTag ?? '无', r.versionOk),
                _gateRow(
                    t,
                    '投影校验',
                    r.projectionsOk ? '通过(version.ps1 -Check)' : '未通过',
                    r.projectionsOk),
                if (r.dirtyLines.isNotEmpty) ...[
                  const SizedBox(height: 6),
                  for (final line in r.dirtyLines.take(5))
                    Text(
                      line,
                      style: TextStyle(
                        fontSize: 12,
                        color: t.danger,
                        fontFamily: AppConst.fontMono,
                      ),
                    ),
                ],
                if (r.problems.isNotEmpty) ...[
                  const SizedBox(height: 8),
                  for (final problem in r.problems)
                    Padding(
                      padding: const EdgeInsets.only(bottom: 4),
                      child: Row(
                        crossAxisAlignment: CrossAxisAlignment.start,
                        children: [
                          Icon(Icons.error_outline, size: 16, color: t.danger),
                          const SizedBox(width: 6),
                          Expanded(
                            child: Text(
                              problem,
                              style:
                                  TextStyle(fontSize: 13, color: t.danger),
                            ),
                          ),
                        ],
                      ),
                    ),
                ],
              ],
            ),
    );
  }

  Widget _gateRow(AppTokens t, String label, String value, bool ok) {
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 4),
      child: Row(
        children: [
          Icon(
            ok ? Icons.check_circle : Icons.error,
            size: 18,
            color: ok ? t.success : t.danger,
          ),
          const SizedBox(width: 8),
          SizedBox(
            width: 110,
            child: Text(label, style: TextStyle(fontSize: 13, color: t.dim)),
          ),
          Expanded(
            child: SelectableText(
              value,
              style: TextStyle(
                fontSize: 13,
                color: t.ink,
                fontFamily: AppConst.fontMono,
              ),
            ),
          ),
        ],
      ),
    );
  }

  Widget _optionsCard(AppTokens t) {
    final r = _report;
    final head = r?.head ?? '';
    final dir = r == null || head.isEmpty
        ? '(门禁通过后确定)'
        : '${app.repoRoot}\\release\\v3\\${releaseFinalDirName(r.version, r.build, head)}';
    return SectionCard(
      title: '发布选项',
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          CheckboxListTile(
            value: _skip,
            onChanged: _running != null
                ? null
                : (value) => setState(() {
                      _skip = value ?? false;
                      _options.skipComponents = _skip;
                    }),
            controlAffinity: ListTileControlAffinity.leading,
            contentPadding: EdgeInsets.zero,
            title: const Text(
              'SkipComponents(复用组件产物)',
              style: TextStyle(fontSize: 13, fontWeight: FontWeight.w600),
            ),
            subtitle: Text(
              '复用既有组件产物,须确保与当前 HEAD 一致;装配仍会逐件复核哈希与 source_commit,不符即拒绝。',
              style: TextStyle(fontSize: 12, color: t.warn),
            ),
          ),
          const SizedBox(height: 6),
          Text(
            '最终目录: $dir',
            style: TextStyle(
              fontSize: 12,
              color: t.dim,
              fontFamily: AppConst.fontMono,
            ),
          ),
          const SizedBox(height: 2),
          Text(
            '合集 ZIP: ${r == null ? '(门禁通过后确定)' : releaseZipName(r.version, r.build)}',
            style: TextStyle(
              fontSize: 12,
              color: t.dim,
              fontFamily: AppConst.fontMono,
            ),
          ),
        ],
      ),
    );
  }

  Widget _startArea(AppTokens t) {
    final spec = operationById('release.formal')!;
    if (_canStart) {
      return OperationButton(
        app: app,
        spec: spec,
        params: {
          'skipComponents': _skip ? 'true' : 'false',
          'head': _report?.head ?? '',
        },
        label: '开始正式发版',
        summaryBuilder: _summary,
        onStarted: (_) => setState(() {}),
      );
    }
    final String reason;
    if (_evaluating) {
      reason = '门禁评估中…';
    } else if (app.locks.holders.isNotEmpty) {
      reason =
          '资源锁被占用,正式发布需独占仓库: ${app.locks.holders.entries.map((e) => '${e.key} → ${e.value}').join('; ')}';
    } else if (_report != null && !_report!.ok) {
      reason = '门禁未通过,禁止出包: ${_report!.problems.join('; ')}';
    } else {
      reason = '门禁尚未评估';
    }
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        const FilledButton(
          onPressed: null,
          child: Text('开始正式发版'),
        ),
        const SizedBox(height: 8),
        Text(reason, style: TextStyle(fontSize: 13, color: t.danger)),
      ],
    );
  }

  Widget _runningCard(AppTokens t, TaskRecord running) {
    final stage = app.tasks.stageOf(running.id) ?? '';
    return SectionCard(
      title: '发版进行中',
      trailing: Text(
        running.id,
        style: TextStyle(
          fontSize: 12,
          color: t.faint,
          fontFamily: AppConst.fontMono,
        ),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Container(
            width: double.infinity,
            padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 10),
            decoration: BoxDecoration(
              color: t.warnSoft,
              borderRadius: BorderRadius.circular(AppConst.radiusCtrl),
            ),
            child: Row(
              children: [
                Icon(Icons.hourglass_top, size: 18, color: t.warn),
                const SizedBox(width: 8),
                Expanded(
                  child: Text(
                    stage.isEmpty ? '发版进行中,等待脚本阶段输出…' : '当前阶段: $stage',
                    style: TextStyle(fontSize: 13, color: t.warn),
                  ),
                ),
              ],
            ),
          ),
          const SizedBox(height: 10),
          LogViewer(
            stream: app.tasks.linesOf(running.id),
            height: 300,
          ),
        ],
      ),
    );
  }

  Widget _resultCard(AppTokens t, TaskRecord record) {
    if (record.status == TaskStatus.succeeded) {
      return _successCard(t, record);
    }
    return _failureCard(t, record);
  }

  Widget _successCard(AppTokens t, TaskRecord record) {
    final zip = record.artifacts
        .where((a) => a.kind == 'zip')
        .firstOrNull;
    final dir = record.artifacts
        .where((a) => a.kind == 'directory')
        .firstOrNull;
    return SectionCard(
      title: '发布结果',
      trailing: _statusChip(t, '成功', t.success, t.successSoft),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          if (zip != null) ...[
            SelectableText(
              '合集 ZIP: ${zip.path}',
              style: TextStyle(
                fontSize: 13,
                color: t.ink,
                fontFamily: AppConst.fontMono,
              ),
            ),
            const SizedBox(height: 4),
            SelectableText(
              'SHA256: ${zip.sha256}',
              style: TextStyle(
                fontSize: 12,
                color: t.dim,
                fontFamily: AppConst.fontMono,
              ),
            ),
            const SizedBox(height: 8),
            ArtifactTile(artifact: zip),
            const SizedBox(height: 12),
          ],
          Text(
            '产物独立复核',
            style: TextStyle(
              fontSize: 13,
              fontWeight: FontWeight.w600,
              color: t.ink,
            ),
          ),
          const SizedBox(height: 6),
          for (final artifact in record.artifacts)
            if (artifact.kind != 'directory')
              _artifactRow(t, artifact),
          if (dir != null) ...[
            const SizedBox(height: 12),
            OutlinedButton.icon(
              onPressed: () => _openDir(dir.path),
              icon: const Icon(Icons.folder_open, size: 18),
              label: const Text('打开目录'),
            ),
          ],
        ],
      ),
    );
  }

  Widget _artifactRow(AppTokens t, ArtifactRef artifact) {
    final name = artifact.extras['name'] is String
        ? artifact.extras['name'] as String
        : artifact.path.split(Platform.pathSeparator).last;
    final channel = artifact.extras['channel'] is String
        ? artifact.extras['channel'] as String
        : '-';
    final kindLabel = switch (artifact.kind) {
      'zip' => '合集 ZIP',
      'manifest' => 'manifest',
      'installer' => '安装包',
      'volume' => '分卷',
      _ => artifact.kind,
    };
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 3),
      child: Row(
        children: [
          SizedBox(
            width: 80,
            child: Text(kindLabel,
                style: TextStyle(fontSize: 12, color: t.dim)),
          ),
          SizedBox(
            width: 60,
            child: Text(channel,
                style: TextStyle(fontSize: 12, color: t.dim)),
          ),
          Expanded(
            child: Text(
              name,
              overflow: TextOverflow.ellipsis,
              style: TextStyle(
                fontSize: 12,
                color: t.ink,
                fontFamily: AppConst.fontMono,
              ),
            ),
          ),
          const SizedBox(width: 8),
          Text(
            '${artifact.bytes} B',
            style: TextStyle(fontSize: 12, color: t.faint),
          ),
          const SizedBox(width: 8),
          SizedBox(
            width: 110,
            child: Text(
              artifact.sha256.isEmpty
                  ? '-'
                  : '${artifact.sha256.substring(0, artifact.sha256.length < 12 ? artifact.sha256.length : 12)}…',
              style: TextStyle(
                fontSize: 12,
                color: t.faint,
                fontFamily: AppConst.fontMono,
              ),
            ),
          ),
          const SizedBox(width: 8),
          _verifyBadge(t, artifact.hashVerified),
        ],
      ),
    );
  }

  Widget _verifyBadge(AppTokens t, bool verified) {
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 2),
      decoration: BoxDecoration(
        color: verified ? t.successSoft : t.dangerSoft,
        borderRadius: BorderRadius.circular(AppConst.radiusCtrl),
      ),
      child: Text(
        verified ? '哈希已复核' : '未复核',
        style: TextStyle(
          fontSize: 11,
          color: verified ? t.success : t.danger,
        ),
      ),
    );
  }

  Widget _statusChip(AppTokens t, String label, Color ink, Color soft) {
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 3),
      decoration: BoxDecoration(
        color: soft,
        borderRadius: BorderRadius.circular(AppConst.radiusCtrl),
      ),
      child: Text(label, style: TextStyle(fontSize: 12, color: ink)),
    );
  }

  Widget _failureCard(AppTokens t, TaskRecord record) {
    final cancelled = record.status == TaskStatus.cancelled;
    return SectionCard(
      title: cancelled ? '发布已取消' : '发布失败',
      trailing: _statusChip(
        t,
        cancelled ? '已取消' : '失败',
        t.danger,
        t.dangerSoft,
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Text(
            record.error.isEmpty ? '(无错误详情)' : record.error,
            style: TextStyle(fontSize: 13, color: t.danger),
          ),
          const SizedBox(height: 10),
          FutureBuilder<List<String>>(
            future: _stagesFromLog(record.logPath),
            builder: (context, snapshot) {
              final stages = snapshot.data ?? const <String>[];
              if (stages.isEmpty) return const SizedBox.shrink();
              return Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Text(
                    '已记录阶段(parts 状态见错误说明与日志)',
                    style: TextStyle(
                      fontSize: 12,
                      fontWeight: FontWeight.w600,
                      color: t.dim,
                    ),
                  ),
                  const SizedBox(height: 4),
                  for (final stage in stages)
                    Text(
                      stage,
                      style: TextStyle(
                        fontSize: 12,
                        color: t.dim,
                        fontFamily: AppConst.fontMono,
                      ),
                    ),
                  const SizedBox(height: 8),
                ],
              );
            },
          ),
          Text(
            '完整日志: ${record.logPath}',
            style: TextStyle(
              fontSize: 12,
              color: t.faint,
              fontFamily: AppConst.fontMono,
            ),
          ),
          const SizedBox(height: 6),
          Text(
            '失败不展示任何成功 ZIP;组件 parts 缓存按 HEAD 键控保留,可复用性以错误说明为准。',
            style: TextStyle(fontSize: 12, color: t.dim),
          ),
        ],
      ),
    );
  }

  Future<List<String>> _stagesFromLog(String logPath) async {
    try {
      final file = File(logPath);
      if (!file.existsSync()) return const [];
      final lines = await file.readAsLines();
      return lines
          .where((l) => l.contains('阶段: '))
          .map((l) => l.substring(l.indexOf('阶段: ')))
          .toList();
    } catch (_) {
      return const [];
    }
  }
}