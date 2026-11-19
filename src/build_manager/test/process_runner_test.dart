import 'dart:convert';
import 'dart:io';

import 'package:fengshen_build_manager/services/log_redactor.dart';
import 'package:fengshen_build_manager/services/process_identity.dart';
import 'package:fengshen_build_manager/services/process_runner.dart';
import 'package:flutter_test/flutter_test.dart';

import 'helpers/fake_process.dart';

void main() {
  group('CommandSpec 环境构造', () {
    test('prod 清除所有 FENGSHEN_SLICER_* 覆盖键后只设 runtime', () {
      const spec = CommandSpec(
        executable: 'powershell.exe',
        clearEnvironmentPrefixes: ['FENGSHEN_SLICER_'],
        environmentOverrides: {'FENGSHEN_SLICER_RUNTIME': 'prod'},
      );
      final env = spec.buildEnvironment({
        'FENGSHEN_SLICER_RUNTIME': 'test',
        'FENGSHEN_SLICER_DDB_ENDPOINT': 'http://127.0.0.1:8000',
        'fengshen_slicer_secrets_rootpassword': 'x',
        'PATH': 'C:\\Windows',
        'CARDKEY_ADDR': '127.0.0.1:18090',
      });
      expect(env['FENGSHEN_SLICER_RUNTIME'], 'prod');
      expect(env.containsKey('FENGSHEN_SLICER_DDB_ENDPOINT'), isFalse);
      expect(
          env.keys.where((k) =>
              k.toUpperCase().startsWith('FENGSHEN_SLICER_') &&
              k != 'FENGSHEN_SLICER_RUNTIME'),
          isEmpty);
      expect(env['PATH'], 'C:\\Windows');
      expect(env['CARDKEY_ADDR'], '127.0.0.1:18090');
    });

    test('PowerShell 脚本参数数组:中文空格与特殊字符保持单参数', () {
      final spec = CommandSpec.powershellScript(
        r'W:\仓库 根\installer\make_all.ps1',
        scriptArguments: ['-OutDir', r'W:\输出 目录;a&b', '-Channel', 'dev'],
      );
      expect(spec.executable, 'powershell.exe');
      expect(spec.arguments.sublist(0, 5),
          ['-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', r'W:\仓库 根\installer\make_all.ps1']);
      expect(spec.arguments[6], r'W:\输出 目录;a&b');
      expect(spec.arguments.contains('-Channel'), isTrue);
    });
  });

  group('judgeOutcome 组合判定', () {
    ProcessOutcome outcome({int? code = 0, List<String> texts = const []}) =>
        ProcessOutcome(
          exitCode: code,
          lines: [for (final t in texts) LogLine(0, 'out', t)],
        );

    test('退出码 0 + 哨兵 + 证据齐全才成功', () {
      final v = judgeOutcome(outcome(texts: ['BUILD_MODEL_CENTER_OK']),
          sentinel: 'BUILD_MODEL_CENTER_OK');
      expect(v.success, isTrue);
    });

    test('退出码 0 但缺哨兵 → 结果不一致失败', () {
      final v = judgeOutcome(outcome(texts: ['一切正常']),
          sentinel: 'ASSETS_INSTALL_OK');
      expect(v.success, isFalse);
      expect(v.reasons.first.contains('结果不一致'), isTrue);
    });

    test('退出码 0 但缺产物证据 → 失败', () {
      final v = judgeOutcome(outcome(), missingEvidence: ['data/app.so']);
      expect(v.success, isFalse);
      expect(v.reasons.first.contains('data/app.so'), isTrue);
    });

    test('非零退出码即使有成功文本也失败', () {
      final v = judgeOutcome(outcome(code: 1, texts: ['SUCCESS']),
          sentinel: 'SUCCESS');
      expect(v.success, isFalse);
      expect(v.reasons.first.contains('退出码 1'), isTrue);
    });

    test('超时/取消/启动失败均不得成功', () {
      expect(judgeOutcome(const ProcessOutcome(timedOut: true)).success, isFalse);
      expect(judgeOutcome(const ProcessOutcome(cancelled: true)).success, isFalse);
      expect(
          judgeOutcome(const ProcessOutcome(startError: '找不到文件')).success,
          isFalse);
    });
  });

  group('FakeProcessRunner 取消语义', () {
    test('cancel 触发终止并以非零退出', () async {
      final runner = FakeProcessRunner();
      final managed = await runner.start(const CommandSpec(executable: 'x'));
      expect(managed.cancelRequested, isFalse);
      await managed.cancel();
      expect(managed.cancelRequested, isTrue);
      expect(runner.handles.single.cancelled, isTrue);
      expect(await managed.exitCode, -1);
    });
  });

  group('真实进程(Windows)', () {
    test('退出码透传:cmd /c exit 3', () async {
      final runner = RealProcessRunner(identity: WindowsProcessIdentity());
      final outcome = await runner.run(const CommandSpec(
        executable: 'cmd.exe',
        arguments: ['/c', 'exit', '3'],
      ));
      expect(outcome.exitCode, 3);
      expect(judgeOutcome(outcome).success, isFalse);
    }, timeout: const Timeout(Duration(seconds: 30)));

    test('参数注入防护:特殊字符路径作为单一参数传给脚本', () async {
      final tmp = Directory.systemTemp.createTempSync('bm_arg 注入_');
      addTearDown(() {
        try {
          tmp.deleteSync(recursive: true);
        } catch (_) {}
      });
      final script = File('${tmp.path}\\echo_args.ps1');
      script.writeAsStringSync(
        '[System.IO.File]::WriteAllText(\$env:BM_ARG_OUT, '
        '(\$args | ConvertTo-Json -Compress), '
        '[System.Text.Encoding]::UTF8)\n',
        encoding: utf8,
      );
      final outFile = '${tmp.path}\\args.json';
      final evilArg = '${tmp.path}\\中文 目录;calc&x|"q';
      final runner = RealProcessRunner(identity: WindowsProcessIdentity());
      final outcome = await runner.run(CommandSpec(
        executable: 'powershell.exe',
        arguments: [
          '-NoProfile',
          '-ExecutionPolicy',
          'Bypass',
          '-File',
          script.path,
          evilArg,
          'second arg',
        ],
        environmentOverrides: {'BM_ARG_OUT': outFile},
        timeout: const Duration(seconds: 60),
      ));
      expect(outcome.exitCode, 0, reason: outcome.lines.map((l) => l.text).join('\n'));
      final args = jsonDecode(File(outFile).readAsStringSync(encoding: utf8))
          as List;
      expect(args.length, 2);
      expect(args[0], evilArg);
      expect(args[1], 'second arg');
    }, timeout: const Timeout(Duration(seconds: 90)));

    test('超时取消:长睡眠进程被终止并记为超时', () async {
      final runner = RealProcessRunner(identity: WindowsProcessIdentity());
      final outcome = await runner.run(const CommandSpec(
        executable: 'powershell.exe',
        arguments: ['-NoProfile', '-Command', 'Start-Sleep -Seconds 60'],
        timeout: Duration(seconds: 2),
      ));
      expect(outcome.timedOut, isTrue);
      expect(judgeOutcome(outcome).success, isFalse);
    }, timeout: const Timeout(Duration(seconds: 60)));

    test('日志脱敏贯穿真实进程输出', () async {
      final runner = RealProcessRunner(identity: WindowsProcessIdentity());
      final outcome = await runner.run(const CommandSpec(
        executable: 'cmd.exe',
        arguments: ['/c', 'echo token=abcdef1234567890'],
      ));
      expect(outcome.exitCode, 0);
      expect(outcome.lines.any((l) => l.text.contains('abcdef1234567890')),
          isFalse);
      expect(outcome.lines.any((l) => l.text.contains(LogRedactor.mask)),
          isTrue);
    }, timeout: const Timeout(Duration(seconds: 30)));
  }, skip: !Platform.isWindows ? '仅 Windows' : null);

  group('进程同一性', () {
    test('PID 复用(创建时间不同)拒绝匹配', () {
      final a = ProcessDescriptor(
          pid: 10, creationTime: DateTime.utc(2026, 1, 1));
      final b = ProcessDescriptor(
          pid: 10, creationTime: DateTime.utc(2026, 2, 2));
      expect(a.matches(b), isFalse);
    });

    test('可执行路径不同拒绝匹配', () {
      final a = ProcessDescriptor(
          pid: 10, executablePath: r'C:\a\engine.exe');
      final b = ProcessDescriptor(
          pid: 10, executablePath: r'C:\b\engine.exe');
      expect(a.matches(b), isFalse);
      expect(a.matches(b, checkPath: false), isTrue);
    });
  });
}