import 'model_center_opener_stub.dart'
    if (dart.library.io) 'model_center_opener_io.dart' as system;

/// Only a canonical, credential-free loopback root from the local engine is opened.
Uri validateModelCenterUrl(Object? value) {
  if (value is! String || value.isEmpty) {
    throw const FormatException('中心未返回可打开的 URL，请重试或检查中心状态');
  }
  final uri = Uri.tryParse(value);
  final canonical = RegExp(r'^http://(127\.0\.0\.1|\[::1\]):([0-9]{1,5})/$');
  if (uri == null || !canonical.hasMatch(value) ||
      uri.scheme != 'http' ||
      (uri.host != '127.0.0.1' && uri.host != '::1') ||
      !uri.hasPort || uri.port < 1 || uri.port > 65535 ||
      uri.path != '/' || uri.userInfo.isNotEmpty ||
      uri.hasQuery || uri.hasFragment) {
    throw const FormatException('中心 URL 不安全：仅允许带有效端口的 HTTP 字面回环根地址');
  }
  return uri;
}

Future<void> openModelCenterUrl(Object? value) async {
  final uri = validateModelCenterUrl(value);
  await system.openModelCenter(uri.toString());
}

/// 依赖检查「打开模型中心」动作:经引擎确认并取回回环 URL 后打开;
/// 中心为外部服务(无 URL)时仅确认可用。失败抛错,由调用方提示。
Future<void> openModelCenterViaEngine(
  Future<Map<String, dynamic>> Function() open,
) async {
  final status = await open().timeout(const Duration(seconds: 25));
  final url = status['url'];
  if (url is String && url.isNotEmpty) {
    await openModelCenterUrl(url);
  }
}
