import 'dart:io';

import 'package:fengshen_build_manager/services/process_runner.dart';
import 'package:flutter_test/flutter_test.dart';

void main() {
  late Directory toolDir;
  late Map<String, String> env;

  setUp(() {
    toolDir = Directory.systemTemp.createTempSync('bm_shell_test');
    env = {'PATH': toolDir.path, 'PATHEXT': '.COM;.EXE;.BAT;.CMD'};
  });

  tearDown(() {
    try {
      toolDir.deleteSync(recursive: true);
    } catch (_) {}
  });

  CommandSpec spec(String exe) => CommandSpec(executable: exe);

  test('显式批处理路径必须走 shell,exe 路径不走', () {
    expect(commandNeedsShell(spec(r'C:\flutter\bin\flutter.bat'), env), isTrue);
    expect(commandNeedsShell(spec(r'C:\tools\run.cmd'), env), isTrue);
    expect(commandNeedsShell(spec(r'C:\Go\bin\go.exe'), env), isFalse);
  });

  test('PATH 中只有 .bat 时无扩展名命令走 shell', () {
    File('${toolDir.path}\\flutter.bat').writeAsStringSync('@echo off\r\n');
    expect(commandNeedsShell(spec('flutter'), env), isTrue);
  });

  test('同名 .exe 优先于 .bat,不走 shell', () {
    File('${toolDir.path}\\go.exe').writeAsStringSync('MZ');
    File('${toolDir.path}\\go.bat').writeAsStringSync('@echo off\r\n');
    expect(commandNeedsShell(spec('go'), env), isFalse);
  });

  test('找不到或含分隔符的无扩展名命令保持不走 shell', () {
    expect(commandNeedsShell(spec('nonexistent-tool'), env), isFalse);
    expect(commandNeedsShell(spec(r'C:\tools\tool'), env), isFalse);
  });
}