import 'dart:convert';
import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:fengshen_dev_client/modes/ai/models.dart' as ai;

/// 字段表镜像守护:admin 保留完整字幕参数，dev/user 只展示共同九叶。
/// 平衡括号解析双端 Dart 声明(options 跨行不漏),固化子集不变量与分组归属。
const _adminOnlySubtitleFields = <String>{
  'subtitle.detection.band_start',
  'subtitle.detection.scene_threshold',
  'subtitle.detection.close_gap',
  'subtitle.detection.edge_pad',
  'subtitle.detection.motion',
  'subtitle.detection.alpha',
  'subtitle.detection.grain',
  'subtitle.style.max_lines',
  'subtitle.style.bottom_margin',
  'subtitle.style.outline',
  'subtitle.style.shadow',
  'subtitle.output.write_srt',
  'subtitle.output.write_ass',
  'subtitle.output.burn_in',
  'subtitle.output.verify',
  'subtitle.output.crf',
};

const _sharedSubtitleFields = <String>{
  'subtitle.processing.mode',
  'subtitle.detection.inpaint_mode',
  'subtitle.detection.ocr_model',
  'subtitle.text.conversion',
  'subtitle.text.rewrite',
  'subtitle.style.override_font',
  'subtitle.style.font_file',
  'subtitle.style.auto_fit_font_size',
  'subtitle.style.font_size',
};

void main() {
  final adminSrc = _readRepoFile('../admin_client/lib/config_def.dart');
  final devSrc = _readRepoFile('lib/modes/traditional/models.dart');

  test('admin/dev 非字幕键同构，字幕高级叶仅由 admin 维护', () {
    final admin = _parseAllFields(adminSrc);
    final dev = _parseAllFields(devSrc);
    expect(admin.containsKey('master.assembly.target_duration_sec'), isTrue,
        reason: '解析器须读到 admin 字段表');
    expect(dev.containsKey('versions_per_process'), isTrue,
        reason: '解析器须读到 dev runFields');
    expect(admin.keys.toSet().difference(dev.keys.toSet()),
        _adminOnlySubtitleFields,
        reason: '仅完整字幕高级叶允许 admin 独管');
    expect(dev.keys.toSet().difference(admin.keys.toSet()), {
      'versions_per_process',
    }, reason: 'dev 额外键仅允许任务全局字段');
  });

  test('共享键控件、选项、标签与字段参数逐字一致', () {
    final admin = _parseAllFields(adminSrc);
    final dev = _parseAllFields(devSrc);
    for (final entry in admin.entries) {
      final key = entry.key;
      if (_adminOnlySubtitleFields.contains(key)) continue;
      final a = entry.value;
      final d = dev[key]!;
      expect(d.kind, a.kind, reason: '$key kind 漂移');
      expect(d.options, a.options, reason: '$key options 漂移');
      expect(d.label, a.label, reason: '$key label 漂移');
      expect(d.namedArgs, a.namedArgs, reason: '$key 字段参数漂移');
    }
  });

  test('dev/user 片头片尾与预植字体控件同 admin', () {
    final admin = _parseAllFields(adminSrc);
    final user = _parseAllFields(
        _readRepoFile('../user_client/lib/modes/traditional/models.dart'));
    for (final pair in const [
      ('master.bookends.intro_path', 'master.bookends.intro_path'),
      ('master.bookends.outro_path', 'master.bookends.outro_path'),
      ('overlay.title.font_file', 'overlay.title.font_file'),
      ('overlay.scrolling_text.font_file', 'overlay.scrolling_text.font_file'),
    ]) {
      final adminKey = pair.$1;
      final userKey = pair.$2;
      final adminField = admin[adminKey];
      final userField = user[userKey];
      expect(userField?.kind, adminField?.kind, reason: '$userKey user kind 漂移');
      expect(userField?.options, adminField?.options,
          reason: '$userKey user options 漂移');
      expect(userField?.label, adminField?.label,
          reason: '$userKey user label 漂移');
      expect(userField?.namedArgs, adminField?.namedArgs,
          reason: '$userKey user 字段参数漂移');
    }
  });

  test('共享页面副标题与分组说明一致,不含客户端拓扑文案', () {
    final admin = _parseConfigPages(adminSrc);
    final dev = _parseConfigPages(devSrc);
    for (final entry in admin.entries) {
      final key = entry.key;
      if (key.startsWith('subtitle.')) continue;
      expect(dev[key]?.pageSubtitle, entry.value.pageSubtitle,
          reason: '$key 页面副标题漂移');
      expect(dev[key]?.groupCaption, entry.value.groupCaption,
          reason: '$key 分组说明漂移');
    }
    for (final banned in const ['各机上报', '所有客户端共用', '全网统一', '用户机']) {
      expect(adminSrc.contains(banned), isFalse, reason: 'admin 残留 $banned');
      expect(devSrc.contains(banned), isFalse, reason: 'dev 残留 $banned');
    }
  });

  test('共享键页面与分组归属一致,GPU 色彩流水线独立成组', () {
    final admin = _parseConfigPages(adminSrc);
    final dev = _parseConfigPages(devSrc);
    for (final entry in admin.entries) {
      final key = entry.key;
      if (_adminOnlySubtitleFields.contains(key)) continue;
      expect(dev[key]?.page, entry.value.page, reason: '$key 页面漂移');
      expect(dev[key]?.group, entry.value.group, reason: '$key 分组漂移');
    }
    expect(dev['encoding.gpu_color_pipeline.enabled']?.group, 'GPU 色彩流水线');
    expect(dev['encoding.gpu_color_pipeline.enabled']?.field.label,
        'GPU 色彩流水线');
  });

  test('剪辑十九叶在 admin/dev/billing 同落 master 且最新无 clip', () {
    const keys = [
      'master.cropping.mode',
      'master.cropping.window_duration_sec',
      'master.cropping.max_head_trim_sec',
      'master.cropping.shuffle_segment_count',
      'master.cropping.micro_segment_count',
      'master.shot_alignment.shuffle_align_shot',
      'master.shot_alignment.scene_threshold',
      'master.bad_frame_avoidance.avoid_bad_frames',
      'master.bad_frame_avoidance.black_min_dur',
      'master.bad_frame_avoidance.black_pix_th',
      'master.bad_frame_avoidance.freeze_min_dur',
      'master.bad_frame_avoidance.seg_black_budget',
      'master.bookends.intro_enabled',
      'master.bookends.intro_path',
      'master.bookends.outro_enabled',
      'master.bookends.outro_path',
      'master.transition.probability',
      'master.transition.kind',
      'master.transition.frames',
    ];
    final billing = jsonDecode(File(
            '../billing_server/internal/core/params_defaults.json')
        .readAsStringSync()) as Map<String, dynamic>;
    expect(billing.containsKey('clip'), isFalse);
    final fields = {
      'admin': _parseAllFields(adminSrc).keys.toSet(),
      'dev': _parseAllFields(devSrc).keys.toSet(),
    };
    for (final entry in fields.entries) {
      for (final key in keys) {
        expect(entry.value.contains(key), isTrue,
            reason: '${entry.key} 缺 $key');
        expect(
            entry.value.contains(key.replaceFirst('master.', 'clip.')), isFalse,
            reason: '${entry.key} 仍定义旧 $key');
      }
    }
    for (final key in keys) {
      expect(_hasJsonPath(billing, key), isTrue, reason: 'billing 默认表缺 $key');
    }
  });

  test('高光 38 分析键与 2 媒体键(含 23 流式扩展键)同 admin,编辑面全覆盖', () {
    final src = _readRepoFile('../admin_client/lib/highlight_params.dart');
    final adminDefaults = _parseNumMap(src, 'highlightAnalysisDefaults');
    final adminExtended = _parseStringList(src, 'highlightExtendedConfigKeys');
    final adminExport = _parseNumMap(src, 'highlightExportDefaults');
    expect(adminDefaults, hasLength(38));
    expect(adminExtended, hasLength(23));
    expect(adminExtended.toSet().difference(adminDefaults.keys.toSet()), isEmpty,
        reason: '扩展键必须都在分析默认表内');

    final devDefaults = <String, Object>{
      ...ai.highlightQualityDefaults,
      ...ai.highlightWindowDefaults,
      ...ai.highlightStreamDefaults,
      ...ai.highlightLocalAudioDefaults,
    };
    for (final key in const [
      'candidate_min_sec',
      'candidate_target_sec',
      'candidate_max_sec',
    ]) {
      devDefaults.remove(key);
    }
    expect(devDefaults.keys.toSet(), adminDefaults.keys.toSet(),
        reason: 'dev 分析键集漂移');
    for (final key in adminDefaults.keys) {
      expect(devDefaults[key], adminDefaults[key], reason: '$key 默认值漂移');
    }
    expect(ai.highlightExtendedConfigKeys, adminExtended);
    expect(ai.highlightExportDefaults, adminExport);
    expect(ai.highlightMediaDefaults, {
      'subtitle_enabled': true,
      'scene_threshold': 0.3,
    });
    expect(ai.highlightGroupOf['subtitle_enabled'], 'media');
    expect(ai.highlightGroupOf['scene_threshold'], 'media');
    expect(ai.highlightGroupFields['media'], 'media');
    expect(src.contains("'subtitle_enabled': true"), isTrue);
    expect(src.contains("'scene_threshold': 0.3"), isTrue);

    final section = _readRepoFile(
        'lib/modes/ai/widgets/highlight_config_section.dart');
    for (final key in [...adminDefaults.keys, ...ai.highlightMediaDefaults.keys]) {
      expect(section.contains("'$key'"), isTrue, reason: '编辑面缺 $key');
    }
    expect(section.contains("'master.shot_alignment.scene_threshold'"), isFalse);
    final export = _readRepoFile(
        'lib/modes/ai/widgets/highlight_export_section.dart');
    expect(export.contains("_exportValue('min')"), isTrue);
    expect(export.contains("_exportValue('max')"), isTrue);
  });

  test('dev/user 共享 widget 与 diff 段逐字节一致', () {
    const shared = [
      'theme.dart',
      'widgets/top_toast.dart',
      'widgets/slider_thumb.dart',
      'modes/traditional/widgets/param_field.dart',
      'modes/traditional/widgets/color_swatch.dart',
      'modes/traditional/widgets/episode_picker_dialog.dart',
      'modes/traditional/widgets/scan_dialog.dart',
      'modes/traditional/diff.dart',
      'modes/traditional/highlight_export_models.dart',
      'modes/ai/diff.dart',
    ];
    for (final rel in shared) {
      final devBytes = File('lib/$rel').readAsBytesSync();
      final userBytes =
          File('../user_client/lib/$rel').readAsBytesSync();
      expect(devBytes, userBytes, reason: '$rel 共用段漂移(须 cp 同步)');
    }
  });

  test('字幕字体缺失明确失败，标题字体共享回退语义不变', () {
    final dev = _readRepoFile('lib/modes/traditional/widgets/font_file_field.dart');
    final user = _readRepoFile('../user_client/lib/modes/traditional/widgets/font_file_field.dart');
    expect(dev, isNot(user), reason: '字幕缺失语义只允许本阶段 dev 扩展');
    expect(dev.contains("widget.def.key == 'subtitle.style.font_file'"), isTrue);
    expect(dev.contains('字幕任务会明确失败'), isTrue);
    expect(dev.contains('渲染时将回退内置默认字体'), isTrue);
    expect(user.contains('渲染时将回退内置默认字体'), isTrue);
    expect(user.contains('subtitle.style.font_file'), isFalse);
  });

  test('生成策略六键 dev 侧覆盖', () {
    final devCard =
        _readRepoFile('lib/modes/ai/widgets/generation_config_sections.dart');
    for (final key in const [
      'resolutions',
      'resolution_credits',
      'duration_seconds',
      'allowed_ratios',
      'allowed_output_resolutions',
      'default_output_resolution',
    ]) {
      expect(
        devCard.contains("'$key'") || devCard.contains("'$key."),
        isTrue,
        reason: 'dev 策略面缺 $key',
      );
    }
    expect(devCard.contains('subtitle'), isFalse,
        reason: 'AI 正脸生成配置不得出现字幕字段');
    final aiWizard =
        _readRepoFile('lib/modes/ai/widgets/task_wizard_dialog.dart');
    expect(aiWizard.contains('subtitle'), isFalse,
        reason: 'AI 正脸生成向导不得出现字幕字段');
  });

  test('向导 center 字段与创建 wire 键 dev↔user 同构', () {
    const wireKeys = [
      'model_execution',
      'export_duration_sec',
      'export_policy_ref',
    ];
    const dartParams = [
      'taskMode',
      'modelExecution',
      'exportDurationSec',
      'exportPolicyRef',
    ];
    final devClient = _readRepoFile('lib/modes/traditional/engine_client.dart');
    final userClient = _readRepoFile(
        '../user_client/lib/modes/traditional/engine_client.dart');
    final dev = _parseCreateTask(devClient);
    final user = _parseCreateTask(userClient);
    expect(user.params.difference(dev.params), isEmpty,
        reason: 'user createTask 参数必须保留在 dev');
    expect(dev.params.difference(user.params), isEmpty,
        reason: 'dev/user createTask 参数必须同构');
    expect(dev.params, containsAll(dartParams));
    expect(dev.params, isNot(contains('subtitle')));
    expect(user.params, isNot(contains('subtitle')));
    expect(dev.bodyMap, isNot(contains("'subtitle'")));
    expect(user.bodyMap, isNot(contains("'subtitle'")));
    expect(dev.bodyMap, isNot(contains('detection')));
    expect(dev.bodyMap, isNot(contains('output')));
    expect(dev.modeField, user.modeField, reason: 'taskCreateModeField 漂移');
    for (final key in [...wireKeys, 'task_mode']) {
      final haystack = '${dev.bodyMap}${dev.modeField}';
      expect(haystack.contains("'$key'"), isTrue, reason: 'dev 创建面缺 $key');
      expect('${user.bodyMap}${user.modeField}'.contains("'$key'"), isTrue,
          reason: 'user 创建面缺 $key');
    }

    final devWizard =
        _readRepoFile('lib/modes/traditional/widgets/task_wizard_dialog.dart');
    final userWizard = _readRepoFile(
        '../user_client/lib/modes/traditional/widgets/task_wizard_dialog.dart');
    final devFields = _wizardResultFields(devWizard);
    final userFields = _wizardResultFields(userWizard);
    expect(userFields.difference(devFields), isEmpty,
        reason: 'user TaskWizardResult 字段必须保留在 dev');
    expect(devFields.difference(userFields), isEmpty,
        reason: 'dev/user TaskWizardResult 字段必须同构');
    expect(devFields, hasLength(12));
    expect(userFields, hasLength(12));
    expect(devFields, isNot(contains('subtitle')));
    expect(userFields, isNot(contains('subtitle')));
    expect(devFields, containsAll(dartParams));
    for (final needle in const [
      'st.client.highlightExportPolicy()',
      '_policy!.policyRef',
      'HighlightExportPolicyChangedException',
    ]) {
      expect(devWizard.contains(needle), isTrue, reason: 'dev 向导缺 $needle');
      expect(userWizard.contains(needle), isTrue, reason: 'user 向导缺 $needle');
    }
  });

  test('dev/user 字幕配置页逐字段逐分组一致且仅含九叶', () {
    final dev = _parseAllFields(devSrc);
    final userSrc = _readRepoFile('../user_client/lib/modes/traditional/models.dart');
    final user = _parseAllFields(userSrc);
    Set<String> subtitleKeys(Map<String, _ParsedField> fields) => fields.keys
        .where((key) => key.startsWith('subtitle.'))
        .toSet();
    expect(subtitleKeys(dev), _sharedSubtitleFields);
    expect(subtitleKeys(user), _sharedSubtitleFields);
    final devPages = _parseConfigPages(devSrc);
    final userPages = _parseConfigPages(userSrc);
    expect(devPages['subtitle']?.pageSubtitle,
        userPages['subtitle']?.pageSubtitle);
    expect(devPages['subtitle']?.groupCaption,
        userPages['subtitle']?.groupCaption);
    expect(_subtitleDisabledRule(devSrc), _subtitleDisabledRule(userSrc),
        reason: 'dev/user 字幕置灰逻辑漂移');
    for (final key in _sharedSubtitleFields) {
      final devField = dev[key];
      final userField = user[key];
      expect(devField, isNotNull, reason: 'dev 配置区缺 $key');
      expect(userField, isNotNull, reason: 'user 配置区缺 $key');
      expect(userField?.kind, devField?.kind, reason: '$key kind 漂移');
      expect(userField?.options, devField?.options, reason: '$key options 漂移');
      expect(userField?.label, devField?.label, reason: '$key label 漂移');
      expect(userField?.namedArgs, devField?.namedArgs,
          reason: '$key 字段参数漂移');
      expect(devPages[key]?.group, userPages[key]?.group,
          reason: '$key 分组漂移');
    }
  });

  test('导出策略模型键集与 Go 契约逐字一致,dev/user 共用段同源', () {
    final goPolicy = _readRepoFile('../engine/highlight/domain/export_policy.go');
    final goFrozen =
        _readRepoFile('../engine/highlight/domain/center_execution.go');
    final model =
        _readRepoFile('lib/modes/traditional/highlight_export_models.dart');

    expect(_dartJsonKeys(model, 'HighlightExportPolicy'),
        _goJsonTags(goPolicy, 'ExportPolicy'),
        reason: 'ExportPolicy 键集漂移');
    expect(_dartJsonKeys(model, 'HighlightExportPolicyRef'),
        _goJsonTags(goPolicy, 'ExportPolicyRef'),
        reason: 'ExportPolicyRef 键集漂移');
    expect(_dartNestedKeys(model), _goJsonTags(goPolicy, 'ExportDurationSeconds'),
        reason: 'export_duration_seconds 子键漂移');
    for (final key in _goJsonTags(goFrozen, 'FrozenExport')) {
      expect(model.contains("'$key'"), isTrue, reason: '冻结导出面缺 $key');
    }
    // schema/范围门禁是契约的一部分,不得只比键名。
    expect(model.contains("if (_integer(j['schema'], 'schema') != 1)"), isTrue);
    expect(model.contains('min < 3 || min > def || def > max || max > 900'), isTrue);
    expect(model.contains("j['kind'] != 'highlight_export'"), isTrue);
    expect(model.contains(r"RegExp(r'^[0-9a-f]{64}$')"), isTrue);
    expect(model.contains('seconds < 3 || seconds > 900'), isTrue);

    final userModel = _readRepoFile(
        '../user_client/lib/modes/traditional/highlight_export_models.dart');
    expect(model, userModel, reason: '导出策略模型共用段漂移(须 cp 同步)');
    expect(model.contains('void validateHighlightCreateRoute('), isTrue);
  });

  test('配置 base_version 乐观锁路径 dev↔admin 双端覆盖', () {
    final devClient = _readRepoFile('lib/modes/traditional/engine_client.dart');
    final devState = _readRepoFile('lib/modes/traditional/app_state.dart');
    final adminApi = _readRepoFile('../admin_client/lib/api.dart');
    final goApi = _readRepoFile('../engine/internal/devapp/v2_api.go');

    // dev:查询参数通道(配置 PUT);admin:请求体通道(参数库)。两条通道
    // 语义同构——基线不一致即拒写并回传当前态,不得静默覆盖。
    expect(devClient.contains('Future<int?> putConfig(Map<String, dynamic> cfg, {int? baseVersion})'),
        isTrue, reason: 'dev putConfig 缺 baseVersion 形参');
    expect(devClient.contains("'/api/config?base_version=\$baseVersion'"), isTrue,
        reason: 'dev 配置 PUT 缺 base_version 查询参数');
    expect(devClient.contains('ConfigVersionConflictException'), isTrue);
    expect(devState.contains('putConfig(config, baseVersion: configBaseVersion)'),
        isTrue, reason: 'dev 保存路径未带基线版本');
    expect(devState.contains('on ConfigVersionConflictException catch (e)'), isTrue,
        reason: 'dev 缺冲突接管分支');
    expect(devState.contains('configBaseVersion = e.currentVersion'), isTrue,
        reason: 'dev 冲突后未刷新基线');
    expect(adminApi.contains("{'payload': payload, 'base_version': baseVersion}"),
        isTrue, reason: 'admin 参数库 PUT 缺 base_version');
    expect(goApi.contains('r.URL.Query().Get("base_version")'), isTrue,
        reason: 'Go 配置 API 未消费 base_version');

    // 配置 IO 语义与管理版同口径(粘贴 JSON 合并显示 / 表单整包存)须有回归。
    final semantics = _readRepoFile('test/config_io_admin_semantics_test.dart');
    for (final needle in const ['base_version', 'configBaseVersion']) {
      expect(semantics.contains(needle) || devState.contains(needle), isTrue,
          reason: '配置 IO 语义回归缺 $needle 覆盖');
    }
  });
}

/// createTask 的命名参数名集合、请求体 map 字面量与 task_mode 助手原文。
({Set<String> params, String bodyMap, String modeField}) _parseCreateTask(
    String src) {
  const signature = 'Future<TaskInfo> createTask({';
  final start = src.indexOf(signature);
  if (start < 0) throw StateError('未找到 createTask');
  final paramsEnd = _matchBracket(src, start + signature.length - 1);
  final params = _splitArgs(src.substring(start + signature.length, paramsEnd))
      .map((p) => p.split('=').first.trim().split(' ').last)
      .toSet();
  const bodyMarker = 'final body = <String, dynamic>{';
  final bodyStart = src.indexOf(bodyMarker, paramsEnd);
  if (bodyStart < 0) throw StateError('未找到 createTask 请求体');
  final bodyOpen = bodyStart + bodyMarker.length - 1;
  final bodyMap = src.substring(bodyOpen, _matchBracket(src, bodyOpen) + 1);
  const modeMarker = 'Map<String, dynamic> taskCreateModeField(';
  final modeStart = src.indexOf(modeMarker);
  if (modeStart < 0) throw StateError('未找到 taskCreateModeField');
  final modeOpen = src.indexOf('{', modeStart);
  final modeField = src.substring(modeStart, _matchBracket(src, modeOpen) + 1);
  return (params: params, bodyMap: bodyMap, modeField: modeField);
}

/// TaskWizardResult 的字段名集合(顺序无关)。
Set<String> _wizardResultFields(String src) {
  const marker = 'class TaskWizardResult {';
  final start = src.indexOf(marker);
  if (start < 0) throw StateError('未找到 TaskWizardResult');
  final open = start + marker.length - 1;
  final body = src.substring(open, _matchBracket(src, open));
  return RegExp(r'final\s+[\w<>?,\s]+?\s(\w+);')
      .allMatches(body)
      .map((m) => m.group(1)!)
      .toSet();
}

/// 取 Dart 类 toJson 返回的键名集合(与 Go json tag 对齐)。
Set<String> _dartJsonKeys(String src, String className) {
  final start = src.indexOf('class $className ');
  if (start < 0) throw StateError('未找到 $className');
  final end = src.indexOf('\nclass ', start + 1);
  final body = src.substring(start, end < 0 ? src.length : end);
  final toJson = body.indexOf('toJson()');
  if (toJson < 0) throw StateError('$className 缺 toJson');
  final open = body.indexOf('{', toJson);
  final inner = body.substring(open + 1, _matchBracket(body, open));
  // 只取顶层键:嵌套子对象的键由 _dartNestedKeys 单独比对。
  return _splitArgs(inner)
      .map((p) => _unquote(p.substring(0, p.indexOf(':')).trim()))
      .toSet();
}

/// export_duration_seconds 的子键(min/max/default)。
Set<String> _dartNestedKeys(String src) {
  final marker = "'export_duration_seconds': {";
  final start = src.indexOf(marker);
  if (start < 0) throw StateError('未找到 export_duration_seconds 子对象');
  final open = start + marker.length - 1;
  return _stringLiterals(src.substring(open, _matchBracket(src, open) + 1))
      .toSet();
}

/// 取 Go 结构体的 json tag 名集合。
Set<String> _goJsonTags(String src, String typeName) {
  final marker = RegExp('type $typeName struct \\{');
  final start = marker.firstMatch(src);
  if (start == null) throw StateError('未找到 Go 类型 $typeName');
  final open = src.indexOf('{', start.start);
  final body = src.substring(open, _matchBracket(src, open));
  return RegExp(r'json:"(\w+)"')
      .allMatches(body)
      .map((m) => m.group(1)!)
      .toSet();
}

bool _hasJsonPath(Object? root, String path) {
  Object? current = root;
  for (final segment in path.split('.')) {
    if (current is! Map<String, dynamic> || !current.containsKey(segment)) {
      return false;
    }
    current = current[segment];
  }
  return true;
}

String _subtitleDisabledRule(String src) {
  const marker = "if (key.startsWith('subtitle.')) {";
  final start = src.indexOf(marker);
  if (start < 0) throw StateError('未找到字幕置灰规则');
  final open = start + marker.length - 1;
  return src.substring(start, _matchBracket(src, open) + 1);
}

/// flutter test 工作目录为包根(src/dev_client),相对路径直达仓库内文件。
String _readRepoFile(String relative) {
  final file = File(relative);
  if (!file.existsSync()) {
    throw StateError('镜像源文件不可读: ${file.absolute.path}');
  }
  return file.readAsStringSync();
}

class _ParsedField {
  final String key;
  final String label;
  final String kind;
  final List<String> options;
  final Map<String, String> namedArgs;
  const _ParsedField(
      this.key, this.label, this.kind, this.options, this.namedArgs);
}

class _FieldLocation {
  final String page;
  final String pageSubtitle;
  final String group;
  final String groupCaption;
  final _ParsedField field;
  const _FieldLocation(this.page, this.pageSubtitle, this.group,
      this.groupCaption, this.field);
}

/// 全文 FieldDef 调用(含 runFields);构造器声明(this. 开头)被跳过。
Map<String, _ParsedField> _parseAllFields(String src) {
  final out = <String, _ParsedField>{};
  for (final args in _callArgsList(src, 'FieldDef')) {
    final field = _parseField(args);
    out[field.key] = field;
  }
  return out;
}

/// ConfigPage → FieldGroup → FieldDef 三层结构,记录页面与分组归属。
Map<String, _FieldLocation> _parseConfigPages(String src) {
  final out = <String, _FieldLocation>{};
  for (final pageArgs in _callArgsList(src, 'ConfigPage')) {
    final pageParts = _splitArgs(pageArgs);
    final page = _unquote(pageParts[0]);
    final pageSubtitle = _unquote(pageParts[2]);
    for (final groupArgs in _callArgsList(pageArgs, 'FieldGroup')) {
      final groupParts = _splitArgs(groupArgs);
      final group = _unquote(groupParts[0]);
      final groupCaption = _unquote(groupParts[1]);
      for (final fieldArgs in _callArgsList(groupArgs, 'FieldDef')) {
        final field = _parseField(fieldArgs);
        out[field.key] = _FieldLocation(
            page, pageSubtitle, group, groupCaption, field);
      }
    }
  }
  return out;
}

_ParsedField _parseField(String args) {
  final parts = _splitArgs(args);
  final key = _unquote(parts[0]);
  final label = _unquote(parts[1]);
  final kind = RegExp(r'FieldKind\.(\w+)').firstMatch(parts[2])!.group(1)!;
  var options = <String>[];
  final namedArgs = <String, String>{};
  for (final part in parts.skip(3)) {
    final named = RegExp(r'^(\w+)\s*:').firstMatch(part);
    if (named == null) continue;
    final value = part.substring(named.end).trim();
    namedArgs[named.group(1)!] = value
        .replaceAll(RegExp(r'\s+'), '')
        .replaceAll(',]', ']')
        .replaceAll(',)', ')')
        .replaceAll(',}', '}');
    if (named.group(1) != 'options') continue;
    if (value.startsWith('[')) {
      final end = _matchBracket(value, 0);
      options = _stringLiterals(value.substring(1, end));
    }
  }
  return _ParsedField(key, label, kind, options, namedArgs);
}

/// 收集 name( 调用的实参文本;跳过字符串/注释与 this. 构造器声明,嵌套调用可续扫。
List<String> _callArgsList(String src, String name) {
  final out = <String>[];
  var i = 0;
  while (i < src.length) {
    final c = src.codeUnitAt(i);
    if (c == 0x2F && i + 1 < src.length) {
      final next = src.codeUnitAt(i + 1);
      if (next == 0x2F) {
        while (i < src.length && src[i] != '\n') {
          i++;
        }
        continue;
      }
      if (next == 0x2A) {
        i += 2;
        while (i + 1 < src.length && !(src[i] == '*' && src[i + 1] == '/')) {
          i++;
        }
        i += 2;
        continue;
      }
    }
    if (c == 0x27 || c == 0x22) {
      i = _skipString(src, i);
      continue;
    }
    if (_identChar(c)) {
      var j = i;
      while (j < src.length && _identChar(src.codeUnitAt(j))) {
        j++;
      }
      if (src.substring(i, j) == name && j < src.length && src[j] == '(') {
        final end = _matchBracket(src, j);
        final args = src.substring(j + 1, end);
        if (!args.trimLeft().startsWith('this.')) out.add(args);
        i = j + 1;
        continue;
      }
      i = j;
      continue;
    }
    i++;
  }
  return out;
}

/// 顶层逗号切分实参;字符串/注释内的逗号与嵌套括号内的逗号不计。
List<String> _splitArgs(String args) {
  final parts = <String>[];
  var depth = 0;
  var start = 0;
  var i = 0;
  while (i < args.length) {
    final c = args[i];
    if (c == '/' && i + 1 < args.length && args[i + 1] == '/') {
      while (i < args.length && args[i] != '\n') {
        i++;
      }
      continue;
    }
    if (c == '/' && i + 1 < args.length && args[i + 1] == '*') {
      i += 2;
      while (i + 1 < args.length && !(args[i] == '*' && args[i + 1] == '/')) {
        i++;
      }
      i += 2;
      continue;
    }
    if (c == "'" || c == '"') {
      i = _skipString(args, i);
      continue;
    }
    if (c == '(' || c == '[' || c == '{') depth++;
    if (c == ')' || c == ']' || c == '}') depth--;
    if (c == ',' && depth == 0) {
      parts.add(args.substring(start, i));
      start = i + 1;
    }
    i++;
  }
  parts.add(args.substring(start));
  return parts
      .map((p) => p.trim())
      .where((p) => p.isNotEmpty)
      .toList();
}

/// 从 open 处的括号配平到闭括号,返回闭括号下标;跳过字符串与注释。
int _matchBracket(String src, int open) {
  final closer = switch (src[open]) { '(' => ')', '[' => ']', '{' => '}', _ => throw StateError('不是括号: ${src[open]}') };
  var depth = 0;
  var i = open;
  while (i < src.length) {
    final c = src[i];
    if (c == '/' && i + 1 < src.length && src[i + 1] == '/') {
      while (i < src.length && src[i] != '\n') {
        i++;
      }
      continue;
    }
    if (c == '/' && i + 1 < src.length && src[i + 1] == '*') {
      i += 2;
      while (i + 1 < src.length && !(src[i] == '*' && src[i + 1] == '/')) {
        i++;
      }
      i += 2;
      continue;
    }
    if (c == "'" || c == '"') {
      i = _skipString(src, i);
      continue;
    }
    if (c == src[open]) depth++;
    if (c == closer) {
      depth--;
      if (depth == 0) return i;
    }
    i++;
  }
  throw StateError('括号不配平: $open');
}

/// 跳过字符串字面量(含三引号与转义),返回闭引号后一下标。
int _skipString(String src, int start) {
  final quote = src[start];
  final triple = src.startsWith(quote * 3, start);
  var i = start + (triple ? 3 : 1);
  while (i < src.length) {
    if (src[i] == r'\') {
      i += 2;
      continue;
    }
    if (triple) {
      if (src.startsWith(quote * 3, i)) return i + 3;
      i++;
      continue;
    }
    if (src[i] == quote) return i + 1;
    i++;
  }
  throw StateError('字符串不闭合: $start');
}

String _unquote(String literal) {
  final t = literal.trim();
  final quote = t[0];
  final triple = t.startsWith(quote * 3);
  final body = t.substring(triple ? 3 : 1, t.length - (triple ? 3 : 1));
  final out = StringBuffer();
  for (var i = 0; i < body.length; i++) {
    if (body[i] == r'\' && i + 1 < body.length) {
      final next = body[i + 1];
      out.write(switch (next) {
        'n' => '\n',
        't' => '\t',
        'r' => '\r',
        _ => next,
      });
      i++;
      continue;
    }
    out.write(body[i]);
  }
  return out.toString();
}

/// 提取片段内全部字符串字面量(展开引用如 ...bundledFontFiles 自然忽略)。
List<String> _stringLiterals(String src) {
  final out = <String>[];
  var i = 0;
  while (i < src.length) {
    final c = src[i];
    if (c == '/' && i + 1 < src.length && src[i + 1] == '/') {
      while (i < src.length && src[i] != '\n') {
        i++;
      }
      continue;
    }
    if (c == "'" || c == '"') {
      final end = _skipString(src, i);
      out.add(_unquote(src.substring(i, end)));
      i = end;
      continue;
    }
    i++;
  }
  return out;
}

List<String> _parseStringList(String src, String name) {
  final marker = RegExp('const $name = <String>\\[').firstMatch(src);
  if (marker == null) throw StateError('未找到 $name');
  final end = _matchBracket(src, marker.end - 1);
  return _stringLiterals(src.substring(marker.end, end));
}

Map<String, num> _parseNumMap(String src, String name) {
  final marker = RegExp('const $name = <String, Object>\\{').firstMatch(src);
  if (marker == null) throw StateError('未找到 $name');
  final end = _matchBracket(src, marker.end - 1);
  final out = <String, num>{};
  for (final part in _splitArgs(src.substring(marker.end, end))) {
    final colon = part.indexOf(':');
    out[_unquote(part.substring(0, colon))] =
        num.parse(part.substring(colon + 1).trim());
  }
  return out;
}

bool _identChar(int c) =>
    (c >= 0x30 && c <= 0x39) ||
    (c >= 0x41 && c <= 0x5A) ||
    (c >= 0x61 && c <= 0x7A) ||
    c == 0x5F ||
    c == 0x24;