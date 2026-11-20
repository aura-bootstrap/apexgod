import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'log_redactor.dart';
import 'process_identity.dart';

/// 命令规格:可执行文件 + 参数数组,绝不拼接 shell 命令字符串。
class CommandSpec {
  final String executable;
  final List<String> arguments;
  final String workingDirectory;
  final Map<String, String> environmentOverrides;

  /// 从继承环境中移除这些前缀的键(如 prod 部署清除 FENGSHEN_SLICER_*)。
  final List<String> clearEnvironmentPrefixes;
  final bool includeParentEnvironment;
  final Duration? timeout;
  final String label;

  const CommandSpec({
    required this.executable,
    this.arguments = const [],
    this.workingDirectory = '',
    this.environmentOverrides = const {},
    this.clearEnvironmentPrefixes = const [],
    this.includeParentEnvironment = true,
    this.timeout,
    this.label = '',
  });

  /// PowerShell 脚本固定启动方式;用户路径只作为独立参数。
  factory CommandSpec.powershellScript(
    String scriptPath, {
    List<String> scriptArguments = const [],
    String workingDirectory = '',
    Map<String, String> environmentOverrides = const {},
    List<String> clearEnvironmentPrefixes = const [],
    Duration? timeout,
    String label = '',
  }) =>
      CommandSpec(
        executable: 'powershell.exe',
        arguments: [
          '-NoProfile',
          '-ExecutionPolicy',
          'Bypass',
          '-File',
          scriptPath,
          ...scriptArguments,
        ],
        workingDirectory: workingDirectory,
        environmentOverrides: environmentOverrides,
        clearEnvironmentPrefixes: clearEnvironmentPrefixes,
        timeout: timeout,
        label: label.isEmpty ? scriptPath : label,
      );

  Map<String, String> buildEnvironment(Map<String, String> parent) {
    final env = <String, String>{};
    if (includeParentEnvironment) {
      for (final e in parent.entries) {
        final blocked = clearEnvironmentPrefixes.any(
          (p) => e.key.toUpperCase().startsWith(p.toUpperCase()),
        );
        if (!blocked) env[e.key] = e.value;
      }
    }
    env.addAll(environmentOverrides);
    return env;
  }

  /// 可安全展示的命令摘要(不含环境变量)。
  String get display => '$executable ${arguments.join(' ')}';
}

class ManagedProcess {
  final int pid;
  final CommandSpec command;
  final Stream<LogLine> lines;
  final Future<int> exitCode;
  final Future<ProcessDescriptor?> descriptor;

  /// 进程标准输入(如 flutter --machine 协议写入);无则为 null。
  final StreamSink<List<int>>? stdin;
  final Future<void> Function() _cancel;
  bool _cancelRequested = false;

  ManagedProcess({
    required this.pid,
    required this.command,
    required this.lines,
    required this.exitCode,
    required this.descriptor,
    required Future<void> Function() cancel,
    this.stdin,
  }) : _cancel = cancel;

  bool get cancelRequested => _cancelRequested;

  Future<void> cancel() async {
    _cancelRequested = true;
    await _cancel();
  }
}

class ProcessOutcome {
  final int? exitCode;
  final bool timedOut;
  final bool cancelled;
  final String startError;
  final List<LogLine> lines;
  final int durationMs;
  final bool logDecodeDegraded;

  const ProcessOutcome({
    this.exitCode,
    this.timedOut = false,
    this.cancelled = false,
    this.startError = '',
    this.lines = const [],
    this.durationMs = 0,
    this.logDecodeDegraded = false,
  });

  bool get started => startError.isEmpty;
}

class OutcomeVerdict {
  final bool success;
  final List<String> reasons;

  const OutcomeVerdict(this.success, this.reasons);
}

/// 组合判定:退出码 + 完成哨兵 + 产物证据。任一缺失即失败。
OutcomeVerdict judgeOutcome(
  ProcessOutcome outcome, {
  String? sentinel,
  List<String> missingEvidence = const [],
}) {
  final reasons = <String>[];
  if (!outcome.started) {
    reasons.add('进程无法启动: ${outcome.startError}');
  } else if (outcome.cancelled) {
    reasons.add('任务已取消');
  } else if (outcome.timedOut) {
    reasons.add('任务超时');
  } else if (outcome.exitCode != 0) {
    reasons.add('退出码 ${outcome.exitCode}');
  } else {
    if (sentinel != null &&
        !outcome.lines.any((l) => l.text.contains(sentinel))) {
      reasons.add('结果不一致: 退出码为 0 但缺少完成哨兵 $sentinel');
    }
    for (final miss in missingEvidence) {
      reasons.add('结果不一致: 缺少产物证据 $miss');
    }
  }
  return OutcomeVerdict(reasons.isEmpty, reasons);
}

/// Windows 批处理(.bat/.cmd,如 flutter.bat)不能由 CreateProcess 直接执行,
/// 必须经 cmd shell;真实 exe 保持 runInShell=false 以保留进程树身份。
bool commandNeedsShell(CommandSpec command, Map<String, String> parentEnv) {
  if (!Platform.isWindows) return false;
  final exe = command.executable;
  final lower = exe.toLowerCase();
  if (lower.endsWith('.bat') || lower.endsWith('.cmd')) return true;
  if (exe.contains('\\') || exe.contains('/') || exe.contains('.')) {
    return false;
  }
  final pathValue = parentEnv['PATH'] ?? parentEnv['Path'] ?? '';
  final exts = (parentEnv['PATHEXT'] ?? '.COM;.EXE;.BAT;.CMD')
      .split(';')
      .map((e) => e.trim().toLowerCase())
      .where((e) => e.isNotEmpty)
      .toList();
  for (final dir in pathValue.split(';').where((d) => d.isNotEmpty)) {
    for (final ext in exts) {
      if (File('$dir${Platform.pathSeparator}$exe$ext').existsSync()) {
        return ext == '.bat' || ext == '.cmd';
      }
    }
  }
  return false;
}

abstract interface class ProcessRunner {
  Future<ManagedProcess> start(CommandSpec command);
  Future<ProcessOutcome> run(CommandSpec command);
}

class RealProcessRunner implements ProcessRunner {
  final ProcessIdentity identity;
  final LogRedactor redactor;
  final Map<String, String> parentEnvironment;

  RealProcessRunner({
    required this.identity,
    LogRedactor? redactor,
    Map<String, String>? parentEnvironment,
  })  : redactor = redactor ?? LogRedactor(),
        parentEnvironment = parentEnvironment ?? Platform.environment;

  @override
  Future<ManagedProcess> start(CommandSpec command) async {
    final env = command.buildEnvironment(parentEnvironment);
    final process = await Process.start(
      command.executable,
      command.arguments,
      workingDirectory:
          command.workingDirectory.isEmpty ? null : command.workingDirectory,
      environment: env,
      includeParentEnvironment: false,
      runInShell: commandNeedsShell(command, parentEnvironment),
    );

    final controller = StreamController<LogLine>.broadcast();
    var seq = 0;
    var decodeDegraded = false;

    void emit(String stream, String text) {
      for (final line in const LineSplitter().convert(text)) {
        controller.add(LogLine(seq++, stream, redactor.redact(line)));
      }
    }

    Future<void> pipe(Stream<List<int>> source, String name) async {
      final buffer = StringBuffer();
      // 流式解码器跨块保留多字节字符状态,避免中文被块边界切断。
      await for (final text
          in const Utf8Decoder(allowMalformed: true).bind(source)) {
        if (text.contains('�')) decodeDegraded = true;
        buffer.write(text);
        final textSoFar = buffer.toString();
        final lastBreak = textSoFar.lastIndexOf('\n');
        if (lastBreak >= 0) {
          emit(name, textSoFar.substring(0, lastBreak));
          buffer.clear();
          buffer.write(textSoFar.substring(lastBreak + 1));
        }
      }
      if (buffer.isNotEmpty) emit(name, buffer.toString());
    }

    final pipesDone = Future.wait([
      pipe(process.stdout, 'out'),
      pipe(process.stderr, 'err'),
    ]);

    final exitFuture = () async {
      final code = await process.exitCode;
      await pipesDone;
      if (decodeDegraded) {
        controller.add(LogLine(seq++, 'sys', '日志出现非法 UTF-8,已用替换字符保留后续内容'));
      }
      await controller.close();
      return code;
    }();

    final descriptor = identity.inspect(process.pid).catchError((_) => null);

    return ManagedProcess(
      pid: process.pid,
      command: command,
      lines: controller.stream,
      exitCode: exitFuture,
      descriptor: descriptor,
      stdin: process.stdin,
      cancel: () async {
        final desc = await descriptor;
        if (desc != null) {
          try {
            await identity.terminateOwnedTree(desc);
            return;
          } on OwnershipLoss {
            // 进程已退出或身份变化,不再强杀。
            return;
          }
        }
        process.kill(ProcessSignal.sigkill);
      },
    );
  }

  @override
  Future<ProcessOutcome> run(CommandSpec command) async {
    final watch = Stopwatch()..start();
    ManagedProcess managed;
    try {
      managed = await start(command);
    } catch (e) {
      return ProcessOutcome(startError: '$e', durationMs: watch.elapsedMilliseconds);
    }
    final lines = <LogLine>[];
    final sub = managed.lines.listen(lines.add);
    var timedOut = false;
    int? code;
    try {
      final exit = managed.exitCode;
      code = command.timeout == null
          ? await exit
          : await exit.timeout(command.timeout!);
    } on TimeoutException {
      timedOut = true;
      await managed.cancel();
      code = await managed.exitCode;
    }
    await sub.cancel();
    return ProcessOutcome(
      exitCode: code,
      timedOut: timedOut,
      cancelled: managed.cancelRequested && !timedOut,
      lines: lines,
      durationMs: watch.elapsedMilliseconds,
    );
  }
}