import 'dart:async';
import 'dart:io';

import 'package:fengshen_build_manager/models.dart';
import 'package:fengshen_build_manager/operations/catalog.dart';
import 'package:fengshen_build_manager/services/process_runner.dart';
import 'package:fengshen_build_manager/services/resource_locks.dart';
import 'package:fengshen_build_manager/services/session_controller.dart';
import 'package:fengshen_build_manager/services/stores.dart';
import 'package:fengshen_build_manager/services/task_controller.dart';
import 'package:flutter_test/flutter_test.dart';

import 'helpers/fake_process.dart';

void main() {
  group('ResourceLockManager', () {
    test('同键冲突,独立键并行', () {
      final locks = ResourceLockManager();
      locks.acquire(['client:dev'], 'task-a');
      expect(() => locks.acquire(['client:dev'], 'task-b'),
          throwsA(isA<LockConflictException>()));
      locks.acquire(['client:user'], 'task-b');
      expect(locks.holderOf('client:user'), 'task-b');
      locks.releaseAll('task-a');
      locks.acquire(['client:dev'], 'task-c');
      expect(locks.holderOf('client:dev'), 'task-c');
    });

    test('repo:release 排他:持有时拒绝一切,被占时无法取得', () {
      final locks = ResourceLockManager();
      locks.acquire(['client:dev'], 'task-a');
      expect(() => locks.acquire(['repo:release'], 'release'),
          throwsA(isA<LockConflictException>()));
      locks.releaseAll('task-a');
      locks.acquire(['repo:release'], 'release');
      expect(() => locks.acquire(['client:user'], 'task-b'),
          throwsA(isA<LockConflictException>()));
      locks.releaseAll('release');
      locks.acquire(['client:user'], 'task-b');
      expect(locks.holderOf('client:user'), 'task-b');
    });

    test('冲突时不部分持有', () {
      final locks = ResourceLockManager();
      locks.acquire(['client:dev'], 'a');
      expect(
          () => locks.acquire(['client:user', 'client:dev'], 'b'),
          throwsA(isA<LockConflictException>()));
      expect(locks.holderOf('client:user'), isNull);
    });
  });

  group('操作目录', () {
    test('所有操作 ID 唯一且锁模板可解析', () {
      final ids = kOperationCatalog.map((o) => o.id).toList();
      expect(ids.toSet().length, ids.length);
      final op = operationById('client.dev.hotReload')!;
      expect(op.locksFor({}), ['client:dev']);
      final install = operationById('assets.install')!;
      expect(install.locksFor({'root': r'C:\fixture\assets'}),
          [r'assets:C:\fixture\assets']);
      expect(install.requiresConfirmation, isTrue);
      expect(operationById('server.prod.deployFirst')!.collapseByDefault,
          isTrue);
      expect(operationById('server.prod.buildOnly')!.risk,
          RiskLevel.localBuild);
      expect(operationById('modelCenter.admin.build'), isNull);
    });
  });

  group('TaskController', () {
    late Directory tmp;
    late FakeProcessRunner runner;
    late ResourceLockManager locks;
    late TaskController controller;
    late AppSettings settings;

    setUp(() {
      tmp = Directory.systemTemp.createTempSync('bm_task_');
      runner = FakeProcessRunner();
      locks = ResourceLockManager();
      settings = AppSettings(repoRoot: tmp.path);
      controller = TaskController(
        runner: runner,
        locks: locks,
        repository: TaskRepository(tmp.path),
        settings: () => settings,
        dataRoot: tmp.path,
      );
    });

    tearDown(() async {
      await controller.cancelAll();
      try {
        tmp.deleteSync(recursive: true);
      } catch (_) {}
    });

    OperationSpec spec(String id,
            {RiskLevel risk = RiskLevel.localBuild,
            List<String> lockTemplates = const ['client:dev'],
            bool confirm = false}) =>
        OperationSpec(
          id: id,
          title: id,
          kind: OperationKind.build,
          target: 'dev',
          risk: risk,
          lockTemplates: lockTemplates,
          requiresConfirmation: confirm,
        );

    test('成功任务:状态迁移 queued→running→succeeded 并持久化', () async {
      controller.registerAdapter('op.ok', (ctx) async {
        final outcome = await ctx.run(const CommandSpec(executable: 'fake'));
        return TaskResult(success: outcome.exitCode == 0, exitCode: outcome.exitCode);
      });
      runner.onStart = (cmd, h) {
        h.emit('BUILD_OK');
        h.exitWith(0);
      };
      final record = await controller.start(spec('op.ok'), const OperationInput());
      expect(record.status, TaskStatus.running);
      await Future<void>.delayed(const Duration(milliseconds: 100));
      final finished = controller.taskById(record.id)!;
      expect(finished.status, TaskStatus.succeeded);
      expect(finished.finishedAt, isNotNull);
      expect(locks.holders, isEmpty);
      final history = await TaskRepository(tmp.path).loadAll();
      expect(history.single.status, TaskStatus.succeeded);
      expect(File(finished.logPath).existsSync(), isTrue);
    });

    test('失败任务保留错误与退出码,不得标成功', () async {
      controller.registerAdapter('op.bad', (ctx) async {
        final outcome = await ctx.run(const CommandSpec(executable: 'fake'));
        final verdict = judgeOutcome(outcome, sentinel: 'NEVER_SENTINEL');
        return TaskResult(
            success: verdict.success,
            error: verdict.reasons.join('; '),
            exitCode: outcome.exitCode);
      });
      runner.onStart = (cmd, h) {
        h.emit('看起来成功了');
        h.exitWith(0);
      };
      final record = await controller.start(spec('op.bad'), const OperationInput());
      await Future<void>.delayed(const Duration(milliseconds: 100));
      final finished = controller.taskById(record.id)!;
      expect(finished.status, TaskStatus.failed);
      expect(finished.error.contains('结果不一致'), isTrue);
    });

    test('缺少确认拒绝启动', () async {
      controller.registerAdapter('op.confirm', (ctx) async => const TaskResult(success: true));
      expect(
        () => controller.start(spec('op.confirm', confirm: true), const OperationInput()),
        throwsA(isA<StateError>()),
      );
      final record = await controller.start(
          spec('op.confirm', confirm: true),
          const OperationInput(confirmed: true));
      expect(record.status, TaskStatus.running);
    });

    test('预检门禁失败禁止启动', () async {
      final gated = TaskController(
        runner: runner,
        locks: locks,
        repository: TaskRepository(tmp.path),
        settings: () => settings,
        dataRoot: tmp.path,
        preflight: _DenyPreflight(['go']),
      );
      gated.registerAdapter('op.gated', (ctx) async => const TaskResult(success: true));
      expect(() => gated.start(spec('op.gated'), const OperationInput()),
          throwsA(isA<PreflightFailure>()));
      expect(locks.holders, isEmpty);
    });

    test('同目标冲突阻止,独立目标并行', () async {
      final completer = Completer<void>();
      controller.registerAdapter('op.long', (ctx) async {
        await completer.future;
        return const TaskResult(success: true);
      });
      final a = await controller.start(spec('op.long'), const OperationInput());
      expect(
        () => controller.start(spec('op.long'), const OperationInput()),
        throwsA(isA<LockConflictException>()),
      );
      final b = await controller.start(
          spec('op.long', lockTemplates: ['client:user']),
          const OperationInput());
      expect(a.id, isNot(b.id));
      completer.complete();
      await Future<void>.delayed(const Duration(milliseconds: 100));
      expect(controller.activeTasks, isEmpty);
    });

    test('取消只终止拥有的进程并记为 cancelled', () async {
      final started = Completer<void>();
      controller.registerAdapter('op.cancel', (ctx) async {
        final managed = await ctx.startProcess(const CommandSpec(executable: 'fake'));
        started.complete();
        await managed.exitCode;
        ctx.checkCancelled();
        return const TaskResult(success: true);
      });
      final record = await controller.start(spec('op.cancel'), const OperationInput());
      await started.future;
      await controller.cancel(record.id);
      await Future<void>.delayed(const Duration(milliseconds: 100));
      final finished = controller.taskById(record.id)!;
      expect(finished.status, TaskStatus.cancelled);
      expect(runner.handles.single.cancelled, isTrue);
      expect(locks.holders, isEmpty);
    });

    test('重启后历史恢复', () async {
      controller.registerAdapter('op.ok', (ctx) async => const TaskResult(success: true));
      await controller.start(spec('op.ok'), const OperationInput());
      await Future<void>.delayed(const Duration(milliseconds: 100));
      final fresh = TaskController(
        runner: runner,
        locks: ResourceLockManager(),
        repository: TaskRepository(tmp.path),
        settings: () => settings,
        dataRoot: tmp.path,
      );
      await fresh.init();
      expect(fresh.history.length, 1);
      expect(fresh.history.single.status, TaskStatus.succeeded);
    });
  });

  group('SessionController', () {
    late Directory tmp;
    late FakeProcessRunner runner;
    late ResourceLockManager locks;
    late SessionController controller;

    setUp(() {
      tmp = Directory.systemTemp.createTempSync('bm_sess_');
      runner = FakeProcessRunner();
      locks = ResourceLockManager();
      controller = SessionController(
        runner: runner,
        locks: locks,
        repository: SessionRepository(tmp.path),
        settings: () => AppSettings(repoRoot: tmp.path),
        dataRoot: tmp.path,
        readyPollInterval: const Duration(milliseconds: 20),
        readyTimeout: const Duration(seconds: 2),
      );
    });

    tearDown(() async {
      await controller.stopAll(force: true);
      try {
        tmp.deleteSync(recursive: true);
      } catch (_) {}
    });

    const spec = SessionSpec(
      kind: SessionKind.localBilling,
      target: 'local',
      locks: ['server:local:127.0.0.1:18090'],
    );

    test('就绪检查通过后 running,停止后释放锁', () async {
      var ready = false;
      final record = await controller.start(spec, (ctx) async {
        final managed = await ctx.startProcess(const CommandSpec(executable: 'fake'));
        return SessionLaunch(process: managed, readyCheck: () async => ready);
      });
      await Future<void>.delayed(const Duration(milliseconds: 60));
      expect(controller.sessionById(record.id)!.status, SessionStatus.starting);
      ready = true;
      await Future<void>.delayed(const Duration(milliseconds: 60));
      expect(controller.sessionById(record.id)!.status, SessionStatus.running);
      expect(locks.holderOf('server:local:127.0.0.1:18090'), record.id);
      await controller.stop(record.id);
      expect(controller.sessionById(record.id)!.status, SessionStatus.stopped);
      expect(locks.holders, isEmpty);
    });

    test('进程提前退出 → failed,不是运行中', () async {
      final record = await controller.start(spec, (ctx) async {
        final managed = await ctx.startProcess(const CommandSpec(executable: 'fake'));
        return SessionLaunch(process: managed, readyCheck: () async => false);
      });
      runner.handles.single.exitWith(1);
      await Future<void>.delayed(const Duration(milliseconds: 80));
      final finished = controller.sessionById(record.id)!;
      expect(finished.status, SessionStatus.failed);
      expect(finished.error.contains('提前退出'), isTrue);
      expect(locks.holders, isEmpty);
    });

    test('同目标重复启动被锁阻止', () async {
      await controller.start(spec, (ctx) async {
        final managed = await ctx.startProcess(const CommandSpec(executable: 'fake'));
        return SessionLaunch(process: managed);
      });
      expect(
        () => controller.start(spec, (ctx) async {
          final managed = await ctx.startProcess(const CommandSpec(executable: 'fake'));
          return SessionLaunch(process: managed);
        }),
        throwsA(isA<LockConflictException>()),
      );
    });

    test('重启后旧活动会话标记未接管,不自动恢复控制', () async {
      final record = await controller.start(spec, (ctx) async {
        final managed = await ctx.startProcess(const CommandSpec(executable: 'fake'));
        return SessionLaunch(process: managed);
      });
      await Future<void>.delayed(const Duration(milliseconds: 40));
      expect(controller.sessionById(record.id)!.status, SessionStatus.running);
      // 模拟应用重启:新控制器只读历史。
      final fresh = SessionController(
        runner: FakeProcessRunner(),
        locks: ResourceLockManager(),
        repository: SessionRepository(tmp.path),
        settings: () => AppSettings(repoRoot: tmp.path),
        dataRoot: tmp.path,
      );
      await fresh.init();
      expect(fresh.history.single.status, SessionStatus.notTakenOver);
      expect(fresh.activeSessions, isEmpty);
    });

    test('degraded 标记与 restart 生成新会话', () async {
      final record = await controller.start(spec, (ctx) async {
        final managed = await ctx.startProcess(const CommandSpec(executable: 'fake'));
        return SessionLaunch(process: managed);
      });
      await Future<void>.delayed(const Duration(milliseconds: 40));
      controller.markDegraded(record.id, 'storage_error: 磁盘不可写');
      expect(controller.sessionById(record.id)!.status, SessionStatus.degraded);
      final next = await controller.restart(record.id);
      expect(next.id, isNot(record.id));
      await Future<void>.delayed(const Duration(milliseconds: 40));
      expect(controller.sessionById(next.id)!.status, SessionStatus.running);
      expect(controller.sessionById(record.id)!.status, SessionStatus.stopped);
    });
  });
}

class _DenyPreflight implements PreflightGate {
  final List<String> missing;
  _DenyPreflight(this.missing);
  @override
  Future<void> requireFor(OperationSpec spec) async {
    throw PreflightFailure(missing);
  }
}