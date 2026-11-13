import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:http/http.dart' as http;
import 'package:http/io_client.dart' show IOClient;

import '../../cardkey.dart';
import 'models.dart';

/// EngineClient 驱动 Go 引擎(-serve 模式)。
///
/// 合并单程序后,引擎进程由共享的 `EngineBootstrap` 拉起一次,本客户端经
/// [attach] 复用同一 loopback 连接与本地令牌(切换工作模式不重新握手)。
/// [start] 仍保留供独立/测试场景自拉起引擎。
class EngineClient {
  Process? _proc;
  late String baseUrl;
  String _token = '';
  // findProxy=null:本地 loopback 引擎不走系统代理(本机代理在 127.0.0.1:7897)。
  final http.Client _http = IOClient(HttpClient()..findProxy = null);
  final http.Client _eventsHttp = IOClient(HttpClient()..findProxy = null);

  bool get running => _proc != null;

  /// 复用已握手的引擎连接(单一引擎、单一令牌);不拉起进程。
  void attach(String baseUrl, String token) {
    this.baseUrl = baseUrl;
    _token = token;
  }

  /// 启动引擎(隐藏窗口),从 stdout 读取 PORT=n 与 TOKEN=hex 完成握手;
  /// 此后全部请求(含 SSE)携带 X-Fengshen-Token 头。
  ///
  /// [appVersion] 由调用方传 kAppVersion:引擎随 verify-task 上报,服务端据此路由
  /// 配置版本锁定线(老 schema 只发给老客户端)。留空则引擎不上报,服务端按 0.0.0 处理。
  Future<void> start(String engineExe, {String appVersion = ''}) async {
    if (_proc != null) return;
    // 引擎以 windowsgui 子系统构建(见 build.ps1),本身无控制台窗口;
    // dart:io 在 Windows 上没有 windowHidden 参数,无需也不能再传。
    final args = ['-serve', '-port', '0'];
    if (appVersion.isNotEmpty) {
      args.addAll(['-app-version', appVersion]);
    }
    _proc = await Process.start(
      engineExe,
      args,
      mode: ProcessStartMode.normal,
      workingDirectory: File(engineExe).parent.absolute.path,
    );
    final completer = Completer<void>();
    String? port;
    String? token; // 本进程的握手令牌:先收局部变量,握手完成才提交 _token——
    // 否则二次启动时 PORT= 先到,而 _token 仍是上一进程的废令牌,会提前完成握手,
    // 之后全部请求带死令牌 → 401(审计发现)。
    // 逐行扫描 PORT=/TOKEN= 前缀(引擎自检日志可能先于 PORT 输出);
    // 两者都拿到才算握手完成
    _proc!.stdout
        .transform(utf8.decoder)
        .transform(const LineSplitter())
        .listen((line) {
      if (line.startsWith('PORT=')) {
        port = line.substring(5);
      } else if (line.startsWith('TOKEN=')) {
        token = line.substring(6).trim();
      }
      if (port != null && token != null && token!.isNotEmpty && !completer.isCompleted) {
        baseUrl = 'http://127.0.0.1:$port';
        _token = token!;
        completer.complete();
      }
    });
    _proc!.stderr.drain<void>();
    unawaited(_proc!.exitCode.then((_) => _proc = null));
    // 首跑遇杀软扫描全新引擎 exe 可能耗数秒,留足余量
    await completer.future.timeout(
      const Duration(seconds: 15),
      onTimeout: () => throw StateError('引擎启动超时(15s 未输出 PORT/TOKEN)'),
    );
  }

  void closeEvents() => _eventsHttp.close();

  Future<void> dispose() async {
    final proc = _proc;
    _proc = null;
    closeEvents();
    _http.close();
    if (proc != null) {
      proc.kill();
      await proc.exitCode;
    }
  }

  Uri _u(String path) => Uri.parse('$baseUrl$path');

  /// 全部 HTTP 调用携带本地令牌头(引擎 withLocalToken 闸)。
  Map<String, String> get _authHeaders => {'X-Fengshen-Token': _token};

  Future<Map<String, dynamic>> getConfig({bool refresh = true}) async {
    final j = decodeJsonObject(
        await _get(refresh ? '/api/config' : '/api/config?refresh=false'));
    final config = j['config'];
    if (config is! Map) {
      throw const FormatException('V3 配置响应缺少 config 对象');
    }
    return config.cast<String, dynamic>();
  }

  Future<List<TextTemplateInfo>> getTemplates() async {
    final j = decodeJsonObject(await _get('/api/templates'));
    return (j['templates'] as List? ?? const [])
        .whereType<Map>()
        .map((item) => TextTemplateInfo.fromJson(item))
        .toList();
  }

  Future<TextTemplateDetailInfo> getTemplateDetail(String id) async {
    final j = decodeJsonObject(
        await _get('/api/templates/${Uri.encodeComponent(id)}'));
    final template = j['template'];
    if (template is! Map) {
      throw const FormatException('V3 模板详情响应缺少 template 对象');
    }
    return TextTemplateDetailInfo.fromJson(template);
  }

  Future<Map<String, dynamic>> scan() async => _postJson('/api/scan');

  /// 智能扫描:识别目录下所有视频的自增命名分组。
  Future<Map<String, dynamic>> smartScan(String dir) async =>
      _postJson('/api/scan/smart', {'dir': dir});

  /// 按传入 dir+regex 预览匹配数(即时反馈用,不依赖已保存配置)。
  Future<Map<String, dynamic>> previewScan(String dir, String regex) async =>
      _postJson('/api/scan/preview', {'dir': dir, 'regex': regex});

  /// 列出目录下全部视频文件(手动指定模式的文件选择器用)。
  Future<List<Map<String, dynamic>>> scanFiles(String dir) async {
    final j = await _postJson('/api/scan/files', {'dir': dir});
    return (j['files'] as List? ?? []).cast<Map<String, dynamic>>();
  }

  // ---- 任务 ----

  /// 任务列表窗口。Dart 参数明确叫 sequence；wire 名称遵循后端 before_id/after_id。
  Future<TaskWindow> tasks(
      {int beforeSequence = 0,
      int afterSequence = 0,
      int limit = 100}) async {
    final params = <String, String>{'limit': '$limit'};
    if (beforeSequence > 0) params['before_id'] = '$beforeSequence';
    if (afterSequence > 0) params['after_id'] = '$afterSequence';
    final j = decodeJsonObject(
        await _get(Uri(path: '/api/tasks', queryParameters: params).toString()));
    return TaskWindow(
      (j['tasks'] as List? ?? const [])
          .whereType<Map>()
          .map((e) => TaskInfo.fromJson(e.cast<String, dynamic>()))
          .toList(),
      (j['total'] as num?)?.toInt() ?? 0,
      j['has_newer'] as bool? ?? false,
      j['has_older'] as bool? ?? false,
    );
  }

  /// 最近运行过的任务(无则 null)。
  Future<TaskInfo?> latestTask() async {
    final j = decodeJsonObject(await _get('/api/tasks/latest'));
    final b = j['task'];
    if (b == null) return null;
    if (b is! Map) throw const FormatException('V3 task 必须是对象');
    return TaskInfo.fromJson(b.cast<String, dynamic>());
  }

  Future<TaskInfo> taskDetail(String id) async =>
      TaskInfo.fromJson(decodeJsonObject(await _get('/api/tasks/$id')));

  /// 创建截图模板草稿；远程图片预检和生成由 Go 引擎接续执行。
  Future<TaskInfo> createTask(PortraitVideoDraft draft) async {
    final j = await _postJson('/api/tasks', draft.toJson());
    final task = j['task'];
    if (task is! Map) throw const FormatException('V3 创建响应缺少 task');
    return TaskInfo.fromJson(task.cast<String, dynamic>());
  }

  /// 请求运行已创建的 queued 任务，返回服务端给出的 V3 状态。
  Future<String> runTask(String id) async {
    final j = await _postJson('/api/tasks/$id/run');
    final status = j['status'];
    if (status is! String || !v3JobStatuses.contains(status)) {
      throw FormatException('V3 运行响应状态无效: $status');
    }
    return status;
  }

  /// 取消对应后端真实 /stop 路由；成功或需恢复时均返回最新规范化任务。
  Future<TaskInfo> stopTask(String id) async {
    final j = await _postJson('/api/tasks/$id/stop');
    final task = j['task'];
    if (task is! Map) throw const FormatException('V3 取消响应缺少 task');
    return TaskInfo.fromJson(task.cast<String, dynamic>());
  }

  /// 请求恢复/继续本地产物下载交付。
  Future<TaskInfo> downloadTask(String id) async {
    final j = await _postJson('/api/tasks/$id/download');
    final task = j['task'];
    if (task is! Map) throw const FormatException('V3 下载响应缺少 task');
    return TaskInfo.fromJson(task.cast<String, dynamic>());
  }

  Future<void> deleteTask(String id) async {
    final resp = await _http.delete(_u('/api/tasks/$id'), headers: _authHeaders);
    _throwUnlessSuccess(resp);
  }

  Future<void> stop() async => _postJson('/api/stop');

  Future<RunStateInfo> runState() async =>
      RunStateInfo.fromJson(decodeJsonObject(await _get('/api/run/state')));

  Future<Map<String, dynamic>> generationStatus() async =>
      decodeJsonObject(await _get('/api/generation/status'));

  Future<Map<String, dynamic>> ffmpegStatus() async =>
      decodeJsonObject(await _get('/api/ffmpeg/status'));

  /// 手动重试 ffmpeg 就绪流水线(检查/安装进行中时引擎回 409)。
  Future<void> ffmpegRecheck() async => _postJson('/api/ffmpeg/recheck');

  Future<Map<String, dynamic>> openModelCenter() =>
      _postJson('/api/model-center/open', const {});

  // ---- 授权码 ----

  /// 当前授权状态(授权码/机器码出参已脱敏)。
  Future<CardkeyStatus> cardkeyStatus() async =>
      CardkeyStatus.fromJson(decodeJsonObject(await _get('/api/cardkey/status')));

  /// 激活授权码;只有明确 active 才成功,其余业务响应也抛 ApiException。
  Future<CardkeyStatus> cardkeyActivate(String cardKey) async {
    final status = CardkeyStatus.fromJson(
        await _postJson('/api/cardkey/activate', {'card_key': cardKey}));
    if (!status.isActive) {
      throw ApiException(
        200,
        status.message.trim().isNotEmpty
            ? status.message.trim()
            : '激活未完成,请重试',
        status.code,
      );
    }
    return status;
  }

  /// 与服务端对账绑定关系:管理端解绑后本地凭据自愈清除并回 inactive。
  /// 判不出绑定关系(离线/限频/故障)时照原样回已激活,不会误判未激活。
  Future<CardkeyStatus> cardkeyReconcile() async =>
      CardkeyStatus.fromJson(await _postJson('/api/cardkey/reconcile'));

  /// 清除本地激活(不换绑;换绑须管理端解绑)。
  Future<CardkeyStatus> cardkeyDeactivate() async =>
      CardkeyStatus.fromJson(await _postJson('/api/cardkey/deactivate'));

  Future<String> _get(String path) async {
    final resp = await _http.get(_u(path), headers: _authHeaders);
    _throwUnlessSuccess(resp);
    return utf8.decode(resp.bodyBytes);
  }

  Future<Map<String, dynamic>> _postJson(String path,
      [Map<String, dynamic>? body]) async {
    final resp = await _http.post(_u(path),
        headers: {'Content-Type': 'application/json', ..._authHeaders},
        body: body == null ? '{}' : jsonEncode(body));
    _throwUnlessSuccess(resp);
    return decodeJsonObject(utf8.decode(resp.bodyBytes));
  }

  void _throwUnlessSuccess(http.Response resp) {
    if (resp.statusCode < 200 || resp.statusCode >= 300) {
      throw _responseError(resp);
    }
  }

  ApiException _responseError(http.Response resp) {
    final text = utf8.decode(resp.bodyBytes).trim();
    String message = text;
    String code = '';
    try {
      final j = decodeJsonObject(text);
      final error = j['error'] as String? ?? '';
      final detail = j['message'] as String? ?? '';
      code = j['code'] as String? ?? '';
      message = error.trim().isNotEmpty
          ? error.trim()
          : detail.trim().isNotEmpty
              ? detail.trim()
              : code.trim().isNotEmpty
                  ? code.trim()
                  : text;
    } catch (_) {}
    if (message.isEmpty) message = '请求失败';
    return ApiException(resp.statusCode, message, code);
  }

  /// 订阅 SSE 事件流;断线由调用方决定重连。
  Stream<EngineEvent> events() async* {
    final req = http.Request('GET', _u('/events'));
    req.headers['X-Fengshen-Token'] = _token;
    final streamed = await _eventsHttp.send(req);
    if (streamed.statusCode < 200 || streamed.statusCode >= 300) {
      final resp = await http.Response.fromStream(streamed);
      throw _responseError(resp);
    }
    final buf = StringBuffer();
    await for (final chunk in streamed.stream.transform(utf8.decoder)) {
      buf.write(chunk);
      var text = buf
          .toString()
          .replaceAll('\r\n', '\n')
          .replaceAll('\r', '\n');
      int idx;
      while ((idx = text.indexOf('\n\n')) >= 0) {
        final frame = text.substring(0, idx);
        text = text.substring(idx + 2);
        final data = frame
            .split('\n')
            .where((line) => line.startsWith('data:'))
            .map((line) {
              var value = line.substring(5);
              if (value.startsWith(' ')) value = value.substring(1);
              return value;
            })
            .join('\n');
        if (data.isEmpty) continue;
        try {
          final decoded = jsonDecode(data);
          if (decoded is Map) {
            yield EngineEvent.fromJson(decoded.cast<String, dynamic>());
          }
        } catch (_) {
          // 单个坏帧不影响后续任务事件。
        }
      }
      buf
        ..clear()
        ..write(text);
    }
  }
}

class ApiException implements Exception {
  final int status;
  final String message;
  final String code;
  const ApiException(this.status, this.message, [this.code = '']);
  @override
  String toString() => 'HTTP $status: $message';
}
