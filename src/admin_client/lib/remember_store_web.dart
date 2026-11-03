// Web:记住登录态非目标——全 no-op(不写 localStorage,关标签页即清,行为与现状完全一致,AC-6)。
// 与 remember_store_io.dart 接口同构,仅实现为空操作。
import 'remember_store.dart';

Future<void> rememberInit({String? overrideDirPath, bool? testRuntime}) async {}

Remembered? loadRemembered() => null;

Future<void> saveRemembered(Remembered r) async {}

Future<void> clearRemembered() async {}
