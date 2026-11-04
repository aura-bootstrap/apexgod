import 'dart:convert';
import 'dart:io';

import 'package:fengshen_admin_client/settings.dart';
import 'package:fengshen_admin_client/theme.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

void main() {
  test('UI 设置写入 exe 旁独立文件', () {
    final file = UiSettings.fileForExecutable(
      r'C:\Users\test\Programs\FengshenSlicerAdmin\fengshen-admin-ui.exe',
    );
    expect(
      file.path,
      r'C:\Users\test\Programs\FengshenSlicerAdmin\ui_settings.json',
    );
  });

  group('主题色本地持久化', () {
    late Directory temp;
    late File file;

    setUp(() async {
      temp = await Directory.systemTemp.createTemp('fengshen-admin-settings-');
      file = File('${temp.path}/ui_settings.json');
      UiSettings.debugFile = file;
    });

    tearDown(() async {
      UiSettings.debugFile = null;
      await temp.delete(recursive: true);
    });

    test('首启默认管理蓝，主题色与明暗模式合并读写互不覆盖', () async {
      expect(await UiSettings.loadThemeColor(), ThemeColor.blue);
      expect(await UiSettings.loadThemeMode(), ThemeMode.light);

      await UiSettings.saveThemeMode(ThemeMode.dark);
      await UiSettings.saveThemeColor(ThemeColor.green);

      expect(await UiSettings.loadThemeColor(), ThemeColor.green);
      expect(await UiSettings.loadThemeMode(), ThemeMode.dark);
      expect(jsonDecode(await file.readAsString()), {
        'theme': 'dark',
        'theme_color': 'green',
      });
    });

    test('未知主题色回退管理蓝且保留明暗，损坏文件回退默认值', () async {
      await file.writeAsString('{"theme":"dark","theme_color":"unknown"}');
      expect(await UiSettings.loadThemeColor(), ThemeColor.blue);
      expect(await UiSettings.loadThemeMode(), ThemeMode.dark);

      await file.writeAsString('{broken');
      expect(await UiSettings.loadThemeColor(), ThemeColor.blue);
      expect(await UiSettings.loadThemeMode(), ThemeMode.light);
    });
  });
}
