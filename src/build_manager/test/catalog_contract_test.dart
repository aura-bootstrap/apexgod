import 'package:fengshen_build_manager/app_state.dart';
import 'package:fengshen_build_manager/models.dart';
import 'package:fengshen_build_manager/operations/assets.dart';
import 'package:fengshen_build_manager/operations/billing.dart';
import 'package:fengshen_build_manager/operations/catalog.dart';
import 'package:fengshen_build_manager/operations/client_ops.dart';
import 'package:fengshen_build_manager/operations/model_center.dart';
import 'package:fengshen_build_manager/operations/release.dart';
import 'package:fengshen_build_manager/services/preflight.dart';
import 'package:fengshen_build_manager/services/resource_locks.dart';
import 'package:flutter_test/flutter_test.dart';

import 'helpers/fake_process.dart';

/// 会话/预检驱动的操作:由 SessionController 或 PreflightService 承载,
/// 不注册任务适配器。其余操作必须有适配器,否则按钮永远禁用。
const Set<String> kSessionDrivenOps = {
  'env.preflight',
  'server.local.start',
  'server.local.stop',
  'server.local.restart',
  'client.user.debugStart',
  'client.user.debugStop',
  'client.dev.debugStart',
  'client.dev.debugStop',
  'client.admin.debugStart',
  'client.admin.debugStop',
  'modelCenter.user.start',
  'modelCenter.user.stop',
  'modelCenter.user.restart',
  'modelCenter.dev.start',
  'modelCenter.dev.stop',
  'modelCenter.dev.restart',
};

void main() {
  group('跨功能契约:目录 → 预检/确认/锁/适配器接线', () {
    test('所有必需预检 id 均在预检服务清单内', () {
      for (final spec in kOperationCatalog) {
        for (final check in spec.requiredChecks) {
          expect(kPreflightCheckIds, contains(check),
              reason: '${spec.id} 引用了未知预检项 $check');
        }
      }
    });

    test('五级风险均有操作覆盖,云端写入与破坏性操作必须一次性确认', () {
      for (final risk in RiskLevel.values) {
        expect(kOperationCatalog.any((o) => o.risk == risk), isTrue,
            reason: '缺少 $risk 等级操作');
      }
      for (final spec in kOperationCatalog) {
        if (spec.risk == RiskLevel.cloudWrite) {
          expect(spec.requiresConfirmation, isTrue,
              reason: '${spec.id} 云端写入必须确认');
        }
        if (spec.risk == RiskLevel.readonly) {
          expect(spec.requiresConfirmation, isFalse,
              reason: '${spec.id} 只读操作不应要求确认');
        }
      }
      // 资源清理、终止非本任务进程、正式出包:需求 10.2 的明确确认面。
      for (final id in [
        'assets.install',
        'release.formal',
        'server.local.init',
        'client.user.killRestart',
        'client.dev.killRestart',
        'client.admin.killRestart',
      ]) {
        expect(operationById(id)!.requiresConfirmation, isTrue,
            reason: '$id 必须一次性确认');
      }
    });

    test('非只读操作均声明资源锁,且模板可被典型参数完全解析', () {
      const params = {
        'address': '127.0.0.1:18090',
        'function': 'fengshen-cardkey',
        'root': r'C:\fixture\assets',
        'channel': 'user',
      };
      for (final spec in kOperationCatalog) {
        if (spec.risk == RiskLevel.readonly) continue;
        expect(spec.lockTemplates, isNotEmpty,
            reason: '${spec.id} 缺少资源锁声明');
        for (final key in spec.locksFor(params)) {
          expect(key, isNot(contains('{')),
              reason: '${spec.id} 锁模板未解析: $key');
          expect(key, isNotEmpty);
        }
      }
      expect(operationById('release.formal')!.locksFor({}),
          [ResourceLockManager.repoReleaseKey]);
    });

    test('全量注册后,非会话操作均有任务适配器', () {
      final app = AppState(
        dataRoot: 'unused',
        runner: FakeProcessRunner(),
      );
      registerBillingAdapters(app);
      registerClientOperations(app);
      registerModelCenterAdapters(app);
      registerAssetsAdapters(app);
      registerReleaseAdapters(app);
      for (final spec in kOperationCatalog) {
        if (kSessionDrivenOps.contains(spec.id)) continue;
        expect(app.tasks.hasAdapter(spec.id), isTrue,
            reason: '${spec.id} 未注册执行逻辑');
      }
      // 会话操作不得误注册为短任务,避免与长会话互斥语义混淆。
      for (final id in kSessionDrivenOps) {
        if (id == 'env.preflight') continue;
        expect(app.tasks.hasAdapter(id), isFalse,
            reason: '$id 是会话操作,不应注册任务适配器');
      }
    });

    test('高风险首次部署默认折叠,模型中心不开放管理渠道', () {
      expect(operationById('server.prod.deployFirst')!.collapseByDefault,
          isTrue);
      for (final spec in kOperationCatalog) {
        if (spec.id.startsWith('modelCenter.')) {
          expect(spec.id, isNot(contains('admin')));
        }
      }
    });
  });
}