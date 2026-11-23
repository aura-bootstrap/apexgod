import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_build_manager/models.dart';
import 'package:fengshen_build_manager/operations/catalog.dart';
import 'package:fengshen_build_manager/services/preflight.dart';
import 'package:fengshen_build_manager/services/task_controller.dart';

const _repoMarkers = [
  'installer',
  'src/user_client',
  'src/dev_client',
  'src/admin_client',
  'src/billing_server',
];

const _scripts = [
  'installer/make_all.ps1',
  'installer/billing_server/deploy.ps1',
  'installer/components/build_engine.ps1',
  'installer/components/build_ui.ps1',
  'installer/components/build_model_center.ps1',
  'installer/setup_assets_root.ps1',
];

String _join(String root, String relative) =>
    '$root${Platform.pathSeparator}${relative.replaceAll('/', Platform.pathSeparator)}';

void main() {
  late Directory tempDir;

  setUp(() {
    tempDir = Directory.systemTemp.createTempSync('bm_preflight_');
  });

  tearDown(() {
    if (tempDir.existsSync()) tempDir.deleteSync(recursive: true);
  });

  Directory makeRepo() {
    final repo = Directory(_join(tempDir.path, 'repo'))
      ..createSync(recursive: true);
    for (final marker in _repoMarkers) {
      Directory(_join(repo.path, marker)).createSync(recursive: true);
    }
    for (final script in _scripts) {
      File(_join(repo.path, script)).createSync(recursive: true);
    }
    return repo;
  }

  test('并发探测工具并按完成顺序乱序回流', () async {
    final repo = makeRepo();
    final started = <String>[];
    final completers = <String, Completer<ToolProbeResult>>{};
    final service = DefaultPreflightService(
      probe: (tool) {
        started.add(tool);
        final completer = Completer<ToolProbeResult>();
        completers[tool] = completer;
        return completer.future;
      },
      innoPathOverride: () => _join(tempDir.path, 'missing-iscc.exe'),
    );

    final events = <CheckResult>[];
    final done = Completer<void>();
    final sub = service
        .checkAll(AppSettings(repoRoot: repo.path))
        .listen(events.add, onDone: done.complete);

    await Future<void>.delayed(Duration.zero);
    expect(
      started.toSet(),
      {'powershell', 'git', 'go', 'flutter', 'python', 'aws', 'sam'},
      reason: '全部工具探测必须在任何一项完成前并发启动',
    );
    expect(events.take(13).every((e) => e.status == CheckStatus.running), isTrue);
    expect(events.take(13).map((e) => e.id).toSet(), kPreflightCheckIds.toSet());

    completers['sam']!.complete(const ToolProbeResult(
        found: true, location: r'C:\tools\sam.exe', version: '1.0'));
    await Future<void>.delayed(Duration.zero);
    completers['git']!
        .complete(const ToolProbeResult(found: true, location: r'C:\tools\git.exe'));
    await Future<void>.delayed(Duration.zero);
    for (final tool in ['powershell', 'go', 'flutter', 'python', 'aws']) {
      completers[tool]!.complete(const ToolProbeResult(found: true));
    }
    await done.future;
    await sub.cancel();

    final finals =
        events.where((e) => e.status != CheckStatus.running).toList();
    expect(finals.length, 13);
    final samIndex = finals.indexWhere((e) => e.id == 'sam');
    final gitIndex = finals.indexWhere((e) => e.id == 'git');
    expect(samIndex, lessThan(gitIndex), reason: '完成顺序决定回流顺序');
    expect(service.latest.length, 13);
    expect(service.latest.firstWhere((e) => e.id == 'sam').status,
        CheckStatus.ok);
    expect(service.latest.firstWhere((e) => e.id == 'sam').location,
        r'C:\tools\sam.exe');
  });

  test('必需项缺失为失败,可选项缺失为降级', () async {
    final repo = makeRepo();
    final service = DefaultPreflightService(
      probe: (_) async => ToolProbeResult.missing,
      innoPathOverride: () => _join(tempDir.path, 'missing-iscc.exe'),
    );
    await service
        .checkAll(AppSettings(
          repoRoot: repo.path,
          nativeComponentsRoot: _join(tempDir.path, 'missing-native'),
        ))
        .drain<void>();
    final byId = {for (final r in service.latest) r.id: r};
    for (final id in ['powershell', 'git', 'go', 'flutter']) {
      expect(byId[id]!.status, CheckStatus.failed, reason: id);
      expect(byId[id]!.optional, isFalse, reason: id);
    }
    for (final id in [
      'python',
      'aws',
      'sam',
      'inno',
      'modelCenterSource',
      'assetsSource',
      'nativeComponentsRoot',
    ]) {
      expect(byId[id]!.status, CheckStatus.degraded, reason: id);
      expect(byId[id]!.optional, isTrue, reason: id);
    }
    expect(byId['repoRoot']!.status, CheckStatus.ok);
    expect(byId['scripts']!.status, CheckStatus.ok);
  });

  test('仓库根目录无效时 repoRoot 与 scripts 失败', () async {
    final service = DefaultPreflightService(
      probe: (_) async => const ToolProbeResult(found: true),
    );
    await service.checkAll(const AppSettings()).drain<void>();
    final byId = {for (final r in service.latest) r.id: r};
    expect(byId['repoRoot']!.status, CheckStatus.failed);
    expect(byId['scripts']!.status, CheckStatus.failed);
  });

  test('requireFor 仅校验操作必需检查项', () async {
    final repo = makeRepo();
    final service = DefaultPreflightService(
      probe: (tool) async => tool == 'powershell'
          ? const ToolProbeResult(found: true)
          : ToolProbeResult.missing,
    );
    await service.checkAll(AppSettings(repoRoot: repo.path)).drain<void>();

    await service.requireFor(operationById('env.preflight')!);
    await service.requireFor(operationById('assets.preview')!);
    await expectLater(
      service.requireFor(operationById('server.local.selfTest')!),
      throwsA(isA<PreflightFailure>().having(
          (e) => e.missingChecks, 'missingChecks', contains('go'))),
    );
  });

  test('latest 为空时 requireFor 自动执行预检', () async {
    final repo = makeRepo();
    final settings = AppSettings(repoRoot: repo.path);
    final service = DefaultPreflightService(
      probe: (tool) async => tool == 'sam'
          ? ToolProbeResult.missing
          : const ToolProbeResult(found: true),
      settingsSource: () => settings,
    );
    expect(service.latest, isEmpty);
    await expectLater(
      service.requireFor(operationById('server.prod.previewFirst')!),
      throwsA(isA<PreflightFailure>()
          .having((e) => e.missingChecks, 'missingChecks', ['sam'])),
    );
    expect(service.latest.length, 13);
    await service.requireFor(operationById('server.local.start')!);
  });

  test('requiredFor 由操作目录填充', () async {
    final service = DefaultPreflightService(
      probe: (_) async => const ToolProbeResult(found: true),
    );
    await service.checkAll(const AppSettings()).drain<void>();
    final byId = {for (final r in service.latest) r.id: r};
    expect(byId['sam']!.requiredFor,
        ['server.prod.previewFirst', 'server.prod.deployFirst']);
    expect(
      byId['inno']!.requiredFor,
      containsAll([
        'client.user.installer',
        'client.dev.installer',
        'client.admin.installer',
        'release.formal',
      ]),
    );
    expect(byId['repoRoot']!.requiredFor, contains('assets.preview'));
    expect(
      byId['modelCenterSource']!.requiredFor,
      containsAll(['modelCenter.user.build', 'modelCenter.dev.build']),
    );
    expect(byId['python']!.requiredFor, isEmpty);
  });

  test('modelCenterSource 与 assetsSource 按仓内布局核对关键内容', () async {
    final repo = makeRepo();
    final centerSource = Directory(_join(repo.path, 'src/model_center'))
      ..createSync(recursive: true);
    final assets = Directory(_join(tempDir.path, 'assets'))
      ..createSync(recursive: true);
    final settings = AppSettings(
      repoRoot: repo.path,
      assetsSource: assets.path,
    );
    final service = DefaultPreflightService(
      probe: (_) async => const ToolProbeResult(found: true),
    );

    await service.checkAll(settings).drain<void>();
    var byId = {for (final r in service.latest) r.id: r};
    expect(byId['modelCenterSource']!.status, CheckStatus.degraded);
    expect(byId['modelCenterSource']!.detail, contains('build.ps1'));
    expect(byId['modelCenterSource']!.location, centerSource.path);
    expect(byId['assetsSource']!.status, CheckStatus.degraded);

    File(_join(centerSource.path, 'external/model-center/build.ps1'))
        .createSync(recursive: true);
    for (final category in kAssetCategories) {
      Directory(_join(assets.path, kAssetCategoryRelativePaths[category]!))
          .createSync(recursive: true);
    }
    await service.checkAll(settings).drain<void>();
    byId = {for (final r in service.latest) r.id: r};
    expect(byId['modelCenterSource']!.status, CheckStatus.ok);
    expect(byId['assetsSource']!.status, CheckStatus.ok);
  });

  test('nativeComponentsRoot 按仓库锁定清单核对组件目录', () async {
    final repo = makeRepo();
    final lockFile = File(
        _join(repo.path, 'installer/components/model_center_native_lock.json'));
    lockFile.writeAsStringSync(jsonEncode({
      'schema': 1,
      'components': [
        {'id': 'whisper-batch', 'version': 'v1', 'files': []},
      ],
    }));
    final nativeRoot = Directory(_join(tempDir.path, 'native'))
      ..createSync(recursive: true);
    final settings = AppSettings(
      repoRoot: repo.path,
      nativeComponentsRoot: nativeRoot.path,
    );
    final service = DefaultPreflightService(
      probe: (_) async => const ToolProbeResult(found: true),
    );

    await service.checkAll(settings).drain<void>();
    var byId = {for (final r in service.latest) r.id: r};
    expect(byId['nativeComponentsRoot']!.status, CheckStatus.degraded);
    expect(byId['nativeComponentsRoot']!.detail, contains('whisper-batch'));

    Directory(_join(nativeRoot.path, 'whisper-batch/v1'))
        .createSync(recursive: true);
    await service.checkAll(settings).drain<void>();
    byId = {for (final r in service.latest) r.id: r};
    expect(byId['nativeComponentsRoot']!.status, CheckStatus.degraded);

    final manifest = File(_join(nativeRoot.path, 'whisper-batch/manifest.json'));
    manifest.createSync(recursive: true);
    manifest.writeAsStringSync('{}');
    await service.checkAll(settings).drain<void>();
    byId = {for (final r in service.latest) r.id: r};
    expect(byId['nativeComponentsRoot']!.status, CheckStatus.ok);
  });

  test('inno 指定路径存在时通过', () async {
    final iscc = File(_join(tempDir.path, 'ISCC.exe'))..createSync();
    final service = DefaultPreflightService(
      probe: (_) async => ToolProbeResult.missing,
      innoPathOverride: () => iscc.path,
    );
    await service.checkAll(const AppSettings()).drain<void>();
    final inno = service.latest.firstWhere((r) => r.id == 'inno');
    expect(inno.status, CheckStatus.ok);
    expect(inno.location, iscc.path);
  });
}