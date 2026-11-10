import 'dart:async';

import 'package:flutter/material.dart';

import '../model_center.dart';
import 'secondary_action_button.dart';

class ModelCenterAction extends StatefulWidget {
  final Future<Map<String, dynamic>> Function() status;
  final Future<Map<String, dynamic>> Function() open;
  final Future<void> Function(Object?) openUrl;
  final bool autoOpen;

  const ModelCenterAction({
    super.key,
    required this.status,
    required this.open,
    this.openUrl = openModelCenterUrl,
    this.autoOpen = false,
  });

  @override
  State<ModelCenterAction> createState() => _ModelCenterActionState();
}

class _ModelCenterActionState extends State<ModelCenterAction> {
  bool _opening = false;
  bool _openAttempted = false;
  String _feedback = '中心状态读取中…';

  @override
  void initState() {
    super.initState();
    if (widget.autoOpen) {
      unawaited(_open());
    } else {
      unawaited(_loadStatus());
    }
  }

  Future<void> _loadStatus() async {
    try {
      final status = await widget.status().timeout(const Duration(seconds: 5));
      if (!mounted || _openAttempted) return;
      setState(() => _feedback = '中心状态：${status['reason'] ?? status['health_state'] ?? '未知'}');
    } catch (error) {
      if (!mounted || _openAttempted) return;
      setState(() => _feedback = '中心状态读取失败：$error；可点击打开重试');
    }
  }

  Future<void> _open() async {
    if (_opening) return;
    setState(() { _opening = true; _openAttempted = true; _feedback = '正在确认并打开中心…'; });
    try {
      final status = await widget.open().timeout(const Duration(seconds: 25));
      if (!mounted) return;
      final url = status['url'];
      if (url is String && url.isNotEmpty) {
        // Validate before even an injected system opener sees the URL.
        final uri = validateModelCenterUrl(url);
        await widget.openUrl(uri.toString());
        if (!mounted) return;
        setState(() => _feedback = '已请求打开模型中心；不代表界面或推理已验证。');
      } else {
        // The center is a separate service without a built-in web UI: a confirmed
        // status is the whole result, so no browser is opened.
        setState(() => _feedback = '已确认模型中心可用（外部服务，无内置界面）。');
      }
    } catch (error) {
      if (!mounted) return;
      setState(() => _feedback = '打开模型中心失败：$error；请检查后重试');
    } finally {
      if (mounted) setState(() => _opening = false);
    }
  }

  @override
  Widget build(BuildContext context) => Column(
    crossAxisAlignment: CrossAxisAlignment.start,
    children: [
      SecondaryActionButton(
        key: const Key('open-model-center'),
        icon: Icons.open_in_browser,
        label: _opening ? '正在打开…' : '打开模型中心',
        onPressed: _opening ? null : _open,
      ),
      const Text('模型中心是独立的本地服务（由 model_center 仓库的 scripts/run.bat 启动）：这里只读取盘点、绑定与组件证据，不会启动或停止它，也不做推理。'),
      Semantics(liveRegion: true, child: Text(_feedback, key: const Key('model-center-feedback'))),
    ],
  );
}
