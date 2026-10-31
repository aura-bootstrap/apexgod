import 'dart:io';

Future<void> openLocalPath(String path) async {
  if (path.trim().isEmpty) return;
  final uri = Uri.file(path, windows: Platform.isWindows);
  try {
    await Process.run('rundll32', ['url.dll,FileProtocolHandler', uri.toString()]);
  } catch (_) {}
}
