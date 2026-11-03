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
    await rememberInit(overrideDirPath: tmp.path, testRuntime: false);
  });

  tearDown(() async {
    await clearRemembered();
    if (await tmp.exists()) await tmp.delete(recursive: true);
  });

  test('save→load 往返且不持久化服务地址', () async {
    await saveRemembered((
      token: 'rt-abc',
      username: 'admin1',
      role: 'admin',
      savedAt: 1756800000,
    ));
    final raw = await File('${tmp.path}/remember.json').readAsString();
    expect(raw, isNot(contains('baseUrl')));
    await rememberInit(overrideDirPath: tmp.path, testRuntime: false);
    final r = loadRemembered();
    expect(r, isNotNull);
    expect(r!.token, 'rt-abc');
    expect(r.username, 'admin1');
    expect(r.role, 'admin');
    expect(r.savedAt, 1756800000);
  });

  test('旧记录中的服务地址被忽略', () async {
    await File('${tmp.path}/remember.json').writeAsString(
      '{"token":"rt-old","username":"a","role":"admin",'
      '"baseUrl":"https://legacy.invalid","savedAt":1}',
    );
    await rememberInit(overrideDirPath: tmp.path, testRuntime: false);
    final r = loadRemembered();
    expect(r?.token, 'rt-old');
  });

  test('clear→load null(内存与盘均清)', () async {
    await saveRemembered((
      token: 'rt-abc',
      username: 'a',
      role: 'admin',
      savedAt: 1,
    ));
    expect(loadRemembered(), isNotNull);
    await clearRemembered();
    expect(loadRemembered(), isNull);
    // 重启后仍为 null(文件已删)
    await rememberInit(overrideDirPath: tmp.path, testRuntime: false);
    expect(loadRemembered(), isNull);
  });

  test('损坏 JSON→load null 且不抛(FR-4 降级)', () async {
    await File('${tmp.path}/remember.json').writeAsString('{ 这不是合法 JSON ');
    await rememberInit(overrideDirPath: tmp.path, testRuntime: false);
    expect(loadRemembered(), isNull);
  });

  test('空 token→load null(拒绝无意义记录)', () async {
    await File('${tmp.path}/remember.json')
        .writeAsString('{"token":"","username":"a","role":"admin"}');
    await rememberInit(overrideDirPath: tmp.path, testRuntime: false);
    expect(loadRemembered(), isNull);
  });

  test('文件不存在→load null(首启无记录)', () async {
    await rememberInit(overrideDirPath: tmp.path, testRuntime: false);
    expect(loadRemembered(), isNull);
  });

  test('沙盒与线上记住令牌分文件隔离', () async {
    await rememberInit(overrideDirPath: tmp.path, testRuntime: true);
    await saveRemembered((
      token: 'rt-sandbox',
      username: 'root',
      role: 'root',
      savedAt: 1,
    ));
    expect(await File('${tmp.path}/remember-sandbox.json').exists(), isTrue);

    await rememberInit(overrideDirPath: tmp.path, testRuntime: false);
    expect(loadRemembered(), isNull);
    await saveRemembered((
      token: 'rt-online',
      username: 'admin',
      role: 'admin',
      savedAt: 2,
    ));

    await rememberInit(overrideDirPath: tmp.path, testRuntime: true);
    expect(loadRemembered()?.token, 'rt-sandbox');
    await rememberInit(overrideDirPath: tmp.path, testRuntime: false);
    expect(loadRemembered()?.token, 'rt-online');
  });
}
