import 'dart:convert';
import 'dart:io';

import 'package:fengshen_user_client/settings.dart';
import 'package:fengshen_user_client/theme.dart';
import 'package:fengshen_user_client/work_mode.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

void main() {
  test('UI 设置写入 V3 独立数据目录', () {
    final file = UiSettings.fileForExecutable(
      r'C:\Users\test\Programs\FengshenSlicerV3\fengshen-slicer-ui.exe',
    );
    expect(
      file.path,
      r'C:\Users\test\Programs\FengshenSlicerV3\v3-data\ui_settings.json',
    );
  });

  group('主题色本地持久化', () {
    late Directory temp;
    late File file;

    setUp(() async {
      temp = await Directory.systemTemp.createTemp('fengshen-user-settings-');
      file = File('${temp.path}/ui_settings.json');
      UiSettings.debugFile = file;
    });

    tearDown(() async {
      UiSettings.debugFile = null;
      await temp.delete(recursive: true);
    });

    test('首启默认用户紫，三类偏好合并读写互不覆盖', () async {
      expect(await UiSettings.loadThemeColor(), ThemeColor.purple);
      expect(await UiSettings.loadThemeMode(), ThemeMode.light);

      await UiSettings.saveThemeMode(ThemeMode.dark);
      await UiSettings.saveThemeColor(ThemeColor.blue);
      await UiSettings.saveWorkMode(WorkMode.traditional);

      expect(await UiSettings.loadThemeColor(), ThemeColor.blue);
      expect(await UiSettings.loadThemeMode(), ThemeMode.dark);
      expect(await UiSettings.loadWorkMode(), WorkMode.traditional);
      expect(jsonDecode(await file.readAsString()), {
        'theme': 'dark',
        'theme_color': 'blue',
        'work_mode': 'traditional',
      });
    });

    test('未知主题色回退用户紫且保留其他偏好，损坏文件回退默认值', () async {
      await file.writeAsString(
        '{"theme":"dark","theme_color":"unknown","work_mode":"traditional"}',
      );
      expect(await UiSettings.loadThemeColor(), ThemeColor.purple);
      expect(await UiSettings.loadThemeMode(), ThemeMode.dark);
      expect(await UiSettings.loadWorkMode(), WorkMode.traditional);

      await file.writeAsString('{broken');
      expect(await UiSettings.loadThemeColor(), ThemeColor.purple);
      expect(await UiSettings.loadThemeMode(), ThemeMode.light);
      expect(await UiSettings.loadWorkMode(), WorkMode.ai);
    });
  });
}
