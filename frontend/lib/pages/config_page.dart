import 'dart:async';

import 'package:file_selector/file_selector.dart';
import 'package:flutter/material.dart';

import '../app_state.dart';
import '../engine_client.dart';
import '../models.dart';
import '../responsive.dart';
import '../theme.dart';
import '../widgets/param_field.dart';
import '../widgets/scan_dialog.dart';
import '../widgets/top_toast.dart';

/// 通用配置页:页头(标题/副标题/保存/重置)+ 分组卡片 + 响应式字段网格。

/// 判断输出目录是否处于"自动生成"形态(空 或 以 \切片 结尾)。
/// 只有自动形态才允许被重选素材目录时覆盖;用户自定义路径一律保留。
bool isAutoOutDir(String? v) => v == null || v.isEmpty || v.endsWith('\\切片');

/// 取目录 basename(正反斜杠/尾斜杠均可);根目录等取不到时返回 null。
String? basenameOf(String dir) {
  final parts = dir.split(RegExp(r'[\\/]')).where((s) => s.isNotEmpty).toList();
  if (parts.isEmpty) return null;
  return parts.last;
}

class ConfigPageView extends StatefulWidget {
  final AppState state;
  final ConfigPage page;
  const ConfigPageView({super.key, required this.state, required this.page});

  @override
  State<ConfigPageView> createState() => _ConfigPageViewState();
}

class _ConfigPageViewState extends State<ConfigPageView> {
  bool _busy = false;
  String _scanResult = '';
  bool _downloading = false;
  Timer? _previewTimer;
  int _previewSeq = 0;
  String _lastRegex = '', _lastDir = '';

  AppState get st => widget.state;

  @override
  void initState() {
    super.initState();
    _lastRegex = getPath(st.config, 'episode_regex')?.toString() ?? '';
    _lastDir = getPath(st.config, 'src_dir')?.toString() ?? '';
    st.addListener(_onConfigChanged);
  }

  @override
  void dispose() {
    _previewTimer?.cancel();
    st.removeListener(_onConfigChanged);
    super.dispose();
  }

  /// 手动改 episode_regex/src_dir 后,停手 600ms 触发匹配预览。
  void _onConfigChanged() {
    final regex = getPath(st.config, 'episode_regex')?.toString() ?? '';
    final dir = getPath(st.config, 'src_dir')?.toString() ?? '';
    if (regex == _lastRegex && dir == _lastDir) return;
    _lastRegex = regex;
    _lastDir = dir;
    _previewTimer?.cancel();
    _previewTimer = Timer(const Duration(milliseconds: 600), _preview);
  }

  Future<void> _preview() async {
    final dir = _lastDir.trim(), regex = _lastRegex.trim();
    if (dir.isEmpty || regex.isEmpty) {
      if (mounted) setState(() => _scanResult = '');
      return;
    }
    final seq = ++_previewSeq;
    try {
      final j = await st.client.previewScan(dir, regex);
      if (!mounted || seq != _previewSeq) return; // 旧响应丢弃,防乱序
      final count = (j['count'] as num?)?.toInt() ?? 0;
      setState(() {
        _scanResult = count == 0
            ? '无匹配文件'
            : '匹配到 $count 集（第${j['first']}集 ~ 第${j['last']}集）';
      });
    } on ApiException catch (e) {
      if (!mounted || seq != _previewSeq) return;
      setState(() => _scanResult = e.message);
    } catch (_) {}
  }

  Future<void> _save() async {
    setState(() => _busy = true);
    try {
      await st.saveConfig();
      _toast('配置已保存');
    } on ConfigValidationException catch (e) {
      _toast('校验失败:${e.issues.map((i) => '${i.field} ${i.msg}').join(';')}',
          error: true);
    } on ApiException catch (e) {
      _toast('保存失败: ${e.message}', error: true);
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Future<void> _reload() async {
    await st.reloadConfig();
    _toast('已重新加载');
  }

  Future<void> _scan() async {
    // 扫描剧集 = 智能扫描当前素材目录并弹选择子界面
    await _smartScanChooser(getPath(st.config, 'src_dir')?.toString() ?? '');
  }

  Future<void> _browseSrcDir() async {
    final dir = await getDirectoryPath(confirmButtonText: '选择素材目录');
    if (dir == null) return;
    st.editConfig('src_dir', dir);
    // 目录名即项目名(取不到 basename 时保持原值)
    final base = basenameOf(dir);
    if (base != null) st.editConfig('project', base);
    // 选定输入目录后,自动生成输出目录全路径 <素材目录>\切片;
    // 但绝不覆盖用户自定义的输出目录
    if (isAutoOutDir(getPath(st.config, 'out_dir')?.toString())) {
      st.editConfig('out_dir', '$dir\\切片');
    }
    // 选完目录自动弹出智能扫描选择子界面
    await _smartScanChooser(dir);
  }

  Future<void> _browseOutDir() async {
    final dir = await getDirectoryPath(confirmButtonText: '选择输出目录');
    if (dir != null) st.editConfig('out_dir', dir);
  }

  /// 智能扫描并弹选择子界面;确认后只回填 episode_regex(不覆盖目录名项目名)。
  Future<void> _smartScanChooser(String dir) async {
    if (dir.isEmpty) return;
    final picked = await showScanChooser(context, st, dir);
    if (picked == null) return;
    st.editConfig('episode_regex', picked.regex);
    setState(() =>
        _scanResult = '已选「${picked.name}」共 ${picked.count} 集（第${picked.first}~${picked.last} 集）');
  }

  Future<void> _downloadFFmpeg(int build, String name) async {
    setState(() => _downloading = true);
    try {
      await st.downloadFFmpeg(build);
      _toast('开始下载 $name,进度见运行日志');
    } on ApiException catch (e) {
      _toast('下载失败: ${e.message}', error: true);
    } finally {
      if (mounted) setState(() => _downloading = false);
    }
  }

  void _toast(String msg, {bool error = false}) {
    if (!mounted) return;
    TopToast.show(context, msg, error: error);
  }

  @override
  Widget build(BuildContext context) {
    final p = widget.page;
    final t = context.tokens;
    return CenteredContent(
      child: ListView(
        padding: const EdgeInsets.fromLTRB(28, 24, 28, 24),
        children: [
          Row(crossAxisAlignment: CrossAxisAlignment.start, children: [
            Expanded(
              child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
                Text(p.title,
                    style: TextStyle(
                        fontSize: 21, fontWeight: FontWeight.w700, color: t.ink)),
                const SizedBox(height: 4),
                Text(p.subtitle,
                    style: TextStyle(fontSize: 12.5, color: t.dim)),
              ]),
            ),
            OutlinedButton(onPressed: _busy ? null : _reload, child: const Text('重置')),
            const SizedBox(width: 10),
            FilledButton(
              onPressed: _busy ? null : _save,
              child: const Text('保存配置'),
            ),
          ]),
          const SizedBox(height: 18),
          if (p.navId == 'project') ...[
            _ProjectExtras(scanResult: _scanResult, onScan: _scan),
            const SizedBox(height: 16),
          ],
          if (p.navId == 'encode') ...[
            _FFmpegExtras(
              state: st,
              downloading: _downloading,
              onDownload: _downloadFFmpeg,
            ),
            const SizedBox(height: 16),
          ],
          for (final g in p.groups) ...[
            _GroupCard(
              group: g,
              state: st,
              onBrowse: (key) =>
                  key == 'out_dir' ? _browseOutDir() : _browseSrcDir(),
            ),
            const SizedBox(height: 16),
          ],
        ],
      ),
    );
  }
}

class _GroupCard extends StatelessWidget {
  final FieldGroup group;
  final AppState state;
  final void Function(String key) onBrowse;
  const _GroupCard({required this.group, required this.state, required this.onBrowse});

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Card(
      child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        Padding(
          padding: const EdgeInsets.fromLTRB(20, 15, 20, 13),
          child: Row(children: [
            Text(group.title,
                style: TextStyle(
                    fontSize: 14, fontWeight: FontWeight.w700, color: t.ink)),
            const SizedBox(width: 10),
            // Flexible + ellipsis:窄窗口下卡头说明文字不再顶出右侧(溢出修复)
            Flexible(
              child: Text(group.caption,
                  style: TextStyle(fontSize: 12, color: t.faint),
                  overflow: TextOverflow.ellipsis),
            ),
          ]),
        ),
        const Divider(indent: 0),
        Padding(
          padding: const EdgeInsets.fromLTRB(20, 18, 20, 20),
          child: LayoutBuilder(builder: (context, c) {
            final cols = Responsive.fieldColumns(c.maxWidth);
            final gap = 36.0;
            final w = (c.maxWidth - gap * (cols - 1)) / cols;
            return Wrap(
              spacing: gap,
              runSpacing: 20,
              children: [
                for (final def in group.fields)
                  SizedBox(
                    width: w,
                    child: buildFieldControl(
                      def: def,
                      value: getPath(state.config, def.key),
                      onChanged: state.editConfig,
                      onBrowse: def.kind == FieldKind.path
                          ? () => onBrowse(def.key)
                          : null,
                    ),
                  ),
              ],
            );
          }),
        ),
      ]),
    );
  }
}

/// 项目页扩展:扫描剧集。
class _ProjectExtras extends StatelessWidget {
  final String scanResult;
  final VoidCallback onScan;
  const _ProjectExtras({required this.scanResult, required this.onScan});

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Card(
      child: Padding(
        padding: const EdgeInsets.all(16),
        child: Row(children: [
          OutlinedButton.icon(
            onPressed: onScan,
            icon: const Icon(Icons.search, size: 16),
            label: const Text('智能扫描选剧'),
          ),
          const SizedBox(width: 14),
          Expanded(
            child: Text(scanResult,
                style: TextStyle(fontSize: 12.5, color: t.dim),
                overflow: TextOverflow.ellipsis),
          ),
        ]),
      ),
    );
  }
}

/// 编码与环境页扩展:ffmpeg 状态徽标 + 两档下载。
class _FFmpegExtras extends StatelessWidget {
  final AppState state;
  final bool downloading;
  final void Function(int build, String name) onDownload;
  const _FFmpegExtras({required this.state, required this.downloading,
      required this.onDownload});

  // 与 config.FFmpegBuilds 保持一致
  static const builds = [
    ('n8.0(驱动≥580,推荐)', 0),
    ('9.x(驱动≥610)', 1),
  ];

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final ok = state.ffmpegReady;
    // Wrap:窄窗口下下载按钮换行,不再横向溢出
    return Card(
      child: Padding(
        padding: const EdgeInsets.all(16),
        child: Wrap(
          spacing: 8,
          runSpacing: 10,
          crossAxisAlignment: WrapCrossAlignment.center,
          children: [
            Container(
              padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 5),
              decoration: BoxDecoration(
                color: ok ? t.successSoft : t.dangerSoft,
                borderRadius: BorderRadius.circular(99),
              ),
              child: Row(mainAxisSize: MainAxisSize.min, children: [
                Icon(ok ? Icons.check_circle : Icons.error_outline,
                    size: 13, color: ok ? t.success : t.danger),
                const SizedBox(width: 5),
                Text(ok ? 'ffmpeg 内置就绪' : 'ffmpeg 未就绪',
                    style: TextStyle(
                        fontSize: 11.5,
                        fontWeight: FontWeight.w700,
                        color: ok ? t.success : t.danger)),
              ]),
            ),
            ConstrainedBox(
              constraints: const BoxConstraints(minWidth: 120, maxWidth: 400),
              child: Text(state.ffmpegInfo,
                  style: TextStyle(fontSize: 11.5, color: t.faint),
                  overflow: TextOverflow.ellipsis),
            ),
            for (final (name, idx) in builds)
              OutlinedButton.icon(
                onPressed: downloading ? null : () => onDownload(idx, name),
                icon: const Icon(Icons.download, size: 15),
                label: Text('下载 $name'),
              ),
          ],
        ),
      ),
    );
  }
}
