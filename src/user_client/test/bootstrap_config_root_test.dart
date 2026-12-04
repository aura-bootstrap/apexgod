import 'dart:io';

import 'package:fengshen_user_client/engine_bootstrap.dart';
import 'package:fengshen_user_client/settings.dart';
import 'package:flutter_test/flutter_test.dart';

/// 真实进程集成验证:EngineBootstrap.start 把 UI 解析的配置根经 FENGSHEN_DATA_DIR
/// 钉给引擎,引擎据此落 logs/配置。需外部注入沙盒根与隔离引擎,缺省跳过(不污染真机)。
/// 运行: `FENGSHEN_DATA_DIR=<sandbox> FS_TEST_ENGINE=<engine.exe> flutter test 本文件`。
void main() {
  test('bootstrap 把 FENGSHEN_DATA_DIR 钉给引擎(真实进程)', () async {
    final sandbox = Platform.environment['FENGSHEN_DATA_DIR'];
    final engineExe = Platform.environment['FS_TEST_ENGINE'];
    if (sandbox == null ||
        sandbox.trim().isEmpty ||
        engineExe == null ||
        !File(engineExe).existsSync()) {
      markTestSkipped('需要 FENGSHEN_DATA_DIR 与 FS_TEST_ENGINE 指向隔离引擎');
      return;
    }
    final root = Directory(sandbox).absolute.path;
    // UI 侧解析的配置根 == 沙盒根(override 优先)。
    expect(UiSettings.configRootForExecutable(engineExe), root);

    final bootstrap = EngineBootstrap();
    addTearDown(bootstrap.dispose);
    await bootstrap.start(engineExe, channel: 'user');
    expect(bootstrap.connected, isTrue, reason: 'PORT/TOKEN 握手应成功');
    expect(bootstrap.baseUrl, startsWith('http://127.0.0.1:'));

    // 引擎把日志落进被钉住的沙盒根 logs/(证明 env 注入生效,而非真机 home)。
    expect(Directory('$root${Platform.pathSeparator}logs').existsSync(), isTrue,
        reason: '引擎日志应落沙盒配置根 logs/');
  }, timeout: const Timeout(Duration(seconds: 60)));
}