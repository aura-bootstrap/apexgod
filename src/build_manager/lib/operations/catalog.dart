import '../models.dart';

/// 不可变操作规格。UI 不自行拼命令,所有能力由此目录描述。
class OperationSpec {
  final String id;
  final String title;
  final OperationKind kind;
  final String target;
  final RiskLevel risk;
  final List<String> requiredChecks;

  /// 锁键模板,{param} 由 OperationInput.params 替换。
  final List<String> lockTemplates;
  final bool requiresConfirmation;

  /// 高风险操作默认折叠执行区(如首次部署)。
  final bool collapseByDefault;

  const OperationSpec({
    required this.id,
    required this.title,
    required this.kind,
    required this.target,
    required this.risk,
    this.requiredChecks = const [],
    this.lockTemplates = const [],
    this.requiresConfirmation = false,
    this.collapseByDefault = false,
  });

  List<String> locksFor(Map<String, String> params) => lockTemplates
      .map((t) => t.replaceAllMapped(
            RegExp(r'\{(\w+)\}'),
            (m) => params[m[1]] ?? '',
          ))
      .toList();

  bool get isSessionOperation =>
      id.endsWith('.start') ||
      id.endsWith('.debugStart') ||
      id == 'server.local.start';
}

class OperationInput {
  final Map<String, String> params;
  final bool confirmed;

  const OperationInput({this.params = const {}, this.confirmed = false});
}

const List<String> kBaseChecks = ['repoRoot', 'powershell'];

OperationSpec _clientOp(
  ClientChannel ch,
  String suffix,
  String title,
  OperationKind kind,
  RiskLevel risk, {
  List<String> extraChecks = const [],
  bool confirm = false,
}) =>
    OperationSpec(
      id: 'client.${ch.name}.$suffix',
      title: title,
      kind: kind,
      target: ch.name,
      risk: risk,
      requiredChecks: [...kBaseChecks, 'flutter', 'go', ...extraChecks],
      lockTemplates: ['client:${ch.name}'],
      requiresConfirmation: confirm,
    );

OperationSpec _modelCenterOp(
  String ch,
  String suffix,
  String title,
  OperationKind kind,
  RiskLevel risk, {
  List<String> extraChecks = const [],
  List<String> locks = const ['model-center:{channel}'],
}) =>
    OperationSpec(
      id: 'modelCenter.$ch.$suffix',
      title: title,
      kind: kind,
      target: 'model-center:$ch',
      risk: risk,
      requiredChecks: [...kBaseChecks, ...extraChecks],
      lockTemplates: locks,
    );

/// 全量操作目录。适配器按 id 注册执行逻辑。
final List<OperationSpec> kOperationCatalog = [
  const OperationSpec(
    id: 'env.preflight',
    title: '环境预检',
    kind: OperationKind.preflight,
    target: 'local',
    risk: RiskLevel.readonly,
  ),
  // ---- 服务器本地(test) ----
  OperationSpec(
    id: 'server.local.selfTest',
    title: '本地构建自检',
    kind: OperationKind.build,
    target: 'local',
    risk: RiskLevel.localBuild,
    requiredChecks: [...kBaseChecks, 'go'],
    lockTemplates: const ['server:local:{address}'],
  ),
  OperationSpec(
    id: 'server.local.init',
    title: '初始化/建表与索引回填',
    kind: OperationKind.run,
    target: 'local',
    risk: RiskLevel.localWrite,
    requiredChecks: [...kBaseChecks, 'go'],
    lockTemplates: const ['server:local:{address}'],
    requiresConfirmation: true,
  ),
  OperationSpec(
    id: 'server.local.start',
    title: '启动本地服务器',
    kind: OperationKind.run,
    target: 'local',
    risk: RiskLevel.localBuild,
    requiredChecks: [...kBaseChecks, 'go'],
    lockTemplates: const ['server:local:{address}'],
  ),
  OperationSpec(
    id: 'server.local.stop',
    title: '停止本地服务器',
    kind: OperationKind.process,
    target: 'local',
    risk: RiskLevel.processKill,
    lockTemplates: const ['server:local:{address}'],
  ),
  OperationSpec(
    id: 'server.local.restart',
    title: '重启本地服务器',
    kind: OperationKind.process,
    target: 'local',
    risk: RiskLevel.processKill,
    requiredChecks: [...kBaseChecks, 'go'],
    lockTemplates: const ['server:local:{address}'],
  ),
  const OperationSpec(
    id: 'server.local.health',
    title: '本地健康检查',
    kind: OperationKind.run,
    target: 'local',
    risk: RiskLevel.readonly,
  ),
  // ---- 服务器线上(prod) ----
  OperationSpec(
    id: 'server.prod.buildOnly',
    title: '构建部署包(BuildOnly)',
    kind: OperationKind.build,
    target: 'prod',
    risk: RiskLevel.localBuild,
    requiredChecks: [...kBaseChecks, 'go', 'aws'],
    lockTemplates: const ['server:prod:{function}'],
  ),
  OperationSpec(
    id: 'server.prod.previewFirst',
    title: '首次部署变更预览',
    kind: OperationKind.deploy,
    target: 'prod',
    risk: RiskLevel.readonly,
    requiredChecks: [...kBaseChecks, 'go', 'aws', 'sam'],
    lockTemplates: const ['server:prod:{function}'],
  ),
  OperationSpec(
    id: 'server.prod.update',
    title: '日常代码更新',
    kind: OperationKind.deploy,
    target: 'prod',
    risk: RiskLevel.cloudWrite,
    requiredChecks: [...kBaseChecks, 'go', 'aws'],
    lockTemplates: const ['server:prod:{function}'],
    requiresConfirmation: true,
  ),
  OperationSpec(
    id: 'server.prod.deployFirst',
    title: '首次部署',
    kind: OperationKind.deploy,
    target: 'prod',
    risk: RiskLevel.cloudWrite,
    requiredChecks: [...kBaseChecks, 'go', 'aws', 'sam'],
    lockTemplates: const ['server:prod:{function}'],
    requiresConfirmation: true,
    collapseByDefault: true,
  ),
  // ---- 三客户端 ----
  for (final ch in ClientChannel.values) ...[
    _clientOp(ch, 'debugStart', '启动调试会话', OperationKind.run,
        RiskLevel.localBuild),
    _clientOp(ch, 'hotReload', '热重载', OperationKind.process,
        RiskLevel.localBuild),
    _clientOp(ch, 'hotRestart', '热重启', OperationKind.process,
        RiskLevel.localBuild),
    _clientOp(ch, 'debugStop', '停止调试会话', OperationKind.process,
        RiskLevel.processKill),
    _clientOp(ch, 'killRestart', '杀进程后重新启动', OperationKind.process,
        RiskLevel.processKill,
        confirm: true),
    _clientOp(ch, 'releaseBuild', 'Release 仅构建', OperationKind.build,
        RiskLevel.localBuild),
    _clientOp(ch, 'releaseBuildRun', 'Release 构建后运行', OperationKind.build,
        RiskLevel.localBuild),
    _clientOp(ch, 'installer', 'Inno 安装包构建', OperationKind.build,
        RiskLevel.localBuild,
        extraChecks: ['inno']),
  ],
  // ---- model-center(仅 user/dev) ----
  for (final ch in kModelCenterChannels) ...[
    _modelCenterOp(ch, 'build', '构建 model-center', OperationKind.build,
        RiskLevel.localBuild,
        extraChecks: ['go', 'modelCenterSource', 'nativeComponentsRoot'],
        locks: ['model-center-source', 'model-center:$ch']),
    _modelCenterOp(ch, 'start', '启动 model-center', OperationKind.run,
        RiskLevel.localBuild),
    _modelCenterOp(ch, 'stop', '停止 model-center', OperationKind.process,
        RiskLevel.processKill),
    _modelCenterOp(ch, 'restart', '重启 model-center', OperationKind.process,
        RiskLevel.processKill),
  ],
  // ---- assets ----
  const OperationSpec(
    id: 'assets.preview',
    title: '资源影响预览',
    kind: OperationKind.assets,
    target: 'local',
    risk: RiskLevel.readonly,
    requiredChecks: ['repoRoot'],
  ),
  OperationSpec(
    id: 'assets.install',
    title: '资源安装',
    kind: OperationKind.assets,
    target: 'local',
    risk: RiskLevel.localWrite,
    requiredChecks: [...kBaseChecks, 'assetsSource'],
    lockTemplates: const ['assets:{root}'],
    requiresConfirmation: true,
  ),
  // ---- 正式发布 ----
  OperationSpec(
    id: 'release.formal',
    title: '正式 V3 发布',
    kind: OperationKind.release,
    target: 'repo',
    risk: RiskLevel.localWrite,
    requiredChecks: [...kBaseChecks, 'git', 'go', 'flutter', 'inno'],
    lockTemplates: const ['repo:release'],
    requiresConfirmation: true,
  ),
];

final Map<String, OperationSpec> kOperationById = {
  for (final op in kOperationCatalog) op.id: op,
};

OperationSpec? operationById(String id) => kOperationById[id];