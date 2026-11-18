import 'dart:io';

import 'package:flutter/material.dart';

import '../app_state.dart';
import '../../../theme.dart';

/// ffmpeg 官方下载页(引导用户手动安装的目标)。
const kFfmpegDownloadUrl = 'https://ffmpeg.org/download.html';

/// ffmpeg 自动安装最终失败(failed)时弹出的居中引导框:
/// 显示官方下载地址(点击用默认浏览器打开),引导用户手动安装;
/// 「已安装,重新检查」触发引擎重走 内置→系统→静默安装 流水线——
/// 检查通过(ready)框自动关闭,仍未就绪(failed)框保持不消失。
Future<void> showFFmpegHelpDialog(BuildContext context, AppState state) {
  return showDialog(
    context: context,
    builder: (_) => _FFmpegHelpDialog(state: state),
  );
}

/// 用默认浏览器打开 URL。rundll32 是 GUI 子系统程序,
/// 不会像 cmd /c start 那样闪控制台窗口;零依赖替代 url_launcher。
Future<void> openExternalUrl(String url) async {
  try {
    await Process.run('rundll32', ['url.dll,FileProtocolHandler', url]);
  } catch (_) {}
}

/// 复用现有系统打开能力打开已交付文件或输出目录，不引入 url_launcher。
Future<void> openLocalPath(String path) async {
  if (path.trim().isEmpty) return;
  final uri = Uri.file(path, windows: Platform.isWindows);
  await openExternalUrl(uri.toString());
}

class _FFmpegHelpDialog extends StatefulWidget {
  final AppState state;
  const _FFmpegHelpDialog({required this.state});

  @override
  State<_FFmpegHelpDialog> createState() => _FFmpegHelpDialogState();
}

class _FFmpegHelpDialogState extends State<_FFmpegHelpDialog> {
  bool _closed = false;

  AppState get st => widget.state;

  /// 就绪/点关闭共用:保证 pop 至多一次(ready 自动关与手点关闭可能竞态)。
  void _closeOnce() {
    if (_closed) return;
    _closed = true;
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (mounted) Navigator.of(context).pop();
    });
  }

  Future<void> _recheck() async {
    try {
      await st.client.ffmpegRecheck();
    } catch (_) {
      // 引擎忙/已在跑时回 409:busy 态按钮本就禁用,这里兜底吞掉
    }
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return AnimatedBuilder(
      animation: st,
      builder: (context, _) {
        // 重新检查通过(ready):框自动消失;仍 failed:保持显示并刷新错误
        if (st.ffmpegReady) _closeOnce();
        final busy =
            st.ffmpegPhase == 'checking' || st.ffmpegPhase == 'downloading';
        return AlertDialog(
          backgroundColor: t.surface,
          shape: RoundedRectangleBorder(
            borderRadius: BorderRadius.circular(AppConst.radiusCard),
          ),
          title: Row(children: [
            Icon(Icons.error_outline, size: 20, color: t.danger),
            const SizedBox(width: 8),
            Text('ffmpeg 自动安装失败',
                style: TextStyle(
                    fontSize: 16, fontWeight: FontWeight.w700, color: t.ink)),
          ]),
          content: SizedBox(
            width: 460,
            child: Column(
              mainAxisSize: MainAxisSize.min,
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text('程序内置与系统 PATH 均未找到 ffmpeg,后台自动安装也未成功。'
                    '请手动下载安装,完成后点击下方「已安装」重新检查。',
                    style: TextStyle(fontSize: 12.5, color: t.dim, height: 1.5)),
                if (st.ffmpegError.isNotEmpty) ...[
                  const SizedBox(height: 12),
                  Container(
                    width: double.infinity,
                    padding: const EdgeInsets.symmetric(
                        horizontal: 12, vertical: 9),
                    decoration: BoxDecoration(
                      color: t.dangerSoft,
                      borderRadius: BorderRadius.circular(8),
                    ),
                    child: Text(st.ffmpegError,
                        maxLines: 3,
                        overflow: TextOverflow.ellipsis,
                        style: TextStyle(fontSize: 11.5, color: t.danger)),
                  ),
                ],
                const SizedBox(height: 14),
                Text('官方下载地址(点击在浏览器打开):',
                    style: TextStyle(fontSize: 12.5, color: t.dim)),
                const SizedBox(height: 6),
                Tooltip(
                  message: '在默认浏览器打开',
                  child: InkWell(
                    borderRadius: BorderRadius.circular(4),
                    onTap: () => openExternalUrl(kFfmpegDownloadUrl),
                    child: Padding(
                      padding: const EdgeInsets.symmetric(
                          horizontal: 2, vertical: 3),
                      child: Row(mainAxisSize: MainAxisSize.min, children: [
                        Icon(Icons.open_in_new, size: 14, color: t.primaryInk),
                        const SizedBox(width: 5),
                        Text(kFfmpegDownloadUrl,
                            style: TextStyle(
                                fontSize: 12.5,
                                color: t.primaryInk,
                                decoration: TextDecoration.underline)),
                      ]),
                    ),
                  ),
                ),
                const SizedBox(height: 12),
                Text('安装方式任选其一:1) 安装后加入系统 PATH 环境变量;'
                    '2) 将 ffmpeg.exe 与 ffprobe.exe 放进本程序目录的 bin 文件夹。',
                    style:
                        TextStyle(fontSize: 11.5, color: t.faint, height: 1.5)),
                const SizedBox(height: 16),
                Center(
                  child: FilledButton(
                    onPressed: busy ? null : _recheck,
                    child: Text(busy
                        ? (st.ffmpegPhase == 'downloading'
                            ? '正在重试自动安装 ${(st.ffmpegPct * 100).round()}%…'
                            : '正在重新检查…')
                        : '已安装,重新检查'),
                  ),
                ),
              ],
            ),
          ),
          actions: [
            TextButton(onPressed: _closeOnce, child: const Text('关闭')),
          ],
        );
      },
    );
  }
}
