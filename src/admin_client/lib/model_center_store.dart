import 'dart:async';

import 'package:flutter/foundation.dart';

import 'api.dart';
import 'model_center_bindings.dart';
import 'widgets/model_center_display.dart';

class BindingStore extends ChangeNotifier {
  final AdminApi api;
  BindingStore(this.api);

  String scene = bindingScenes.keys.first;
  BindingSnapshot? snapshot;
  Map<String, dynamic> report = {};
  List<Map<String, dynamic>> files = [];
  final Map<String, BindingSelection> _drafts = {};
  final Set<String> _dirty = {};
  bool loading = false, filesLoading = false, saving = false, needsRefresh = false;
  bool _disposed = false;
  int _epoch = 0, _filesEpoch = 0;
  String error = '', filesError = '', message = '';

  BindingSelection get draft => _drafts[scene] ?? const BindingSelection();
  BindingView? get current => snapshot?.bindings[scene];
  String get inventoryId => '${centerMap(report['inventory'])['id'] ?? ''}';
  bool get inventoryCurrent {
    final inventory = centerMap(report['inventory']);
    final state = centerMap(report['state']);
    return report['schema'] == 1 && report['stale'] == false && inventory['stale'] != true &&
      bindingOpaque(inventoryId) && state['current_inventory'] == inventoryId &&
      inventory['registry_revision'] == centerMap(state['registry'])['revision'] &&
      (state['storage_error'] == null || state['storage_error'] == '');
  }
  List<Map<String, dynamic>> get models => centerRows(report['models'])
      .where((row) => bindingModels[scene]!.contains(row['id'])).toList();
  List<BindingComponent> get componentOptions {
    final options = <String, BindingComponent>{};
    for (final row in centerRows(report['components'])) {
      final manifest = centerMap(row['manifest']);
      if (row['files_state'] != 'complete' || row['platform'] != 'matched' ||
          row['integrity'] == 'mismatch' || manifest['component_id'] != row['component_id'] ||
          manifest['version'] != row['version'] || manifest['protocols'] is! List) {
        continue;
      }
      for (final protocol in manifest['protocols'] as List) {
        if (row['component_id'] is! String || row['version'] is! String ||
            row['manifest_sha256'] is! String || protocol is! String) {
          continue;
        }
        final component = BindingComponent(row['component_id'] as String, row['version'] as String,
            row['manifest_sha256'] as String, protocol);
        if (component.validFor(scene)) options[component.key] = component;
      }
    }
    return options.values.toList();
  }
  bool get busy => loading || filesLoading || saving;
  bool get canDelete => !busy && !needsRefresh && snapshot != null && snapshot!.error.isEmpty && current != null;
  bool get canSave => !busy && !needsRefresh && snapshot != null && snapshot!.error.isEmpty &&
    filesError.isEmpty && inventoryCurrent && draft.inventoryId == inventoryId && draft.validFor(scene) &&
    componentOptions.any((c) => c.key == draft.component?.key) &&
    draft.files.every((ref) => files.any((file) => file['model_id'] == ref.modelId &&
      file['id'] == ref.fileId && selectable(file)));

  bool selectable(Map<String, dynamic> file) => bindingOpaque(file['id']) &&
    file['evidence'] == 'recognized_by_rule' && file['identity'] is String &&
    (file['identity'] as String).isNotEmpty && (BigInt.tryParse('${file['bytes']}') ?? BigInt.zero) > BigInt.zero &&
    file['group'] is String && (file['group'] as String).isNotEmpty;

  void _edit(BindingSelection next) {
    if (_disposed || busy) return;
    _drafts[scene] = next;
    _dirty.add(scene);
    message = '';
    notifyListeners();
  }
  void toggleFile(String modelId, String fileId, bool selected) {
    final file = files.where((f) => f['model_id'] == modelId && f['id'] == fileId).firstOrNull;
    if (file == null || !selectable(file)) return;
    final previous = draft;
    final refs = [...previous.files]..removeWhere((f) => f.modelId == modelId && f.fileId == fileId);
    if (selected) refs.add(BindingFileRef(modelId, fileId));
    _edit(BindingSelection(inventoryId: previous.inventoryId.isEmpty ? inventoryId : previous.inventoryId,
      files: refs, component: previous.component, device: previous.device));
  }
  void selectComponent(BindingComponent component) {
    if (!componentOptions.any((c) => c.key == component.key)) return;
    _edit(BindingSelection(inventoryId: draft.inventoryId.isEmpty ? inventoryId : draft.inventoryId,
      files: draft.files, component: component, device: draft.device));
  }
  void selectDevice(String device) => _edit(BindingSelection(inventoryId: draft.inventoryId.isEmpty ? inventoryId : draft.inventoryId,
    files: draft.files, component: draft.component, device: device));

  void resetDraft() {
    if (_disposed || busy) return;
    final selection = current?.selection;
    _drafts[scene] = selection != null && selection.inventoryId == inventoryId
        ? selection : BindingSelection(inventoryId: inventoryId);
    _dirty.remove(scene);
    message = '已重置当前草稿，请明确选择后保存';
    notifyListeners();
  }

  Future<void> selectScene(String next) async {
    if (_disposed || saving || next == scene) return;
    validateBindingScene(next);
    scene = next;
    message = '';
    _drafts.putIfAbsent(scene, () => current?.selection ?? const BindingSelection());
    await _loadFiles();
  }

  void cancelRead() {
    if (_disposed || saving || (!loading && !filesLoading)) return;
    _epoch++;
    _filesEpoch++;
    loading = false;
    filesLoading = false;
    needsRefresh = true;
    message = '已取消读取，迟到响应将忽略；草稿已保留，请刷新后再写入';
    notifyListeners();
  }

  Future<void> load() async {
    if (_disposed || loading || saving) return;
    final epoch = ++_epoch;
    loading = true;
    error = '';
    message = '';
    notifyListeners();
    try {
      final nextSnapshot = await api.modelCenterBindings();
      final nextReport = await api.modelCenterReport();
      if (_disposed || epoch != _epoch) return;
      if (nextReport['schema'] != 1 || nextReport['models'] is! List || nextReport['components'] is! List || nextReport['state'] is! Map) {
        throw const FormatException('中心盘点报告格式无效');
      }
      snapshot = nextSnapshot;
      report = nextReport;
      for (final id in bindingScenes.keys) {
        if (!_dirty.contains(id)) _drafts[id] = snapshot!.bindings[id]?.selection ?? const BindingSelection();
      }
      needsRefresh = false;
      await _loadFiles();
      if (_disposed || epoch != _epoch) return;
      if (_dirty.isNotEmpty) message = '已刷新，草稿已保留；请核对后明确重试，不会自动提交';
    } catch (e) {
      if (_disposed || epoch != _epoch) return;
      error = '$e';
      needsRefresh = true;
    } finally {
      if (!_disposed && epoch == _epoch) {
        loading = false;
        notifyListeners();
      }
    }
  }

  Future<void> _loadFiles() async {
    final epoch = ++_filesEpoch;
    final selectedScene = scene;
    final inventory = inventoryId;
    files = [];
    filesError = '';
    filesLoading = true;
    notifyListeners();
    try {
      if (!inventoryCurrent) return;
      final collected = <Map<String, dynamic>>[];
      for (final model in bindingModels[selectedScene]!) {
        var cursor = '';
        final cursors = <String>{};
        do {
          if (!cursors.add(cursor) || cursors.length > 128) throw const FormatException('文件分页游标无效或过多');
          final page = await api.modelCenterFiles(inventory, model, cursor: cursor);
          if (_disposed || epoch != _filesEpoch) return;
          if (page['schema'] != 1 || page['files'] is! List || page['next_cursor'] is! String) throw const FormatException('模型文件响应无效');
          for (final row in page['files'] as List) {
            if (row is! Map<String, dynamic> || !bindingOpaque(row['id']) || row['path'] is! String || row['group'] is! String) {
              throw const FormatException('模型文件引用无效');
            }
            if (collected.any((f) => f['id'] == row['id'])) throw const FormatException('重复文件引用');
            collected.add({...row, 'model_id': model});
          }
          cursor = page['next_cursor'] as String;
        } while (cursor.isNotEmpty);
      }
      if (!_disposed && epoch == _filesEpoch) files = collected;
    } catch (e) {
      if (!_disposed && epoch == _filesEpoch) filesError = '$e';
    } finally {
      if (!_disposed && epoch == _filesEpoch) {
        filesLoading = false;
        notifyListeners();
      }
    }
  }

  Future<void> save() => _write(false);
  Future<void> remove() => _write(true);
  Future<void> _write(bool remove) async {
    if (_disposed || (remove ? !canDelete : !canSave)) return;
    final epoch = ++_epoch;
    final selectedScene = scene;
    final selection = draft;
    final revision = snapshot!.revision;
    saving = true;
    error = '';
    message = '';
    notifyListeners();
    try {
      final result = remove
          ? await api.deleteModelCenterBinding(selectedScene, expectedRevision: revision)
          : await api.putModelCenterBinding(selectedScene, selection, expectedRevision: revision);
      if (_disposed || epoch != _epoch) return;
      snapshot = result;
      _dirty.remove(selectedScene);
      _drafts[selectedScene] = result.bindings[selectedScene]?.selection ?? (remove ? const BindingSelection() : selection);
      message = remove ? '已取消本机绑定，模型文件未修改' : '已保存本机绑定；不代表推理通过';
    } catch (e) {
      if (_disposed || epoch != _epoch) return;
      needsRefresh = true;
      error = e is ApiException && e.conflict
          ? '${e.code}：绑定或盘点已变化。草稿已保留，请刷新后明确重试；不会自动重发。'
          : '$e；草稿已保留，写入结果请先刷新核对，不会自动重发。';
    } finally {
      if (!_disposed && epoch == _epoch) {
        saving = false;
        notifyListeners();
      }
    }
  }

  @override
  void dispose() {
    _disposed = true;
    _epoch++;
    _filesEpoch++;
    super.dispose();
  }
}

class ModelCenterStore extends ChangeNotifier {
  final AdminApi api;
  ModelCenterStore(this.api);

  bool loading = false, filesLoading = false, scanning = false, _disposed = false, _confirmed = false;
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

  /// Starts a center-side rescan and waits for it to finish. The center owns the
  /// scan; this only asks for it and then re-reads the report.
  Future<void> scan() async {
    if (_disposed || loading || scanning) return;
    scanning = true;
    error = '';
    notifyListeners();
    try {
      final started = await api.modelCenterScan();
      final id = '${started['id'] ?? ''}';
      if (id.isEmpty) throw const FormatException('扫描任务未返回编号');
      String status = '';
      for (var attempt = 0; attempt < 240; attempt++) {
        await Future<void>.delayed(const Duration(milliseconds: 750));
        if (_disposed) return;
        final operation = await api.modelCenterOperation(id);
        status = '${operation['status'] ?? ''}';
        if (status == 'completed') break;
        if (status == 'failed' || status == 'cancelled') {
          throw FormatException('扫描未完成：$status');
        }
      }
      if (status != 'completed') throw const FormatException('扫描超时，请稍后重试');
      scanning = false;
      await load();
    } catch (e) {
      if (!_disposed) {
        error = '$e';
      }
    } finally {
      if (!_disposed) {
        scanning = false;
        notifyListeners();
      }
    }
  }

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
