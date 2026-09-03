import 'dart:convert';
import 'dart:js_interop';

import 'package:web/web.dart' as web;

/// Web:Blob + 隐匿锚点触发浏览器下载。
Future<String?> exportTxt(String filename, String content) async {
  final blob = web.Blob(
    [utf8.encode(content).toJS].toJS,
    web.BlobPropertyBag(type: 'text/plain;charset=utf-8'),
  );
  final url = web.URL.createObjectURL(blob);
  final a = web.document.createElement('a') as web.HTMLAnchorElement
    ..href = url
    ..download = filename;
  a.click();
  web.URL.revokeObjectURL(url);
  return '已开始下载 $filename';
}
