import 'dart:io';

typedef ModelCenterProcessRunner = Future<ProcessResult> Function(
    String executable, List<String> arguments, {bool runInShell});

Future<void> openModelCenter(String url, {ModelCenterProcessRunner? runner}) async {
  final String executable;
  final List<String> arguments;
  if (Platform.isWindows) {
    executable = '${Platform.environment['SystemRoot'] ?? r'C:\Windows'}\\System32\\rundll32.exe';
    arguments = ['url.dll,FileProtocolHandler', url];
  } else if (Platform.isMacOS) {
    executable = '/usr/bin/open';
    arguments = [url];
  } else if (Platform.isLinux) {
    executable = 'xdg-open';
    arguments = [url];
  } else {
    throw UnsupportedError('当前平台不支持系统浏览器打开模型中心');
  }
  final result = await (runner ?? Process.run)(executable, arguments, runInShell: false)
      .timeout(const Duration(seconds: 10));
  if (result.exitCode != 0) {
    throw StateError('系统浏览器打开失败（退出码 ${result.exitCode}），请检查默认浏览器后重试');
  }
}
