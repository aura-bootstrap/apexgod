import 'dart:convert';
import 'dart:io';

import 'package:flutter/material.dart';

import 'theme.dart';
import 'work_mode.dart';

/// UI 本地偏好(主题模式 / 工作模式),存用户目录配置根 ui_settings.json
/// (~/.fengshen/slicer/user,FENGSHEN_DATA_DIR 可覆盖),与引擎 dataroot.ConfigRoot 同约定。
///
/// 单一文件多键,读-改-写合并,互不覆盖(主题模式、工作模式,及后续主题色)。
class UiSettings {
  @visibleForTesting
  static File? debugFile;

  /// 配置根纯函数: FENGSHEN_DATA_DIR > USERPROFILE/HOME + .fengshen/slicer/user。
  /// home 缺失时回落 exe 旁(与引擎解析失败回落 exeDir 一致);env 可注入便于测试。
  @visibleForTesting
  static String configRootFromEnv(Map<String, String> env, String executablePath) {
    final override = env['FENGSHEN_DATA_DIR'];
    if (override != null && override.trim().isNotEmpty) {
      return Directory(override.trim()).absolute.path;
    }
    final home = env['USERPROFILE'] ?? env['HOME'];
    if (home == null || home.trim().isEmpty) {
      return File(executablePath).parent.path;
    }
    return '$home\\.fengshen\\slicer\\user';
  }

  static String configRootForExecutable(String executablePath) =>
      configRootFromEnv(Platform.environment, executablePath);

  @visibleForTesting
  static File fileForExecutable(String executablePath) =>
      File('${configRootForExecutable(executablePath)}\\ui_settings.json');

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

  static Future<ThemeColor> loadThemeColor() async =>
      ThemeColor.fromWire((await _readAll())['theme_color'], ThemeColor.blue);

  static Future<void> saveThemeColor(ThemeColor color) =>
      _writeAll({'theme_color': color.wire});

  /// 上次的工作模式(缺省切片,与单引擎默认一致)。
  static Future<WorkMode> loadWorkMode() async =>
      WorkMode.fromWire((await _readAll())['work_mode'] as String?);

  static Future<void> saveWorkMode(WorkMode mode) =>
      _writeAll({'work_mode': mode.wire});
}
