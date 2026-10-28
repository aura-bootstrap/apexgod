import 'dart:async';

import 'package:flutter/foundation.dart';

import 'engine_client.dart';
import 'models.dart';

class AppState extends ChangeNotifier {
  final EngineClient client;
  final bool enablePolling;

  V3Config config = V3Config.initial();
  List<V3Job> jobs = const [];
  ToolStatus tools = const ToolStatus(ready: false, message: '尚未读取本地工具状态');
  List<EngineEvent> logs = const [];
  String? selectedJobId;
  String? lastError;
  bool busy = false;

  Timer? _timer;
  StreamSubscription<EngineEvent>? _events;
  Future<void>? _closing;
  bool _refreshingTasks = false;

  void Function(V3Job job)? onOpenTask;
  ValueChanged<String>? onErrorToast;

  AppState(this.client, {this.enablePolling = true});

  V3Job? get selectedJob {
    for (final job in jobs) {
      if (job.id == selectedJobId) return job;
    }
    return null;
  }

  int get activeCount => jobs.where((job) => job.isActive).length;

  Future<void> init() async {
    config = await client.getConfig();
    jobs = await client.tasks();
    tools = await client.tools();
    if (jobs.isNotEmpty) selectedJobId ??= jobs.first.id;
    notifyListeners();
    _events = client.events().listen(
      _onEvent,
      onError: (Object error) => _setError('V3 事件流中断: $error'),
    );
    if (enablePolling) {
      _timer = Timer.periodic(const Duration(seconds: 1), (_) {
        unawaited(refreshTasks(silent: true));
      });
    }
  }

  void _onEvent(EngineEvent event) {
    if (event.message.isNotEmpty) {
      logs = [event, ...logs].take(200).toList();
    }
    notifyListeners();
    if (event.type == 'job' || event.type == 'artifact' || event.type == 'error') {
      unawaited(refreshTasks(silent: true));
    }
  }

  void _setError(String message) {
    lastError = message;
    onErrorToast?.call(message);
    notifyListeners();
  }

  Future<void> refreshConfig() async {
    try {
      config = await client.getConfig();
      lastError = null;
      notifyListeners();
    } catch (error) {
      _setError('$error');
      rethrow;
    }
  }

  Future<void> refreshTools() async {
    try {
      tools = await client.tools();
      notifyListeners();
    } catch (error) {
      _setError('$error');
      rethrow;
    }
  }

  Future<void> refreshTasks({bool silent = false}) async {
    if (_refreshingTasks) return;
    _refreshingTasks = true;
    try {
      final refreshed = await client.tasks();
      jobs = refreshed;
      if (refreshed.isEmpty) {
        selectedJobId = null;
      } else if (selectedJobId == null || !refreshed.any((job) => job.id == selectedJobId)) {
        selectedJobId = refreshed.first.id;
      }
      if (!silent) lastError = null;
      notifyListeners();
    } catch (error) {
      if (!silent) {
        _setError('$error');
        rethrow;
      }
    } finally {
      _refreshingTasks = false;
    }
  }

  Future<void> saveConfig(V3Config value) async {
    busy = true;
    notifyListeners();
    try {
      config = await client.putConfig(value);
      lastError = null;
    } catch (error) {
      _setError('$error');
      rethrow;
    } finally {
      busy = false;
      notifyListeners();
    }
  }

  void _upsert(V3Job job) {
    final next = [...jobs];
    final index = next.indexWhere((value) => value.id == job.id);
    if (index >= 0) {
      next[index] = job;
    } else {
      next.insert(0, job);
    }
    jobs = next;
    selectedJobId = job.id;
  }

  Future<V3Job> createJob({
    required String name,
    required String imagePath,
    required String templateId,
    required int templateVersion,
    required String resolution,
    required int durationSeconds,
    required String ratio,
    bool runNow = true,
  }) async {
    busy = true;
    notifyListeners();
    try {
      final job = await client.createTask(
        name: name,
        imagePath: imagePath,
        templateId: templateId,
        templateVersion: templateVersion,
        resolution: resolution,
        durationSeconds: durationSeconds,
        ratio: ratio,
        runNow: runNow,
      );
      _upsert(job);
      lastError = null;
      notifyListeners();
      unawaited(refreshTasks(silent: true));
      return job;
    } catch (error) {
      _setError('$error');
      rethrow;
    } finally {
      busy = false;
      notifyListeners();
    }
  }

  Future<V3Job> runJob(String id) async {
    try {
      final job = await client.runTask(id);
      _upsert(job);
      notifyListeners();
      unawaited(refreshTasks(silent: true));
      return job;
    } catch (error) {
      _setError('$error');
      rethrow;
    }
  }

  Future<V3Job> cancelJob(String id) async {
    try {
      final job = await client.cancelTask(id);
      _upsert(job);
      notifyListeners();
      unawaited(refreshTasks(silent: true));
      return job;
    } catch (error) {
      _setError('$error');
      rethrow;
    }
  }

  Future<void> deleteJob(String id) async {
    try {
      await client.deleteTask(id);
      jobs = jobs.where((job) => job.id != id).toList();
      if (selectedJobId == id) selectedJobId = jobs.isEmpty ? null : jobs.first.id;
      notifyListeners();
    } catch (error) {
      _setError('$error');
      rethrow;
    }
  }

  void selectJob(String id) {
    selectedJobId = id;
    notifyListeners();
  }

  void openJob(V3Job job) {
    selectJob(job.id);
    onOpenTask?.call(job);
  }

  Future<void> close() => _closing ??= _cancelSubscriptions();

  Future<void> _cancelSubscriptions() async {
    _timer?.cancel();
    await _events?.cancel();
  }

  @override
  void dispose() {
    unawaited(close());
    super.dispose();
  }
}
