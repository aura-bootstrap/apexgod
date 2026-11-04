import 'dart:convert';
import 'dart:io';

import 'package:flutter/material.dart';

import 'theme.dart';

class UiSettings {
  @visibleForTesting
  static File? debugFile;

  @visibleForTesting
  static File fileForExecutable(String executablePath) {
    final exeDir = File(executablePath).parent;
    return File('${exeDir.path}\\ui_settings.json');
  }

  static File _file() => debugFile ?? fileForExecutable(Platform.resolvedExecutable);

  static Future<Map<String, dynamic>> _readAll() async {
    try {
      final decoded = jsonDecode(await _file().readAsString());
      return decoded is Map
          ? decoded.cast<String, dynamic>()
          : <String, dynamic>{};
    } catch (_) {
      return <String, dynamic>{};
    }
  }

  static Future<void> _writeAll(Map<String, dynamic> patch) async {
    try {
      final merged = await _readAll();
      merged.addAll(patch);
      await _file().parent.create(recursive: true);
      await _file().writeAsString(jsonEncode(merged));
    } catch (_) {}
  }

  static Future<ThemeMode> loadThemeMode() async {
    final j = await _readAll();
    return switch (j['theme']) {
      'dark' => ThemeMode.dark,
      _ => ThemeMode.light,
    };
  }

  static Future<void> saveThemeMode(ThemeMode mode) => _writeAll({
        'theme': mode == ThemeMode.dark ? 'dark' : 'light',
      });

  static Future<ThemeColor> loadThemeColor() async =>
      ThemeColor.fromWire((await _readAll())['theme_color'], ThemeColor.blue);

  static Future<void> saveThemeColor(ThemeColor color) =>
      _writeAll({'theme_color': color.wire});
}
