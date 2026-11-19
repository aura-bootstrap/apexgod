import 'dart:convert';
import 'dart:io';

import 'package:http/http.dart' as http;

import '../app_state.dart';
import '../models.dart';
import '../services/log_redactor.dart';
import '../services/process_runner.dart';
import '../services/repo_info.dart';
import '../services/session_controller.dart';
import '../services/task_controller.dart';
import 'catalog.dart';

const String _runtimeKey = 'FENGSHEN_SLICER_RUNTIME';
const List<String> _clearPrefixes = ['FENGSHEN_SLICER_'];

String _billingDir(String repoRoot) => '$repoRoot\\src\\billing_server';

String _deployScript(String repoRoot) =>
    '$repoRoot\\installer\\billing_server\\deploy.ps1';

Map<String, String> _localEnv(AppSettings settings) => {
      _runtimeKey: 'test',
      'CARDKEY_ADDR': settings.localBilling.address,
      if (settings.localBilling.ddbEndpoint.isNotEmpty)
        'FENGSHEN_SLICER_DDB_ENDPOINT_URL': settings.localBilling.ddbEndpoint,
      if (settings.localBilling.ddbTable.isNotEmpty)
        'FENGSHEN_SLICER_DDB_TABLE': settings.localBilling.ddbTable,
    };

typedef _HealthProbe = ({bool ok, String detail});

Future<_HealthProbe> _probeHealth(String address) async {
  final url = 'http://$address/health';
  try {
    final resp =
        await http.get(Uri.parse(url)).timeout(const Duration(seconds: 5));
    final body = resp.body.length > 300
        ? '${resp.body.substring(0, 300)}…'
        : resp.body;
    if (resp.statusCode != 200) {
      return (ok: false, detail: 'HTTP ${resp.statusCode}: $body');
    }
    final decoded = jsonDecode(resp.body);
    if (decoded is! Map<String, Object?> || decoded['ok'] is! bool) {
      return (ok: false, detail: '响应不是预期 JSON 信封: $body');
    }
    if (decoded['ok'] != true) {
      return (ok: false, detail: '信封 ok=false: $body');
    }
    return (ok: true, detail: 'HTTP 200, ok=true');
  } catch (e) {
    return (ok: false, detail: '无法连接 $url: $e');
  }
}

List<String> _awsBase(AppSettings settings) => [
      '--region',
      settings.aws.region,
      '--profile',
      settings.aws.profile,
    ];

CommandSpec _aws(AppSettings settings, List<String> args, String label) =>
    CommandSpec(
      executable: 'aws',
      arguments: [...args, ..._awsBase(settings)],
      workingDirectory: settings.repoRoot,
      label: label,
    );

Map<String, Object?>? _parseGetFunction(List<LogLine> lines) {
  final text =
      lines.where((l) => l.stream == 'out').map((l) => l.text).join('\n');
  final decoded = jsonDecode(text);
  if (decoded is! Map<String, Object?>) return null;
  final config = decoded['Configuration'];
  return config is Map<String, Object?> ? config : null;
}

/// 注册 billing server 本地(test)与线上(prod)任务适配器。
/// [headResolver] 仅供测试注入;生产默认读取真实 git HEAD。
void registerBillingAdapters(
  AppState app, {
  Future<String> Function(String repoRoot)? headResolver,
}) {
  final resolveHead = headResolver ?? gitHead;
  final tasks = app.tasks;

  tasks.registerAdapter('server.local.selfTest', (ctx) async {
    final settings = ctx.settings;
    final cwd = _billingDir(settings.repoRoot);
    ctx.stage('编译自检');
    final command = CommandSpec(
      executable: 'go',
      arguments: [
        'test',
        '-run',
        r'^$',
        './cmd/devlocal',
        './cmd/mktables',
        './cmd/backfillcardindex',
      ],
      workingDirectory: cwd,
      environmentOverrides: {
        _runtimeKey: 'test',
        'CARDKEY_ADDR': settings.localBilling.address,
      },
      label: '本地 billing 编译自检',
    );
    final outcome = await ctx.run(command);
    final verdict = judgeOutcome(outcome);
    return TaskResult(
      success: verdict.success,
      error: verdict.success ? '' : '编译自检失败: ${verdict.reasons.join('; ')}',
      exitCode: outcome.exitCode,
      workingDirectory: cwd,
      arguments: command.arguments,
    );
  });

  tasks.registerAdapter('server.local.init', (ctx) async {
    final settings = ctx.settings;
    final cwd = _billingDir(settings.repoRoot);
    final env = _localEnv(settings);
    ctx.log('初始化目标: ${settings.localBilling.address} '
        '(DDB ${settings.localBilling.ddbEndpoint} / '
        '表 ${settings.localBilling.ddbTable})');
    final steps = <(String, List<String>)>[
      ('建表', ['run', './cmd/mktables']),
      ('授权码索引回填', ['run', './cmd/backfillcardindex', '--apply']),
    ];
    for (final (name, args) in steps) {
      ctx.stage(name);
      final command = CommandSpec(
        executable: 'go',
        arguments: args,
        workingDirectory: cwd,
        environmentOverrides: env,
        label: '本地 billing $name',
      );
      final outcome = await ctx.run(command);
      final verdict = judgeOutcome(outcome);
      if (!verdict.success) {
        return TaskResult(
          success: false,
          error: '初始化失败,本地数据可能已部分变更: '
              '$name ${verdict.reasons.join('; ')}',
          exitCode: outcome.exitCode,
          workingDirectory: cwd,
          arguments: args,
        );
      }
    }
    return TaskResult(
      success: true,
      exitCode: 0,
      workingDirectory: cwd,
      arguments: steps.last.$2,
    );
  });

  tasks.registerAdapter('server.local.health', (ctx) async {
    final address = ctx.settings.localBilling.address;
    ctx.stage('健康检查');
    final probe = await _probeHealth(address);
    ctx.log('GET http://$address/health → ${probe.detail}');
    return TaskResult(
      success: probe.ok,
      error: probe.ok ? '' : '健康检查失败: ${probe.detail}',
    );
  });

  Future<(ProcessOutcome, OutcomeVerdict, CommandSpec)> runProdScript(
    TaskContext ctx,
    List<String> scriptArguments,
    String label,
  ) async {
    final settings = ctx.settings;
    final command = CommandSpec.powershellScript(
      _deployScript(settings.repoRoot),
      scriptArguments: scriptArguments,
      workingDirectory: settings.repoRoot,
      environmentOverrides: const {_runtimeKey: 'prod'},
      clearEnvironmentPrefixes: _clearPrefixes,
      label: label,
    );
    final outcome = await ctx.run(command);
    return (outcome, judgeOutcome(outcome), command);
  }

  List<String> prodTargetArgs(AppSettings settings) => [
        '-Region',
        settings.aws.region,
        '-Profile',
        settings.aws.profile,
        '-StackName',
        settings.aws.stack,
        '-FunctionName',
        settings.aws.function,
      ];

  tasks.registerAdapter('server.prod.buildOnly', (ctx) async {
    ctx.stage('构建部署包');
    final settings = ctx.settings;
    final (outcome, verdict, command) =
        await runProdScript(ctx, ['-BuildOnly', ...prodTargetArgs(settings)],
            'billing 部署包构建(BuildOnly)');
    final zip = File('${_billingDir(settings.repoRoot)}\\dist\\function.zip');
    final missing = [if (!zip.existsSync()) zip.path];
    final judged = verdict.success
        ? judgeOutcome(outcome, missingEvidence: missing)
        : verdict;
    return TaskResult(
      success: judged.success,
      error: judged.success ? '' : '构建失败: ${judged.reasons.join('; ')}',
      exitCode: outcome.exitCode,
      workingDirectory: command.workingDirectory,
      arguments: command.arguments,
      artifacts: [
        if (judged.success)
          ArtifactRef(
            kind: 'zip',
            path: zip.path,
            bytes: zip.lengthSync(),
          ),
      ],
    );
  });

  tasks.registerAdapter('server.prod.previewFirst', (ctx) async {
    ctx.stage('首次部署变更预览');
    final settings = ctx.settings;
    final (outcome, verdict, command) = await runProdScript(
      ctx,
      ['-First', '-PreviewChangeset', ...prodTargetArgs(settings)],
      'billing 首次部署变更预览',
    );
    return TaskResult(
      success: verdict.success,
      error: verdict.success
          ? ''
          : '变更预览失败: ${verdict.reasons.join('; ')}',
      exitCode: outcome.exitCode,
      workingDirectory: command.workingDirectory,
      arguments: command.arguments,
    );
  });

  Future<TaskResult> prodDeploy(TaskContext ctx, {required bool first}) async {
    final settings = ctx.settings;
    final function = settings.aws.function;
    ctx.stage(first ? '首次部署' : '日常代码更新');
    final (outcome, verdict, command) = await runProdScript(
      ctx,
      [if (first) '-First', ...prodTargetArgs(settings)],
      first ? 'billing 首次部署' : 'billing 日常代码更新',
    );
    if (!outcome.started) {
      return TaskResult(
        success: false,
        error: '部署脚本无法启动: ${outcome.startError}',
        workingDirectory: command.workingDirectory,
        arguments: command.arguments,
      );
    }
    if (!verdict.success) {
      return TaskResult(
        success: false,
        error: '部署脚本失败,云端可能已变更,不回滚: ${verdict.reasons.join('; ')}',
        remoteEffect: RemoteEffect.changedOrUnknown,
        exitCode: outcome.exitCode,
        workingDirectory: command.workingDirectory,
        arguments: command.arguments,
      );
    }
    // 脚本已触云;此后任何失败(含取消)都不能声称线上未变更或已回滚。
    try {
      ctx.checkCancelled();
      final head = await resolveHead(settings.repoRoot);
      if (!isHexCommit(head)) {
        return TaskResult(
          success: false,
          error: '云端可能已变更,不回滚: 无法取得合法 40 位 HEAD(实际: $head)',
          remoteEffect: RemoteEffect.changedOrUnknown,
          exitCode: outcome.exitCode,
        );
      }
      final description = 'fengshen-slicer $head deployed '
          '${DateTime.now().toUtc().toIso8601String()} by build-manager';
      ctx.stage('写入函数描述');
      final update = await ctx.run(_aws(
        settings,
        [
          'lambda',
          'update-function-configuration',
          '--function-name',
          function,
          '--description',
          description,
        ],
        '写入 Lambda Description',
      ));
      final updateVerdict = judgeOutcome(update);
      if (!updateVerdict.success) {
        return TaskResult(
          success: false,
          error: '云端可能已变更,不回滚: 描述写入失败 '
              '${updateVerdict.reasons.join('; ')}',
          remoteEffect: RemoteEffect.changedOrUnknown,
          exitCode: update.exitCode,
        );
      }
      ctx.stage('等待更新生效');
      final wait = await ctx.run(_aws(
        settings,
        ['lambda', 'wait', 'function-updated', '--function-name', function],
        '等待 Lambda 更新生效',
      ));
      final waitVerdict = judgeOutcome(wait);
      if (!waitVerdict.success) {
        return TaskResult(
          success: false,
          error: '云端可能已变更,不回滚: 等待更新生效失败 '
              '${waitVerdict.reasons.join('; ')}',
          remoteEffect: RemoteEffect.changedOrUnknown,
          exitCode: wait.exitCode,
        );
      }
      ctx.stage('回读核验');
      final get = await ctx.run(_aws(
        settings,
        [
          'lambda',
          'get-function',
          '--function-name',
          function,
          '--output',
          'json',
        ],
        '回读 Lambda 配置',
      ));
      final getVerdict = judgeOutcome(get);
      if (!getVerdict.success) {
        return TaskResult(
          success: false,
          error: '云端可能已变更,不回滚: 回读失败 ${getVerdict.reasons.join('; ')}',
          remoteEffect: RemoteEffect.changedOrUnknown,
          exitCode: get.exitCode,
        );
      }
      final config = _parseGetFunction(get.lines);
      if (config == null) {
        return TaskResult(
          success: false,
          error: '云端可能已变更,不回滚: get-function 输出缺少 Configuration',
          remoteEffect: RemoteEffect.changedOrUnknown,
          exitCode: get.exitCode,
        );
      }
      final readDescription = config['Description'] is String
          ? config['Description'] as String
          : '';
      final state = config['State'] is String ? config['State'] as String : '';
      final lastUpdateStatus = config['LastUpdateStatus'] is String
          ? config['LastUpdateStatus'] as String
          : '';
      final lastModified = config['LastModified'] is String
          ? config['LastModified'] as String
          : '';
      final codeSize = config['CodeSize'];
      ctx.log('回读: 函数状态=$state 更新状态=$lastUpdateStatus '
          '更新时间=$lastModified 代码体积=$codeSize');
      if (!readDescription.contains(head)) {
        return TaskResult(
          success: false,
          error: '云端可能已变更,不回滚: Description 与本次 HEAD 不一致 '
              '(期望包含 $head,实际: $readDescription)',
          remoteEffect: RemoteEffect.changedOrUnknown,
          exitCode: get.exitCode,
        );
      }
      if ((state.isNotEmpty && state != 'Active') ||
          (lastUpdateStatus.isNotEmpty && lastUpdateStatus != 'Successful')) {
        return TaskResult(
          success: false,
          error: '云端可能已变更,不回滚: 函数未处于可用状态 '
              '(State=$state LastUpdateStatus=$lastUpdateStatus)',
          remoteEffect: RemoteEffect.changedOrUnknown,
          exitCode: get.exitCode,
        );
      }
      ctx.log('部署核验通过: $function 已记录 HEAD $head');
      return TaskResult(
        success: true,
        remoteEffect: RemoteEffect.changedOrUnknown,
        exitCode: 0,
        workingDirectory: command.workingDirectory,
        arguments: command.arguments,
      );
    } on TaskCancelledException {
      return TaskResult(
        success: false,
        error: '任务已取消,云端可能已变更,不回滚',
        remoteEffect: RemoteEffect.changedOrUnknown,
      );
    } catch (e) {
      return TaskResult(
        success: false,
        error: '云端可能已变更,不回滚: $e',
        remoteEffect: RemoteEffect.changedOrUnknown,
      );
    }
  }

  tasks.registerAdapter(
      'server.prod.update', (ctx) => prodDeploy(ctx, first: false));
  tasks.registerAdapter(
      'server.prod.deployFirst', (ctx) => prodDeploy(ctx, first: true));
}

/// 本地 devlocal 长会话启动器;停止由控制器终止拥有的进程树。
SessionStarter localBillingStarter(AppState app) {
  return (SessionContext ctx) async {
    final settings = ctx.settings;
    final cwd = _billingDir(settings.repoRoot);
    final address = settings.localBilling.address;
    final command = CommandSpec(
      executable: 'go',
      arguments: ['run', './cmd/devlocal'],
      workingDirectory: cwd,
      environmentOverrides: _localEnv(settings),
      label: '本地计费服务 devlocal',
    );
    final process = await ctx.startProcess(command);
    return SessionLaunch(
      process: process,
      baseUrl: 'http://$address',
      readyCheck: () async => (await _probeHealth(address)).ok,
    );
  };
}

/// 线上操作确认摘要:环境/Region/Profile/Stack/Function/HEAD/操作名。
String prodDeploySummary(AppState app, OperationSpec spec) {
  final aws = app.settings.aws;
  final head = app.gitInfo?.head ?? '';
  return [
    '环境: prod',
    'Region: ${aws.region}',
    'Profile: ${aws.profile}',
    'Stack: ${aws.stack}',
    'Function: ${aws.function}',
    'HEAD: ${head.isEmpty ? '未知(请先刷新仓库信息)' : head}',
    '操作: ${spec.title}',
  ].join('\n');
}