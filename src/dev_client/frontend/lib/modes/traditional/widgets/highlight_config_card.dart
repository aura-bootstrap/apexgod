import 'dart:async';

import 'package:flutter/material.dart';

import '../../../highlight_diagnostics.dart';
import '../../../theme.dart';
import '../../../widgets/model_center_action.dart';
import '../../../widgets/top_toast.dart';
import '../engine_client.dart';
import '../models.dart';
import 'highlight_params_section.dart';

/// 既有生成配置页内的高光评分区。模型推理一律经客户端模型中心，
/// 本机不再承载任何模型路径；可调的只有切片参数与导出时长策略。
class HighlightConfigCard extends StatefulWidget {
  final EngineClient client;
  const HighlightConfigCard({super.key, required this.client});

  @override
  State<HighlightConfigCard> createState() => _HighlightConfigCardState();
}

class _HighlightConfigCardState extends State<HighlightConfigCard> {
  HighlightConfig _config = const HighlightConfig();
  bool _loading = false;
  bool _busy = false;
  bool _loaded = false;
  String _error = '';
  String _message = '';
  String _sha256 = '';
  int _serial = 0;

  @override
  void initState() {
    super.initState();
    unawaited(_load());
  }

  @override
  void dispose() {
    _serial++;
    super.dispose();
  }

  void _apply(HighlightConfigResponse response) {
    _config = response.config;
    _sha256 = response.publicSHA256;
    _loaded = true;
  }

  Future<void> _load() async {
    final serial = ++_serial;
    setState(() {
      _loading = true;
      _error = '';
      _message = '';
    });
    try {
      final response = await widget.client.highlightConfig();
      if (!mounted || serial != _serial) return;
      setState(() {
        _apply(response);
        _loading = false;
      });
    } catch (error) {
      if (!mounted || serial != _serial) return;
      setState(() {
        _loading = false;
        _error = '高光配置读取失败：${highlightDiagnostic(error)}';
      });
      TopToast.show(context, _error, error: true);
    }
  }

  void _updateParams(HighlightConfig config) {
    setState(() {
      _config = config;
      _error = '';
      _message = '';
    });
  }

  void _reviseLegacy() {
    if (!_config.needsRevision || _busy) return;
    setState(() {
      _config = _config.copyWith(
        analysisChain: highlightAudioTextStreamChain,
        audioFeatureSchema: highlightAudioFeatureSchema,
        promptVersion: highlightAudioTextPrompt,
        // 旧链不带流式指标，翻链前须补齐，否则保存被流式校验拒。
        analysis: {...highlightAnalysisDefaults, ..._config.analysis},
      );
      _error = '';
      _message = '已显式修订为内置原生流式中心档；保存后生效。';
    });
  }

  Future<void> _save() async {
    if (_busy || _loading || !_loaded) return;
    setState(() {
      _busy = true;
      _error = '';
      _message = '';
    });
    try {
      final response = await widget.client.putHighlightConfig(_config);
      if (!mounted) return;
      setState(() {
        _apply(response);
        _busy = false;
        _message = '高光配置已保存为 v${response.config.version}；已创建任务仍使用原配置版本和密钥修订。';
      });
    } catch (error) {
      if (!mounted) return;
      setState(() {
        _busy = false;
        _error = '高光配置保存失败：${highlightDiagnostic(error)}';
      });
      TopToast.show(context, _error, error: true);
    }
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Card(
      key: const Key('highlight-config-card'),
      child: Padding(
        padding: const EdgeInsets.fromLTRB(18, 16, 20, 18),
        child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          Wrap(spacing: 10, runSpacing: 6, crossAxisAlignment: WrapCrossAlignment.center, children: [
            Icon(Icons.auto_awesome, size: 20, color: t.primaryInk),
            Text('高光评分', style: TextStyle(fontSize: 15, fontWeight: FontWeight.w700, color: t.ink)),
            Text(
              '配置 v${_config.version}',
              key: const Key('highlight-config-status'),
              style: TextStyle(fontSize: 11.5, color: t.faint),
            ),
          ]),
          const SizedBox(height: 6),
          Text(
            '音频文本链只发送音频与转写文本；转写与评分一律经本机模型中心，公开版本随任务快照固化。',
            style: TextStyle(fontSize: 11.5, color: t.faint),
          ),
          if (_sha256.isNotEmpty)
            Padding(
              padding: const EdgeInsets.only(top: 5),
              child: Text(
                '公开配置 SHA-256：$_sha256',
                key: const Key('highlight-config-sha256'),
                style: TextStyle(fontSize: 10.5, color: t.faint, fontFamily: 'monospace'),
              ),
            ),
          if (_loading) ...[
            const SizedBox(height: 10),
            const LinearProgressIndicator(minHeight: 2),
          ],
          const SizedBox(height: 14),
          ModelCenterAction(status: widget.client.modelCenterStatus, open: widget.client.openModelCenter),
          const SizedBox(height: 14),
          HighlightParamsSection(
            config: _config,
            busy: _busy,
            onChanged: _updateParams,
          ),
          if (_config.needsRevision) ...[
            const SizedBox(height: 10),
            Text(
              '当前配置不是内置原生流式中心档（旧 Contact Sheet 或整集批处理链）。必须显式修订，读取时不会自动切换。',
              style: TextStyle(fontSize: 12, color: t.danger),
            ),
            const SizedBox(height: 6),
            OutlinedButton.icon(
              key: const Key('highlight-revise-legacy'),
              onPressed: _busy ? null : _reviseLegacy,
              icon: const Icon(Icons.edit_note, size: 17),
              label: const Text('修订为原生流式链'),
            ),
          ] else
            Padding(
              padding: const EdgeInsets.only(top: 8),
              child: Text(
                '${_config.analysisChain} · ${_config.audioFeatureSchema} · ${_config.promptVersion} · 禁止视觉输入',
                style: TextStyle(fontSize: 11.5, color: t.faint),
              ),
            ),
          if (_error.isNotEmpty)
            Padding(
              padding: const EdgeInsets.only(top: 10),
              child: Text(_error, key: const Key('highlight-config-error'), style: TextStyle(fontSize: 12, color: t.danger)),
            ),
          if (_message.isNotEmpty)
            Padding(
              padding: const EdgeInsets.only(top: 10),
              child: Text(_message, style: TextStyle(fontSize: 12, color: t.success)),
            ),
          const SizedBox(height: 12),
          Row(children: [
            if (_error.startsWith('高光配置读取失败'))
              OutlinedButton.icon(
                key: const Key('highlight-reload'),
                onPressed: _loading ? null : _load,
                icon: const Icon(Icons.refresh, size: 16),
                label: const Text('重新读取'),
              ),
            const Spacer(),
            FilledButton.icon(
              key: const Key('save-highlight-config'),
              onPressed: _busy || _loading || !_loaded ? null : _save,
              icon: _busy
                  ? const SizedBox(width: 16, height: 16, child: CircularProgressIndicator(strokeWidth: 2))
                  : const Icon(Icons.save_outlined, size: 17),
              label: Text(_busy ? '保存中…' : '保存高光配置'),
            ),
          ]),
        ]),
      ),
    );
  }
}
