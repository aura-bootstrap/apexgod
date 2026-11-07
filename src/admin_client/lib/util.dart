/// 秒级时间戳 → 'yyyy-MM-dd HH:mm:ss';0 显示为 '-'。
String fmtTs(int sec) {
  if (sec <= 0) return '-';
  final d = DateTime.fromMillisecondsSinceEpoch(sec * 1000);
  String two(int n) => n.toString().padLeft(2, '0');
  return '${d.year}-${two(d.month)}-${two(d.day)} ${two(d.hour)}:${two(d.minute)}:${two(d.second)}';
}

String fmtDay(int sec) {
  if (sec <= 0) return '-';
  final d = DateTime.fromMillisecondsSinceEpoch(sec * 1000);
  String two(int n) => n.toString().padLeft(2, '0');
  return '${d.year}-${two(d.month)}-${two(d.day)}';
}

/// 状态徽标文案:new=未激活,bound=已激活(惰性过期=已过期),banned=已封禁。
/// 解绑后回未激活但时长字段保留(首次绑定起算):已跨过到期点的解绑卡同样显示已过期。
String statusLabel(String status, {bool expired = false}) => switch (status) {
      'bound' => expired ? '已过期' : '已激活',
      'banned' => '已封禁',
      _ => expired ? '已过期' : '未激活',
    };

/// 机器码展示:取前 16 位按 XXXX-XXXX-XXXX-XXXX 分组,与授权码同构
/// (Crockford base32 字母表完整包含 hex 的 0-9A-F,故无需任何转码)。
/// 不足 16 位则按实际长度分组、末组可短,不补零;空串返回空串(未绑定)。
/// 三处统一使用本函数:管理端卡页面、用户版授权卡(引擎出口同则)、审计历史行改写。
String groupMachine16(String raw) {
  final s = raw.trim().toUpperCase();
  if (s.isEmpty) return '';
  final p = s.length > 16 ? s.substring(0, 16) : s;
  final buf = StringBuffer();
  for (var i = 0; i < p.length; i++) {
    if (i > 0 && i % 4 == 0) buf.write('-');
    buf.write(p[i]);
  }
  return buf.toString();
}

/// 审计明细明文改写:服务端新行已是 XXXX-XXXX-XXXX-XXXX 分组明文,原样透传;
/// 历史行有两种旧形态需重算——旧 ASCII「前4...后4」与线上曾部署过的分组打码
/// 「XXXX-****-****-XXXX」——均用本卡全长机器码重算为分组明文,使新旧行一致。
/// deviceId/machineHash 传卡记录全长值;不足 16 位或归属校验不符时保留原文不猜,
/// 两者皆空(卡记录拿不到)时等价于原样透传。
String auditDetailPlain(
  String detail, {
  required String deviceId,
  required String machineHash,
}) {
  var out = detail;
  // device= 与 machine= 同值属同机重复(激活审计两字段),在原文层去重,
  // 先于下方改写,否则改写后两段格式对不上。两字段之间可能夹着
  // degraded/vm_hint 标志,故按值反查而非要求相邻。
  final machine = RegExp(r'(^|\s)machine=(\S+)').firstMatch(out);
  if (machine != null) {
    final value = machine.group(2)!;
    out = out.replaceFirst(
      RegExp(r'\s+device=' + RegExp.escape(value) + r'(?=\s|$)'),
      '',
    );
  }
  // 旧 ASCII 形态:group(3) 有值而 group(4) 缺失 = 更旧的「前8」。两种 ASCII
  // 变体的可见信息里只有前 4 位可靠,故只校验前 4 位归属;不符则保留原文不猜。
  out = out.replaceAllMapped(
    RegExp(
      r'(^|\s)(machine|device)=([0-9A-Fa-f]{4})([0-9A-Fa-f]{4})?\.\.\.([0-9A-Fa-f]{4})?(?=\s|$)',
    ),
    (match) {
      final field = match.group(2)!;
      final full =
          (field == 'device' ? deviceId : machineHash).toUpperCase();
      if (full.length < 16 ||
          !full.startsWith(match.group(3)!.toUpperCase())) {
        return match.group(0)!;
      }
      return '${match.group(1)}$field=${groupMachine16(full)}';
    },
  );
  // 分组打码形态:可见信息是首 4 位与第 13-16 位,两者共同校验归属后重算。
  out = out.replaceAllMapped(
    RegExp(
      r'(^|\s)(machine|device)=([0-9A-Fa-f]{4})-\*\*\*\*-\*\*\*\*-([0-9A-Fa-f]{4})(?=\s|$)',
    ),
    (match) {
      final field = match.group(2)!;
      final full =
          (field == 'device' ? deviceId : machineHash).toUpperCase();
      if (full.length < 16 ||
          !full.startsWith(match.group(3)!.toUpperCase()) ||
          full.substring(12, 16) != match.group(4)!.toUpperCase()) {
        return match.group(0)!;
      }
      return '${match.group(1)}$field=${groupMachine16(full)}';
    },
  );
  return out;
}

/// 审计动作中文化(展示层):覆盖服务端全部动作码,未知动作原样透传。
String auditActionLabel(String action) => switch (action) {
  'generate' => '生成',
  'activate' => '激活',
  'verify' => '验证',
  'ban' => '封禁',
  'unban' => '解封',
  'unbind' => '解绑',
  'migrate-device' => '迁移设备',
  'params_update' => '参数更新',
  'params_rollback' => '参数回滚',
  'params_lock' => '锁定配置',
  'params_unlock' => '解除锁定',
  'logout' => '登出',
  'user_create' => '创建账号',
  'user_enable' => '启用账号',
  'user_disable' => '禁用账号',
  'user_resetpw' => '重置密码',
  'user_delete' => '删除账号',
  'password_change' => '修改密码',
  _ => action,
};

/// 审计明细键中文化(展示层):必须在 auditDetailPlain 之后调用——明文改写
/// 正则只认英文键。值原样保留(机器码分组明文/版本号/批次名);
/// degraded/vm_hint 两个 true 标志整体译为中文短语。
String auditDetailZh(String detail) {
  var out = detail.replaceAll('degraded=true', '降级采集');
  out = out.replaceAll('vm_hint=true', '疑似虚拟机');
  const keys = {
    'machine': '机器码',
    'device': '设备码',
    'count': '数量',
    'batch': '批次',
    'days': '有效天数',
    'from_version': '回滚自版本',
    'version': '版本',
    'role': '角色',
    'lock_id': '锁定线',
    'max_client_version': '客户端版本上限',
    'snapshot_version': '快照自版本',
  };
  for (final e in keys.entries) {
    out = out.replaceAllMapped(
      RegExp('(^|\\s)${e.key}='),
      (m) => '${m.group(1)}${e.value}=',
    );
  }
  return out;
}
