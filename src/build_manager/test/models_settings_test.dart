import 'dart:convert';
import 'dart:io';

import 'package:fengshen_build_manager/models.dart';
import 'package:fengshen_build_manager/settings.dart';
import 'package:flutter_test/flutter_test.dart';

void main() {
  group('模型 JSON 往返', () {
    test('AppSettings 往返保留未知字段并丢弃废弃中心设置', () {
      final settings = AppSettings(
        repoRoot: r'W:\repo 中文\项目',
        aws: const AwsSettings(profile: 'prod', region: 'ap-east-1'),
        extras: {'futureField': 42},
      );
      final decoded = AppSettings.fromJson({
        ...settings.toJson(),
        'centerRepo': r'W:\legacy\model-center',
        'centerCommit': 'legacy-commit',
      });
      expect(decoded.repoRoot, settings.repoRoot);
      expect(decoded.aws.profile, 'prod');
      expect(decoded.extras['futureField'], 42);
      expect(decoded.extras, isNot(contains('centerRepo')));
      expect(decoded.extras, isNot(contains('centerCommit')));
      final output = jsonDecode(jsonEncode(decoded.toJson()));
      expect(output, isNot(contains('centerRepo')));
      expect(output, isNot(contains('centerCommit')));
      expect(output['futureField'], 42);
      final manualExtras = const AppSettings(extras: {
        'centerRepo': 'legacy',
        'centerCommit': 'legacy',
      }).toJson();
      expect(manualExtras, isNot(contains('centerRepo')));
      expect(manualExtras, isNot(contains('centerCommit')));
    });

    test('TaskRecord 往返保留状态/产物/remoteEffect/未知字段', () {
      final record = TaskRecord(
        id: 'task-1',
        operationId: 'server.prod.update',
        target: 'prod',
        status: TaskStatus.failed,
        risk: RiskLevel.cloudWrite,
        createdAt: DateTime.utc(2026, 11, 19, 8),
        exitCode: 1,
        remoteEffect: RemoteEffect.changedOrUnknown,
        artifacts: const [
          ArtifactRef(kind: 'zip', path: r'W:\out\a.zip', sha256: 'ab'),
        ],
        extras: {'x': 'y'},
      );
      final decoded =
          TaskRecord.fromJson(jsonDecode(jsonEncode(record.toJson())));
      expect(decoded.status, TaskStatus.failed);
      expect(decoded.risk, RiskLevel.cloudWrite);
      expect(decoded.remoteEffect, RemoteEffect.changedOrUnknown);
      expect(decoded.artifacts.single.path, r'W:\out\a.zip');
      expect(decoded.extras['x'], 'y');
      expect(decoded.createdAt, record.createdAt);
    });

    test('SessionRecord 往返保留 Flutter/服务器字段', () {
      final record = SessionRecord(
        id: 'sess-1',
        kind: SessionKind.flutterDebug,
        target: 'dev',
        rootPid: 123,
        startedAt: DateTime.utc(2026, 11, 19),
        appId: 'app-1',
        pidFile: r'W:\tmp\pid',
        baseUrl: 'http://127.0.0.1:18090',
        stateDir: r'W:\state',
      );
      final decoded =
          SessionRecord.fromJson(jsonDecode(jsonEncode(record.toJson())));
      expect(decoded.kind, SessionKind.flutterDebug);
      expect(decoded.rootPid, 123);
      expect(decoded.appId, 'app-1');
      expect(decoded.baseUrl, record.baseUrl);
      expect(decoded.stateDir, record.stateDir);
    });

    test('未知枚举值安全回落', () {
      final decoded = TaskRecord.fromJson({
        'id': 't',
        'operationId': 'op',
        'target': 'x',
        'status': 'bogus',
        'createdAt': '2026-11-19T00:00:00Z',
      });
      expect(decoded.status, TaskStatus.failed);
    });
  });

  group('校验', () {
    test('端口与地址解析', () {
      expect(isValidPort(18090), isTrue);
      expect(isValidPort(0), isFalse);
      expect(isValidPort(70000), isFalse);
      expect(parseAddress('127.0.0.1:18090')?.port, 18090);
      expect(parseAddress('127.0.0.1'), isNull);
      expect(parseAddress('127.0.0.1:abc'), isNull);
      expect(parseAddress(':18090'), isNull);
    });

    test('commit 必须 40 位 hex', () {
      expect(isHexCommit('a' * 40), isTrue);
      expect(isHexCommit('A' * 40), isTrue);
      expect(isHexCommit('a' * 39), isFalse);
      expect(isHexCommit('g' * 40), isFalse);
    });

    test('channel 集合只允许三端,model-center 只允许 user/dev', () {
      expect(ClientChannel.values.map((e) => e.name),
          containsAll(['user', 'dev', 'admin']));
      expect(kModelCenterChannels, {'user', 'dev'});
      expect(kAssetCategories.length, 5);
    });

    test('AppSettings.validate 字段级报错且忽略旧 commit 设置', () {
      final bad = AppSettings.fromJson({
        'centerCommit': 'short',
        'localBilling': const LocalBillingSettings(address: 'no-port').toJson(),
      });
      final issues = bad.validate();
      expect(issues.any((i) => i.contains('仓库根')), isTrue);
      expect(issues.any((i) => i.contains('40 位 hex')), isFalse);
      expect(issues.any((i) => i.contains('监听地址')), isTrue);
    });
  });

  group('秘密防线', () {
    test('AWS 设置只有非敏感字段', () {
      const aws = AwsSettings();
      expect(aws.toJson().keys,
          containsAll(['profile', 'region', 'stack', 'function']));
      expect(
        aws.toJson().keys.any((k) =>
            k.toLowerCase().contains('secret') ||
            k.toLowerCase().contains('accesskey') ||
            k.toLowerCase().contains('password')),
        isFalse,
      );
    });
  });

  group('FileSettingsStore', () {
    late Directory tmp;

    setUp(() {
      tmp = Directory.systemTemp.createTempSync('bm_settings_');
    });

    tearDown(() {
      try {
        tmp.deleteSync(recursive: true);
      } catch (_) {}
    });

    test('保存/加载往返,中文与空格路径保持', () async {
      final store = FileSettingsStore(tmp.path);
      final value = AppSettings(
        repoRoot: '${tmp.path}\\仓库 根',
        assetsRoot: '${tmp.path}\\资源 根',
      );
      await store.save(value);
      final loaded = await store.load();
      expect(loaded.repoRoot, value.repoRoot);
      expect(loaded.assetsRoot, value.assetsRoot);
    });

    test('损坏设置先备份再回落默认值', () async {
      final store = FileSettingsStore(tmp.path);
      File(store.settingsPath).writeAsStringSync('{损坏的 JSON');
      final result = await store.loadWithDiagnostics();
      expect(result.warning, isNotNull);
      expect(result.corruptBackupPath, isNotNull);
      expect(File(result.corruptBackupPath!).existsSync(), isTrue);
      expect(result.settings.schema, 1);
    });

    test('数据根环境变量覆盖', () {
      final root = resolveDataRoot(
          environment: {'FENGSHEN_BUILD_MANAGER_DATA_DIR': r'W:\custom 根'});
      expect(root, r'W:\custom 根');
      final fallback = resolveDataRoot(environment: {'USERPROFILE': r'C:\u'});
      expect(fallback, r'C:\u\.fengshen\slicer\build_manager');
    });

    test('仓库根自动定位识别五个标记,支持中文空格路径', () {
      final repo = Directory('${tmp.path}\\仓库 根')
        ..createSync(recursive: true);
      for (final marker in kRepoMarkers) {
        Directory('${repo.path}\\$marker').createSync(recursive: true);
      }
      final nested = Directory('${repo.path}\\src\\dev_client\\lib')
        ..createSync(recursive: true);
      expect(detectRepoRoot(nested.path), repo.path);
      expect(looksLikeRepoRoot(repo.path), isTrue);
      expect(looksLikeRepoRoot(tmp.path), isFalse);
    });
  });
}