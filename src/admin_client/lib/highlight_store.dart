import 'package:flutter/foundation.dart';

import 'api.dart';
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
  'HIGHLIGHT_INTERNAL' => '高光服务内部错误，请稍后重试或联系管理员',
  _ => error.message,
};

/// 传统高光配置的独立版本化状态。普通 V2/V3 ConfigStore 不感知这些字段。
class HighlightConfigStore extends ChangeNotifier {
  HighlightConfigStore(this._state);

  final AdminState _state;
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
  String error = '';
  int secretResetRevision = 0;
  int configResetRevision = 0;
  final Set<HighlightProvider> _secretInFlight = <HighlightProvider>{};
  final Map<HighlightProvider, String> _secretErrors =
      <HighlightProvider, String>{};

  bool get loaded => _loadStarted && !loading && error.isEmpty;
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
    secretResetRevision++;
    configResetRevision++;
  }

  void edit(String key, Object value) {
    draft = draft.withField(key, value);
    error = '';
    notifyListeners();
  }

  Future<bool> save() async {
    final epoch = _epoch;
    if (!_current(epoch) || saving) return false;
    final validation = draft.validate();
    if (validation != null) {
      error = validation;
      notifyListeners();
      return false;
    }
    saving = true;
    error = '';
    notifyListeners();
    try {
      final snapshot = await _state.api.putHighlightConfig(
        draft,
        baseVersion: version,
      );
      if (!_current(epoch)) return false;
      _applySnapshot(snapshot);
      return true;
    } on ApiException catch (e) {
      if (!_current(epoch)) return false;
      if (_state.handleUnauthorized(e)) {
        error = '会话失效';
      } else {
        error = '${e.code.isEmpty ? '' : '[${e.code}] '}${_highlightErrorMessage(e)}';
      }
      return false;
    } catch (e) {
      if (!_current(epoch)) return false;
      error = e.toString();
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
    _loadStarted = false;
    draft = const HighlightConfig();
    secrets = const HighlightSecretStatuses();
    version = 0;
    sha256 = '';
    savedAt = 0;
    actor = '';
    loading = false;
    saving = false;
    error = '';
    _secretInFlight.clear();
    _secretErrors.clear();
    secretResetRevision++;
    configResetRevision++;
    notifyListeners();
  }

  @override
  void dispose() {
    _disposed = true;
    _epoch++;
    _secretInFlight.clear();
    _secretErrors.clear();
    super.dispose();
  }
}
