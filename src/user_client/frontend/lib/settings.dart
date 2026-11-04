import 'dart:convert';
import 'dart:io';

import 'package:flutter/material.dart';

import 'theme.dart';
import 'work_mode.dart';

/// UI 本地偏好(主题模式 / 工作模式),存 V3 独立数据目录 ui_settings.json。
///
/// 单一文件多键,读-改-写合并,互不覆盖(主题模式、工作模式,及后续主题色)。
class UiSettings {
  @visibleForTesting
  static File? debugFile;

  @visibleForTesting
  static File fileForExecutable(String executablePath) {
    final exeDir = File(executablePath).parent;
    return File('${exeDir.path}\\v3-data\\ui_settings.json');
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
      'light' => ThemeMode.light,
      'dark' => ThemeMode.dark,
      _ => ThemeMode.light, // 默认浅色
    };
  }

  static Future<void> saveThemeMode(ThemeMode m) => _writeAll({
        'theme': switch (m) {
          ThemeMode.light => 'light',
          ThemeMode.dark => 'dark',
          _ => 'system',
        },
      });

  static Future<ThemeColor> loadThemeColor() async =>
      ThemeColor.fromWire((await _readAll())['theme_color'], ThemeColor.purple);

  static Future<void> saveThemeColor(ThemeColor color) =>
      _writeAll({'theme_color': color.wire});

  /// 上次的工作模式(缺省 AI,与单引擎默认一致)。
  static Future<WorkMode> loadWorkMode() async =>
      WorkMode.fromWire((await _readAll())['work_mode'] as String?);

  static Future<void> saveWorkMode(WorkMode mode) =>
      _writeAll({'work_mode': mode.wire});
}
