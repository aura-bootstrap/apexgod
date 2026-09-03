import 'dart:io';

import 'package:file_selector/file_selector.dart';

/// 桌面/移动:系统保存对话框写文件;取消返回 null。
Future<String?> exportTxt(String filename, String content) async {
  final loc = await getSaveLocation(suggestedName: filename);
  if (loc == null) return null;
  await File(loc.path).writeAsString(content);
  return '已导出 ${loc.path}';
}
