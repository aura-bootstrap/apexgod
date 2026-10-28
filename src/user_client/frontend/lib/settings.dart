import 'dart:convert';
import 'dart:io';

import 'package:flutter/material.dart';

/// UI 本地偏好(主题模式),存 V3 独立数据目录。
class UiSettings {
  @visibleForTesting
  static File fileForExecutable(String executablePath) {
    final exeDir = File(executablePath).parent;
    return File('${exeDir.path}\\v3-data\\ui_settings.json');
  }

  static File _file() => fileForExecutable(Platform.resolvedExecutable);

  static Future<ThemeMode> loadThemeMode() async {
    try {
      final j = jsonDecode(await _file().readAsString());
      return switch (j['theme']) {
        'light' => ThemeMode.light,
        'dark' => ThemeMode.dark,
        _ => ThemeMode.system,
      };
    } catch (_) {
      return ThemeMode.light; // 默认浅色
    }
  }

  static Future<void> saveThemeMode(ThemeMode m) async {
    try {
      await _file().parent.create(recursive: true);
      await _file().writeAsString(jsonEncode({
        'theme': switch (m) {
          ThemeMode.light => 'light',
          ThemeMode.dark => 'dark',
          _ => 'system',
        },
      }));
    } catch (_) {}
  }
}
