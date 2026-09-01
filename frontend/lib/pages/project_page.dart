import 'package:file_selector/file_selector.dart';
import 'package:flutter/material.dart';

import '../app_state.dart';
import '../engine_client.dart';
import '../models.dart';
import '../theme.dart';
import '../widgets/episode_picker_dialog.dart';
import '../widgets/scan_dialog.dart';
import '../widgets/top_toast.dart';
import 'config_page.dart' show isAutoOutDir, basenameOf;

/// 项目页(定制):自动识别 / 手动指定 双入口创建项目,
/// 显示区共用:项目名 + 已选剧集列表 + 切片目录 + 输出命名。
class ProjectPage extends StatefulWidget {
  final AppState state;
  const ProjectPage({super.key, required this.state});

  @override
  State<ProjectPage> createState() => _ProjectPageState();
}

class _ProjectPageState extends State<ProjectPage> {
  AppState get st => widget.state;
  List<String> _autoNames = []; // 自动识别模式下预览出的剧集名
  bool _busy = false;
  bool _episodesExpanded = false; // 已选剧集默认收起

  bool get _manualMode =>
      (getPath(st.config, 'episode_files') as List?)?.isNotEmpty ?? false;

  /// 项目是否已创建:创建流程必经写入素材目录,以此判定。
  bool get _hasProject =>
      (getPath(st.config, 'src_dir')?.toString().trim().isNotEmpty) ?? false;

  @override
  void initState() {
    super.initState();
    st.addListener(_sync);
    _sync();
  }

  @override
  void dispose() {
    st.removeListener(_sync);
    super.dispose();
  }

  void _sync() {
    if (!_manualMode) _previewNames();
    if (mounted) setState(() {});
  }

  /// 自动识别模式:预览正则匹配出的剧集名(供列表显示)。
  Future<void> _previewNames() async {
    final dir = getPath(st.config, 'src_dir')?.toString() ?? '';
    final regex = getPath(st.config, 'episode_regex')?.toString() ?? '';
    if (dir.isEmpty || regex.isEmpty) {
      _autoNames = [];
      return;
    }
    try {
      final j = await st.client.previewScan(dir, regex);
      if (!mounted || _manualMode) return;
      setState(() {
        _autoNames =
            (j['names'] as List? ?? []).map((e) => e.toString()).toList();
      });
    } catch (_) {
      if (mounted && !_manualMode) setState(() => _autoNames = []);
    }
  }

  Future<void> _save() async {
    setState(() => _busy = true);
    try {
      await st.saveConfig();
      if (!mounted) return;
      TopToast.show(context, '配置已保存');
    } on ConfigValidationException catch (e) {
      if (!mounted) return;
      TopToast.show(context,
          '校验失败:${e.issues.map((i) => '${i.field} ${i.msg}').join(';')}',
          error: true);
    } on ApiException catch (e) {
      if (!mounted) return;
      TopToast.show(context, '保存失败: ${e.message}', error: true);
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Future<void> _reload() async {
    await st.reloadConfig();
    if (!mounted) return;
    TopToast.show(context, '已重新加载');
  }

  /// 「创建项目」入口:弹窗二选一(自动识别/手动指定),
  /// 选定剧集后覆盖当前项目信息。
  Future<void> _createProject() async {
    final choice = await showDialog<String>(
      context: context,
      builder: (ctx) {
        final t = ctx.tokens;
        return AlertDialog(
          title: const Text('创建项目'),
          contentPadding: const EdgeInsets.fromLTRB(20, 12, 20, 20),
          content: SizedBox(
            width: 460,
            child: Row(children: [
              Expanded(
                child: _modeBtn(t,
                    icon: Icons.auto_awesome,
                    title: '自动识别',
                    desc: '选目录,智能识别剧集',
                    on: false,
                    onTap: () => Navigator.pop(ctx, 'auto')),
              ),
              const SizedBox(width: 12),
              Expanded(
                child: _modeBtn(t,
                    icon: Icons.checklist,
                    title: '手动指定',
                    desc: '选目录,多选剧集文件',
                    on: false,
                    onTap: () => Navigator.pop(ctx, 'manual')),
              ),
            ]),
          ),
        );
      },
    );
    if (!mounted || choice == null) return;
    if (choice == 'auto') {
      await _autoIdentify();
    } else {
      await _manualSpecify();
    }
  }

  // ---- 自动识别入口 ----
  Future<void> _autoIdentify() async {
    final dir = await getDirectoryPath(confirmButtonText: '选择素材目录');
    if (dir == null || !mounted) return;
    final picked = await showScanChooser(context, st, dir);
    if (picked == null || !mounted) return;
    st.editConfig('src_dir', dir);
    final base = basenameOf(dir);
    if (base != null) st.editConfig('project', base);
    st.editConfig('episode_regex', picked.regex);
    st.editConfig('episode_files', <String>[]); // 清手动列表=自动模式
    if (isAutoOutDir(getPath(st.config, 'out_dir')?.toString())) {
      st.editConfig('out_dir', '$dir\\切片');
    }
    _episodesExpanded = false;
    TopToast.show(context, '已识别「${picked.name}」共 ${picked.count} 集');
  }

  // ---- 手动指定入口 ----
  Future<void> _manualSpecify() async {
    final dir = await getDirectoryPath(confirmButtonText: '选择素材目录');
    if (dir == null || !mounted) return;
    final files = await showEpisodePickerDialog(context, st, dir);
    if (files == null || files.isEmpty || !mounted) return;
    st.editConfig('src_dir', dir);
    final base = basenameOf(dir);
    if (base != null) st.editConfig('project', base);
    st.editConfig('episode_files', files);
    if (isAutoOutDir(getPath(st.config, 'out_dir')?.toString())) {
      st.editConfig('out_dir', '$dir\\切片');
    }
    _episodesExpanded = false;
    TopToast.show(context, '已指定 ${files.length} 个剧集文件');
  }

  Future<void> _browseDir(String key) async {
    final dir = await getDirectoryPath(
        confirmButtonText: key == 'out_dir' ? '选择切片目录' : '选择素材目录');
    if (dir != null) st.editConfig(key, dir);
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final manual = _manualMode;
    final episodes = manual ? _manualEpisodes() : _autoEpisodes();
    return ListView(
      padding: const EdgeInsets.fromLTRB(28, 24, 28, 24),
      children: [
        Row(crossAxisAlignment: CrossAxisAlignment.start, children: [
          Expanded(
            child: Column(crossAxisAlignment: CrossAxisAlignment.start,
                children: [
              Text('项目',
                  style: TextStyle(
                      fontSize: 21, fontWeight: FontWeight.w700, color: t.ink)),
              const SizedBox(height: 4),
              Text(
                  _hasProject
                      ? '再次点「创建项目」将覆盖当前项目信息'
                      : '自动识别或手动指定,二选一创建项目',
                  style: TextStyle(fontSize: 12.5, color: t.dim)),
            ]),
          ),
          OutlinedButton(
              onPressed: _busy ? null : _reload, child: const Text('重置')),
          const SizedBox(width: 10),
          OutlinedButton(
              onPressed: _busy ? null : _save, child: const Text('保存配置')),
          const SizedBox(width: 10),
          FilledButton.icon(
              onPressed: _busy ? null : _createProject,
              icon: const Icon(Icons.add, size: 17),
              label: const Text('创建项目')),
        ]),
        const SizedBox(height: 18),
        // 未创建项目时不提前展示详细信息
        if (!_hasProject)
          _emptyCard(t)
        else ...[
          _projectCard(t),
          const SizedBox(height: 16),
          _episodesCard(t, episodes, manual),
          const SizedBox(height: 16),
          _outputCard(t),
        ],
      ],
    );
  }

  /// 未创建项目时的占位卡片。
  Widget _emptyCard(AppTokens t) {
    return Card(
      child: Padding(
        padding: const EdgeInsets.symmetric(vertical: 56),
        child: Center(
          child: Column(children: [
            Icon(Icons.video_library_outlined, size: 40, color: t.faint),
            const SizedBox(height: 14),
            Text('尚未创建项目',
                style: TextStyle(
                    fontSize: 15, fontWeight: FontWeight.w700, color: t.ink)),
            const SizedBox(height: 6),
            Text('点右上角「创建项目」,自动识别或手动指定剧集',
                style: TextStyle(fontSize: 12.5, color: t.faint)),
          ]),
        ),
      ),
    );
  }

  List<({int num, String name})> _autoEpisodes() => [
        for (var i = 0; i < _autoNames.length; i++)
          (num: i + 1, name: _autoNames[i])
      ];

  List<({int num, String name})> _manualEpisodes() {
    final files = (getPath(st.config, 'episode_files') as List?) ?? [];
    final parsed = <({int num, String name, String raw})>[];
    var fallback = 0;
    for (final f in files) {
      final name = f.toString().split(RegExp(r'[\\/]')).last;
      final m = RegExp(r'(\d+)').firstMatch(name);
      final n = m != null ? int.tryParse(m.group(1)!) : null;
      if (n != null) {
        parsed.add((num: n, name: name, raw: ''));
      } else {
        fallback++;
        parsed.add((num: 9000 + fallback, name: name, raw: ''));
      }
    }
    parsed.sort((a, b) => a.num.compareTo(b.num));
    return [
      for (var i = 0; i < parsed.length; i++)
        (num: i + 1, name: parsed[i].name)
    ];
  }

  /// 卡片头:主色指示条 + 加粗标题(可带紧邻徽标/右侧尾部件),
  /// 下方细分隔线与内容区隔开。
  Widget _cardHeader(AppTokens t, String title,
      {Widget? beside, List<Widget> trailing = const []}) {
    return Column(children: [
      Row(children: [
        Container(
          width: 4,
          height: 15,
          decoration: BoxDecoration(
              color: t.primary, borderRadius: BorderRadius.circular(2)),
        ),
        const SizedBox(width: 8),
        Text(title,
            style: TextStyle(
                fontSize: 15, fontWeight: FontWeight.w700, color: t.ink)),
        if (beside != null) ...[const SizedBox(width: 10), beside],
        const Spacer(),
        ...trailing,
      ]),
      const SizedBox(height: 12),
      const Divider(height: 1),
    ]);
  }

  Widget _projectCard(AppTokens t) {
    return Card(
      child: Padding(
        padding: const EdgeInsets.all(20),
        child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          _cardHeader(t, '项目信息'),
          const SizedBox(height: 16),
          _labeledField(t, '项目名',
              value: getPath(st.config, 'project')?.toString() ?? '',
              onChanged: (s) => st.editConfig('project', s)),
          const SizedBox(height: 12),
          _labeledField(t, '素材目录',
              value: getPath(st.config, 'src_dir')?.toString() ?? '',
              onChanged: (s) => st.editConfig('src_dir', s),
              onBrowse: () => _browseDir('src_dir')),
        ]),
      ),
    );
  }

  Widget _modeBtn(AppTokens t,
      {required IconData icon,
      required String title,
      required String desc,
      required bool on,
      required VoidCallback onTap}) {
    return InkWell(
      borderRadius: BorderRadius.circular(10),
      onTap: onTap,
      child: Container(
        padding: const EdgeInsets.all(14),
        decoration: BoxDecoration(
          color: on ? t.primarySoft : t.bg,
          border: Border.all(color: on ? t.primary : t.border,
              width: on ? 1.5 : 1),
          borderRadius: BorderRadius.circular(10),
        ),
        child: Row(children: [
          Icon(icon, size: 20, color: on ? t.primaryInk : t.faint),
          const SizedBox(width: 10),
          Expanded(
            child: Column(crossAxisAlignment: CrossAxisAlignment.start,
                children: [
              Text(title,
                  style: TextStyle(
                      fontSize: 13.5,
                      fontWeight: FontWeight.w700,
                      color: on ? t.primaryInk : t.ink)),
              Text(desc, style: TextStyle(fontSize: 11, color: t.faint)),
            ]),
          ),
        ]),
      ),
    );
  }

  Widget _labeledField(AppTokens t, String label,
      {required String value,
      required ValueChanged<String> onChanged,
      VoidCallback? onBrowse}) {
    return Row(children: [
      SizedBox(
        width: 68,
        child: Text(label,
            style: TextStyle(
                fontSize: 13, fontWeight: FontWeight.w600, color: t.ink)),
      ),
      Expanded(
        child: TextFormField(
          key: ValueKey('$label|$value'),
          initialValue: value,
          style: TextStyle(fontSize: 13, color: t.ink),
          decoration: const InputDecoration(isDense: true),
          onChanged: onChanged,
        ),
      ),
      if (onBrowse != null) ...[
        const SizedBox(width: 8),
        OutlinedButton.icon(
          onPressed: onBrowse,
          icon: const Icon(Icons.folder_open, size: 15),
          label: const Text('浏览'),
        ),
      ],
    ]);
  }

  Widget _episodesCard(AppTokens t, List<({int num, String name})> episodes,
      bool manual) {
    return Card(
      child: Padding(
        padding: const EdgeInsets.all(18),
        child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          _cardHeader(t, '已选剧集',
              beside: Container(
                padding:
                    const EdgeInsets.symmetric(horizontal: 9, vertical: 3),
                decoration: BoxDecoration(
                    color: t.primarySoft,
                    borderRadius: BorderRadius.circular(99)),
                child: Text(manual ? '手动指定' : '自动识别',
                    style: TextStyle(
                        fontSize: 11,
                        fontWeight: FontWeight.w700,
                        color: t.primaryInk)),
              ),
              trailing: [
                Text('共 ${episodes.length} 集',
                    style: TextStyle(
                        fontSize: 12.5,
                        fontWeight: FontWeight.w600,
                        color: t.dim)),
                if (episodes.isNotEmpty) ...[
                  const SizedBox(width: 2),
                  IconButton(
                    onPressed: () =>
                        setState(() => _episodesExpanded = !_episodesExpanded),
                    icon: Icon(
                        _episodesExpanded
                            ? Icons.expand_less
                            : Icons.expand_more,
                        size: 20,
                        color: t.dim),
                    tooltip: _episodesExpanded ? '收起' : '展开',
                    visualDensity: VisualDensity.compact,
                  ),
                ],
              ]),
          const SizedBox(height: 12),
          if (episodes.isEmpty)
            Padding(
              padding: const EdgeInsets.symmetric(vertical: 24),
              child: Center(
                child: Text('尚未选择剧集——点上方入口开始',
                    style: TextStyle(fontSize: 12.5, color: t.faint)),
              ),
            )
          else if (!_episodesExpanded)
            // 默认收起:一行摘要,点击展开
            InkWell(
              borderRadius: BorderRadius.circular(6),
              onTap: () => setState(() => _episodesExpanded = true),
              child: Padding(
                padding: const EdgeInsets.symmetric(vertical: 6),
                child: Row(children: [
                  Expanded(
                    child: Text(
                        '第${episodes.first.num}集 ~ 第${episodes.last.num}集 · 点击展开',
                        style: TextStyle(fontSize: 12.5, color: t.faint)),
                  ),
                ]),
              ),
            )
          else
            ConstrainedBox(
              constraints: const BoxConstraints(maxHeight: 300),
              // 三列网格,横向放 3 列
              child: GridView.builder(
                shrinkWrap: true,
                gridDelegate: const SliverGridDelegateWithFixedCrossAxisCount(
                  crossAxisCount: 3,
                  mainAxisExtent: 26,
                ),
                itemCount: episodes.length,
                itemBuilder: (c, i) {
                  final ep = episodes[i];
                  return Row(children: [
                    SizedBox(
                      width: 56,
                      child: Text('第${ep.num}集',
                          style: TextStyle(
                              fontSize: 12,
                              fontWeight: FontWeight.w600,
                              color: t.primaryInk)),
                    ),
                    Expanded(
                      child: Text(ep.name,
                          style: TextStyle(fontSize: 12, color: t.ink),
                          overflow: TextOverflow.ellipsis),
                    ),
                  ]);
                },
              ),
            ),
        ]),
      ),
    );
  }

  Widget _outputCard(AppTokens t) {
    return Card(
      child: Padding(
        padding: const EdgeInsets.all(20),
        child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          _cardHeader(t, '输出'),
          const SizedBox(height: 14),
          _labeledField(t, '切片目录',
              value: getPath(st.config, 'out_dir')?.toString() ?? '',
              onChanged: (s) => st.editConfig('out_dir', s),
              onBrowse: () => _browseDir('out_dir')),
          const SizedBox(height: 12),
          _labeledField(t, '命名模板',
              value: getPath(st.config, 'out_name')?.toString() ?? '',
              onChanged: (s) => st.editConfig('out_name', s)),
          const SizedBox(height: 4),
          Text('支持 {prefix} {seq:03d} 占位',
              style: TextStyle(fontSize: 11, color: t.faint)),
        ]),
      ),
    );
  }
}
