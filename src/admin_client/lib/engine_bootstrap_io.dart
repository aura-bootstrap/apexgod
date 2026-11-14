import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'settings.dart';

class AdminEngineBootstrap {
  Process? _process;
  String _baseUrl = '';
  String _token = '';

  String get baseUrl => _baseUrl;
  String get token => _token;

  Future<void> start() async {
    if (_process != null) return;
    final exeDir = File(Platform.resolvedExecutable).parent;
    final engineExe = '${exeDir.path}${Platform.pathSeparator}engine.exe';
    if (!File(engineExe).existsSync()) {
      throw StateError('引擎未连接：缺少 engine.exe');
    }
    final process = await Process.start(
      engineExe,
      const ['-serve', '-port', '0', '-channel', 'admin'],
      workingDirectory: exeDir.path,
      // 把 UI 解析的配置根钉给引擎,消除 Dart/Go 双实现漂移(UI 在握手前已读 UiSettings)。
      environment: {'FENGSHEN_DATA_DIR': UiSettings.configRootForExecutable(engineExe)},
    );
    _process = process;
    final completer = Completer<void>();
    var port = '';
    process.stdout
        .transform(utf8.decoder)
        .transform(const LineSplitter())
        .listen(
          (line) {
            if (line.startsWith('PORT=')) port = line.substring(5).trim();
            if (line.startsWith('TOKEN=')) _token = line.substring(6).trim();
            if (port.isNotEmpty && _token.isNotEmpty && !completer.isCompleted) {
              _baseUrl = 'http://127.0.0.1:$port';
              completer.complete();
            }
          },
          onError: (Object error) {
            if (!completer.isCompleted) completer.completeError(error);
          },
          onDone: () {
            if (!completer.isCompleted) {
              completer.completeError(StateError('引擎在握手前退出'));
            }
          },
        );
    unawaited(process.stderr.drain<void>());
    unawaited(process.exitCode.then((_) => _process = null));
    try {
      await completer.future.timeout(const Duration(seconds: 15));
    } catch (_) {
      process.kill();
      _process = null;
      rethrow;
    }
  }
}
