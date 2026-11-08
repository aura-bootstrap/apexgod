import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../../../highlight_diagnostics.dart';
import '../../../theme.dart';
import '../engine_client.dart';
import '../models.dart';
import 'styled_dropdown.dart';

/// 既有生成配置页内的高光评分区。执行路由与任务一起固化，秘密只经独立字段提交。
class HighlightConfigCard extends StatefulWidget {
  final EngineClient client;
  const HighlightConfigCard({super.key, required this.client});

  @override
  State<HighlightConfigCard> createState() => _HighlightConfigCardState();
}

class _HighlightConfigCardState extends State<HighlightConfigCard> {
  static const _mask = '************';
  static final _maskPattern = RegExp(r'^\*+$');
  final _baseUrl = TextEditingController();
  final _model = TextEditingController();
  final _timeout = TextEditingController();
  final _whisperCLIPath = TextEditingController();
  final _whisperModelPath = TextEditingController();
  final _vadModelPath = TextEditingController();
  final _apiKey = TextEditingController();
  final _visionBaseUrl = TextEditingController();
  final _visionModel = TextEditingController();
  final _visionTimeout = TextEditingController();
  final _visionApiKey = TextEditingController();

  HighlightConfig _config = const HighlightConfig();
  bool _apiKeySet = false;
  bool _localVisionApiKeySet = false;
  bool _loading = false;
  bool _busy = false;
  bool _obscureKey = true;
  bool _obscureVisionKey = true;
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
      _baseUrl,
      _model,
      _timeout,
      _whisperCLIPath,
      _whisperModelPath,
      _vadModelPath,
      _apiKey,
      _visionBaseUrl,
      _visionModel,
      _visionTimeout,
      _visionApiKey,
    ]) {
      controller.dispose();
    }
    super.dispose();
  }

  void _apply(HighlightConfigResponse response) {
    _config = response.config;
    _apiKeySet = response.apiKeySet;
    _localVisionApiKeySet = response.localVisionApiKeySet;
    _sha256 = response.publicSHA256;
    _baseUrl.text = _config.scoring.baseUrl;
    _model.text = _config.scoring.model;
    _timeout.text = '${_config.scoring.timeoutSec}';
    _whisperCLIPath.text = _config.local['whisper_cli_path'] as String? ?? '';
    _whisperModelPath.text =
        _config.local['whisper_model_path'] as String? ?? '';
    _vadModelPath.text = _config.local['vad_model_path'] as String? ?? '';
    _apiKey.text = _apiKeySet ? _mask : '';
    _obscureKey = true;
    _visionBaseUrl.text = _config.localVision.baseUrl;
    _visionModel.text = _config.localVision.model;
    _visionTimeout.text = '${_config.localVision.timeoutSec}';
    _visionApiKey.text = _localVisionApiKeySet ? _mask : '';
    _obscureVisionKey = true;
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

  void _setExecution(String? execution) {
    if (execution == null || _busy || execution == _config.modelExecution) return;
    if (_config.needsRevision) {
      setState(() => _error = '旧视觉配置须先显式修订为音频文本链，再切换执行位置。');
      return;
    }
    final local = execution == 'local';
    final previous = _config.scoring;
    final scoring = previous.copyWith(
      provider: local ? 'local' : 'volcano',
      baseUrl: local
          ? highlightLocalBaseUrl
          : 'https://ark.cn-beijing.volces.com/api/v3',
      // 路由切换不猜测或沿用另一端模型名，用户必须显式填写。
      model: '',
      visionEnabled: false,
    );
    _baseUrl.text = scoring.baseUrl;
    _model.text = '';
    _apiKey.text = '';
    _apiKeySet = false;
    _obscureKey = true;
    if (!local) {
      _visionApiKey.text = '';
      _localVisionApiKeySet = false;
      _obscureVisionKey = true;
    }
    setState(() {
      _config = _config.copyWith(
        scoring: scoring,
        modelExecution: local ? 'local' : 'cloud',
        scoreRoute: local ? 'loopback' : 'direct',
        secretRevision: '',
        localVision: local
            ? _config.localVision
            : _config.localVision.copyWith(enabled: false, secretRevision: ''),
      );
      _error = '';
      _message = '';
    });
  }

  void _setProvider(String? provider) {
    if (provider == null || _busy || provider == _config.scoring.provider) return;
    final deepseek = provider == 'deepseek';
    final previous = _config.scoring;
    final model = deepseek
        ? (previous.model.startsWith('deepseek-')
            ? previous.model
            : 'deepseek-chat')
        : (previous.provider == 'deepseek' && previous.model == 'deepseek-chat'
            ? ''
            : previous.model);
    final baseUrl = deepseek
        ? 'https://api.deepseek.com/v1'
        : 'https://ark.cn-beijing.volces.com/api/v3';
    _baseUrl.text = baseUrl;
    _model.text = model;
    _apiKey.text = '';
    _apiKeySet = false;
    _obscureKey = true;
    _config = _config.copyWith(secretRevision: '');
    _updateScoring(previous.copyWith(
      provider: provider,
      baseUrl: baseUrl,
      model: model,
    ));
  }

  void _reviseLegacy() {
    if (!_config.needsRevision || _busy) return;
    setState(() {
      _config = _config.copyWith(
        analysisChain: highlightAudioTextChain,
        audioFeatureSchema: highlightAudioFeatureSchema,
        promptVersion: highlightAudioTextPrompt,
        scoring: _config.scoring.copyWith(visionEnabled: false),
      );
      _error = '';
      _message = '已显式修订为 audio_text_v1，仍保持云端 Provider 直连；保存后生效。';
    });
  }

  void _updateLocalVision(HighlightLocalVisionConfig value) {
    setState(() {
      _config = _config.copyWith(localVision: value);
      _error = '';
      _message = '';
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

  String? _cloudUrlError(String raw) {
    try {
      final uri = Uri.parse(raw.trim());
      final loopback = uri.host == 'localhost' ||
          uri.host == '127.0.0.1' ||
          uri.host == '::1';
      if ((uri.scheme != 'https' && !(uri.scheme == 'http' && loopback)) ||
          uri.host.isEmpty ||
          uri.userInfo.isNotEmpty ||
          uri.hasQuery ||
          uri.hasFragment) {
        return '云端 Base URL 须为 HTTPS；仅回环地址可使用 HTTP，且不得含凭据、query 或 fragment';
      }
      uri.port;
    } catch (_) {
      return '云端 Base URL 不是有效 URL';
    }
    return null;
  }

  bool _isNewSecret(String value) =>
      value.isNotEmpty && !_maskPattern.hasMatch(value);

  void _keyChanged(String value, {required bool vision}) {
    setState(() {
      if (value.isEmpty || _maskPattern.hasMatch(value)) {
        if (vision) {
          _obscureVisionKey = true;
        } else {
          _obscureKey = true;
        }
      }
    });
  }

  Future<void> _save() async {
    if (_busy || _loading || !_loaded) return;
    if (_config.needsRevision) {
      setState(() => _error =
          '旧视觉配置不能直接用于新任务；请先点击“修订为音频文本链”，不会自动改为本地执行。');
      return;
    }
    final modelError = validateHighlightModel(_model.text);
    final timeout = int.tryParse(_timeout.text.trim());
    String? fieldError = _validateWhisperPaths() ?? modelError;
    if (_config.isLocal) {
      fieldError ??= validateHighlightLoopbackUrl(_baseUrl.text);
    } else {
      fieldError ??= _cloudUrlError(_baseUrl.text);
      if (!_apiKeySet && !_isNewSecret(_apiKey.text)) {
        fieldError ??= '云端 Provider 直连需要 API Key；本地执行才允许空 Key';
      }
    }
    if (timeout == null || timeout < 1 || timeout > 600) {
      fieldError ??= '超时须为 1..600 秒';
    }
    final vision = _config.localVision;
    final visionTimeout = int.tryParse(_visionTimeout.text.trim());
    if (!_config.isLocal && (vision.enabled || vision.secretRevision.isNotEmpty)) {
      fieldError ??= '云端直连不能携带本地视觉配置或秘密；请切回本地或关闭视觉补充。';
    }
    if (vision.enabled) {
      fieldError ??= validateHighlightLoopbackUrl(
        _visionBaseUrl.text,
        label: '本地视觉 Base URL',
      );
      fieldError ??= validateHighlightModel(
        _visionModel.text,
        label: '本地视觉模型',
      );
      if (visionTimeout == null || visionTimeout < 1 || visionTimeout > 600) {
        fieldError ??= '本地视觉超时须为 1..600 秒';
      }
      if (!_config.localVisionSupported) {
        fieldError ??= '当前引擎尚未提供本地视觉持久化字段，无法保存此开关；请关闭后保存文本配置或升级引擎。';
      }
    }
    if (fieldError != null) {
      setState(() => _error = fieldError!);
      return;
    }
    final scoring = _config.scoring.copyWith(
      baseUrl: _baseUrl.text.trim(),
      model: _model.text.trim(),
      timeoutSec: timeout,
    );
    final localVision = vision.copyWith(
      baseUrl: _visionBaseUrl.text.trim(),
      model: _visionModel.text.trim(),
      timeoutSec: visionTimeout ?? vision.timeoutSec,
    );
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
        _config.copyWith(
          local: local,
          scoring: scoring,
          localVision: localVision,
        ),
        apiKey: _apiKey.text,
        localVisionApiKey: _config.isLocal ? _visionApiKey.text : '',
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

  Widget _secretField({
    required Key key,
    required TextEditingController controller,
    required String label,
    required bool obscure,
    required Key visibilityKey,
    required VoidCallback onVisibility,
    required ValueChanged<String> onChanged,
  }) {
    final maskOnly = controller.text.isEmpty || _maskPattern.hasMatch(controller.text);
    return TextField(
      key: key,
      controller: controller,
      enabled: !_busy,
      obscureText: obscure,
      decoration: InputDecoration(
        labelText: label,
        helperText: '已保存密钥只显示纯星号；同 Provider 空 Key/纯星号保留旧值，换 Provider 须重输（本地可空）。',
        suffixIcon: IconButton(
          key: visibilityKey,
          tooltip: maskOnly ? '已保存秘密不可揭示' : (obscure ? '显示当前输入' : '隐藏当前输入'),
          onPressed: maskOnly ? null : onVisibility,
          icon: Icon(obscure ? Icons.visibility_outlined : Icons.visibility_off_outlined),
        ),
      ),
      onChanged: onChanged,
    );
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
    final vision = _config.localVision;
    return Card(
      key: const Key('highlight-config-card'),
      child: Padding(
        padding: const EdgeInsets.fromLTRB(18, 16, 20, 18),
        child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          Wrap(spacing: 10, runSpacing: 6, crossAxisAlignment: WrapCrossAlignment.center, children: [
            Icon(Icons.auto_awesome, size: 20, color: t.primaryInk),
            Text('高光评分', style: TextStyle(fontSize: 15, fontWeight: FontWeight.w700, color: t.ink)),
            Text(
              '配置 v${_config.version} · ${_apiKeySet ? '密钥已保存 · api_key_set=true' : '未保存密钥 · api_key_set=false'}',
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
          Wrap(spacing: 14, runSpacing: 12, children: [
            SizedBox(
              width: 250,
              child: StyledDropdown(
                key: const Key('highlight-execution'),
                value: _config.modelExecution,
                options: const ['local', 'cloud'],
                labelOf: (value) => value == 'local' ? '本地模型（回环）' : '开发云端（Provider 直连）',
                decoration: const InputDecoration(labelText: '执行位置'),
                onChanged: _busy ? (_) {} : _setExecution,
              ),
            ),
            if (!_config.isLocal)
              SizedBox(
                width: 250,
                child: StyledDropdown(
                  key: const Key('highlight-provider'),
                  value: scoring.provider,
                  options: const ['volcano', 'deepseek'],
                  labelOf: (value) => value == 'volcano' ? 'Volcano' : 'DeepSeek',
                  decoration: const InputDecoration(labelText: 'Provider'),
                  onChanged: _busy ? (_) {} : _setProvider,
                ),
              ),
            SizedBox(
              width: 380,
              child: TextField(
                key: const Key('highlight-base-url'),
                controller: _baseUrl,
                enabled: !_busy,
                decoration: InputDecoration(
                  labelText: 'Base URL',
                  helperText: _config.isLocal ? '仅 localhost、127.0.0.1 或 ::1；禁止凭据、query、fragment' : '开发云端直连地址',
                ),
                onChanged: (value) => _updateScoring(scoring.copyWith(baseUrl: value.trim())),
              ),
            ),
            SizedBox(
              width: 300,
              child: TextField(
                key: const Key('highlight-model'),
                controller: _model,
                enabled: !_busy,
                decoration: InputDecoration(
                  labelText: _config.isLocal ? '本地模型（必填，不自动猜测）' : '模型 / 火山 endpoint ID',
                ),
                onChanged: (value) => _updateScoring(scoring.copyWith(model: value)),
              ),
            ),
            SizedBox(
              width: 160,
              child: TextField(
                key: const Key('highlight-timeout'),
                controller: _timeout,
                enabled: !_busy,
                keyboardType: TextInputType.number,
                inputFormatters: [FilteringTextInputFormatter.digitsOnly],
                decoration: const InputDecoration(labelText: '超时（秒，1–600）'),
                onChanged: (value) => _updateScoring(scoring.copyWith(timeoutSec: int.tryParse(value) ?? 0)),
              ),
            ),
          ]),
          const SizedBox(height: 14),
          _whisperFields(),
          if (_config.needsRevision) ...[
            const SizedBox(height: 10),
            Text(
              '检测到旧 Contact Sheet 视觉配置。新音频文本任务禁止沿用视觉；必须显式修订，且不会自动切换到本地。',
              style: TextStyle(fontSize: 12, color: t.danger),
            ),
            const SizedBox(height: 6),
            OutlinedButton.icon(
              key: const Key('highlight-revise-legacy'),
              onPressed: _busy ? null : _reviseLegacy,
              icon: const Icon(Icons.edit_note, size: 17),
              label: const Text('修订为音频文本链'),
            ),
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
          _secretField(
            key: const Key('highlight-api-key'),
            controller: _apiKey,
            label: _config.isLocal ? '本地 API Key（可选）' : '云端 API Key',
            obscure: _obscureKey,
            visibilityKey: const Key('highlight-key-visibility'),
            onVisibility: () => setState(() => _obscureKey = !_obscureKey),
            onChanged: (value) => _keyChanged(value, vision: false),
          ),
          const Divider(height: 28),
          SwitchListTile(
            key: const Key('highlight-local-vision-enabled'),
            contentPadding: EdgeInsets.zero,
            title: const Text('独立本地视觉补充'),
            subtitle: Text(
              _config.localVisionSupported
                  ? '可选回环多模态模型；不回退云端，与主文本评分独立。'
                  : 'UI 投影 · 当前引擎尚无持久化字段；启用后保存会被明确阻止，不会回退云端。',
            ),
            value: vision.enabled,
            onChanged: _busy ? null : (value) => _updateLocalVision(vision.copyWith(enabled: value)),
          ),
          if (vision.enabled) ...[
            Wrap(spacing: 14, runSpacing: 12, children: [
              SizedBox(
                width: 380,
                child: TextField(
                  key: const Key('highlight-local-vision-base-url'),
                  controller: _visionBaseUrl,
                  enabled: !_busy,
                  decoration: const InputDecoration(labelText: '本地视觉 Base URL', helperText: '独立回环多模态服务'),
                  onChanged: (value) => _updateLocalVision(vision.copyWith(baseUrl: value.trim())),
                ),
              ),
              SizedBox(
                width: 280,
                child: TextField(
                  key: const Key('highlight-local-vision-model'),
                  controller: _visionModel,
                  enabled: !_busy,
                  decoration: const InputDecoration(labelText: '本地视觉模型（必填）'),
                  onChanged: (value) => _updateLocalVision(vision.copyWith(model: value)),
                ),
              ),
              SizedBox(
                width: 160,
                child: TextField(
                  key: const Key('highlight-local-vision-timeout'),
                  controller: _visionTimeout,
                  enabled: !_busy,
                  keyboardType: TextInputType.number,
                  inputFormatters: [FilteringTextInputFormatter.digitsOnly],
                  decoration: const InputDecoration(labelText: '视觉超时（秒）'),
                  onChanged: (value) => _updateLocalVision(vision.copyWith(timeoutSec: int.tryParse(value) ?? 0)),
                ),
              ),
            ]),
            _secretField(
              key: const Key('highlight-local-vision-api-key'),
              controller: _visionApiKey,
              label: '本地视觉 API Key（可选）',
              obscure: _obscureVisionKey,
              visibilityKey: const Key('highlight-local-vision-key-visibility'),
              onVisibility: () => setState(() => _obscureVisionKey = !_obscureVisionKey),
              onChanged: (value) => _keyChanged(value, vision: true),
            ),
          ],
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
