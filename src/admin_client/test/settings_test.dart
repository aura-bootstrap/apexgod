import 'dart:convert';
import 'dart:io';

import 'package:fengshen_admin_client/settings.dart';
import 'package:fengshen_admin_client/theme.dart';
import 'package:flutter_test/flutter_test.dart';

void main() {
  test('UI 设置写入用户目录配置根', () {
    const exe = r'C:\Users\test\Programs\FengshenSlicerAdmin\fengshen-admin-ui.exe';
    // 配置根约定:USERPROFILE + .fengshen/slicer/admin;FENGSHEN_DATA_DIR 优先。
    expect(
      UiSettings.configRootFromEnv({'USERPROFILE': r'C:\Users\test'}, exe),
      r'C:\Users\test\.fengshen\slicer\admin',
    );
    expect(
      UiSettings.configRootFromEnv(
        {'FENGSHEN_DATA_DIR': r'D:\sandbox\cfg', 'USERPROFILE': r'C:\Users\test'},
        exe,
      ),
      r'D:\sandbox\cfg',
    );
    // ui_settings.json 挂在配置根下(随当前环境解析)。
    expect(
      UiSettings.fileForExecutable(exe).path,
      '${UiSettings.configRootForExecutable(exe)}\\ui_settings.json',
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

    test('首启默认蓝色，旧 dark 被忽略且其他设置键保留', () async {
      expect(await UiSettings.loadThemeColor(), ThemeColor.blue);

      await file.writeAsString('{"theme":"dark","other":"keep"}');
      await UiSettings.saveThemeColor(ThemeColor.purple);

      expect(await UiSettings.loadThemeColor(), ThemeColor.purple);
      expect(jsonDecode(await file.readAsString()), {
        'theme': 'dark',
        'theme_color': 'purple',
        'other': 'keep',
      });
    });

    test('未知主题色回退蓝色，损坏文件回退默认值', () async {
      await file.writeAsString('{"theme":"dark","theme_color":"unknown"}');
      expect(await UiSettings.loadThemeColor(), ThemeColor.blue);

      await file.writeAsString('{broken');
      expect(await UiSettings.loadThemeColor(), ThemeColor.blue);
    });
  });
}
