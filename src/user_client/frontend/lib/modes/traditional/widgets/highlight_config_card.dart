import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../../../theme.dart';
import '../../../widgets/hover_card.dart';
import '../engine_client.dart';
import '../highlight_diagnostics.dart';
import '../models.dart';
import 'param_field.dart';

/// 既有配置工作区内的高光模型区。普通配置与高光配置分别防抖、分别保存。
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
  final _cloudBaseUrl = TextEditingController();
  final _cloudModel = TextEditingController();
  final _cloudTimeout = TextEditingController();
  final _visionBaseUrl = TextEditingController();
  final _visionModel = TextEditingController();
  final _visionTimeout = TextEditingController();
  final _visionApiKey = TextEditingController();

  HighlightConfig _config = const HighlightConfig();
  HighlightConfig? _localDraft;
  HighlightConfig? _cloudProjection;
  bool _apiKeySet = false;
  bool _localVisionApiKeySet = false;
  bool _localKeySetCache = false;
  bool _localVisionKeySetCache = false;
  bool _loading = false;
  bool _busy = false;
  bool _loaded = false;
  bool _obscureKey = true;
  bool _obscureVisionKey = true;
  String _error = '';
  String _message = '';
  Timer? _debounce;
  int _loadSerial = 0;

  @override
  void initState() {
    super.initState();
    unawaited(_load());
  }

  @override
  void dispose() {
    _loadSerial++;
    _debounce?.cancel();
    for (final controller in [
      _baseUrl,
      _model,
      _timeout,
      _whisperCLIPath,
      _whisperModelPath,
      _vadModelPath,
      _apiKey,
      _cloudBaseUrl,
      _cloudModel,
      _cloudTimeout,
      _visionBaseUrl,
      _visionModel,
      _visionTimeout,
      _visionApiKey,
    ]) {
      controller.dispose();
    }
    super.dispose();
  }

  void _syncControllers() {
    final local = _config.isLocal ? _config : _localDraft;
    final scoring = (local ?? _config).scoring;
    _baseUrl.text = scoring.baseUrl;
    _model.text = scoring.model;
    _timeout.text = '${scoring.timeoutSec}';
    final localSettings = (local ?? _config).local;
    _whisperCLIPath.text = localSettings['whisper_cli_path'] as String? ?? '';
    _whisperModelPath.text =
        localSettings['whisper_model_path'] as String? ?? '';
    _vadModelPath.text = localSettings['vad_model_path'] as String? ?? '';
    final cloud = _cloudProjection?.scoring;
    _cloudBaseUrl.text = cloud?.baseUrl ?? '';
    _cloudModel.text = cloud?.model ?? '';
    _cloudTimeout.text = cloud == null ? '' : '${cloud.timeoutSec}';
    final vision = (local ?? _config).localVision;
    _visionBaseUrl.text = vision.baseUrl;
    _visionModel.text = vision.model;
    _visionTimeout.text = '${vision.timeoutSec}';
  }

  void _apply(HighlightConfigResponse response) {
    _config = response.config;
    _apiKeySet = response.apiKeySet;
    _localVisionApiKeySet = response.localVisionApiKeySet;
    if (_config.isLocal) {
      _localDraft = _config;
      _localKeySetCache = response.apiKeySet;
      _localVisionKeySetCache = response.localVisionApiKeySet;
    } else {
      _cloudProjection = _config;
      _localDraft ??= _config.asLocalDraft();
    }
    _apiKey.text = _config.isLocal && _apiKeySet ? _mask : '';
    _obscureKey = true;
    _visionApiKey.text = _config.isLocal && _localVisionApiKeySet ? _mask : '';
    _obscureVisionKey = true;
    _loaded = true;
    _syncControllers();
  }

  Future<void> _load() async {
    final serial = ++_loadSerial;
    _debounce?.cancel();
    setState(() {
      _loading = true;
      _error = '';
      _message = '';
    });
    try {
      final response = await widget.client.highlightConfig();
      if (!mounted || serial != _loadSerial) return;
      setState(() {
        _apply(response);
        _loading = false;
      });
    } catch (error) {
      if (!mounted || serial != _loadSerial) return;
      setState(() {
        _loading = false;
        _error = '高光配置读取失败：${highlightDiagnostic(error)}';
      });
    }
  }

  Future<void> _loadCloudProjection() async {
    final serial = ++_loadSerial;
    setState(() {
      _loading = true;
      _error = '';
      _message = '正在读取服务器公开配置…';
    });
    try {
      final response = await widget.client.highlightCloudConfig();
      if (!mounted || serial != _loadSerial) return;
      if (response.config.isLocal || response.config.isLegacy) {
        throw const FormatException('服务器未提供 audio_text_v1 云端公开配置');
      }
      setState(() {
        _cloudProjection = response.config;
        _loading = false;
        _message = '已读取服务器公开配置';
      });
      _setExecution('cloud');
    } catch (error) {
      if (!mounted || serial != _loadSerial) return;
      setState(() {
        _loading = false;
        _message = '';
        _error = '云端公开配置读取失败：${highlightDiagnostic(error)}';
      });
    }
  }

  void _touch() {
    _debounce?.cancel();
    _debounce = Timer(const Duration(seconds: 1), () {
      unawaited(_save());
    });
  }

  void _edit(HighlightConfig next) {
    if (_busy || _loading || !_loaded) return;
    setState(() {
      _config = next;
      if (next.isLocal) {
        _localDraft = next;
      }
      _error = '';
      _message = '修改将在停止输入 1 秒后自动保存';
    });
    _touch();
  }

  void _updateScoring(HighlightScoringConfig scoring) {
    if (!_config.isLocal) return;
    _edit(_config.copyWith(scoring: scoring));
  }

  void _updateLocalPath(String key, String value) {
    final base = _config.isLocal ? _config : (_localDraft ?? _config);
    final local = Map<String, dynamic>.from(base.local);
    local[key] = value.trim();
    if (!_config.isLocal) {
      _localDraft = base.copyWith(local: local);
    }
    _edit(_config.copyWith(local: local));
  }

  void _setExecution(String? execution) {
    if (execution == null ||
        _busy ||
        _loading ||
        execution == _config.modelExecution) {
      return;
    }
    if (_config.isLegacy) {
      setState(() => _error = '旧视觉配置须先显式修订为音频文本链，再切换执行位置。');
      return;
    }
    if (_config.isLocal) {
      _localDraft = _config;
    } else {
      _cloudProjection = _config;
    }
    final local = execution == 'local';
    if (!local && _cloudProjection == null) {
      unawaited(_loadCloudProjection());
      return;
    }
    late final HighlightConfig next;
    if (local) {
      _apiKeySet = _localKeySetCache;
      _localVisionApiKeySet = _localVisionKeySetCache;
      next = (_localDraft ?? _config.asLocalDraft()).copyWith(
        modelExecution: 'local',
        scoreRoute: 'loopback',
      );
    } else if (_cloudProjection != null) {
      // 恢复完整服务器公开投影，本地草稿、Key 与视觉配置均不混入云端。
      next = _cloudProjection!.copyWith(
        modelExecution: 'cloud',
        scoreRoute: 'highlight_api',
        secretRevision: '',
        localVision: const HighlightLocalVisionConfig(),
        localVisionSupported: false,
      );
    } else {
      // 新安装尚无服务器公开投影时只展示只读占位，并明确阻止无效保存。
      next = _config.copyWith(
        modelExecution: 'cloud',
        scoreRoute: 'highlight_api',
        secretRevision: '',
        localVision: const HighlightLocalVisionConfig(),
        localVisionSupported: false,
      );
    }
    if (!local) {
      _localKeySetCache = _apiKeySet;
      _localVisionKeySetCache = _localVisionApiKeySet;
    }
    _syncControllersFor(next);
    _edit(next);
  }

  void _syncControllersFor(HighlightConfig next) {
    final scoring = next.isLocal
        ? next.scoring
        : (_cloudProjection?.scoring ?? const HighlightScoringConfig(
            provider: '', baseUrl: '', model: '', timeoutSec: 0));
    if (next.isLocal) {
      _baseUrl.text = scoring.baseUrl;
      _model.text = scoring.model;
      _timeout.text = '${scoring.timeoutSec}';
    } else {
      _cloudBaseUrl.text = scoring.baseUrl;
      _cloudModel.text = scoring.model;
      _cloudTimeout.text = scoring.timeoutSec > 0 ? '${scoring.timeoutSec}' : '';
    }
    final localSettings = (next.isLocal ? next : (_localDraft ?? next)).local;
    _whisperCLIPath.text = localSettings['whisper_cli_path'] as String? ?? '';
    _whisperModelPath.text =
        localSettings['whisper_model_path'] as String? ?? '';
    _vadModelPath.text = localSettings['vad_model_path'] as String? ?? '';
    final vision = next.isLocal
        ? next.localVision
        : const HighlightLocalVisionConfig();
    _visionBaseUrl.text = vision.baseUrl;
    _visionModel.text = vision.model;
    _visionTimeout.text = '${vision.timeoutSec}';
    _apiKey.text = next.isLocal && _apiKeySet ? _mask : '';
    _visionApiKey.text = next.isLocal && _localVisionApiKeySet ? _mask : '';
    _obscureKey = true;
    _obscureVisionKey = true;
  }

  void _reviseLegacy() {
    if (!_config.isLegacy || _busy) return;
    _edit(_config.copyWith(
      analysisChain: highlightAudioTextChain,
      audioFeatureSchema: highlightAudioFeatureSchema,
      promptVersion: highlightAudioTextPrompt,
      scoring: _config.scoring.copyWith(visionEnabled: false),
    ));
    setState(() => _message = '已显式修订为音频文本链，仍保持云端执行；将自动保存。');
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

  String? _validate() {
    if (_config.isLegacy) {
      return '旧视觉配置不能直接用于新任务；请先显式修订为音频文本链，不会自动改为本地。';
    }
    final timeout = int.tryParse(_timeout.text.trim());
    if (!_config.isLocal) {
      if (_cloudProjection == null) {
        return '云端服务器公开配置尚未下发，未保存；请重新读取或恢复本地执行。';
      }
      return _validateWhisperPaths();
    }
    String? error = _validateWhisperPaths();
    error ??= validateHighlightModel(_model.text, label: '本地模型');
    error ??= validateHighlightLoopbackUrl(_baseUrl.text, label: '本地 Base URL');
    if (timeout == null || timeout < 1 || timeout > 600) {
      error ??= '本地超时须为 1..600 秒';
    }
    final vision = _config.localVision;
    final visionTimeout = int.tryParse(_visionTimeout.text.trim());
    if (vision.enabled) {
      error ??= validateHighlightLoopbackUrl(
        _visionBaseUrl.text,
        label: '本地视觉 Base URL',
      );
      error ??= validateHighlightModel(_visionModel.text, label: '本地视觉模型');
      if (visionTimeout == null || visionTimeout < 1 || visionTimeout > 600) {
        error ??= '本地视觉超时须为 1..600 秒';
      }
      if (!_config.localVisionSupported) {
        error ??= '当前引擎尚未提供本地视觉持久化字段，未保存；不会改用云端视觉。';
      }
    }
    return error;
  }

  Future<void> _save() async {
    if (_busy || _loading || !_loaded) return;
    final fieldError = _validate();
    if (fieldError != null) {
      setState(() {
        _error = fieldError;
        _message = '';
      });
      return;
    }
    final timeout = int.tryParse(_timeout.text.trim());
    final visionTimeout = int.tryParse(_visionTimeout.text.trim());
    final scoring = _config.isLocal
        ? _config.scoring.copyWith(
            provider: 'local',
            baseUrl: _baseUrl.text.trim(),
            model: _model.text.trim(),
            timeoutSec: timeout,
            visionEnabled: false,
          )
        : _config.scoring;
    final localVision = _config.isLocal
        ? _config.localVision.copyWith(
            baseUrl: _visionBaseUrl.text.trim(),
            model: _visionModel.text.trim(),
            timeoutSec: visionTimeout ?? _config.localVision.timeoutSec,
          )
        : const HighlightLocalVisionConfig();
    final local = Map<String, dynamic>.from(_config.local)
      ..['whisper_cli_path'] = _whisperCLIPath.text.trim()
      ..['whisper_model_path'] = _whisperModelPath.text.trim()
      ..['vad_model_path'] = _vadModelPath.text.trim();
    final submitted = _config.copyWith(
      local: local,
      scoring: scoring,
      localVision: localVision,
      secretRevision: _config.isLocal ? _config.secretRevision : '',
    );
    setState(() {
      _busy = true;
      _error = '';
      _message = '正在自动保存完整高光配置…';
    });
    try {
      final response = await widget.client.putHighlightConfig(
        submitted,
        apiKey: submitted.isLocal ? _apiKey.text : '',
        localVisionApiKey:
            submitted.isLocal && submitted.localVisionSupported
                ? _visionApiKey.text
                : '',
      );
      if (!mounted) return;
      setState(() {
        _apply(response);
        _busy = false;
        _error = '';
        _message = '已自动保存为 v${response.config.version}；已创建任务仍使用原配置和秘密修订。';
      });
    } catch (error) {
      if (!mounted) return;
      setState(() {
        _busy = false;
        _error = '高光配置自动保存失败：${highlightDiagnostic(
          error,
          execution: _config.modelExecution,
          localVision: _config.isLocal && _config.localVision.enabled,
        )}';
        _message = '';
      });
    }
  }

  void _keyChanged(String value, {required bool vision}) {
    setState(() {
      if (value.isEmpty || _maskPattern.hasMatch(value)) {
        if (vision) {
          _obscureVisionKey = true;
        } else {
          _obscureKey = true;
        }
      }
      _error = '';
      _message = '密钥将在停止输入 1 秒后自动保存；空值或纯星号保留旧秘密。';
    });
    _touch();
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
    final maskOnly =
        controller.text.isEmpty || _maskPattern.hasMatch(controller.text);
    return TextField(
      key: key,
      controller: controller,
      enabled: !_busy,
      obscureText: obscure,
      decoration: InputDecoration(
        labelText: label,
        helperText: '已保存秘密只显示纯星号；眼睛仅切换当前输入，不能揭示已保存秘密。',
        suffixIcon: IconButton(
          key: visibilityKey,
          tooltip: maskOnly ? '已保存秘密不可揭示' : (obscure ? '显示当前输入' : '隐藏当前输入'),
          onPressed: maskOnly ? null : onVisibility,
          icon: Icon(obscure
              ? Icons.visibility_outlined
              : Icons.visibility_off_outlined),
        ),
      ),
      onChanged: onChanged,
    );
  }

  Widget _localFields() {
    final scoring = _config.scoring;
    return Wrap(spacing: 14, runSpacing: 12, children: [
      SizedBox(
        width: 390,
        child: TextField(
          key: const Key('highlight-base-url'),
          controller: _baseUrl,
          enabled: !_busy,
          decoration: const InputDecoration(
            labelText: '本地 Base URL',
            helperText: '仅 localhost、127.0.0.1 或 ::1；禁止凭据、query、fragment',
          ),
          onChanged: (value) =>
              _updateScoring(scoring.copyWith(baseUrl: value.trim())),
        ),
      ),
      SizedBox(
        width: 290,
        child: TextField(
          key: const Key('highlight-model'),
          controller: _model,
          enabled: !_busy,
          decoration: const InputDecoration(labelText: '本地模型（必填，不自动猜测）'),
          onChanged: (value) =>
              _updateScoring(scoring.copyWith(model: value)),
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
          onChanged: (value) => _updateScoring(
              scoring.copyWith(timeoutSec: int.tryParse(value) ?? 0)),
        ),
      ),
    ]);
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

  Widget _cloudFields() {
    final cloud = _cloudProjection;
    return Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
      Wrap(spacing: 14, runSpacing: 12, children: [
        SizedBox(
          width: 390,
          child: TextField(
            key: const Key('highlight-cloud-base-url'),
            controller: _cloudBaseUrl,
            enabled: false,
            decoration: const InputDecoration(
              labelText: '云端 Base URL（服务器托管，只读）',
              hintText: '由 Highlight API 解析，不下发本机编辑',
            ),
          ),
        ),
        SizedBox(
          width: 290,
          child: TextField(
            key: const Key('highlight-cloud-model'),
            controller: _cloudModel,
            enabled: false,
            decoration: const InputDecoration(labelText: '云端模型（只读）'),
          ),
        ),
        SizedBox(
          width: 160,
          child: TextField(
            key: const Key('highlight-cloud-timeout'),
            controller: _cloudTimeout,
            enabled: false,
            decoration: const InputDecoration(labelText: '云端超时（只读）'),
          ),
        ),
      ]),
      const SizedBox(height: 8),
      Text(
        cloud == null
            ? '当前响应没有云端公开投影，未用本地字段冒充服务器配置。'
            : 'Provider：${cloud.scoring.provider} · ConfigRef 由创建任务时固定；服务器秘密与本机 Key 均不下发。',
        key: const Key('highlight-cloud-readonly-note'),
        style: TextStyle(fontSize: 11.5, color: context.tokens.faint),
      ),
    ]);
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final vision = _config.localVision;
    return HoverCard(
      selected: false,
      child: Container(
        key: const Key('highlight-config-card'),
        padding: const EdgeInsets.fromLTRB(18, 16, 20, 18),
        child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          Wrap(
            spacing: 10,
            runSpacing: 6,
            crossAxisAlignment: WrapCrossAlignment.center,
            children: [
              Icon(Icons.auto_awesome, size: 20, color: t.primaryInk),
              Text('高光模型',
                  style: TextStyle(
                      fontSize: 15, fontWeight: FontWeight.w700, color: t.ink)),
              Text(
                '配置 v${_config.version} · ${_config.isLocal ? (_apiKeySet ? '本地密钥已保存 · api_key_set=true' : '本地密钥未设置 · api_key_set=false') : '云端秘密仅由服务器管理'}',
                key: const Key('highlight-config-status'),
                style: TextStyle(fontSize: 11.5, color: t.faint),
              ),
            ],
          ),
          const SizedBox(height: 6),
          Text(
            '音频文本链与执行位置随任务快照固化；此区独立自动保存，不进入普通配置版本管理。',
            style: TextStyle(fontSize: 11.5, color: t.faint),
          ),
          if (_loading) ...[
            const SizedBox(height: 10),
            const LinearProgressIndicator(minHeight: 2),
          ],
          const SizedBox(height: 14),
          SizedBox(
            width: 360,
            child: StyledDropdown(
              key: const Key('highlight-execution'),
              value: _config.modelExecution,
              options: const ['local', 'cloud'],
              labelOf: (value) => value == 'local' ? '本地模型（回环）' : '云端模型（Highlight API）',
              decoration: const InputDecoration(labelText: '执行位置'),
              onChanged: _busy || _loading ? (_) {} : _setExecution,
            ),
          ),
          const SizedBox(height: 14),
          if (_config.isLocal) _localFields() else _cloudFields(),
          const SizedBox(height: 14),
          _whisperFields(),
          if (_config.isLegacy) ...[
            const SizedBox(height: 12),
            Text(
              '检测到旧视觉配置。新任务必须显式修订为音频文本链；不会自动切换为本地。',
              key: const Key('highlight-legacy-warning'),
              style: TextStyle(fontSize: 12, color: t.danger),
            ),
            const SizedBox(height: 6),
            OutlinedButton.icon(
              key: const Key('highlight-revise-legacy'),
              onPressed: _busy ? null : _reviseLegacy,
              icon: const Icon(Icons.edit_note, size: 17),
              label: const Text('修订为音频文本链'),
            ),
          ] else
            Padding(
              padding: const EdgeInsets.only(top: 8),
              child: Text(
                '${_config.analysisChain} · ${_config.audioFeatureSchema} · ${_config.promptVersion}',
                style: TextStyle(fontSize: 11.5, color: t.faint),
              ),
            ),
          if (_config.isLocal) ...[
            const SizedBox(height: 12),
            _secretField(
              key: const Key('highlight-api-key'),
              controller: _apiKey,
              label: '本地 API Key（可选）',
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
                    ? '可选本机回环多模态服务；默认关闭，不回退云端。'
                    : '显式 UI 开关 · 当前引擎未提供持久化字段；启用后保存会失败关闭，不回退云端。',
              ),
              value: vision.enabled,
              onChanged: _busy
                  ? null
                  : (value) =>
                      _edit(_config.copyWith(localVision: vision.copyWith(enabled: value))),
            ),
            if (vision.enabled) ...[
              Wrap(spacing: 14, runSpacing: 12, children: [
                SizedBox(
                  width: 390,
                  child: TextField(
                    key: const Key('highlight-local-vision-base-url'),
                    controller: _visionBaseUrl,
                    enabled: !_busy,
                    decoration: const InputDecoration(
                        labelText: '本地视觉 Base URL', helperText: '独立回环多模态服务'),
                    onChanged: (value) => _edit(_config.copyWith(
                        localVision: vision.copyWith(baseUrl: value.trim()))),
                  ),
                ),
                SizedBox(
                  width: 290,
                  child: TextField(
                    key: const Key('highlight-local-vision-model'),
                    controller: _visionModel,
                    enabled: !_busy,
                    decoration:
                        const InputDecoration(labelText: '本地视觉模型（必填）'),
                    onChanged: (value) => _edit(_config.copyWith(
                        localVision: vision.copyWith(model: value))),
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
                    onChanged: (value) => _edit(_config.copyWith(
                        localVision: vision.copyWith(
                            timeoutSec: int.tryParse(value) ?? 0))),
                  ),
                ),
              ]),
              _secretField(
                key: const Key('highlight-local-vision-api-key'),
                controller: _visionApiKey,
                label: '本地视觉 API Key（可选）',
                obscure: _obscureVisionKey,
                visibilityKey: const Key('highlight-local-vision-key-visibility'),
                onVisibility: () =>
                    setState(() => _obscureVisionKey = !_obscureVisionKey),
                onChanged: (value) => _keyChanged(value, vision: true),
              ),
            ],
          ],
          if (_error.isNotEmpty)
            Padding(
              padding: const EdgeInsets.only(top: 10),
              child: Text(_error,
                  key: const Key('highlight-config-error'),
                  style: TextStyle(fontSize: 12, color: t.danger)),
            ),
          if (_message.isNotEmpty)
            Padding(
              padding: const EdgeInsets.only(top: 10),
              child: Text(_message,
                  key: const Key('highlight-config-save-state'),
                  style: TextStyle(fontSize: 12, color: t.success)),
            ),
          if (_error.startsWith('高光配置读取失败'))
            Padding(
              padding: const EdgeInsets.only(top: 10),
              child: OutlinedButton.icon(
                key: const Key('highlight-reload'),
                onPressed: _loading ? null : _load,
                icon: const Icon(Icons.refresh, size: 16),
                label: const Text('重新读取'),
              ),
            ),
        ]),
      ),
    );
  }
}
