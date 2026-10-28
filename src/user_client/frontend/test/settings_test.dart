import 'package:fengshen_user_client/settings.dart';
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
}
