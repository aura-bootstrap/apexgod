// 记住登录态持久化:桌面/移动落应用私有目录 remember.json;Web 全 no-op(不写 localStorage)。
// 存的是记住令牌(kind=r,30d 有效)+ 用户名/角色/服务地址/时间戳,绝不存密码。
// 沿用 token_store.dart 的条件导入模式:非 Web 走 io 实现,Web 走 no-op 实现。
export 'remember_store_io.dart'
    if (dart.library.js_interop) 'remember_store_web.dart';

typedef Remembered = ({
  String token,
  String username,
  String role,
  String baseUrl,
  int savedAt,
});
