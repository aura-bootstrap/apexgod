import 'dart:async';
import 'dart:convert';

/// `flutter run --machine` 行协议解析:一行一个 JSON,事件可能是单对象或数组。
/// 非 JSON 的 daemon 杂音直接容忍;请求按 id 配对,乱序响应也能正确完成。
class FlutterRunProtocol {
  final Completer<String> _appIdReady = Completer<String>();
  final Map<int, Completer<Map<String, dynamic>>> _pending = {};
  final StreamController<String> _logs = StreamController<String>.broadcast();
  int _nextId = 1;
  String? _appId;
  bool _ready = false;
  bool _closed = false;

  /// app.log 回调(与 [logs] 流同时可用)。
  void Function(String line)? onLog;

  Future<String> get appIdReady => _appIdReady.future;
  bool get ready => _ready;
  String? get appId => _appId;
  Stream<String> get logs => _logs.stream;

  void feed(String line) {
    if (_closed) return;
    final trimmed = line.trim();
    if (trimmed.isEmpty) return;
    Object? decoded;
    try {
      decoded = jsonDecode(trimmed);
    } catch (_) {
      return;
    }
    if (decoded is List) {
      for (final item in decoded) {
        if (item is Map<String, dynamic>) _handle(item);
      }
    } else if (decoded is Map<String, dynamic>) {
      _handle(decoded);
    }
  }

  void _handle(Map<String, dynamic> json) {
    final event = json['event'];
    if (event is String) {
      final params = json['params'] is Map<String, dynamic>
          ? json['params'] as Map<String, dynamic>
          : const <String, dynamic>{};
      switch (event) {
        case 'app.start':
          _trackAppId(params['appId']);
        case 'app.started':
          _trackAppId(params['appId']);
          _ready = true;
        case 'app.log':
          final text = params['log'];
          if (text is String && text.isNotEmpty) {
            onLog?.call(text);
            if (!_logs.isClosed) _logs.add(text);
          }
      }
      return;
    }
    final id = json['id'];
    if (id is! int) return;
    final completer = _pending[id];
    if (completer == null || completer.isCompleted) return;
    if (json.containsKey('error')) {
      completer.completeError('Flutter 协议错误: ${json['error']}');
      return;
    }
    final result = json['result'];
    final ok = result == true ||
        (result is Map<String, dynamic> && result['code'] == 0);
    if (ok) {
      completer.complete(json);
    } else {
      completer.completeError('Flutter 请求 $id 返回失败: $result');
    }
  }

  void _trackAppId(Object? value) {
    if (value is! String || value.isEmpty) return;
    _appId = value;
    if (!_appIdReady.isCompleted) _appIdReady.complete(value);
  }

  /// 发送 app.restart;返回请求 id,用 [responseOf] 等待配对响应。
  int requestRestart(StreamSink<List<int>>? stdin, {bool fullRestart = false}) {
    final id = _nextId++;
    _pending[id] = Completer<Map<String, dynamic>>();
    final payload = jsonEncode({
      'id': id,
      'method': 'app.restart',
      'params': {'appId': _appId, 'fullRestart': fullRestart},
    });
    // daemon 输入只接受数组包裹的请求,裸对象会被静默忽略。
    stdin?.add(utf8.encode('[$payload]\n'));
    return id;
  }

  /// 配对响应;超时由调用方负责。错误响应/失败 result 以异常完成。
  Future<Map<String, dynamic>> responseOf(int id) {
    final completer = _pending[id];
    if (completer == null) {
      return Future.error(StateError('未知的 Flutter 请求 ID: $id'));
    }
    return completer.future;
  }

  void sendStop(StreamSink<List<int>>? stdin) {
    final id = _nextId++;
    _pending[id] = Completer<Map<String, dynamic>>();
    final payload = jsonEncode({
      'id': id,
      'method': 'app.stop',
      'params': {'appId': _appId},
    });
    stdin?.add(utf8.encode('[$payload]\n'));
  }

  /// 进程退出/会话结束时调用:未完成请求立即失败,避免调用方空等超时。
  void close() {
    if (_closed) return;
    _closed = true;
    for (final completer in _pending.values) {
      if (!completer.isCompleted) {
        // 调用方可能已超时离开;ignore 防止无人接收的异步错误。
        completer.future.ignore();
        completer.completeError('Flutter 调试进程已退出');
      }
    }
    if (!_appIdReady.isCompleted) {
      _appIdReady.future.ignore();
      _appIdReady.completeError('Flutter 调试进程已退出');
    }
    _logs.close();
  }
}