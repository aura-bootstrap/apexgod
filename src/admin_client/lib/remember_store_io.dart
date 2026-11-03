// 桌面/移动:记住令牌持久化到应用私有目录 remember.json(绝不存密码)。
// 全路径 try-catch 降级:目录不可解析 / 读写失败一律 no-op,绝不因记住功能崩溃或阻断正常登录。
// 测试经 rememberInit(overrideDirPath:) 注入临时目录,不依赖 path_provider 插件通道。
import 'dart:convert';
import 'dart:io';

import 'package:path_provider/path_provider.dart';

import 'remember_store.dart';
import 'runtime_config.dart';

var _fileName = 'remember.json';

Directory? _dir;
Remembered? _cached;

/// 启动初始化:解析私有目录(override 优先,否则 path_provider)→ 读 remember.json 入缓存。
/// 任何异常 → 降级(_dir=null、_cached=null),记住功能静默不可用,不影响正常登录(FR-4)。
Future<void> rememberInit({String? overrideDirPath, bool? testRuntime}) async {
  _fileName = (testRuntime ?? isTestRuntime())
      ? 'remember-sandbox.json'
      : 'remember.json';
  try {
    _dir = overrideDirPath != null
        ? Directory(overrideDirPath)
        : await getApplicationSupportDirectory();
    _cached = await _read();
  } catch (_) {
    _dir = null;
    _cached = null;
  }
}

/// 同步读缓存(构造 AdminState 时用,不触发 IO)。
Remembered? loadRemembered() => _cached;

/// 写入记住令牌(登录/旋转后回写):先更新内存缓存,best-effort 落盘。异常吞掉(降级)。
/// 目录仅用 rememberInit 建立的 _dir;未初始化(测试未注入/init 失败)则 no-op,
/// 刻意不惰性触发 path_provider——测试环境无插件通道会挂起,真实应用 main() 必先 rememberInit。
Future<void> saveRemembered(Remembered r) async {
  _cached = r;
  try {
    final d = _dir;
    if (d == null) return;
    await File('${d.path}/$_fileName').writeAsString(
      jsonEncode({
        'token': r.token,
        'username': r.username,
        'role': r.role,
        'savedAt': r.savedAt,
      }),
      flush: true,
    );
  } catch (_) {/* 降级:落盘失败不影响内存缓存与本次会话 */}
}

/// 清除:先同步清内存缓存,再 best-effort 删文件。异常吞掉(降级)。同 save:仅用 _dir,未初始化则 no-op。
Future<void> clearRemembered() async {
  _cached = null;
  try {
    final d = _dir;
    if (d == null) return;
    final f = File('${d.path}/$_fileName');
    if (await f.exists()) await f.delete();
  } catch (_) {/* 降级 */}
}

/// 读 remember.json 解析为 Remembered;不存在 / 损坏 / 空 token → null(不抛,FR-4)。
Future<Remembered?> _read() async {
  try {
    if (_dir == null) return null;
    final f = File('${_dir!.path}/$_fileName');
    if (!await f.exists()) return null;
    final m = jsonDecode(await f.readAsString()) as Map<String, dynamic>;
    final tok = m['token'] as String? ?? '';
    if (tok.isEmpty) return null; // 空令牌无意义,视为无记录
    return (
      token: tok,
      username: m['username'] as String? ?? '',
      role: m['role'] as String? ?? '',
      savedAt: (m['savedAt'] as num?)?.toInt() ?? 0,
    );
  } catch (_) {
    return null; // 损坏 JSON 等一律降级为无记录
  }
}
