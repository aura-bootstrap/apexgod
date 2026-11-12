import 'dart:async';

import 'package:flutter/foundation.dart';

import 'api.dart';
import 'params_store.dart';
import 'state.dart';

// 仅替换已确认的稳定高光错误码；未知码保留服务端安全原文。
String _highlightErrorMessage(ApiException error) => switch (error.code) {
  'HIGHLIGHT_INVALID_REQUEST' => '高光请求无效，请检查请求内容后重试',
  'HIGHLIGHT_REQUEST_INVALID' => '高光评分请求无效，请检查高光配置后重试',
  'HIGHLIGHT_UNAUTHORIZED' => '高光服务授权失败，请重新登录或联系管理员',
  'HIGHLIGHT_FORBIDDEN' => '当前账号无权访问高光服务，请联系管理员',
  'HIGHLIGHT_QUOTA_EXCEEDED' => '高光服务配额已用尽，请调整配额或稍后再试',
  'HIGHLIGHT_CONFIG_INVALID' => '高光配置无效，请检查模型服务、模型和服务地址等配置',
  'HIGHLIGHT_CONFIG_NOT_FOUND' => '高光配置不存在，请先保存高光配置',
  'HIGHLIGHT_CONFIG_CHANGED' => '高光配置已变更，请刷新后重试',
  'HIGHLIGHT_PROVIDER_TIMEOUT' => '高光模型服务响应超时，请稍后重试',
  'HIGHLIGHT_PROVIDER_UNAVAILABLE' => '高光模型服务暂不可用，请稍后重试',
  'HIGHLIGHT_PROVIDER_RESPONSE_INVALID' ||
  'HIGHLIGHT_RESPONSE_INVALID' =>
    '高光模型服务响应协议无效，请检查模型服务配置或联系管理员',
  'HIGHLIGHT_PROVIDER_FAILURE' => '高光模型服务处理失败，请检查模型服务配置或稍后重试',
  'HIGHLIGHT_RATE_LIMITED' => '高光服务请求过于频繁，请稍后重试',
  'HIGHLIGHT_TEMPORARILY_UNAVAILABLE' => '高光服务暂不可用，请稍后重试',
  'HIGHLIGHT_CANCELED' => '高光评分已取消',
  'HIGHLIGHT_AUDIO_ANALYSIS_FAILED' => '音频分析失败：请检查源片音轨、音频解码与本机音频工具。',
  'HIGHLIGHT_TRANSCRIPT_FAILED' => '转写失败：请检查 Whisper 模型、音频输入与本机转写工具。',
  'HIGHLIGHT_LOCAL_MODEL_CONFIG_INVALID' => '本地模型配置无效：请检查回环 Base URL、模型、超时与凭据设置。',
  'HIGHLIGHT_LOCAL_ENDPOINT_REJECTED' => '本地模型端点被拒绝：仅允许本机回环地址，且不得使用重定向。',
  'HIGHLIGHT_LOCAL_SECRET_UNAVAILABLE' => '本地模型凭据不可用：请重新输入本机 API Key；秘密内容已隐藏。',
  'HIGHLIGHT_LOCAL_MODEL_UNAVAILABLE' => '本地模型不可用：请检查回环服务、Base URL、模型与超时设置。',
  'HIGHLIGHT_AUDIO_FEATURES_INVALID' => '音频特征无效：请检查特征 schema、数值与时间范围。',
  'HIGHLIGHT_ANALYSIS_CHAIN_INVALID' => '高光分析链无效：请检查分析链版本与配置引用。',
  'HIGHLIGHT_AMBIGUOUS_EXECUTION' => '高光执行快照无法判定：请重新读取任务详情，不会改用当前全局配置。',
  'HIGHLIGHT_LOCAL_VISION_FAILED' => '本地视觉补充失败：请检查独立回环多模态服务、Base URL、模型与超时。',
  'HIGHLIGHT_INTERNAL' => '高光服务内部错误，请稍后重试或联系管理员',
  _ => error.message,
};

/// 传统高光配置的独立版本化状态。普通 V2/V3 ConfigStore 不感知这些字段。
class HighlightConfigStore extends ChangeNotifier {
  HighlightConfigStore(this._state);

  final AdminState _state;

  AdminState get adminState => _state;
  int get sessionEpoch => _epoch;

  Future<Map<String, dynamic>> modelCenterStatus() => _state.api.modelCenterStatus();
  Future<Map<String, dynamic>> openModelCenter() => _state.api.openModelCenter();
  int _epoch = 0;
  bool _disposed = false;
  bool _loadStarted = false;

  HighlightConfig draft = const HighlightConfig();
  HighlightSecretStatuses secrets = const HighlightSecretStatuses();
  int version = 0;
  String sha256 = '';
  int savedAt = 0;
  String actor = '';
  bool loading = false;
  bool saving = false;
  SavePhase savePhase = SavePhase.idle;
  Timer? _debounce;
  String error = '';
  int secretResetRevision = 0;
  HighlightProvider? secretResetProvider;
  int configResetRevision = 0;
  final Set<HighlightProvider> _secretInFlight = <HighlightProvider>{};
  final Map<HighlightProvider, String> _secretErrors =
      <HighlightProvider, String>{};

  bool get loaded => _loadStarted && !loading && error.isEmpty;
  bool get readOnly => draft.isLegacy;
  bool secretSaving(HighlightProvider provider) =>
      _secretInFlight.contains(provider);
  String secretError(HighlightProvider provider) =>
      _secretErrors[provider] ?? '';

  bool _current(int epoch) => !_disposed && epoch == _epoch;

  Future<void> ensureLoaded() async {
    if (_loadStarted || _disposed) return;
    _loadStarted = true;
    await load();
  }

  Future<void> load() async {
    final epoch = _epoch;
    if (!_current(epoch)) return;
    loading = true;
    error = '';
    notifyListeners();
    try {
      final snapshot = await _state.api.highlightConfig();
      if (!_current(epoch)) return;
      _applySnapshot(snapshot);
    } on ApiException catch (e) {
      if (!_current(epoch)) return;
      if (_state.handleUnauthorized(e)) {
        error = '会话失效';
      } else {
        error = _highlightErrorMessage(e);
      }
      _loadStarted = false;
    } catch (e) {
      if (!_current(epoch)) return;
      error = e.toString();
      _loadStarted = false;
    } finally {
      if (_current(epoch)) {
        loading = false;
        notifyListeners();
      }
    }
  }

  void _applySnapshot(HighlightConfigSnapshot snapshot) {
    draft = snapshot.config;
    secrets = snapshot.secrets;
    version = snapshot.version;
    sha256 = snapshot.sha256;
    savedAt = snapshot.savedAt;
    actor = snapshot.actor;
    error = '';
    savePhase = SavePhase.idle;
    secretResetProvider = null;
    secretResetRevision++;
    configResetRevision++;
  }

  void edit(String key, Object value) {
    if (readOnly) {
      error = 'legacy 高光配置只读，请显式创建音频文本新版本';
      notifyListeners();
      return;
    }
    draft = draft.withField(key, value);
    error = '';
    _touch();
  }

  void _touch() {
    notifyListeners();
    _debounce?.cancel();
    final epoch = _epoch;
    _debounce = Timer(const Duration(seconds: 1), () {
      if (!_current(epoch) || readOnly || loading || saving) return;
      // ignore: discarded_futures
      save();
    });
  }

  void startAudioTextRevision() {
    if (!readOnly || saving) return;
    final defaults = const HighlightConfig();
    draft = HighlightConfig.fromJson(
      {
        ...draft.toJson(),
        'analysis_chain': highlightAnalysisChainAudioTextStreamV1,
        'audio_feature_schema': highlightAudioFeatureSchemaV1,
        'model': draft.model == 'doubao-vision-pro-32k'
            ? draft.provider == HighlightProvider.volcano
                ? 'doubao-pro-32k'
                : defaults.model
            : draft.model,
        'vision_enabled': false,
      },
      requireAnalysisFields: true,
    );
    error = '';
    configResetRevision++;
    _touch();
  }

  Future<bool> save() async {
    final epoch = _epoch;
    if (!_current(epoch) || saving) return false;
    _debounce?.cancel();
    if (readOnly) {
      error = 'legacy 高光配置只读，不能直接保存或迁移';
      savePhase = SavePhase.failed;
      notifyListeners();
      return false;
    }
    final validation = draft.validate();
    if (validation != null) {
      error = validation;
      savePhase = SavePhase.failed;
      notifyListeners();
      return false;
    }
    saving = true;
    savePhase = SavePhase.saving;
    error = '';
    notifyListeners();
    try {
      final snapshot = await _state.api.putHighlightConfig(
        draft,
        baseVersion: version,
      );
      if (!_current(epoch)) return false;
      _applySnapshot(snapshot);
      savePhase = SavePhase.saved;
      notifyListeners();
      return true;
    } on ApiException catch (e) {
      if (!_current(epoch)) return false;
      if (e.conflict || e.code == 'HIGHLIGHT_CONFIG_CHANGED') {
        try {
          final latest = await _state.api.highlightConfig();
          if (!_current(epoch)) return false;
          _applySnapshot(latest);
          error = '[${e.code.isEmpty ? 'CONFLICT' : e.code}] '
              '高光配置已被他人修改，已加载最新版本 ${latest.version}，请核对后重试';
        } catch (_) {
          if (!_current(epoch)) return false;
          error = '[${e.code.isEmpty ? 'CONFLICT' : e.code}] '
              '高光配置已变更，刷新最新版本失败，请稍后重试';
        }
      } else if (_state.handleUnauthorized(e)) {
        error = '会话失效';
      } else {
        error = '${e.code.isEmpty ? '' : '[${e.code}] '}${_highlightErrorMessage(e)}';
      }
      savePhase = SavePhase.failed;
      return false;
    } catch (e) {
      if (!_current(epoch)) return false;
      error = e.toString();
      savePhase = SavePhase.failed;
      return false;
    } finally {
      if (_current(epoch)) {
        saving = false;
        notifyListeners();
      }
    }
  }

  Future<bool> saveSecret(HighlightProvider provider, String key) async {
    final epoch = _epoch;
    if (!_current(epoch) || _secretInFlight.contains(provider)) return false;
    if (key.isEmpty) {
      _secretErrors[provider] = '请输入新 Key；空输入不会替换现有秘密';
      notifyListeners();
      return false;
    }
    _secretInFlight.add(provider);
    _secretErrors.remove(provider);
    notifyListeners();
    try {
      final status = await _state.api.putHighlightSecret(provider, key);
      if (!_current(epoch)) return false;
      secrets = secrets.withStatus(provider, status);
      secretResetProvider = provider;
      secretResetRevision++;
      return true;
    } on ApiException catch (e) {
      if (!_current(epoch)) return false;
      _secretErrors[provider] = _state.handleUnauthorized(e)
          ? '会话失效'
          : '${e.code.isEmpty ? '' : '[${e.code}] '}${_highlightErrorMessage(e)}';
      return false;
    } catch (e) {
      if (!_current(epoch)) return false;
      _secretErrors[provider] = e.toString();
      return false;
    } finally {
      if (_current(epoch)) {
        _secretInFlight.remove(provider);
        notifyListeners();
      }
    }
  }

  Future<bool> clearSecret(HighlightProvider provider) async {
    final epoch = _epoch;
    if (!_current(epoch) || _secretInFlight.contains(provider)) return false;
    _secretInFlight.add(provider);
    _secretErrors.remove(provider);
    notifyListeners();
    try {
      final status = await _state.api.clearHighlightSecret(provider);
      if (!_current(epoch)) return false;
      secrets = secrets.withStatus(provider, status);
      secretResetProvider = provider;
      secretResetRevision++;
      return true;
    } on ApiException catch (e) {
      if (!_current(epoch)) return false;
      _secretErrors[provider] = _state.handleUnauthorized(e)
          ? '会话失效'
          : '${e.code.isEmpty ? '' : '[${e.code}] '}${_highlightErrorMessage(e)}';
      return false;
    } catch (e) {
      if (!_current(epoch)) return false;
      _secretErrors[provider] = e.toString();
      return false;
    } finally {
      if (_current(epoch)) {
        _secretInFlight.remove(provider);
        notifyListeners();
      }
    }
  }

  void reset() {
    if (_disposed) return;
    _epoch++;
    _debounce?.cancel();
    _loadStarted = false;
    draft = const HighlightConfig();
    secrets = const HighlightSecretStatuses();
    version = 0;
    sha256 = '';
    savedAt = 0;
    actor = '';
    loading = false;
    saving = false;
    savePhase = SavePhase.idle;
    error = '';
    _secretInFlight.clear();
    _secretErrors.clear();
    secretResetProvider = null;
    secretResetRevision++;
    configResetRevision++;
    notifyListeners();
  }

  @override
  void dispose() {
    _disposed = true;
    _epoch++;
    _debounce?.cancel();
    _secretInFlight.clear();
    _secretErrors.clear();
    super.dispose();
  }
}
