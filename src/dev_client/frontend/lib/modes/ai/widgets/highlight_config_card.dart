import 'dart:async';

import 'package:flutter/material.dart';

import '../../../highlight_diagnostics.dart';
import '../../../theme.dart';
import '../../../widgets/model_center_action.dart';
import '../engine_client.dart';
import '../models.dart';
import 'highlight_params_section.dart';

/// 既有生成配置页内的高光评分区。网络模型由管理版维护，历史执行路由保留。
class HighlightConfigCard extends StatefulWidget {
  final EngineClient client;
  const HighlightConfigCard({super.key, required this.client});

  @override
  State<HighlightConfigCard> createState() => _HighlightConfigCardState();
}

class _HighlightConfigCardState extends State<HighlightConfigCard> {
  final _whisperCLIPath = TextEditingController();
  final _whisperModelPath = TextEditingController();
  final _vadModelPath = TextEditingController();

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
    for (final controller in [
      _whisperCLIPath,
      _whisperModelPath,
      _vadModelPath,
    ]) {
      controller.dispose();
    }
    super.dispose();
  }

  void _apply(HighlightConfigResponse response) {
    _config = response.config;
    _sha256 = response.publicSHA256;
    _whisperCLIPath.text = _config.local['whisper_cli_path'] as String? ?? '';
    _whisperModelPath.text =
        _config.local['whisper_model_path'] as String? ?? '';
    _vadModelPath.text = _config.local['vad_model_path'] as String? ?? '';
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
    }
  }

  void _updateScoring(HighlightScoringConfig scoring) {
    setState(() {
      _config = _config.copyWith(scoring: scoring);
      _error = '';
      _message = '';
    });
  }

  void _updateLocalPath(String key, String value) {
    final local = Map<String, dynamic>.from(_config.local)
      ..[key] = value.trim();
    setState(() {
      _config = _config.copyWith(local: local);
      _error = '';
      _message = '';
    });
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
        scoring: _config.scoring.copyWith(visionEnabled: false),
      );
      _error = '';
      _message = '已显式修订为 audio_text_stream_v1；保存后生效。';
    });
  }

  String? _validateWhisperPaths() {
    final cli = _whisperCLIPath.text.trim();
    final model = _whisperModelPath.text.trim();
    if (cli.isEmpty != model.isEmpty) {
      return 'Whisper CLI 与模型路径须同时填写';
    }
    if (_vadModelPath.text.trim().isNotEmpty && cli.isEmpty) {
      return '配置 VAD 前须同时填写 Whisper CLI 与模型路径';
    }
    return null;
  }

  Future<void> _save() async {
    if (_busy || _loading || !_loaded) return;
    // 网络模型与秘密由管理版维护，不参与本地路径保存校验或修改。
    final fieldError = _validateWhisperPaths();
    if (fieldError != null) {
      setState(() => _error = fieldError);
      return;
    }
    final local = Map<String, dynamic>.from(_config.local)
      ..['whisper_cli_path'] = _whisperCLIPath.text.trim()
      ..['whisper_model_path'] = _whisperModelPath.text.trim()
      ..['vad_model_path'] = _vadModelPath.text.trim();
    setState(() {
      _busy = true;
      _error = '';
      _message = '';
    });
    try {
      final response = await widget.client.putHighlightConfig(
        _config.copyWith(local: local),
      );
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
        _error = '高光配置保存失败：${highlightDiagnostic(
          error,
          execution: _config.modelExecution,
          localVision: _config.localVision.enabled,
        )}';
      });
    }
  }

  Widget _whisperFields() {
    return Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
      Text(
        '本地 Whisper 转写',
        style: TextStyle(
          fontSize: 13,
          fontWeight: FontWeight.w600,
          color: context.tokens.ink,
        ),
      ),
      const SizedBox(height: 4),
      Text(
        '无论文本评分在本地还是云端，转写都在本机执行；路径不进入公开哈希或云端请求。CLI 与模型均留空时仅使用有效字幕或缓存。',
        style: TextStyle(fontSize: 11.5, color: context.tokens.faint),
      ),
      const SizedBox(height: 10),
      Wrap(spacing: 14, runSpacing: 12, children: [
        SizedBox(
          width: 390,
          child: TextField(
            key: const Key('highlight-whisper-cli-path'),
            controller: _whisperCLIPath,
            enabled: !_busy,
            decoration: const InputDecoration(
              labelText: 'Whisper CLI 路径',
              helperText: '与 Whisper 模型路径同时填写或同时留空',
            ),
            onChanged: (value) =>
                _updateLocalPath('whisper_cli_path', value),
          ),
        ),
        SizedBox(
          width: 390,
          child: TextField(
            key: const Key('highlight-whisper-model-path'),
            controller: _whisperModelPath,
            enabled: !_busy,
            decoration: const InputDecoration(labelText: 'Whisper 模型路径'),
            onChanged: (value) =>
                _updateLocalPath('whisper_model_path', value),
          ),
        ),
        SizedBox(
          width: 390,
          child: TextField(
            key: const Key('highlight-vad-model-path'),
            controller: _vadModelPath,
            enabled: !_busy,
            decoration: const InputDecoration(
              labelText: 'VAD 模型路径（可选）',
              helperText: '填写前须先配置完整 Whisper 路径',
            ),
            onChanged: (value) => _updateLocalPath('vad_model_path', value),
          ),
        ),
      ]),
    ]);
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final scoring = _config.scoring;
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
            '音频文本链只发送音频与转写文本；执行位置、Provider、模型、超时和公开版本随任务快照固化。',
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
          if (_config.isLocal)
            const Text('本版本暂停接入自定义本地模型；历史配置与秘密引用保留，不自动切云。中心仅提供盘点，尚未接通新任务推理。'),
          const SizedBox(height: 14),
          _whisperFields(),
          HighlightParamsSection(
            config: _config,
            busy: _busy,
            onChanged: _updateParams,
          ),
          if (_config.needsRevision) ...[
            const SizedBox(height: 10),
            Text(
              '当前配置不是内置原生流式档（旧 Contact Sheet / 整集批处理，或仍开启视觉输入）。必须显式修订，且不会自动切换到本地。',
              style: TextStyle(fontSize: 12, color: t.danger),
            ),
            const SizedBox(height: 6),
            OutlinedButton.icon(
              key: const Key('highlight-revise-legacy'),
              onPressed: _busy ? null : _reviseLegacy,
              icon: const Icon(Icons.edit_note, size: 17),
              label: const Text('修订为原生流式链'),
            ),
            if (_config.isLegacy || scoring.visionEnabled)
              SwitchListTile(
                key: const Key('highlight-vision'),
                contentPadding: EdgeInsets.zero,
                title: const Text('旧配置视觉输入（仅历史语义）'),
                subtitle: const Text('仅用于识别旧配置；新任务保存前必须显式修订并关闭视觉。'),
                value: scoring.visionEnabled,
                onChanged: _busy ? null : (value) => _updateScoring(scoring.copyWith(visionEnabled: value)),
              ),
          ] else
            Padding(
              padding: const EdgeInsets.only(top: 8),
              child: Text(
                '${_config.analysisChain} · ${_config.audioFeatureSchema} · ${_config.promptVersion} · 禁止视觉输入',
                style: TextStyle(fontSize: 11.5, color: t.faint),
              ),
            ),
          if (_config.localVision.enabled)
            const Text('历史独立本地视觉配置与秘密引用保留，本版本暂停新增接入。'),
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
