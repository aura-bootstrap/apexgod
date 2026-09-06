// remember_store io 实现单测(VM 下条件导入解析到 _io):
//   save→load 往返、clear→load null、损坏 JSON→null 不抛、空 token→null。
// 经 rememberInit(overrideDirPath:) 注入临时目录,不依赖 path_provider 插件通道。
// Web no-op 实现不在此测(由 T14 冒烟验证:load 恒 null、无 localStorage 写入)。
import 'dart:io';

import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_admin_client/remember_store.dart';

void main() {
  late Directory tmp;

  setUp(() async {
    tmp = await Directory.systemTemp.createTemp('remember_store_test');
    await rememberInit(overrideDirPath: tmp.path);
  });

  tearDown(() async {
    await clearRemembered();
    if (await tmp.exists()) await tmp.delete(recursive: true);
  });

  test('save→load 往返(重启后从盘读回)', () async {
    await saveRemembered((
      token: 'rt-abc',
      username: 'admin1',
      role: 'admin',
      baseUrl: 'http://dev.local',
      savedAt: 1756800000,
    ));
    // 重新 init 模拟进程重启:应从 remember.json 读回同一记录
    await rememberInit(overrideDirPath: tmp.path);
    final r = loadRemembered();
    expect(r, isNotNull);
    expect(r!.token, 'rt-abc');
    expect(r.username, 'admin1');
    expect(r.role, 'admin');
    expect(r.baseUrl, 'http://dev.local');
    expect(r.savedAt, 1756800000);
  });

  test('clear→load null(内存与盘均清)', () async {
    await saveRemembered((
      token: 'rt-abc',
      username: 'a',
      role: 'admin',
      baseUrl: 'http://x',
      savedAt: 1,
    ));
    expect(loadRemembered(), isNotNull);
    await clearRemembered();
    expect(loadRemembered(), isNull);
    // 重启后仍为 null(文件已删)
    await rememberInit(overrideDirPath: tmp.path);
    expect(loadRemembered(), isNull);
  });

  test('损坏 JSON→load null 且不抛(FR-4 降级)', () async {
    await File('${tmp.path}/remember.json').writeAsString('{ 这不是合法 JSON ');
    await rememberInit(overrideDirPath: tmp.path);
    expect(loadRemembered(), isNull);
  });

  test('空 token→load null(拒绝无意义记录)', () async {
    await File('${tmp.path}/remember.json')
        .writeAsString('{"token":"","username":"a","role":"admin"}');
    await rememberInit(overrideDirPath: tmp.path);
    expect(loadRemembered(), isNull);
  });

  test('文件不存在→load null(首启无记录)', () async {
    await rememberInit(overrideDirPath: tmp.path);
    expect(loadRemembered(), isNull);
  });
}
