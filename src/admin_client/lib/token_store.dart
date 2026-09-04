// 会话存放:默认(桌面/移动)仅存内存;Web 覆盖为 sessionStorage(关标签页即清)。
export 'token_store_io.dart' if (dart.library.js_interop) 'token_store_web.dart';
