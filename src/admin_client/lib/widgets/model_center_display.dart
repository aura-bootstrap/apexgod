import 'package:flutter/material.dart';

import '../theme.dart';

Map<String, dynamic> centerMap(Object? value) => value is Map ? value.cast<String, dynamic>() : {};
List<Map<String, dynamic>> centerRows(Object? value) => value is List
    ? value.whereType<Map>().map((e) => e.cast<String, dynamic>()).toList() : [];

String centerBytes(Object? value) {
  final bytes = BigInt.tryParse('$value');
  if (bytes == null || bytes.isNegative) return '未知 / 未测量';
  final gib = BigInt.from(1073741824);
  final unit = bytes >= gib ? gib : BigInt.from(1048576);
  final scaled = (bytes * BigInt.from(100) + unit ~/ BigInt.two) ~/ unit;
  return '${scaled ~/ BigInt.from(100)}.${(scaled % BigInt.from(100)).toString().padLeft(2, '0')} ${bytes >= gib ? 'GiB' : 'MiB'}';
}

String centerMetric(Object? value) {
  final metric = centerMap(value);
  return '${centerBytes(metric['bytes'])}${metric['bytes'] != null && metric['complete'] != true ? ' · 部分结果' : ''}';
}

String centerLabel(Object? value) => _labels['$value'] ?? (value == null || value == '' ? '未知' : '$value');
const _labels = <String, String>{
  'not_scanned': '尚未扫描', 'not_checked': '未检查', 'not_tested': '未验证', 'unknown': '未知',
  'missing': '未发现', 'found': '已发现文件', 'inaccessible': '不可访问', 'unavailable': '不可访问',
  'empty': '空文件', 'incomplete': '不完整', 'partial': '部分完成', 'complete': '组成齐全',
  'not_applicable': '不适用', 'development_venv': '开发 venv（非交付组件）',
  'registered_identity_unconfirmed': '已登记、身份未确认', 'unconfirmed': '身份未确认',
  'recognized_by_rule': '规则识别（非认证）', 'running': '进行中', 'cancelling': '正在取消',
  'completed': '已完成', 'cancelled': '已取消（未完成）', 'failed': '失败',
  'passed': '已通过（仅入口测试）', 'stale': '已过期', 'fingerprint_computed': '已计算指纹（非认证）',
  'pending_build': '待构建 / 未交付', 'matched': '与清单匹配（非官方认证）', 'mismatch': '不匹配',
  'not_declared': '未声明', 'declared_not_tested': '已声明、未执行验证',
  'missing_required_declaration': '缺少必需协议声明', 'invalid_manifest': '清单无效',
  'dependency_missing': '依赖缺失', 'dependency_cycle': '依赖循环',
  'satisfied': '依赖文件已发现（未验证兼容）', 'not_required': '无独立依赖', 'none': '无',
  'scan': '受限扫描', 'verify': '文件 SHA-256', 'verify-component': '组件清单校验',
  'go': 'Go 二进制', 'native': '原生二进制', 'pyinstaller-onedir': '冻结打包（携带 Python 运行时）',
  'id': '标识', 'name': '名称', 'family': '模型家族', 'category': '类别', 'purpose': '用途',
  'invocation': '调用链', 'runtime': '运行环境', 'optional': '可选能力', 'description': '说明',
  'dependencies': '模型依赖', 'components': '预期组成', 'allowed_extensions': '允许类型',
  'recognition_rules': '识别规则', 'consumer': '消费者', 'identity_note': '身份边界',
  'discovery_status': '文件发现', 'identity_status': '身份', 'composition_status': '组成',
  'dependency_status': '依赖', 'verification_status': '摘要校验', 'inference': '推理验证',
  'size': '逻辑大小', 'file_count': '文件数', 'groups': '组成组', 'bytes': '精确字节',
  'counted_files': '计入文件对象', 'identity_quality': '身份统计质量', 'file_identity': '文件身份',
  'path': '路径', 'aliases': '别名 / 共享路径', 'modified': '修改时间', 'identity': '文件身份',
  'scope_id': '范围标识', 'link_kind': '链接类型', 'evidence': '发现证据', 'group': '组成组',
  'duplicate_candidate': '重复候选（非删除依据）', 'hash': '文件摘要', 'content_equal': '盘点内内容组',
  'file_id': '文件标识', 'status': '状态', 'sha256': 'SHA-256', 'checked_at': '检查时间', 'message': '说明',
  'component_id': '组件', 'version': '版本', 'packaging': '交付方式', 'platform': '平台',
  'files_state': '文件状态', 'integrity': '按清单完整性', 'startup_test': '入口启动测试',
  'protocol_evidence': '协议证据', 'diagnostics': '诊断', 'manifest': '只读交付清单',
  'manifest_sha256': '清单 SHA-256', 'startup_report': '入口测试报告', 'schema': '协议版本',
  'os': '操作系统', 'arch': '架构', 'entry_type': '入口类型', 'entry': '入口相对路径',
  'protocols': '协议声明', 'files': '交付文件 / 运行库', 'runtime_dependencies': '运行库组件依赖',
  'model_refs': '权重引用', 'driver_requirements': '外部驱动要求', 'build_inputs': '构建输入',
  'license': '许可证', 'startup_report_ref': '入口报告引用', 'kind': '类型', 'code': '诊断码',
  'model_id': '模型', 'scope': '范围', 'model_ids': '关联模型',
  'interpreter_path': '解释器路径', 'interpreter_status': '解释器发现状态',
  'interpreter_bytes': '解释器文件字节', 'delivery_status': '交付状态',
  'input_path': '登记输入路径', 'resolved_path': '解析路径', 'updated_at': '更新时间',
  'registry_revision': '登记版本', 'rules_version': '规则版本', 'started_at': '开始时间',
  'finished_at': '结束时间', 'checked_entries': '已检查条目', 'processed_bytes': '已处理字节',
  'result_id': '结果标识', 'hashes': '摘要结果', 'project_root': '项目根目录',
  'current_inventory': '当前盘点', 'last_complete_inventory': '上次完整盘点',
  'weight_size': '权重逻辑大小', 'asset_size': '资产范围逻辑大小', 'runtime_size': '运行环境逻辑大小',
  'seed_suite_size': 'Seed-VC 套件并集', 'scopes': '发现范围', 'runtime_environments': '运行环境元数据',
  'models': '模型证据', 'ready': '就绪', 'healthy': '健康', 'degraded': '降级', 'read_only': '只读',
  'active_operation': '当前操作与进度', 'last_attempt': '最近操作', 'instance_id': '中心实例',
  'build': '构建标识', 'capabilities': '中心能力', 'registry': '完整路径登记',
  'center_inference_available': '提供推理', 'custom_url_model_configurable': '支持自定义 URL 模型',
  'inventory_available': '支持资产盘点', 'reason': '能力说明', 'schema_version': '登记协议版本',
  'revision': '版本', 'registrations': '路径登记',
};

class CenterPanel extends StatelessWidget {
  final String title;
  final String? subtitle;
  final Widget child;
  final Widget? trailing;
  const CenterPanel({super.key, required this.title, this.subtitle, required this.child, this.trailing});

  @override
  Widget build(BuildContext context) => Card(
    margin: EdgeInsets.zero,
    child: Padding(padding: const EdgeInsets.all(20), child: Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Row(children: [
          Expanded(child: Text(title, style: const TextStyle(fontSize: 16, fontWeight: FontWeight.w700))),
          ?trailing,
        ]),
        if (subtitle != null) Padding(padding: const EdgeInsets.only(top: 6),
          child: Text(subtitle!, style: TextStyle(fontSize: 12, color: context.tokens.dim))),
        const SizedBox(height: 16), child,
      ],
    )),
  );
}

class CenterBadge extends StatelessWidget {
  final String text;
  const CenterBadge(this.text, {super.key});
  @override
  Widget build(BuildContext context) => Container(
    padding: const EdgeInsets.symmetric(horizontal: 9, vertical: 5),
    decoration: BoxDecoration(color: context.tokens.primarySoft, borderRadius: BorderRadius.circular(8)),
    child: Text(text, style: TextStyle(fontSize: 11, color: context.tokens.primaryInk)),
  );
}

class CenterFields extends StatelessWidget {
  final Map<String, dynamic> values;
  const CenterFields(this.values, {super.key});

  @override
  Widget build(BuildContext context) => Column(
    crossAxisAlignment: CrossAxisAlignment.stretch,
    children: values.entries.map((entry) {
      final value = entry.value;
      if (value is Map || value is List) {
        final empty = value is Map ? value.isEmpty : (value as List).isEmpty;
        return ExpansionTile(
          tilePadding: EdgeInsets.zero,
          childrenPadding: const EdgeInsets.only(left: 12, bottom: 8),
          title: Text(centerLabel(entry.key), style: const TextStyle(fontSize: 13)),
          subtitle: empty ? const Text('无记录', style: TextStyle(fontSize: 12)) : null,
          children: [if (value is Map) CenterFields(centerMap(value))
            else for (var i = 0; i < (value as List).length; i++)
              if (value[i] is Map) CenterFields(centerMap(value[i]))
              else Padding(padding: const EdgeInsets.symmetric(vertical: 4),
                child: SelectableText(centerLabel(value[i]), style: const TextStyle(fontSize: 12)))],
        );
      }
      final text = value == null ? '未取得' : value is bool ? (value ? '是' : '否') : centerLabel(value);
      return Padding(padding: const EdgeInsets.symmetric(vertical: 6), child: LayoutBuilder(
        builder: (context, constraints) => constraints.maxWidth < 360
          ? Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
              Text(centerLabel(entry.key), style: TextStyle(fontSize: 12, color: context.tokens.dim)),
              const SizedBox(height: 4), SelectableText(text, style: const TextStyle(fontSize: 13)),
            ])
          : Row(crossAxisAlignment: CrossAxisAlignment.start, children: [
              SizedBox(width: 136, child: Text(centerLabel(entry.key), style: TextStyle(fontSize: 12, color: context.tokens.dim))),
              Expanded(child: SelectableText(text, style: const TextStyle(fontSize: 13))),
            ]),
      ));
    }).toList(),
  );
}
