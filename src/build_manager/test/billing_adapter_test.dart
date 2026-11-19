import 'dart:convert';
import 'dart:io';

import 'package:fengshen_build_manager/app_state.dart';
import 'package:fengshen_build_manager/models.dart';
import 'package:fengshen_build_manager/operations/billing.dart';
import 'package:fengshen_build_manager/operations/catalog.dart';
import 'package:fengshen_build_manager/services/session_controller.dart';
import 'package:flutter_test/flutter_test.dart';

import 'helpers/fake_process.dart';

const String kHead = 'a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2';

void main() {
  late Directory temp;
  late String repo;
  late String billingDir;
  late FakeProcessRunner fake;
  late AppState app;

  setUp(() {
    temp = Directory.systemTemp.createTempSync('bm_billing_');
    repo = '${temp.path}\\repo';
    billingDir = '$repo\\src\\billing_server';
    Directory('$billingDir\\dist').createSync(recursive: true);
    File('$billingDir\\dist\\function.zip').writeAsStringSync('zip-bytes');
    File('$billingDir\\dist\\bootstrap').writeAsStringSync('bin-bytes');
    fake = FakeProcessRunner();
    app = AppState(dataRoot: '${temp.path}\\data', runner: fake);
    app.settings = AppSettings(
      repoRoot: repo,
      localBilling: const LocalBillingSettings(
        address: '127.0.0.1:18090',
        ddbEndpoint: 'http://127.0.0.1:8000',
        ddbTable: 'local-table',
      ),
      aws: const AwsSettings(
        profile: 'prod-profile',
        region: 'ap-east-1',
        stack: 'stack-x',
        function: 'fn-x',
      ),
    );
    registerBillingAdapters(app, headResolver: (_) async => kHead);
    fake.onStart = (cmd, handle) => handle.exitWith(0);
  });

  tearDown(() async {
    await app.tasks.cancelAll();
    await app.sessions.stopAll();
    try {
      temp.deleteSync(recursive: true);
    } catch (_) {}
  });

  Future<TaskRecord> runTask(
    String id, {
    Map<String, String> params = const {},
    bool confirmed = true,
  }) async {
    final record = await app.tasks.start(
      operationById(id)!,
      OperationInput(params: params, confirmed: confirmed),
    );
    final deadline = DateTime.now().add(const Duration(seconds: 10));
    while (app.tasks.taskById(record.id)!.isActive) {
      if (DateTime.now().isAfter(deadline)) {
        throw StateError('等待任务结束超时: $id');
      }
      await Future<void>.delayed(const Duration(milliseconds: 5));
    }
    return app.tasks.taskById(record.id)!;
  }

  Future<HttpServer> startHealthServer({int status = 200, String? body}) async {
    final server = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
    server.listen((request) async {
      request.response.statusCode = status;
      request.response.headers.contentType = ContentType.json;
      request.response.write(body ?? jsonEncode({'ok': status == 200}));
      await request.response.close();
    });
    addTearDown(() => server.close(force: true));
    return server;
  }

  void useLocalAddress(int port) {
    final old = app.settings.localBilling;
    app.settings = app.settings.copyWith(
      localBilling: LocalBillingSettings(
        address: '127.0.0.1:$port',
        ddbEndpoint: old.ddbEndpoint,
        ddbTable: old.ddbTable,
      ),
    );
  }

  void stubAwsSuccess({String? description}) {
    fake.onStart = (cmd, handle) {
      if (cmd.executable == 'aws' && cmd.arguments.contains('get-function')) {
        handle.emit(jsonEncode({
          'Configuration': {
            'Description': description ??
                'fengshen-slicer $kHead deployed '
                    '2026-01-01T00:00:00.000Z by build-manager',
            'State': 'Active',
            'LastUpdateStatus': 'Successful',
            'LastModified': '2026-01-01T00:00:00.000+0000',
            'CodeSize': 12345,
          },
        }));
      }
      handle.exitWith(0);
    };
  }

  Future<SessionRecord> waitSession(String id, SessionStatus status) async {
    final deadline = DateTime.now().add(const Duration(seconds: 10));
    while (true) {
      final record = app.sessions.sessionById(id)!;
      if (record.status == status) return record;
      if (record.status == SessionStatus.failed &&
          status != SessionStatus.failed) {
        fail('会话意外失败: ${record.error}');
      }
      if (DateTime.now().isAfter(deadline)) {
        fail('等待会话状态超时: ${record.status}');
      }
      await Future<void>.delayed(const Duration(milliseconds: 10));
    }
  }

  group('本地 test 适配器', () {
    test('selfTest 命令、工作目录与 test 环境', () async {
      final result = await runTask('server.local.selfTest',
          params: {'address': '127.0.0.1:18090'});
      expect(result.status, TaskStatus.succeeded);
      expect(result.remoteEffect, RemoteEffect.none);
      final cmd = fake.commands.single;
      expect(cmd.executable, 'go');
      expect(cmd.arguments, [
        'test',
        '-run',
        r'^$',
        './cmd/devlocal',
        './cmd/mktables',
        './cmd/backfillcardindex',
      ]);
      expect(cmd.workingDirectory, billingDir);
      final env = cmd.buildEnvironment({
        'FENGSHEN_SLICER_SECRETS_ROOTPASSWORD': 'sensitive',
        'PATH': 'p',
      });
      expect(env['FENGSHEN_SLICER_RUNTIME'], 'test');
      expect(env['CARDKEY_ADDR'], '127.0.0.1:18090');
      expect(env['FENGSHEN_SLICER_SECRETS_ROOTPASSWORD'], 'sensitive');
    });

    test('init 依次执行 mktables 与 backfillcardindex --apply', () async {
      final result = await runTask('server.local.init',
          params: {'address': '127.0.0.1:18090'});
      expect(result.status, TaskStatus.succeeded);
      expect(fake.commands.length, 2);
      expect(fake.commands[0].arguments, ['run', './cmd/mktables']);
      expect(fake.commands[1].arguments,
          ['run', './cmd/backfillcardindex', '--apply']);
      final env = fake.commands[1].buildEnvironment({
        'FENGSHEN_SLICER_SECRETS_MASTERKEY': 'sensitive',
      });
      expect(env['FENGSHEN_SLICER_RUNTIME'], 'test');
      expect(env['CARDKEY_ADDR'], '127.0.0.1:18090');
      expect(env['FENGSHEN_SLICER_DDB_ENDPOINT_URL'], 'http://127.0.0.1:8000');
      expect(env['FENGSHEN_SLICER_DDB_TABLE'], 'local-table');
      expect(env['FENGSHEN_SLICER_SECRETS_MASTERKEY'], 'sensitive');
    });

    test('init 首步失败立即停止并提示部分变更', () async {
      fake.onStart = (cmd, handle) =>
          handle.exitWith(cmd.arguments.contains('./cmd/mktables') ? 1 : 0);
      final result = await runTask('server.local.init');
      expect(result.status, TaskStatus.failed);
      expect(result.error, contains('初始化失败,本地数据可能已部分变更'));
      expect(fake.commands.length, 1);
    });

    test('init 回填失败保留部分变更提示', () async {
      fake.onStart = (cmd, handle) => handle
          .exitWith(cmd.arguments.contains('./cmd/backfillcardindex') ? 1 : 0);
      final result = await runTask('server.local.init');
      expect(result.status, TaskStatus.failed);
      expect(result.error, contains('初始化失败,本地数据可能已部分变更'));
      expect(fake.commands.length, 2);
    });

    test('init 未确认拒绝启动', () async {
      expect(
        app.tasks.start(
            operationById('server.local.init')!, const OperationInput()),
        throwsStateError,
      );
    });

    test('健康检查 200 + ok 信封成功', () async {
      final server = await startHealthServer();
      useLocalAddress(server.port);
      final result = await runTask('server.local.health');
      expect(result.status, TaskStatus.succeeded);
    });

    test('健康检查非 200 失败', () async {
      final server = await startHealthServer(status: 500);
      useLocalAddress(server.port);
      final result = await runTask('server.local.health');
      expect(result.status, TaskStatus.failed);
      expect(result.error, contains('HTTP 500'));
    });

    test('健康检查非 JSON 信封失败', () async {
      final server = await startHealthServer(body: 'not-json');
      useLocalAddress(server.port);
      final result = await runTask('server.local.health');
      expect(result.status, TaskStatus.failed);
    });
  });

  group('prod 环境与脚本参数', () {
    test('prod 清除继承 FENGSHEN_SLICER_* 仅保留 RUNTIME=prod', () async {
      await runTask('server.prod.buildOnly', params: {'function': 'fn-x'});
      final env = fake.commands.single.buildEnvironment({
        'FENGSHEN_SLICER_SECRETS_ROOTPASSWORD': 'sensitive',
        'FENGSHEN_SLICER_SECRETS_MASTERKEY': 'sensitive',
        'FENGSHEN_SLICER_DDB_ENDPOINT_URL': 'http://127.0.0.1:8000',
        'FENGSHEN_SLICER_RUNTIME': 'test',
        'PATH': 'p',
      });
      final prefixed =
          env.keys.where((k) => k.startsWith('FENGSHEN_SLICER_')).toList();
      expect(prefixed, ['FENGSHEN_SLICER_RUNTIME']);
      expect(env['FENGSHEN_SLICER_RUNTIME'], 'prod');
      expect(env['PATH'], 'p');
    });

    test('BuildOnly 脚本参数与产物证据', () async {
      final result =
          await runTask('server.prod.buildOnly', params: {'function': 'fn-x'});
      expect(result.status, TaskStatus.succeeded);
      expect(result.remoteEffect, RemoteEffect.none);
      expect(result.artifacts.single.path, '$billingDir\\dist\\function.zip');
      final cmd = fake.commands.single;
      expect(cmd.executable, 'powershell.exe');
      expect(cmd.arguments.sublist(0, 4),
          ['-NoProfile', '-ExecutionPolicy', 'Bypass', '-File']);
      expect(cmd.arguments[4], '$repo\\installer\\billing_server\\deploy.ps1');
      expect(cmd.arguments, contains('-BuildOnly'));
      expect(cmd.arguments, isNot(contains('-First')));
      expect(cmd.arguments, isNot(contains('-PreviewChangeset')));
      final idx = cmd.arguments.indexOf('-Region');
      expect(cmd.arguments[idx + 1], 'ap-east-1');
      expect(cmd.arguments[cmd.arguments.indexOf('-Profile') + 1],
          'prod-profile');
      expect(cmd.arguments[cmd.arguments.indexOf('-StackName') + 1], 'stack-x');
      expect(cmd.arguments[cmd.arguments.indexOf('-FunctionName') + 1], 'fn-x');
    });

    test('previewFirst 使用 -First -PreviewChangeset', () async {
      final result = await runTask('server.prod.previewFirst',
          params: {'function': 'fn-x'});
      expect(result.status, TaskStatus.succeeded);
      expect(result.remoteEffect, RemoteEffect.none);
      final args = fake.commands.single.arguments;
      expect(args, contains('-First'));
      expect(args, contains('-PreviewChangeset'));
    });

    test('BuildOnly 与预览不产生任何 aws 命令', () async {
      await runTask('server.prod.buildOnly', params: {'function': 'fn-x'});
      await runTask('server.prod.previewFirst', params: {'function': 'fn-x'});
      expect(fake.commands.where((c) => c.executable == 'aws'), isEmpty);
    });

    test('BuildOnly 缺少 function.zip 判失败', () async {
      File('$billingDir\\dist\\function.zip').deleteSync();
      final result =
          await runTask('server.prod.buildOnly', params: {'function': 'fn-x'});
      expect(result.status, TaskStatus.failed);
      expect(result.error, contains('function.zip'));
    });
  });

  group('prod 云更新与回读核验', () {
    test('update 成功写入 Description 并回读一致', () async {
      stubAwsSuccess();
      final result =
          await runTask('server.prod.update', params: {'function': 'fn-x'});
      expect(result.status, TaskStatus.succeeded);
      expect(result.remoteEffect, RemoteEffect.changedOrUnknown);
      final scriptArgs = fake.commands.first.arguments;
      expect(scriptArgs, isNot(contains('-First')));
      expect(scriptArgs, isNot(contains('-BuildOnly')));
      expect(scriptArgs, isNot(contains('-PreviewChangeset')));
      final awsCmds =
          fake.commands.where((c) => c.executable == 'aws').toList();
      expect(awsCmds.length, 3);
      expect(awsCmds[0].arguments, contains('update-function-configuration'));
      expect(awsCmds[1].arguments, contains('wait'));
      expect(awsCmds[1].arguments, contains('function-updated'));
      expect(awsCmds[2].arguments, contains('get-function'));
      expect(awsCmds[2].arguments, contains('--output'));
      final desc = awsCmds[0]
          .arguments[awsCmds[0].arguments.indexOf('--description') + 1];
      expect(desc, contains(kHead));
      expect(desc, contains('by build-manager'));
      for (final cmd in awsCmds) {
        expect(cmd.arguments[cmd.arguments.indexOf('--function-name') + 1],
            'fn-x');
        expect(cmd.arguments[cmd.arguments.indexOf('--region') + 1],
            'ap-east-1');
        expect(cmd.arguments[cmd.arguments.indexOf('--profile') + 1],
            'prod-profile');
      }
    });

    test('deployFirst 使用 -First 且同样回读核验', () async {
      stubAwsSuccess();
      final result = await runTask('server.prod.deployFirst',
          params: {'function': 'fn-x'});
      expect(result.status, TaskStatus.succeeded);
      expect(result.remoteEffect, RemoteEffect.changedOrUnknown);
      expect(fake.commands.first.arguments, contains('-First'));
      expect(fake.commands.first.arguments, isNot(contains('-PreviewChangeset')));
      expect(
          fake.commands.where((c) => c.executable == 'aws').length, 3);
    });

    test('回读 Description 不一致判失败且 changedOrUnknown', () async {
      stubAwsSuccess(
          description: 'fengshen-slicer ${'b' * 40} deployed '
              '2026-01-01T00:00:00.000Z by build-manager');
      final result =
          await runTask('server.prod.update', params: {'function': 'fn-x'});
      expect(result.status, TaskStatus.failed);
      expect(result.remoteEffect, RemoteEffect.changedOrUnknown);
      expect(result.error, contains('云端可能已变更,不回滚'));
      expect(result.error, contains('不一致'));
    });

    test('wait 失败判 changedOrUnknown 且不再回读', () async {
      fake.onStart = (cmd, handle) {
        if (cmd.executable == 'aws' && cmd.arguments.contains('wait')) {
          handle.exitWith(1);
          return;
        }
        handle.exitWith(0);
      };
      final result =
          await runTask('server.prod.update', params: {'function': 'fn-x'});
      expect(result.status, TaskStatus.failed);
      expect(result.remoteEffect, RemoteEffect.changedOrUnknown);
      expect(result.error, contains('云端可能已变更,不回滚'));
      expect(
          fake.commands
              .where((c) => c.arguments.contains('get-function'))
              .length,
          0);
    });

    test('部署脚本失败记 changedOrUnknown', () async {
      fake.onStart = (cmd, handle) => handle.exitWith(1);
      final result =
          await runTask('server.prod.update', params: {'function': 'fn-x'});
      expect(result.status, TaskStatus.failed);
      expect(result.remoteEffect, RemoteEffect.changedOrUnknown);
      expect(fake.commands.where((c) => c.executable == 'aws'), isEmpty);
    });

    test('update 未确认拒绝启动', () async {
      expect(
        app.tasks.start(
            operationById('server.prod.update')!, const OperationInput()),
        throwsStateError,
      );
    });
  });

  group('本地 devlocal 会话', () {
    test('就绪后 running,停止后释放锁', () async {
      final server = await startHealthServer();
      useLocalAddress(server.port);
      final address = '127.0.0.1:${server.port}';
      fake.onStart = (cmd, handle) => handle.emit('devlocal 监听 $address');
      final record = await app.sessions.start(
        SessionSpec(
          kind: SessionKind.localBilling,
          target: 'local',
          locks: ['server:local:$address'],
          workingDirectory: billingDir,
          label: '本地计费服务 $address',
        ),
        localBillingStarter(app),
      );
      final running = await waitSession(record.id, SessionStatus.running);
      expect(running.rootPid, isNotNull);
      expect(running.baseUrl, 'http://$address');
      expect(app.locks.holderOf('server:local:$address'), record.id);
      final cmd = fake.commands.single;
      expect(cmd.executable, 'go');
      expect(cmd.arguments, ['run', './cmd/devlocal']);
      expect(cmd.workingDirectory, billingDir);
      final env = cmd.buildEnvironment({
        'FENGSHEN_SLICER_SECRETS_SESSIONKEY': 'sensitive',
      });
      expect(env['FENGSHEN_SLICER_RUNTIME'], 'test');
      expect(env['CARDKEY_ADDR'], address);
      expect(env['FENGSHEN_SLICER_SECRETS_SESSIONKEY'], 'sensitive');
      await app.sessions.stop(record.id);
      expect(app.sessions.sessionById(record.id)!.status,
          SessionStatus.stopped);
      expect(app.locks.holderOf('server:local:$address'), isNull);
    });

    test('进程提前退出判 failed 并释放锁', () async {
      final server = await startHealthServer();
      useLocalAddress(server.port);
      final address = '127.0.0.1:${server.port}';
      fake.onStart = (cmd, handle) => handle.exitWith(1);
      final record = await app.sessions.start(
        SessionSpec(
          kind: SessionKind.localBilling,
          target: 'local',
          locks: ['server:local:$address'],
          workingDirectory: billingDir,
          label: '本地计费服务 $address',
        ),
        localBillingStarter(app),
      );
      final failed = await waitSession(record.id, SessionStatus.failed);
      expect(failed.error, contains('进程提前退出'));
      expect(app.locks.holderOf('server:local:$address'), isNull);
    });
  });
}