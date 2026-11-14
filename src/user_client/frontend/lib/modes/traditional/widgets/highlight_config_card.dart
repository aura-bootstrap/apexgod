import 'dart:async';

import 'package:flutter/material.dart';

import '../../../theme.dart';
import '../../../widgets/hover_card.dart';
import '../../../widgets/model_center_action.dart';
import '../engine_client.dart';
import '../highlight_diagnostics.dart';
import '../highlight_models.dart';

/// 高光模型区域只呈现执行身份与凭据状态,不编辑任何调参项。
/// 本机 Whisper 路径与高光可编辑子集(质量门槛/候选窗口/成片时长/评分开关)同属
/// config.json 本地覆盖域,由配置页 FieldDef 分组编辑;highlight-config 档案
/// 只保留凭据指针与历史身份,不是配置源。
class HighlightConfigCard extends StatefulWidget {
  final EngineClient client;
  const HighlightConfigCard({super.key, required this.client});

  @override
  State<HighlightConfigCard> createState() => _HighlightConfigCardState();
}

class _HighlightConfigCardState extends State<HighlightConfigCard> {
  HighlightConfig _config = const HighlightConfig();
  bool _loading = true;
  String _error = '';

  @override
  void initState() {
    super.initState();
    unawaited(_load());
  }

  Future<void> _load() async {
    setState(() { _loading = true; _error = ''; });
    try {
      final response = await widget.client.highlightConfig();
      if (!mounted) return;
      setState(() { _config = response.config; _loading = false; });
    } catch (error) {
      if (!mounted) return;
      setState(() {
        _loading = false;
        _error = '高光配置读取失败：${highlightDiagnostic(error)}';
      });
    }
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return HoverCard(
      selected: false,
      child: Container(
        key: const Key('highlight-config-card'),
        padding: const EdgeInsets.fromLTRB(18, 16, 20, 18),
        child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          Text('高光模型', style: TextStyle(fontSize: 15, fontWeight: FontWeight.w700, color: t.ink)),
          Text(_config.isLocal ? '历史本地配置保留' : '云端秘密仅由服务器管理',
            key: const Key('highlight-config-status')),
          if (_loading) const LinearProgressIndicator(minHeight: 2),
          const SizedBox(height: 14),
          ModelCenterAction(status: widget.client.modelCenterStatus, open: widget.client.openModelCenter),
          if (_config.isLocal)
            const Text('本版本暂停接入自定义本地模型；历史配置与秘密引用保留，不自动切云。模型管理中心本期仅提供盘点，尚未接通新任务推理。',
              key: Key('highlight-local-paused')),
          if (_config.localVision.enabled)
            const Text('历史独立本地视觉配置仅保留，本版本暂停新增接入；中心盘点不代表推理可用。'),
          if (_config.isLegacy)
            const Text('历史视觉配置只读保留，不自动修订或切换执行路由。', key: Key('highlight-legacy-warning')),
          if (_error.isNotEmpty) ...[
            const SizedBox(height: 14),
            Text(_error, key: const Key('highlight-config-error'), style: TextStyle(color: t.danger)),
            OutlinedButton.icon(
              key: const Key('highlight-reload'), onPressed: _loading ? null : _load,
              icon: const Icon(Icons.refresh), label: const Text('重新读取'),
            ),
          ],
        ]),
      ),
    );
  }
}
