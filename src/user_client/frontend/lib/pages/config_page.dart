import 'package:flutter/material.dart';
import 'package:file_selector/file_selector.dart';

import '../app_state.dart';
import '../engine_client.dart';
import '../models.dart';
import '../responsive.dart';
import '../theme.dart';
import '../widgets/param_field.dart';
import '../widgets/top_toast.dart';

/// 通用配置页:页头(标题/副标题/保存/重置)+ 分组卡片 + 响应式字段网格。
/// 「项目」相关字段(素材目录/剧集/输出命名)不在此——由任务向导按任务录入。
class ConfigPageView extends StatefulWidget {
  final AppState state;
  final ConfigPage page;
  const ConfigPageView({super.key, required this.state, required this.page});

  @override
  State<ConfigPageView> createState() => _ConfigPageViewState();
}

class _ConfigPageViewState extends State<ConfigPageView> {
  bool _busy = false;

  AppState get st => widget.state;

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

  void _toast(String msg, {bool error = false}) {
    if (!mounted) return;
    TopToast.show(context, msg, error: error);
  }

  @override
  Widget build(BuildContext context) {
    final p = widget.page;
    final t = context.tokens;
    // 服务器托管配置页只读；本地开放裁剪、首尾拼接与蒙版配置。
    if (p.serverManaged) return _ServerManagedPage(page: p);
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
          if (p.navId == 'encoding') ...[
            _FFmpegStatus(state: st),
            const SizedBox(height: 16),
          ],
          for (final g in p.groups) ...[
            _GroupCard(group: g, state: st),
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
  const _GroupCard({required this.group, required this.state});

  Future<void> _browse(BuildContext context, FieldDef def) async {
    try {
      final String? path;
      if (def.kind == FieldKind.videofile) {
        final file = await openFile(acceptedTypeGroups: const [
          XTypeGroup(label: '视频', extensions: ['mp4', 'mov', 'mkv', 'avi', 'm4v', 'webm', 'ts', 'm2ts']),
        ]);
        path = file?.path;
      } else {
        path = await getDirectoryPath(confirmButtonText: '选择模板文件夹');
      }
      if (!context.mounted || path == null) return;
      state.editConfig(def.key, path);
    } catch (error) {
      if (!context.mounted) return;
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(content: Text('无法打开选择窗口：$error')),
      );
    }
  }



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
        // 托管组只读:纯徽章列出字段名,不渲染编辑控件(与 _ServerManagedPage 同视觉)
        if (group.serverManaged)
          Padding(
            padding: const EdgeInsets.fromLTRB(20, 14, 20, 18),
            child: Wrap(spacing: 8, runSpacing: 8, children: [
              for (final f in group.fields)
                Container(
                  padding:
                      const EdgeInsets.symmetric(horizontal: 10, vertical: 5),
                  decoration: BoxDecoration(
                    color: t.bg,
                    border: Border.all(color: t.border),
                    borderRadius: BorderRadius.circular(99),
                  ),
                  child: Text(f.label,
                      style: TextStyle(fontSize: 11.5, color: t.dim)),
                ),
            ]),
          )
        else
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
                  Builder(builder: (context) {
                    final disabled = fieldDisabled(state.config, def.key);
                    final ctl = buildFieldControl(
                      def: def,
                      onBrowse: () => _browse(context, def),
                      value: getPath(state.config, def.key),
                      onChanged: (key, value) {
                        if (def.kind == FieldKind.range && value is Map) {
                          final lo = asDouble(value['min']);
                          final hi = asDouble(value['max']);
                          if (lo == null || hi == null) return;
                          state.editConfig(key, {
                            'min': def.rangeInteger ? lo.round() : lo,
                            'max': def.rangeInteger ? hi.round() : hi,
                          });
                        } else {
                          state.editConfig(key, value);
                        }
                      },
                      fontsLoader: state.loadFonts,
                    );
                    final pathPrompt = switch (def.key) {
                      'clip.bookends.intro_path' => '请选择片头视频，开始生成前需补齐。',
                      'clip.bookends.outro_path' => '请选择片尾视频，开始生成前需补齐。',
                      _ => null,
                    };
                    final needsPath = !disabled && pathPrompt != null &&
                        (getPath(state.config, def.key)?.toString().trim().isEmpty ?? true);
                    return SizedBox(
                      width: w,
                      child: disabled
                          ? IgnorePointer(
                              child: Opacity(opacity: 0.45, child: ctl))
                          : Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
                              ctl,
                              if (needsPath) ...[
                                const SizedBox(height: 6),
                                Text(pathPrompt, style: TextStyle(fontSize: 12, color: t.warn)),
                              ],
                            ]),
                    );
                  }),
              ],
            );
          }),
        ),
      ]),
    );
  }
}

/// 服务器托管配置页:只读说明,不渲染编辑控件、不提供保存。
/// 说明卡列出本页包含的托管项,避免用户误以为配置丢失。
class _ServerManagedPage extends StatelessWidget {
  final ConfigPage page;
  const _ServerManagedPage({required this.page});

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return CenteredContent(
      child: ListView(
        padding: const EdgeInsets.fromLTRB(28, 24, 28, 24),
        children: [
          Text(page.title,
              style: TextStyle(
                  fontSize: 21, fontWeight: FontWeight.w700, color: t.ink)),
          const SizedBox(height: 4),
          Text(page.subtitle, style: TextStyle(fontSize: 12.5, color: t.dim)),
          const SizedBox(height: 18),
          Card(
            child: Padding(
              padding: const EdgeInsets.all(20),
              child: Column(crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Row(children: [
                      Icon(Icons.cloud_done, size: 16, color: t.primary),
                      const SizedBox(width: 8),
                      Expanded(
                        child: Text('核心参数由服务器按任务下发,本页只读',
                            style: TextStyle(
                                fontSize: 13.5,
                                fontWeight: FontWeight.w700,
                                color: t.ink)),
                      ),
                    ]),
                    const SizedBox(height: 10),
                    Text('这组参数(秘方)不保存在本机:激活授权码后,每次运行任务时由服务器'
                        '按任务加密下发到内存,运行结束即清除。本机配置文件不再保存这些值,'
                        '也无需手动调整。',
                        style:
                            TextStyle(fontSize: 12.5, color: t.dim, height: 1.6)),
                  ]),
            ),
          ),
          const SizedBox(height: 16),
          for (final g in page.groups) ...[
            Card(
              child: Padding(
                padding: const EdgeInsets.fromLTRB(20, 15, 20, 16),
                child: Column(crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Row(children: [
                        Text(g.title,
                            style: TextStyle(
                                fontSize: 14,
                                fontWeight: FontWeight.w700,
                                color: t.ink)),
                        const SizedBox(width: 10),
                        Flexible(
                          child: Text(g.caption,
                              style:
                                  TextStyle(fontSize: 12, color: t.faint),
                              overflow: TextOverflow.ellipsis),
                        ),
                      ]),
                      const SizedBox(height: 10),
                      // 只读:纯文本列出托管字段名,无编辑控件
                      Wrap(spacing: 8, runSpacing: 8, children: [
                        for (final f in g.fields)
                          Container(
                            padding: const EdgeInsets.symmetric(
                                horizontal: 10, vertical: 5),
                            decoration: BoxDecoration(
                              color: t.bg,
                              border: Border.all(color: t.border),
                              borderRadius: BorderRadius.circular(99),
                            ),
                            child: Text(f.label,
                                style: TextStyle(
                                    fontSize: 11.5, color: t.dim)),
                          ),
                      ]),
                    ]),
              ),
            ),
            const SizedBox(height: 16),
          ],
        ],
      ),
    );
  }
}

/// 编码页扩展:ffmpeg 内置状态徽标(ffmpeg 随安装包内置,无下载入口)。
class _FFmpegStatus extends StatelessWidget {
  final AppState state;
  const _FFmpegStatus({required this.state});

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final ok = state.ffmpegReady;
    return Card(
      child: Padding(
        padding: const EdgeInsets.all(16),
        child: Row(children: [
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
          const SizedBox(width: 10),
          Expanded(
            child: Text(
                ok ? state.ffmpegInfo : '${state.ffmpegInfo}(请重新安装或检查 bin 目录)',
                style: TextStyle(fontSize: 11.5, color: t.faint),
                overflow: TextOverflow.ellipsis),
          ),
        ]),
      ),
    );
  }
}
