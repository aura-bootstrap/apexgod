import 'package:flutter/material.dart';

import '../app_state.dart';
import '../../../theme.dart';
import '../../../widgets/top_toast.dart';

/// 手动指定模式的剧集多选对话框:列出目录下全部视频文件,复选确认。
/// 返回选中的文件绝对路径列表;取消返回 null。
Future<List<String>?> showEpisodePickerDialog(
    BuildContext context, AppState state, String dir) {
  return showDialog<List<String>>(
    context: context,
    builder: (_) => _EpisodePickerDialog(state: state, dir: dir),
  );
}

class _EpisodePickerDialog extends StatefulWidget {
  final AppState state;
  final String dir;
  const _EpisodePickerDialog({required this.state, required this.dir});

  @override
  State<_EpisodePickerDialog> createState() => _EpisodePickerDialogState();
}

class _EpisodePickerDialogState extends State<_EpisodePickerDialog> {
  bool _loading = true;
  String? _error;
  List<Map<String, dynamic>> _files = [];
  final Set<int> _selected = {};

  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load() async {
    try {
      final files = await widget.state.client.scanFiles(widget.dir);
      if (mounted) {
        setState(() {
          _files = files;
          _selected.addAll(List.generate(files.length, (i) => i)); // 默认全选
          _loading = false;
        });
      }
    } catch (e) {
      if (mounted) {
        setState(() {
          _error = '$e';
          _loading = false;
        });
        TopToast.show(context, _error!, error: true);
      }
    }
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return AlertDialog(
      backgroundColor: t.surface,
      title: Text('手动指定剧集', style: TextStyle(fontSize: 16, color: t.ink)),
      content: SizedBox(
        width: 560,
        height: 440,
        child: _loading
            ? const Center(child: CircularProgressIndicator())
            : _error != null
                ? Center(child: Text(_error!, style: TextStyle(color: t.danger)))
                : _files.isEmpty
                    ? Center(
                        child: Text('目录下没有视频文件',
                            style: TextStyle(color: t.dim)))
                    : Column(crossAxisAlignment: CrossAxisAlignment.start,
                        children: [
                        Row(children: [
                          Expanded(
                            child: Text('${widget.dir} 下共 ${_files.length} 个视频',
                                overflow: TextOverflow.ellipsis,
                                style: TextStyle(fontSize: 12, color: t.dim)),
                          ),
                          TextButton(
                            onPressed: () => setState(() => _selected
                                .addAll(List.generate(_files.length, (i) => i))),
                            child: const Text('全选'),
                          ),
                          TextButton(
                            onPressed: () => setState(() => _selected.clear()),
                            child: const Text('全不选'),
                          ),
                        ]),
                        const SizedBox(height: 6),
                        Expanded(
                          child: ListView.builder(
                            itemCount: _files.length,
                            itemBuilder: (c, i) {
                              final f = _files[i];
                              final on = _selected.contains(i);
                              final size = (f['size'] as num?)?.toInt() ?? 0;
                              return CheckboxListTile(
                                dense: true,
                                value: on,
                                onChanged: (v) => setState(() =>
                                    on ? _selected.remove(i) : _selected.add(i)),
                                title: Text(f['name'] as String? ?? '',
                                    style: TextStyle(
                                        fontSize: 12.5, color: t.ink)),
                                subtitle: Text('${(size / 1024 / 1024).toStringAsFixed(0)} MB',
                                    style: TextStyle(fontSize: 11, color: t.faint)),
                              );
                            },
                          ),
                        ),
                      ]),
      ),
      actions: [
        Text('已选 ${_selected.length} 个',
            style: TextStyle(fontSize: 12, color: t.dim)),
        const SizedBox(width: 12),
        TextButton(
          onPressed: () => Navigator.of(context).pop(),
          child: const Text('取消'),
        ),
        FilledButton(
          onPressed: _selected.isEmpty
              ? null
              : () => Navigator.of(context).pop([
                    for (final i in _selected.toList()..sort())
                      _files[i]['path'] as String
                  ]),
          child: const Text('确定'),
        ),
      ],
    );
  }
}
