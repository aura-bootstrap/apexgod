import 'dart:async';

import 'package:fengshen_build_manager/services/process_identity.dart';
import 'package:fengshen_build_manager/services/process_runner.dart';
import 'package:fengshen_build_manager/services/log_redactor.dart';

class FakeProcessHandle {
  final StreamController<LogLine> _lines;
  final Completer<int> _exit;
  int _seq = 0;
  bool cancelled = false;
  void Function()? onCancelCb;

  FakeProcessHandle(this._lines, this._exit);

  void emit(String text, {String stream = 'out'}) {
    if (!_lines.isClosed) {
      _lines.add(LogLine(_seq++, stream, text));
    }
  }

  void exitWith(int code) {
    if (!_exit.isCompleted) _exit.complete(code);
    if (!_lines.isClosed) _lines.close();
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