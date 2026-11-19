import 'dart:async';

import 'package:fengshen_build_manager/services/process_identity.dart';
import 'package:fengshen_build_manager/services/process_runner.dart';
import 'package:fengshen_build_manager/services/log_redactor.dart';

class FakeProcessHandle {
  final StreamController<LogLine> _lines;
  final Completer<int> _exit;
  final StreamController<List<int>> _stdin = StreamController<List<int>>();
  final List<int> stdinBytes = <int>[];
  int _seq = 0;
  bool cancelled = false;
  void Function()? onCancelCb;

  FakeProcessHandle(this._lines, this._exit) {
    _stdin.stream.listen(stdinBytes.addAll);
  }

  StreamSink<List<int>> get stdin => _stdin.sink;

  String get stdinText => String.fromCharCodes(stdinBytes);

  void emit(String text, {String stream = 'out'}) {
    if (!_lines.isClosed) {
      _lines.add(LogLine(_seq++, stream, text));
    }
  }

  void exitWith(int code) {
    if (_exit.isCompleted) return;
    // 与 RealProcessRunner 契约一致:exitCode 必须在日志流全部投递并关闭后
    // 才完成,否则 whenComplete 取消订阅会抢在尾行投递之前,丢失哨兵行。
    if (_lines.isClosed) {
      _exit.complete(code);
    } else {
      _lines.close().then((_) {
        if (!_exit.isCompleted) _exit.complete(code);
      });
    }
  }
}

/// 假进程运行器:记录命令、可控输出/退出/取消,不启动真实进程。
class FakeProcessRunner implements ProcessRunner {
  final List<CommandSpec> commands = [];
  final List<FakeProcessHandle> handles = [];
  void Function(CommandSpec cmd, FakeProcessHandle handle)? onStart;
  int _pid = 1000;

  @override
  Future<ManagedProcess> start(CommandSpec command) async {
    commands.add(command);
    final controller = StreamController<LogLine>.broadcast();
    final exitCompleter = Completer<int>();
    final handle = FakeProcessHandle(controller, exitCompleter);
    handles.add(handle);
    final pid = _pid++;
    final managed = ManagedProcess(
      pid: pid,
      command: command,
      lines: controller.stream,
      exitCode: exitCompleter.future,
      stdin: handle.stdin,
      descriptor: Future.value(ProcessDescriptor(
        pid: pid,
        creationTime: DateTime.now().toUtc(),
        executablePath: command.executable,
      )),
      cancel: () async {
        handle.cancelled = true;
        handle.onCancelCb?.call();
        if (!exitCompleter.isCompleted) exitCompleter.complete(-1);
        if (!controller.isClosed) await controller.close();
      },
    );
    // 延迟到事件队列,确保调用方已挂接日志监听(broadcast 流不缓存早期事件)。
    if (onStart != null) {
      Timer(const Duration(milliseconds: 1), () => onStart!(command, handle));
    }
    return managed;
  }

  @override
  Future<ProcessOutcome> run(CommandSpec command) async {
    final managed = await start(command);
    final lines = <LogLine>[];
    final sub = managed.lines.listen(lines.add);
    final code = await managed.exitCode;
    await sub.cancel();
    return ProcessOutcome(
      exitCode: code,
      cancelled: managed.cancelRequested,
      lines: lines,
    );
  }
}