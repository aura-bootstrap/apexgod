// 服务地址解析:桌面/移动在调试构建读运行时环境变量 CARDKEY_URL(发布版忽略,防劫持);
// Web 读不到进程环境变量。
export 'server_url_io.dart' if (dart.library.js_interop) 'server_url_web.dart';
