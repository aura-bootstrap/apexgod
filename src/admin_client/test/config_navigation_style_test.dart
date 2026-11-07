import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_admin_client/config_def.dart';
import 'package:fengshen_admin_client/pages/config_form_page.dart';
import 'package:fengshen_admin_client/theme.dart';

void main() {
  test('传统配置每个子栏目都有独立语义图标', () {
    for (final page in configPages) {
      final icons = [
        for (final group in page.groups) configGroupIcons[group.title],
      ];
      expect(
        icons,
        isNot(contains(null)),
        reason: '${page.title}存在未配置图标的子栏目',
      );
      expect(
        icons.toSet(),
        hasLength(icons.length),
        reason: '${page.title}存在重复图标',
      );
    }
  });

  test('传统配置子栏目按四种识别色循环', () {
    expect(
      [for (var index = 0; index < 8; index++) configGroupAccent(index)],
      const [
        AppAccent.primary,
        AppAccent.info,
        AppAccent.warning,
        AppAccent.violet,
        AppAccent.primary,
        AppAccent.info,
        AppAccent.warning,
        AppAccent.violet,
      ],
    );
  });
}
