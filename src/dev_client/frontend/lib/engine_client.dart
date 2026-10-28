import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:http/http.dart' as http;
import 'package:http/io_client.dart' show IOClient;

import 'models.dart';

class ApiException implements Exception {
  final int status;
  final String message;
  const ApiException(this.status, this.message);

  @override
  String toString() => 'HTTP $status: $message';
}

class EngineClient {
  Process? _proc;
  Future<void>? _disposal;
  final http.Client _http;
  Uri? _baseUri;
  String _token = '';

  EngineClient({http.Client? httpClient, String? baseUrl, String token = ''})
      : _http = httpClient ?? IOClient(HttpClient()..findProxy = null) {
    if (baseUrl != null) attach(baseUrl, token);
  }

  bool get running => _proc != null;
  Uri? get baseUri => _baseUri;

  void attach(String baseUrl, String token) {
    final uri = Uri.parse(baseUrl);
    final loopback = uri.host == 'localhost' || uri.host == '127.0.0.1' || uri.host == '::1';
    if (uri.scheme != 'http' || !loopback || uri.hasQuery || uri.hasFragment) {
      throw ArgumentError('V3 EngineClient only attaches to a loopback HTTP sidecar');
    }
    _baseUri = uri;
    _token = token;
  }

  Future<void> start(String engineExe) async {
    if (_proc != null) return;
    _proc = await Process.start(
      engineExe,
      ['-serve', '-port', '0'],
      mode: ProcessStartMode.normal,
      workingDirectory: File(engineExe).parent.absolute.path,
    );
    final completer = Completer<void>();
    var port = '';
    var token = '';
    void completeHandshake() {
      if (port.isNotEmpty && token.isNotEmpty && !completer.isCompleted) {
        attach('http://127.0.0.1:$port', token);
        completer.complete();
      }
    }
    _proc!.stdout.transform(utf8.decoder).transform(const LineSplitter()).listen(
      (line) {
        if (line.startsWith('PORT=')) port = line.substring(5).trim();
        if (line.startsWith('TOKEN=')) token = line.substring(6).trim();
        completeHandshake();
      },
      onError: (Object error) {
        if (!completer.isCompleted) completer.completeError(error);
      },
      onDone: () {
        if (!completer.isCompleted) {
          completer.completeError(StateError('V3 sidecar exited before PORT/TOKEN handshake'));
        }
      },
    );
    _proc!.stderr.drain<void>();
    unawaited(_proc!.exitCode.then((_) => _proc = null));
    try {
      await completer.future.timeout(const Duration(seconds: 15));
    } catch (_) {
      _proc?.kill();
      _proc = null;
      rethrow;
    }
  }

  Uri _uri(String path) {
    final base = _baseUri;
    if (base == null) throw StateError('V3 sidecar is not attached');
    return base.resolve(path);
  }

  Map<String, String> get _headers => {
    'X-Fengshen-Token': _token,
    'Content-Type': 'application/json',
  };

  Future<Map<String, dynamic>> _send(
    String method,
    String path, {
    Map<String, dynamic>? body,
  }) async {
    final request = http.Request(method, _uri(path));
    request.followRedirects = false;
    request.headers.addAll(_headers);
    if (body != null) request.body = jsonEncode(body);
    final streamed = await _http.send(request).timeout(const Duration(seconds: 20));
    final response = await http.Response.fromStream(streamed);
    final text = utf8.decode(response.bodyBytes);
    if (response.statusCode < 200 || response.statusCode >= 300) {
      var message = text;
      try {
        final decoded = jsonDecode(text);
        if (decoded is Map && decoded['error'] is String) message = decoded['error'] as String;
      } catch (_) {}
      throw ApiException(response.statusCode, message);
    }
    final decoded = jsonDecode(text);
    if (decoded is! Map) throw const FormatException('V3 API response must be a JSON object');
    return Map<String, dynamic>.from(decoded);
  }

  Future<V3Config> getConfig() async =>
      V3Config.fromJson(await _send('GET', '/api/config'));

  Future<V3Config> putConfig(V3Config config) async {
    final response = await _send('PUT', '/api/config', body: config.toJson());
    return V3Config.fromJson(Map<String, dynamic>.from(response['config'] as Map));
  }

  Future<ToolStatus> tools() async => ToolStatus.fromJson(await _send('GET', '/api/tools'));

  Future<List<V3Job>> tasks() async {
    final response = await _send('GET', '/api/tasks');
    return (response['tasks'] as List? ?? const [])
        .map((value) => V3Job.fromJson(Map<String, dynamic>.from(value as Map)))
        .toList();
  }

  Future<V3Job> taskDetail(String id) async =>
      V3Job.fromJson(await _send('GET', '/api/tasks/$id'));

  Future<V3Job> createTask({
    required String name,
    required String imagePath,
    required String templateId,
    required int templateVersion,
    required String resolution,
    required int durationSeconds,
    required String ratio,
    bool runNow = true,
  }) async {
    final response = await _send('POST', '/api/tasks', body: {
      'name': name,
      'image_path': imagePath,
      'template_id': templateId,
      'template_version': templateVersion,
      'resolution': resolution,
      'duration_seconds': durationSeconds,
      'ratio': ratio,
      'run_now': runNow,
    });
    return V3Job.fromJson(Map<String, dynamic>.from(response['task'] as Map));
  }

  Future<V3Job> runTask(String id) async {
    final response = await _send('POST', '/api/tasks/$id/run', body: const {});
    return V3Job.fromJson(Map<String, dynamic>.from(response['task'] as Map));
  }

  Future<V3Job> cancelTask(String id) async {
    final response = await _send('POST', '/api/tasks/$id/cancel', body: const {});
    return V3Job.fromJson(Map<String, dynamic>.from(response['task'] as Map));
  }

  Future<List<ArtifactRecord>> artifacts(String id) async {
    final response = await _send('GET', '/api/tasks/$id/artifacts');
    return (response['artifacts'] as List? ?? const [])
        .map((value) => ArtifactRecord.fromJson(Map<String, dynamic>.from(value as Map)))
        .toList();
  }

  Future<void> deleteTask(String id) async {
    await _send('DELETE', '/api/tasks/$id');
  }

  Stream<EngineEvent> events() {
    late StreamController<EngineEvent> controller;
    StreamSubscription<String>? chunks;
    var cancelled = false;

    Future<void> cancelChunks() async {
      cancelled = true;
      await chunks?.cancel();
    }

    controller = StreamController<EngineEvent>(
      onListen: () {
        unawaited(() async {
          try {
            final request = http.Request('GET', _uri('/events'));
            request.followRedirects = false;
            request.headers.addAll(_headers);
            final response = await _http.send(request);
            if (response.statusCode != 200) {
              throw ApiException(response.statusCode, 'V3 SSE connection failed');
            }
            final buffer = StringBuffer();
            chunks = response.stream.transform(utf8.decoder).listen(
              (chunk) {
                if (cancelled) return;
                buffer.write(chunk);
                var text = buffer.toString();
                int index;
                while ((index = text.indexOf('\n\n')) >= 0) {
                  final frame = text.substring(0, index);
                  text = text.substring(index + 2);
                  for (final line in frame.split('\n')) {
                    if (line.startsWith('data: ')) {
                      try {
                        controller.add(EngineEvent.fromJson(
                          Map<String, dynamic>.from(jsonDecode(line.substring(6)) as Map),
                        ));
                      } catch (_) {
                        // Ignore malformed events; a subsequent task refresh reconciles state.
                      }
                    }
                  }
                }
                buffer
                  ..clear()
                  ..write(text);
              },
              onError: (Object error, StackTrace stack) {
                if (!cancelled) controller.addError(error, stack);
              },
              onDone: () {
                if (!cancelled) unawaited(controller.close());
              },
            );
            if (cancelled) await chunks!.cancel();
          } catch (error, stack) {
            if (!cancelled) {
              controller.addError(error, stack);
              await controller.close();
            }
          }
        }());
      },
      onCancel: cancelChunks,
    );
    return controller.stream;
  }

  Future<void> dispose() => _disposal ??= _stopSidecar();

  Future<void> _stopSidecar() async {
    final proc = _proc;
    _proc = null;
    _http.close();
    if (proc == null) return;
    try {
      await proc.stdin.close();
    } catch (_) {}
    try {
      await proc.exitCode.timeout(const Duration(seconds: 8));
    } on TimeoutException {
      proc.kill();
      await proc.exitCode;
    }
  }
}
