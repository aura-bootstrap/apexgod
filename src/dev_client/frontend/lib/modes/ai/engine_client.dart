import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:http/http.dart' as http;
import 'package:http/io_client.dart' show IOClient;

import 'models.dart';

class ApiException implements Exception {
  final int status;
  final String message;
  final String code;

  const ApiException(this.status, this.message, [this.code = '']);

  @override
  String toString() => 'HTTP $status: $message';
}

class EngineClient {
  Process? _proc;
  Future<void>? _disposal;
  final http.Client _http;
  final http.Client _eventsHttp;
  Uri? _baseUri;
  String _token = '';

  EngineClient({
    http.Client? httpClient,
    http.Client? eventsHttpClient,
    String? baseUrl,
    String token = '',
  })  : _http = httpClient ?? IOClient(HttpClient()..findProxy = null),
        _eventsHttp = eventsHttpClient ?? IOClient(HttpClient()..findProxy = null) {
    if (baseUrl != null) attach(baseUrl, token);
  }

  bool get running => _proc != null;
  Uri? get baseUri => _baseUri;

  void attach(String baseUrl, String token) {
    final uri = Uri.parse(baseUrl);
    final loopback = uri.host == 'localhost' || uri.host == '127.0.0.1' || uri.host == '::1';
    if (uri.scheme != 'http' || !loopback || uri.hasQuery || uri.hasFragment) {
      throw ArgumentError('开发版 EngineClient 只连接 loopback HTTP sidecar');
    }
    _baseUri = uri;
    _token = token;
  }

  Future<void> start(String engineExe, {String appVersion = ''}) async {
    if (_proc != null) return;
    final args = ['-serve', '-port', '0'];
    if (appVersion.isNotEmpty) args.addAll(['-app-version', appVersion]);
    _proc = await Process.start(
      engineExe,
      args,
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
          completer.completeError(StateError('开发版 sidecar 在 PORT/TOKEN 握手前退出'));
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
    if (base == null) throw StateError('开发版 sidecar 尚未连接');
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
    final response = await _response(method, path, body: body);
    return decodeJsonObject(utf8.decode(response.bodyBytes));
  }

  Future<http.Response> _response(
    String method,
    String path, {
    Map<String, dynamic>? body,
  }) async {
    final request = http.Request(method, _uri(path));
    request.followRedirects = false;
    request.headers.addAll(_headers);
    if (body != null) request.body = jsonEncode(body);
    final streamed = await _http.send(request).timeout(const Duration(seconds: 30));
    final response = await http.Response.fromStream(streamed);
    if (response.statusCode < 200 || response.statusCode >= 300) {
      throw _responseError(response);
    }
    return response;
  }

  ApiException _responseError(http.Response response) {
    final text = utf8.decode(response.bodyBytes).trim();
    var message = text;
    var code = '';
    try {
      final decoded = decodeJsonObject(text);
      final error = decoded['error'] as String? ?? '';
      final detail = decoded['message'] as String? ?? '';
      code = decoded['code'] as String? ?? '';
      message = error.trim().isNotEmpty
          ? error.trim()
          : detail.trim().isNotEmpty
              ? detail.trim()
              : code.trim().isNotEmpty
                  ? code.trim()
                  : text;
    } catch (_) {}
    if (message.isEmpty) message = '请求失败';
    return ApiException(response.statusCode, message, code);
  }

  Future<TemplatePage> templates({String query = '', int page = 1, int pageSize = 20}) async {
    final uri = Uri(path: '/api/templates', queryParameters: {
      if (query.trim().isNotEmpty) 'query': query.trim(),
      'page': '$page',
      'page_size': '$pageSize',
    });
    return TemplatePage.fromJson(await _send('GET', uri.toString()));
  }

  Future<TemplateDetail> templateDetail(String id, int version) async =>
      TemplateDetail.fromJson(
          await _send('GET', '/api/templates/${Uri.encodeComponent(id)}/$version'));

  Future<TemplateDetail> createTemplate(Map<String, dynamic> input) async =>
      TemplateDetail.fromJson(await _send('POST', '/api/templates', body: input));

  Future<TemplateDetail> updateTemplate(String id, Map<String, dynamic> input) async =>
      TemplateDetail.fromJson(
          await _send('PUT', '/api/templates/${Uri.encodeComponent(id)}', body: input));

  Future<void> deleteTemplate(String id) async =>
      _send('DELETE', '/api/templates/${Uri.encodeComponent(id)}');

  Future<TemplateDetail> saveGeneration(String id, GenerationConfig generation) async =>
      TemplateDetail.fromJson(await _send(
        'PUT',
        '/api/templates/${Uri.encodeComponent(id)}/generation',
        body: generation.toJson(),
      ));

  Future<List<TemplateSummary>> templateHistory(String id) async {
    final response = await _send('GET', '/api/templates/${Uri.encodeComponent(id)}/history');
    return (response['history'] as List? ?? const [])
        .whereType<Map>()
        .map((item) => TemplateSummary.fromJson(item.cast<String, dynamic>()))
        .toList();
  }

  Future<TemplateDiff> templateDiff(String id, int from, int to) async => TemplateDiff.fromJson(
      await _send('GET', '/api/templates/${Uri.encodeComponent(id)}/diff?from=$from&to=$to'));

  Future<TemplateDetail> duplicateTemplate(String id, String newId) async =>
      TemplateDetail.fromJson(await _send(
        'POST',
        '/api/templates/${Uri.encodeComponent(id)}/duplicate',
        body: {'new_id': newId},
      ));

  Future<TemplateDetail> duplicateTemplateVersion(String id, int version, String newId) async =>
      TemplateDetail.fromJson(await _send(
        'POST',
        '/api/templates/${Uri.encodeComponent(id)}/versions/$version/duplicate',
        body: {'new_id': newId},
      ));

  Future<TemplateDetail> rollbackTemplate(String id, int version) async =>
      TemplateDetail.fromJson(await _send(
        'POST',
        '/api/templates/${Uri.encodeComponent(id)}/versions/$version/rollback',
        body: const {},
      ));

  Future<TemplateDetail> importTemplate(Map<String, dynamic> data) async =>
      TemplateDetail.fromJson(await _send('POST', '/api/templates/import', body: {'data': data}));

  Future<TemplateDetail> pasteTemplate(Map<String, dynamic> data, String newId) async =>
      TemplateDetail.fromJson(await _send(
        'POST',
        '/api/templates/paste',
        body: {'data': data, 'new_id': newId},
      ));

  Future<Map<String, dynamic>> exportTemplate(String id, int version) async {
    final response = await _response(
        'GET', '/api/templates/${Uri.encodeComponent(id)}/versions/$version/export');
    return decodeJsonObject(utf8.decode(response.bodyBytes));
  }

  Future<Map<String, dynamic>> modelCenterStatus() =>
      _send('GET', '/api/model-center/status');

  Future<Map<String, dynamic>> modelCenterCapabilities() =>
      _send('GET', '/api/model-center/capabilities');

  Future<Map<String, dynamic>> openModelCenter() =>
      _send('POST', '/api/model-center/open', body: const {});

  Future<HighlightConfigResponse> highlightConfig() async =>
      HighlightConfigResponse.fromJson(
          await _send('GET', '/api/highlight-config'));

  Future<HighlightConfigResponse> putHighlightConfig(
    HighlightConfig config, {
    String apiKey = '',
    String localVisionApiKey = '',
  }) async {
    if (config.localVision.enabled && !config.localVisionSupported) {
      throw StateError('当前引擎尚未提供本地视觉持久化字段');
    }
    String submittedSecret(String value) =>
        value.isEmpty || RegExp(r'^\*+$').hasMatch(value) ? '' : value;
    return HighlightConfigResponse.fromJson(await _send(
      'PUT',
      '/api/highlight-config',
      body: {
        'config': config.toJson(),
        // 空字符串或纯星号都表示保留旧密钥，响应模型不接收任何 Key 字段。
        'api_key': submittedSecret(apiKey),
        if (config.localVisionSupported)
          'local_vision_api_key': submittedSecret(localVisionApiKey),
      },
    ));
  }

  Future<TaskWindow> tasks({int beforeSequence = 0, int afterSequence = 0, int limit = 100}) async {
    final uri = Uri(path: '/api/tasks', queryParameters: {
      'limit': '$limit',
      if (beforeSequence > 0) 'before_id': '$beforeSequence',
      if (afterSequence > 0) 'after_id': '$afterSequence',
    });
    final response = await _send('GET', uri.toString());
    return TaskWindow(
      (response['tasks'] as List? ?? const [])
          .whereType<Map>()
          .map((item) => TaskInfo.fromJson(item.cast<String, dynamic>()))
          .toList(),
      (response['total'] as num?)?.toInt() ?? 0,
      response['has_newer'] as bool? ?? false,
      response['has_older'] as bool? ?? false,
    );
  }

  Future<TaskInfo?> latestTask() async {
    final response = await _send('GET', '/api/tasks/latest');
    final task = response['task'];
    if (task == null) return null;
    if (task is! Map) throw const FormatException('V3 task 必须是对象');
    return TaskInfo.fromJson(task.cast<String, dynamic>());
  }

  Future<String> nextTaskName() async {
    final response = await _send('GET', '/api/tasks/next-name');
    final name = response['name'];
    if (name is! String || name.trim().isEmpty) {
      throw const FormatException('V3 默认任务名响应缺少 name');
    }
    return name;
  }

  Future<TaskInfo> taskDetail(String id) async =>
      TaskInfo.fromJson(await _send('GET', '/api/tasks/${Uri.encodeComponent(id)}'));

  Future<TaskInfo> createTask(PortraitVideoDraft draft) async {
    final response = await _send('POST', '/api/tasks', body: draft.toJson());
    final task = response['task'];
    if (task is! Map) throw const FormatException('V3 创建响应缺少 task');
    return TaskInfo.fromJson(task.cast<String, dynamic>());
  }

  Future<TaskInfo> runTask(String id) async {
    final response = await _send(
        'POST', '/api/tasks/${Uri.encodeComponent(id)}/run', body: const {});
    final task = response['task'];
    if (task is! Map) throw const FormatException('V3 运行响应缺少 task');
    return TaskInfo.fromJson(task.cast<String, dynamic>());
  }

  Future<TaskInfo> stopTask(String id) async {
    final response = await _send(
        'POST', '/api/tasks/${Uri.encodeComponent(id)}/cancel', body: const {});
    final task = response['task'];
    if (task is! Map) throw const FormatException('V3 取消响应缺少 task');
    return TaskInfo.fromJson(task.cast<String, dynamic>());
  }

  Future<TaskInfo> downloadTask(String id) async {
    final response = await _send(
        'POST', '/api/tasks/${Uri.encodeComponent(id)}/download', body: const {});
    final task = response['task'];
    if (task is! Map) throw const FormatException('V3 下载响应缺少 task');
    return TaskInfo.fromJson(task.cast<String, dynamic>());
  }

  Future<List<ArtifactInfo>> artifacts(String id) async {
    final response = await _send('GET', '/api/tasks/${Uri.encodeComponent(id)}/artifacts');
    return (response['artifacts'] as List? ?? const [])
        .whereType<Map>()
        .map((item) => ArtifactInfo.fromJson(item.cast<String, dynamic>()))
        .toList();
  }

  Future<void> deleteTask(String id) async =>
      _send('DELETE', '/api/tasks/${Uri.encodeComponent(id)}');

  Future<RunStateInfo> runState() async =>
      RunStateInfo.fromJson(await _send('GET', '/api/run/state'));

  Future<Map<String, dynamic>> ffmpegStatus() => _send('GET', '/api/ffmpeg/status');

  Future<void> ffmpegRecheck() async =>
      _send('POST', '/api/ffmpeg/recheck', body: const {});

  Future<Map<String, dynamic>> generationStatus() =>
      _send('GET', '/api/generation/status');

  Future<Map<String, dynamic>> getGenerationConfig() =>
      _send('GET', '/api/generation-config');

  Future<Map<String, dynamic>> putGenerationConfig(
          Map<String, dynamic> config) =>
      _send('PUT', '/api/generation-config', body: {'config': config});

  Stream<EngineEvent> events() async* {
    final request = http.Request('GET', _uri('/events'));
    request.followRedirects = false;
    request.headers['X-Fengshen-Token'] = _token;
    final streamed = await _eventsHttp.send(request);
    if (streamed.statusCode < 200 || streamed.statusCode >= 300) {
      throw _responseError(await http.Response.fromStream(streamed));
    }
    final buffer = StringBuffer();
    await for (final chunk in streamed.stream.transform(utf8.decoder)) {
      buffer.write(chunk);
      var text = buffer.toString().replaceAll('\r\n', '\n').replaceAll('\r', '\n');
      var index = text.indexOf('\n\n');
      while (index >= 0) {
        final frame = text.substring(0, index);
        text = text.substring(index + 2);
        final data = frame
            .split('\n')
            .where((line) => line.startsWith('data:'))
            .map((line) => line.substring(5).trimLeft())
            .join('\n');
        if (data.isNotEmpty) {
          try {
            final decoded = jsonDecode(data);
            if (decoded is Map) yield EngineEvent.fromJson(decoded.cast<String, dynamic>());
          } catch (_) {}
        }
        index = text.indexOf('\n\n');
      }
      buffer
        ..clear()
        ..write(text);
    }
  }

  Future<void> dispose() => _disposal ??= _stopSidecar();

  Future<void> _stopSidecar() async {
    final proc = _proc;
    _proc = null;
    _eventsHttp.close();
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
