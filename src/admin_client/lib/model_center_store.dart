import 'dart:async';

import 'package:flutter/foundation.dart';

import 'api.dart';
import 'widgets/model_center_display.dart';

class ModelCenterStore extends ChangeNotifier {
  final AdminApi api;
  ModelCenterStore(this.api);

  bool loading = false, filesLoading = false, _disposed = false, _confirmed = false;
  String error = '', filesError = '', selectedId = '', nextCursor = '';
  Map<String, dynamic> dashboard = {}, inventory = {};
  List<Map<String, dynamic>> files = [];
  final List<String> _cursors = [''];
  int pageIndex = 0, _epoch = 0, _filesEpoch = 0;
  Timer? _poll;

  Map<String, dynamic> get state => centerMap(dashboard['state']);
  Map<String, dynamic> get registry => centerMap(state['registry']);
  Map<String, dynamic> get operation => centerMap(state['active_operation'] ?? state['last_attempt']);
  List<Map<String, dynamic>> get components => centerRows(dashboard['components']);
  List<Map<String, dynamic>> get models => centerRows(historical ? inventory['models'] : dashboard['models']);
  Map<String, dynamic> get selected => models.where((m) => m['id'] == selectedId).firstOrNull ?? {};
  bool get historical => inventory.isNotEmpty && inventory['id'] != centerMap(dashboard['inventory'])['id'];
  bool _current(int epoch) => !_disposed && epoch == _epoch;

  Future<void> load() async {
    if (loading || _disposed) return;
    final epoch = ++_epoch;
    _poll?.cancel();
    loading = true;
    error = '';
    notifyListeners();
    try {
      if (!_confirmed) {
        await api.openModelCenter();
        if (!_current(epoch)) return;
        _confirmed = true;
      }
      final result = await api.modelCenterReport();
      if (!_current(epoch)) return;
      if (result['schema'] != 1 || result['models'] is! List || result['summary'] is! Map ||
          result['state'] is! Map || result['components'] is! List ||
          centerMap(result['state'])['catalog'] is! List ||
          (result['inventory'] != null && result['inventory'] is! Map) ||
          (result['last_complete_inventory'] != null && result['last_complete_inventory'] is! Map)) {
        throw const FormatException('模型中心信息格式无效');
      }
      final previousInventory = inventory['id'];
      final keepHistorical = historical;
      dashboard = result;
      inventory = centerMap(keepHistorical
          ? result['last_complete_inventory'] ?? result['inventory']
          : result['inventory'] ?? result['last_complete_inventory']);
      if (!models.any((m) => m['id'] == selectedId)) selectedId = models.firstOrNull?['id'] as String? ?? '';
      if (previousInventory != inventory['id']) _resetFiles();
      if (inventory.isNotEmpty && selectedId.isNotEmpty) await loadFiles();
      if (!_current(epoch)) return;
    } catch (e) {
      if (!_current(epoch)) return;
      error = '$e';
      _confirmed = false;
    } finally {
      if (_current(epoch)) {
        loading = false;
        notifyListeners();
        final active = centerMap(state['active_operation']);
        if (error.isEmpty && active.isNotEmpty && ['running', 'cancelling'].contains(active['status'])) {
          _poll = Timer(const Duration(seconds: 2), load);
        }
      }
    }
  }

  void selectModel(String id) {
    if (id == selectedId) return;
    selectedId = id;
    _resetFiles();
    notifyListeners();
    unawaited(loadFiles());
  }

  void viewInventory(bool lastComplete) {
    final next = centerMap(dashboard[lastComplete ? 'last_complete_inventory' : 'inventory']);
    if (next.isEmpty || next['id'] == inventory['id']) return;
    inventory = next;
    _resetFiles();
    notifyListeners();
    unawaited(loadFiles());
  }

  void _resetFiles() {
    _filesEpoch++;
    files = [];
    filesError = '';
    filesLoading = false;
    pageIndex = 0;
    _cursors..clear()..add('');
    nextCursor = '';
  }

  Future<void> changePage(bool next) async {
    if (filesLoading || (next ? nextCursor.isEmpty : pageIndex == 0)) return;
    if (next) {
      if (_cursors.length <= pageIndex + 1) {
        _cursors.add(nextCursor);
      } else {
        _cursors[pageIndex + 1] = nextCursor;
      }
      pageIndex++;
    } else {
      pageIndex--;
    }
    await loadFiles();
  }

  Future<void> loadFiles() async {
    if (_disposed || inventory.isEmpty || selectedId.isEmpty) return;
    final epoch = ++_filesEpoch;
    filesLoading = true;
    filesError = '';
    files = [];
    nextCursor = '';
    notifyListeners();
    try {
      final page = await api.modelCenterFiles('${inventory['id']}', selectedId, cursor: _cursors[pageIndex]);
      if (_disposed || epoch != _filesEpoch) return;
      if (page['files'] is! List || page['next_cursor'] is! String) {
        throw const FormatException('模型文件信息格式无效');
      }
      files = centerRows(page['files']);
      nextCursor = page['next_cursor'] as String;
    } catch (e) {
      if (_disposed || epoch != _filesEpoch) return;
      filesError = '$e';
    } finally {
      if (!_disposed && epoch == _filesEpoch) {
        filesLoading = false;
        notifyListeners();
      }
    }
  }

  @override
  void dispose() {
    _disposed = true;
    _epoch++;
    _filesEpoch++;
    _poll?.cancel();
    super.dispose();
  }
}
