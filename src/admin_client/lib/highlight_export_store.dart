import 'package:flutter/foundation.dart';

import 'api.dart';
import 'state.dart';

/// Server policy state is independent of candidate windows and their versions.
class HighlightExportStore extends ChangeNotifier {
  HighlightExportStore(this._state) {
    _sessionEpoch = _state.highlightConfig.sessionEpoch;
    _state.highlightConfig.addListener(_onSessionChanged);
  }

  final AdminState _state;
  late int _sessionEpoch;
  int _epoch = 0;
  int _detailRequest = 0;
  bool _disposed = false;
  bool _started = false;
  HighlightExportPolicySnapshot? current;
  HighlightExportPolicySnapshot? selectedHistory;
  Map<String, String> draft = {};
  List<ParamHistEntry> history = [];
  bool missing = false;
  bool conflict = false;
  bool loading = false;
  bool saving = false;
  bool historyLoading = false;
  bool detailLoading = false;
  String error = '';
  String historyError = '';
  String feedback = '';

  bool get busy => loading || saving;
  bool _active(int epoch) => !_disposed && epoch == _epoch;

  void _onSessionChanged() {
    final epoch = _state.highlightConfig.sessionEpoch;
    if (epoch == _sessionEpoch) return;
    _sessionEpoch = epoch;
    reset();
  }

  Future<void> ensureLoaded() async {
    if (_started || _disposed) return;
    await load();
  }

  void _setDraft(HighlightExportPolicy policy) {
    draft = {'min': '${policy.min}', 'default': '${policy.defaultSeconds}', 'max': '${policy.max}'};
  }

  Future<void> load() => _load(preserveDraft: false);
  Future<void> refresh() => _load(preserveDraft: true);

  Future<void> _load({required bool preserveDraft}) async {
    if (_disposed || busy) return;
    final epoch = _epoch;
    _started = true;
    loading = true;
    error = feedback = '';
    notifyListeners();
    try {
      final snapshot = await _state.api.highlightExportPolicy();
      if (!_active(epoch)) return;
      current = snapshot;
      missing = conflict = false;
      if (!preserveDraft || draft.isEmpty) _setDraft(snapshot.policy);
      if (preserveDraft) feedback = '已刷新当前版本 ${snapshot.version}；草稿已保留，请核对后保存';
    } catch (e) {
      if (!_active(epoch)) return;
      if (e is ApiException && e.code == 'highlight_export_policy_missing') {
        current = null;
        missing = true;
        conflict = false;
        if (!preserveDraft) draft = {};
        error = '服务器尚未发布导出策略（highlight_export_policy_missing）';
      } else {
        final message = _errorText(e);
        if (_active(epoch)) error = message;
      }
    } finally {
      if (_active(epoch)) { loading = false; notifyListeners(); }
    }
  }

  String _errorText(Object e) {
    if (e is ApiException) {
      if (_state.handleUnauthorized(e)) return '会话失效，请重新登录';
      return '[${e.code}] ${e.message}';
    }
    return '导出策略操作失败：$e';
  }

  void createDraft() {
    if (_disposed || busy || !missing || draft.isNotEmpty) return;
    _setDraft(const HighlightExportPolicy(min: 20, defaultSeconds: 60, max: 120));
    error = feedback = '';
    notifyListeners();
  }

  void edit(String field, String raw) {
    if (_disposed || busy || !draft.containsKey(field)) return;
    draft = {...draft, field: raw};
    feedback = '';
    if (!conflict) error = '';
    notifyListeners();
  }

  Future<bool> save() async {
    if (_disposed || busy || conflict) return false;
    final values = ['min', 'default', 'max'].map((key) {
      final raw = draft[key] ?? '';
      return RegExp(r'^[0-9]+$').hasMatch(raw) ? int.tryParse(raw) : null;
    }).toList();
    final policy = values.contains(null) ? null : HighlightExportPolicy(
        min: values[0]!, defaultSeconds: values[1]!, max: values[2]!);
    if (policy == null || policy.validate() != null || (current == null && !missing)) {
      error = '时长必须为整数秒，满足 1 ≤ 最小 ≤ 默认 ≤ 最大 ≤ 600；缺策略时请先新建策略';
      notifyListeners();
      return false;
    }
    final epoch = _epoch;
    saving = true;
    error = feedback = '';
    notifyListeners();
    try {
      final snapshot = await _state.api.putHighlightExportPolicy(policy, baseVersion: current?.version ?? 0);
      if (!_active(epoch)) return false;
      current = snapshot;
      missing = conflict = false;
      _setDraft(snapshot.policy);
      history = [];
      selectedHistory = null;
      _detailRequest++;
      detailLoading = false;
      feedback = '已保存导出策略版本 ${snapshot.version}';
      return true;
    } catch (e) {
      if (!_active(epoch)) return false;
      if (e is ApiException && (e.conflict || e.code == 'highlight_export_policy_changed')) {
        conflict = true;
        error = '导出策略版本冲突，草稿已保留；请显式刷新当前版本，核对后再保存';
      } else {
        final message = _errorText(e);
        if (_active(epoch)) error = message;
      }
      return false;
    } finally {
      if (_active(epoch)) { saving = false; notifyListeners(); }
    }
  }

  Future<void> loadHistory() async {
    if (_disposed || historyLoading || busy) return;
    final epoch = _epoch;
    historyLoading = true;
    historyError = '';
    notifyListeners();
    try {
      final entries = await _state.api.highlightExportPolicyHistory();
      if (_active(epoch)) history = entries;
    } catch (e) {
      if (_active(epoch)) {
        final message = _errorText(e);
        if (_active(epoch)) historyError = message;
      }
    } finally {
      if (_active(epoch)) { historyLoading = false; notifyListeners(); }
    }
  }

  Future<void> viewHistory(int version) async {
    if (_disposed) return;
    final epoch = _epoch;
    final request = ++_detailRequest;
    detailLoading = true;
    selectedHistory = null;
    historyError = '';
    notifyListeners();
    try {
      final snapshot = await _state.api.highlightExportPolicyHistoryDetail(version);
      if (_active(epoch) && request == _detailRequest) selectedHistory = snapshot;
    } catch (e) {
      if (_active(epoch) && request == _detailRequest) {
        final message = _errorText(e);
        if (_active(epoch) && request == _detailRequest) historyError = message;
      }
    } finally {
      if (_active(epoch) && request == _detailRequest) { detailLoading = false; notifyListeners(); }
    }
  }

  void reset() {
    if (_disposed) return;
    _epoch++;
    _detailRequest++;
    _started = missing = conflict = loading = saving = historyLoading = detailLoading = false;
    current = selectedHistory = null;
    draft = {};
    history = [];
    error = historyError = feedback = '';
    notifyListeners();
  }

  @override
  void dispose() {
    _disposed = true;
    _epoch++;
    _state.highlightConfig.removeListener(_onSessionChanged);
    super.dispose();
  }
}
