import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:http/http.dart' as http;
import 'package:http/io_client.dart' show IOClient;

import 'deps_check.dart';
import 'settings.dart';

/// 单一引擎进程引导(需求 1.2:模式切换不重启、不更换引擎)。
///
/// 启动 `engine.exe` **一次**,完成 PORT/TOKEN 握手;传统/AI 两模式的
/// EngineClient 都 attach 到这一个连接,切换工作模式不重新握手。引擎的进程内
/// 模式切换走 [setMode](透传 WorkMode.wire 给 `/api/mode`)。
class EngineBootstrap {
  Process? _proc;
  String? _baseUrl;
  String _token = '';
  Future<void>? _disposal;
  final http.Client _control = IOClient(HttpClient()..findProxy = null);

  bool get connected => _baseUrl != null;
  String get baseUrl => _baseUrl ?? '';
  String get token => _token;

  /// 拉起引擎并从 stdout 读取 `PORT=` / `TOKEN=` 完成握手(15s 超时)。
  Future<void> start(String engineExe, {String appVersion = '', String channel = ''}) async {
    if (_proc != null) return;
    final args = ['-serve', '-port', '0'];
    if (appVersion.isNotEmpty) args.addAll(['-app-version', appVersion]);
    if (channel.isNotEmpty) args.addAll(['-channel', channel]);
    _proc = await Process.start(
      engineExe,
      args,
      mode: ProcessStartMode.normal,
      workingDirectory: File(engineExe).parent.absolute.path,
      // 把 UI 解析的配置根钉给引擎,消除 Dart/Go 双实现漂移(UI 在握手前已读 UiSettings)。
      environment: {'FENGSHEN_DATA_DIR': UiSettings.configRootForExecutable(engineExe)},
    );
    final completer = Completer<void>();
    var port = '';
    var token = '';

    void completeHandshake() {
      if (port.isNotEmpty && token.isNotEmpty && !completer.isCompleted) {
        _baseUrl = 'http://127.0.0.1:$port';
        _token = token;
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
          completer.completeError(StateError('引擎在 PORT/TOKEN 握手前退出'));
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

  Map<String, String> get _headers => {
        'X-Fengshen-Token': _token,
        'Content-Type': 'application/json',
      };

  /// 引擎当前工作模式(traditional|ai);未连接或失败返回 null。
  Future<String?> getMode() async {
    if (_baseUrl == null) return null;
    try {
      final response = await _control
          .get(Uri.parse('$_baseUrl/api/mode'), headers: _headers)
          .timeout(const Duration(seconds: 10));
      if (response.statusCode != 200) return null;
      final decoded = jsonDecode(utf8.decode(response.bodyBytes));
      return decoded is Map ? decoded['mode'] as String? : null;
    } catch (_) {
      return null;
    }
  }

  /// 进程内切换引擎工作模式(不重启引擎)。
  Future<void> setMode(String wire) async {
    if (_baseUrl == null) throw StateError('引擎尚未连接');
    final response = await _control
        .post(
          Uri.parse('$_baseUrl/api/mode'),
          headers: _headers,
          body: jsonEncode({'mode': wire}),
        )
        .timeout(const Duration(seconds: 30));
    if (response.statusCode != 200) {
      final text = utf8.decode(response.bodyBytes).trim();
      throw StateError('引擎切换模式失败(HTTP ${response.statusCode})$text');
    }
  }

  /// Phase 3 依赖检查(需求 3):对 [modeWire] 单趟并发下发,经 SSE 逐项回流。
  /// 未连接 → 单帧 [DepsFrame.engineDown](需求 3.7);HTTP/网络错误 → error 帧;
  /// 正常 → 若干 result 帧后一帧 done。调用方(切换对话框)据帧独立刷新详单行,
  /// 不等其余项(需求 3.8)。检查为只读探针,不改引擎工作模式。
  Stream<DepsFrame> checkDeps(String modeWire) async* {
    final baseUrl = _baseUrl;
    if (baseUrl == null) {
      yield const DepsFrame.engineDown();
      return;
    }
    final request = http.Request('POST', Uri.parse('$baseUrl/api/deps/check'))
      ..headers.addAll(_headers)
      ..body = jsonEncode({'mode': modeWire});
    final http.StreamedResponse response;
    try {
      response = await _control.send(request);
    } catch (e) {
      yield DepsFrame.error('依赖检查请求失败：$e');
      return;
    }
    if (response.statusCode != 200) {
      final text = await response.stream.transform(utf8.decoder).join();
      yield DepsFrame.error(
        '依赖检查失败(HTTP ${response.statusCode})${text.trim()}',
      );
      return;
    }
    final lines = response.stream.transform(utf8.decoder);
    await for (final event in parseSseChunks(lines)) {
      final frame = depsFrameFromSse(event);
      if (frame == null) continue;
      yield frame;
      if (frame.isDone) return;
    }
  }

  Future<void> dispose() => _disposal ??= _stop();

  Future<void> _stop() async {
    final proc = _proc;
    _proc = null;
    _control.close();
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
