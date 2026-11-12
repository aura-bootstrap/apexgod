import 'dart:convert';
import 'dart:io';

import 'package:fengshen_dev_client/settings.dart';
import 'package:fengshen_dev_client/theme.dart';
import 'package:fengshen_dev_client/work_mode.dart';
import 'package:flutter_test/flutter_test.dart';

void main() {
  test('UI 设置写入 exe 旁独立文件', () {
    final file = UiSettings.fileForExecutable(
      r'C:\Users\test\Programs\FengshenSlicerDev\fengshen-dev-ui.exe',
    );
    expect(
      file.path,
      r'C:\Users\test\Programs\FengshenSlicerDev\ui_settings.json',
    );
  });

  group('主题色本地持久化', () {
    late Directory temp;
    late File file;

    setUp(() async {
      temp = await Directory.systemTemp.createTemp('fengshen-dev-settings-');
      file = File('${temp.path}/ui_settings.json');
      UiSettings.debugFile = file;
    });

    tearDown(() async {
      UiSettings.debugFile = null;
      await temp.delete(recursive: true);
    });

    test('首启默认开发绿，旧 dark 被忽略且其他设置键保留', () async {
      expect(await UiSettings.loadThemeColor(), ThemeColor.green);

      await file.writeAsString('{"theme":"dark","other":"keep"}');
      await UiSettings.saveThemeColor(ThemeColor.purple);
      await UiSettings.saveWorkMode(WorkMode.traditional);

      expect(await UiSettings.loadThemeColor(), ThemeColor.purple);
      expect(await UiSettings.loadWorkMode(), WorkMode.traditional);
      expect(jsonDecode(await file.readAsString()), {
        'theme': 'dark',
        'theme_color': 'purple',
        'work_mode': 'traditional',
        'other': 'keep',
      });
    });

    test('未知主题色回退开发绿且保留其他偏好，损坏文件回退默认值', () async {
      await file.writeAsString(
        '{"theme":"dark","theme_color":"unknown","work_mode":"traditional"}',
      );
      expect(await UiSettings.loadThemeColor(), ThemeColor.green);
      expect(await UiSettings.loadWorkMode(), WorkMode.traditional);

      await file.writeAsString('{broken');
      expect(await UiSettings.loadThemeColor(), ThemeColor.green);
      expect(await UiSettings.loadWorkMode(), WorkMode.traditional);
    });
  });
}
