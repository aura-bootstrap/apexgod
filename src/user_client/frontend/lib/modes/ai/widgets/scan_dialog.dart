import 'package:flutter/material.dart';

import '../app_state.dart';
import '../models.dart';
import '../../../theme.dart';
import '../../../widgets/top_toast.dart';

/// 智能扫描选择子界面:识别目录下所有视频文件,自动按自增文件名分组,
/// 用户从候选中选择是哪部连续剧(唯一候选也需确认)。
/// 返回选中的候选;取消返回 null。
Future<ScanCandidate?> showScanChooser(
    BuildContext context, AppState state, String dir) {
  return showDialog<ScanCandidate>(
    context: context,
    builder: (_) => _ScanDialog(state: state, dir: dir),
  );
}

class _ScanDialog extends StatefulWidget {
  final AppState state;
  final String dir;
  const _ScanDialog({required this.state, required this.dir});

  @override
  State<_ScanDialog> createState() => _ScanDialogState();
}

class _ScanDialogState extends State<_ScanDialog> {
  bool _loading = true;
  String? _error;
  List<ScanCandidate> _cands = [];
  int _selected = -1;

  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load() async {
    try {
      final j = await widget.state.client.smartScan(widget.dir);
      final list = (j['candidates'] as List? ?? [])
          .map((e) => ScanCandidate.fromJson(e as Map<String, dynamic>))
          .toList();
      if (mounted) {
        setState(() {
          _cands = list;
          _loading = false;
          if (list.length == 1) _selected = 0; // 唯一候选预选中,仍需用户确认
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
      title: Text('选择连续剧', style: TextStyle(fontSize: 16, color: t.ink)),
      content: SizedBox(
        width: 560,
        height: 420,
        child: _loading
            ? const Center(child: CircularProgressIndicator())
            : _error != null
                ? Center(child: Text(_error!, style: TextStyle(color: t.danger)))
                : _cands.isEmpty
                    ? Center(
                        child: Text('未识别到成组视频文件',
                            style: TextStyle(color: t.dim)))
                    : ListView(children: [
                        Padding(
                          padding: const EdgeInsets.only(bottom: 10),
                          child: Text('在 ${widget.dir} 下识别到 ${_cands.length} 部连续剧,请选择:',
                              style: TextStyle(fontSize: 12.5, color: t.dim)),
                        ),
                        for (var i = 0; i < _cands.length; i++)
                          _candidateTile(i, _cands[i], t),
                      ]),
      ),
      actions: [
        TextButton(
          onPressed: () => Navigator.of(context).pop(),
          child: const Text('取消'),
        ),
        FilledButton(
          onPressed: _selected >= 0
              ? () => Navigator.of(context).pop(_cands[_selected])
              : null,
          child: const Text('使用这部剧'),
        ),
      ],
    );
  }

  Widget _candidateTile(int idx, ScanCandidate c, AppTokens t) {
    final on = _selected == idx;
    return Padding(
      padding: const EdgeInsets.only(bottom: 10),
      child: InkWell(
        borderRadius: BorderRadius.circular(10),
        onTap: () => setState(() => _selected = idx),
        child: Container(
          padding: const EdgeInsets.all(14),
          decoration: BoxDecoration(
            color: on ? t.primarySoft : t.bg,
            border: Border.all(color: on ? t.primary : t.border,
                width: on ? 1.5 : 1),
            borderRadius: BorderRadius.circular(10),
          ),
          child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
            Row(children: [
              Icon(
                  on
                      ? Icons.radio_button_checked
                      : Icons.radio_button_off,
                  size: 17,
                  color: on ? t.primary : t.faint),
              const SizedBox(width: 9),
              Expanded(
                child: Text(c.name,
                    style: TextStyle(
                        fontSize: 14,
                        fontWeight: FontWeight.w700,
                        color: on ? t.primaryInk : t.ink)),
              ),
              Text('共 ${c.count} 集 · ${c.sizeLabel}',
                  style: TextStyle(
                      fontSize: 12,
                      fontWeight: FontWeight.w600,
                      color: on ? t.primaryInk : t.dim)),
            ]),
            const SizedBox(height: 7),
            Text('第 ${c.first} ~ ${c.last} 集 · 命名规则 ${c.regex}',
                style: TextStyle(
                    fontSize: 11.5, color: t.dim, fontFamily: AppConst.fontMono)),
            if (c.samples.isNotEmpty) ...[
              const SizedBox(height: 5),
              Text('样例: ${c.samples.join('、')}',
                  style: TextStyle(fontSize: 11, color: t.faint),
                  overflow: TextOverflow.ellipsis),
            ],
          ]),
        ),
      ),
    );
  }
}
