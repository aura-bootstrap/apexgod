import 'dart:async';

import 'package:flutter/foundation.dart';

import 'api.dart';
import 'params_store.dart';
import 'state.dart';

/// Server policy state is independent of candidate windows and their versions.
/// 表单编辑经 1s 防抖自动保存为新的不可变版本（版本管理路线，无独立保存按钮）。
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
  bool _conflictRetried = false;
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
  SavePhase savePhase = SavePhase.idle;
  Timer? _debounce;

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
    draft = {'min': '${policy.min}', 'max': '${policy.max}'};
  }

  Future<void> load() => _load(preserveDraft: false);
  Future<void> refresh() => _load(preserveDraft: true);

  Future<void> _load({required bool preserveDraft}) async {
    if (_disposed || busy) return;
    final epoch = _epoch;
    _started = true;
    loading = true;
    error = '';
    notifyListeners();
    try {
      final snapshot = await _state.api.highlightExportPolicy();
      if (!_active(epoch)) return;
      current = snapshot;
      missing = conflict = false;
      savePhase = SavePhase.idle;
      if (!preserveDraft || draft.isEmpty) _setDraft(snapshot.policy);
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
    _setDraft(const HighlightExportPolicy(min: 3, defaultSeconds: 60, max: 60));
    error = '';
    _touch();
  }

  void edit(String field, String raw) {
    if (_disposed || busy || !draft.containsKey(field)) return;
    draft = {...draft, field: raw};
    conflict = false;
    _conflictRetried = false;
    error = '';
    _touch();
  }

  void _touch() {
    notifyListeners();
    _debounce?.cancel();
    final epoch = _epoch;
    _debounce = Timer(const Duration(seconds: 1), () {
      if (!_active(epoch) || busy || conflict) return;
      // ignore: discarded_futures
      save();
    });
  }

  Future<bool> save() async {
    if (_disposed || busy || conflict) return false;
    _debounce?.cancel();
    final min = _parseInt(draft['min']);
    final max = _parseInt(draft['max']);
    // 线上协议要求 default 字段；UI 不再提供默认时长选项，保存时取上限。
    final policy = (min == null || max == null)
        ? null
        : HighlightExportPolicy(min: min, max: max, defaultSeconds: max);
    if (policy == null || policy.validate() != null || (current == null && !missing)) {
      error = '时长必须为整数秒，满足 3 ≤ 最小 ≤ 最大 ≤ 60；缺策略时请先新建策略';
      savePhase = SavePhase.failed;
      notifyListeners();
      return false;
    }
    final epoch = _epoch;
    saving = true;
    savePhase = SavePhase.saving;
    error = '';
    notifyListeners();
    try {
      final snapshot = await _state.api.putHighlightExportPolicy(policy, baseVersion: current?.version ?? 0);
      if (!_active(epoch)) return false;
      current = snapshot;
      missing = conflict = false;
      _conflictRetried = false;
      _setDraft(snapshot.policy);
      history = [];
      selectedHistory = null;
      _detailRequest++;
      detailLoading = false;
      savePhase = SavePhase.saved;
      return true;
    } catch (e) {
      if (!_active(epoch)) return false;
      savePhase = SavePhase.failed;
      if (e is ApiException && (e.conflict || e.code == 'highlight_export_policy_changed')) {
        if (!_conflictRetried) {
          // 自动接管：拉取最新版本后保留草稿重试一次。
          _conflictRetried = true;
          saving = false;
          await _load(preserveDraft: true);
          if (_active(epoch) && !conflict) _touch();
        } else {
          conflict = true;
          error = '导出策略版本冲突，草稿已保留；请编辑后重试自动保存';
        }
      } else {
        error = _errorText(e);
      }
      return false;
    } finally {
      if (_active(epoch)) { saving = false; notifyListeners(); }
    }
  }

  int? _parseInt(String? raw) =>
      raw != null && RegExp(r'^[0-9]+$').hasMatch(raw) ? int.tryParse(raw) : null;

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
    _debounce?.cancel();
    _started = missing = conflict = loading = saving = historyLoading = detailLoading = false;
    _conflictRetried = false;
    current = selectedHistory = null;
    draft = {};
    history = [];
    error = historyError = '';
    savePhase = SavePhase.idle;
    notifyListeners();
  }

  @override
  void dispose() {
    _disposed = true;
    _epoch++;
    _debounce?.cancel();
    _state.highlightConfig.removeListener(_onSessionChanged);
    super.dispose();
  }
}
