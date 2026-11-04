import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:http/http.dart' as http;
import 'package:http/io_client.dart' show IOClient;

/// 单一引擎进程引导(需求 1.2:模式切换不重启、不更换引擎)。
///
/// 启动 `fengshen-engine.exe` **一次**,完成 PORT/TOKEN 握手;传统/AI 两模式的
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
