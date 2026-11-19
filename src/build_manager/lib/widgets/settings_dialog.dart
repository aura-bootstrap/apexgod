import 'package:flutter/material.dart';

import '../app_state.dart';
import '../models.dart';
import '../services/resource_locks.dart';
import '../settings.dart';
import '../theme.dart';

Future<void> showSettingsDialog(BuildContext context, AppState app) {
  return showDialog<void>(
    context: context,
    builder: (_) => _SettingsDialog(app: app),
  );
}

class _SettingsDialog extends StatefulWidget {
  final AppState app;
  const _SettingsDialog({required this.app});

  @override
  State<_SettingsDialog> createState() => _SettingsDialogState();
}

class _SettingsDialogState extends State<_SettingsDialog> {
  late final TextEditingController _repoRoot;
  late final TextEditingController _centerRepo;
  late final TextEditingController _centerCommit;
  late final TextEditingController _assetsSource;
  late final TextEditingController _assetsRoot;
  late final TextEditingController _nativeComponentsRoot;
  late final TextEditingController _address;
  late final TextEditingController _ddbEndpoint;
  late final TextEditingController _ddbTable;
  late final TextEditingController _awsProfile;
  late final TextEditingController _awsRegion;
  late final TextEditingController _awsStack;
  late final TextEditingController _awsFunction;

  List<String> _errors = const [];
  bool _saving = false;

  @override
  void initState() {
    super.initState();
    final s = widget.app.settings;
    _repoRoot = TextEditingController(text: s.repoRoot);
    _centerRepo = TextEditingController(text: s.centerRepo);
    _centerCommit = TextEditingController(text: s.centerCommit);
    _assetsSource = TextEditingController(text: s.assetsSource);
    _assetsRoot = TextEditingController(text: s.assetsRoot);
    _nativeComponentsRoot = TextEditingController(text: s.nativeComponentsRoot);
    _address = TextEditingController(text: s.localBilling.address);
    _ddbEndpoint = TextEditingController(text: s.localBilling.ddbEndpoint);
    _ddbTable = TextEditingController(text: s.localBilling.ddbTable);
    _awsProfile = TextEditingController(text: s.aws.profile);
    _awsRegion = TextEditingController(text: s.aws.region);
    _awsStack = TextEditingController(text: s.aws.stack);
    _awsFunction = TextEditingController(text: s.aws.function);
  }

  @override
  void dispose() {
    for (final c in [
      _repoRoot,
      _centerRepo,
      _centerCommit,
      _assetsSource,
      _assetsRoot,
      _nativeComponentsRoot,
      _address,
      _ddbEndpoint,
      _ddbTable,
      _awsProfile,
      _awsRegion,
      _awsStack,
      _awsFunction,
    ]) {
      c.dispose();
    }
    super.dispose();
  }

  AppSettings _candidate() {
    final s = widget.app.settings;
    return s.copyWith(
      repoRoot: _repoRoot.text.trim(),
      centerRepo: _centerRepo.text.trim(),
      centerCommit: _centerCommit.text.trim(),
      assetsSource: _assetsSource.text.trim(),
      assetsRoot: _assetsRoot.text.trim(),
      nativeComponentsRoot: _nativeComponentsRoot.text.trim(),
      localBilling: LocalBillingSettings(
        address: _address.text.trim(),
        ddbEndpoint: _ddbEndpoint.text.trim(),
        ddbTable: _ddbTable.text.trim(),
        extras: s.localBilling.extras,
      ),
      aws: AwsSettings(
        profile: _awsProfile.text.trim(),
        region: _awsRegion.text.trim(),
        stack: _awsStack.text.trim(),
        function: _awsFunction.text.trim(),
        extras: s.aws.extras,
      ),
    );
  }

  Future<void> _save() async {
    final candidate = _candidate();
    final errors = <String>{
      if (!looksLikeRepoRoot(candidate.repoRoot))
        '仓库根目录无效: ${candidate.repoRoot.isEmpty ? '(空)' : candidate.repoRoot}'
            '(需包含 installer 与三客户端、billing_server 源码目录)',
      if (parseAddress(candidate.localBilling.address) == null)
        '监听地址无效: ${candidate.localBilling.address}(应为 host:port)',
      ...candidate.validate(),
    }.toList();
    if (errors.isNotEmpty) {
      setState(() => _errors = errors);
      return;
    }
    setState(() {
      _errors = const [];
      _saving = true;
    });
    await widget.app.updateSettings(candidate);
    if (!mounted) return;
    Navigator.pop(context);
  }

  Widget _field(String label, TextEditingController controller,
      {String? hint, String? helper}) {
    return Padding(
      padding: const EdgeInsets.only(bottom: 10),
      child: TextField(
        controller: controller,
        decoration: InputDecoration(
            labelText: label, hintText: hint, helperText: helper),
        style: const TextStyle(fontSize: 13),
      ),
    );
  }

  Widget _groupTitle(String text) {
    final t = context.tokens;
    return Padding(
      padding: const EdgeInsets.only(top: 6, bottom: 8),
      child: Text(
        text,
        style: TextStyle(
          fontSize: 12.5,
          fontWeight: FontWeight.w700,
          color: t.primaryInk,
        ),
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return ListenableBuilder(
      listenable: widget.app,
      builder: (context, _) {
        final releaseHolder =
            widget.app.locks.holderOf(ResourceLockManager.repoReleaseKey);
        final locked = releaseHolder != null;
        final warning = widget.app.settingsWarning;
        return AlertDialog(
          title: const Text(
            '设置',
            style: TextStyle(fontSize: 16, fontWeight: FontWeight.w700),
          ),
          content: SizedBox(
            width: 560,
            child: SingleChildScrollView(
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                mainAxisSize: MainAxisSize.min,
                children: [
                  if (warning != null)
                    Container(
                      width: double.infinity,
                      margin: const EdgeInsets.only(bottom: 10),
                      padding: const EdgeInsets.all(10),
                      decoration: BoxDecoration(
                        color: t.warnSoft,
                        borderRadius: BorderRadius.circular(AppConst.radiusCtrl),
                      ),
                      child: Text(
                        warning,
                        style: TextStyle(fontSize: 12, color: t.warn),
                      ),
                    ),
                  if (locked)
                    Container(
                      width: double.infinity,
                      margin: const EdgeInsets.only(bottom: 10),
                      padding: const EdgeInsets.all(10),
                      decoration: BoxDecoration(
                        color: t.dangerSoft,
                        borderRadius: BorderRadius.circular(AppConst.radiusCtrl),
                      ),
                      child: Text(
                        '正式发版进行中,禁止修改设置(持有者: $releaseHolder)',
                        style: TextStyle(fontSize: 12, color: t.danger),
                      ),
                    ),
                  if (_errors.isNotEmpty)
                    Container(
                      width: double.infinity,
                      margin: const EdgeInsets.only(bottom: 10),
                      padding: const EdgeInsets.all(10),
                      decoration: BoxDecoration(
                        color: t.dangerSoft,
                        borderRadius: BorderRadius.circular(AppConst.radiusCtrl),
                      ),
                      child: Column(
                        crossAxisAlignment: CrossAxisAlignment.start,
                        children: [
                          for (final error in _errors)
                            Padding(
                              padding: const EdgeInsets.only(bottom: 4),
                              child: Text(
                                error,
                                style: TextStyle(fontSize: 12, color: t.danger),
                              ),
                            ),
                        ],
                      ),
                    ),
                  _groupTitle('路径'),
                  _field('仓库根目录', _repoRoot),
                  _field('model-center 仓库', _centerRepo),
                  _field('model-center Commit', _centerCommit,
                      hint: '40 位 hex,可留空'),
                  _field('assets 源目录', _assetsSource),
                  _field('assets 安装根目录', _assetsRoot,
                      helper: '留空从 assets_manifest.json 读取'),
                  _field('原生组件目录', _nativeComponentsRoot,
                      helper: '留空从 assets_manifest.json 推导'),
                  _groupTitle('本地服务器'),
                  _field('监听地址', _address, hint: 'host:port'),
                  _field('DDB 端点', _ddbEndpoint),
                  _field('DDB 表名', _ddbTable),
                  _groupTitle('AWS'),
                  _field('AWS Profile', _awsProfile),
                  _field('AWS Region', _awsRegion),
                  _field('AWS Stack', _awsStack),
                  _field('Lambda Function', _awsFunction),
                  Text(
                    '仅保存非敏感配置;不保存任何密钥或密码。',
                    style: TextStyle(fontSize: 11.5, color: t.faint),
                  ),
                ],
              ),
            ),
          ),
          actions: [
            TextButton(
              onPressed: () => Navigator.pop(context),
              child: const Text('取消'),
            ),
            FilledButton(
              onPressed: locked || _saving ? null : _save,
              child: const Text('保存'),
            ),
          ],
        );
      },
    );
  }
}