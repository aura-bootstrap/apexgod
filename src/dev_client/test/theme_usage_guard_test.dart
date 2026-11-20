import 'dart:io';

import 'package:flutter_test/flutter_test.dart';

void main() {
  test('主题强调色只允许来自三槽令牌', () {
    final themeFiles = {
      'lib${Platform.pathSeparator}theme.dart',
      'lib${Platform.pathSeparator}theme_color.dart',
    };
    final paletteSource =
        File('lib${Platform.pathSeparator}theme_color.dart').readAsStringSync();
    final slotHex = RegExp(r'Color\(0x[0-9A-Fa-f]{8}\)')
        .allMatches(paletteSource)
        .map((match) => match.group(0)!.toUpperCase())
        .toSet();
    const legacyHex = {
      'COLOR(0xFF3B82F6)',
      'COLOR(0xFFFACC15)',
      'COLOR(0xFFEF4444)',
      'COLOR(0xFFE81123)',
      'COLOR(0xFFC3CFFB)',
      'COLOR(0xFF7A5AF8)',
      'COLOR(0xFF3B5BFD)',
      'COLOR(0xFF1E9E62)',
      'COLOR(0xFFC98A0B)',
      'COLOR(0xFF0EA5E9)',
      'COLOR(0xFFEC4899)',
      'COLOR(0xFF14B8A6)',
      'COLOR(0xFF7C3AED)',
      'COLOR(0xFFA78BFA)',
      'COLOR(0xFF16A249)',
      'COLOR(0xFF38C276)',
      'COLOR(0xFF6B85FF)',
    };
    final legacyTokens = RegExp(
      r'\b(?:t|tokens|base)\.(?:info|infoSoft|success|successSoft|warn|warnSoft|violet|violetSoft)\b'
      r'|\bAppAccent\.(?:primary|info|warning|violet)\b',
    );
    final materialAccent = RegExp(
      r'\bColors\.(?:red|blue|green|purple|orange|amber|teal|cyan|pink|indigo|lime)\b',
    );
    final colorLiteral = RegExp(r'Color\(0x[0-9A-Fa-f]{8}\)');

    final violations = <String>[];
    final files = Directory('lib')
        .listSync(recursive: true)
        .whereType<File>()
        .where((file) => file.path.endsWith('.dart'))
        .where((file) => !themeFiles.contains(file.path));
    for (final file in files) {
      final lines = file.readAsLinesSync();
      for (var index = 0; index < lines.length; index++) {
        final line = lines[index];
        final where = '${file.path}:${index + 1}';
        if (legacyTokens.hasMatch(line)) {
          violations.add('$where 旧语义色令牌: ${line.trim()}');
        }
        if (materialAccent.hasMatch(line)) {
          violations.add('$where Material 固定强调色: ${line.trim()}');
        }
        for (final match in colorLiteral.allMatches(line)) {
          final literal = match.group(0)!.toUpperCase();
          if (slotHex.contains(literal) || legacyHex.contains(literal)) {
            violations.add('$where 绕过主题槽位的颜色字面量: ${line.trim()}');
          }
        }
      }
    }

    expect(violations, isEmpty, reason: violations.join('\n'));
  });
}