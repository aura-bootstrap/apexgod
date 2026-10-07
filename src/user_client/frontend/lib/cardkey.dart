/// 授权码状态模型 + 错误码→中文自救提示映射(与 Go 侧 internal/cardkey 同表)。
///
/// 本地 API(引擎 -serve 提供):
///   GET  /api/cardkey/status     → CardkeyStatus(授权码打码;机器码前 16 位分组明文)
///   POST /api/cardkey/activate   {card_key} → 409 时 error 已是中文提示
///   POST /api/cardkey/reconcile  → 与服务端对账绑定关系(解绑后自愈清凭据回未激活)
///   POST /api/cardkey/deactivate → 清除本地激活(换绑须管理端解绑)
library;

/// 授权状态(cardKey 已脱敏不可用于再请求;machineHash 为前 16 位分组明文)。
class CardkeyStatus {
  final bool activated;
  final String cardKey; // ABCD-****-****-NPQR
  final String machineHash; // XXXX-XXXX-XXXX-XXXX(前 16 位分组明文,与管理端同串)
  final int activatedAt, expiresAt; // 秒级 epoch(0=未知)
  final int paramVersion;
  final String status;
  final String code;
  final String message;
  const CardkeyStatus(this.activated, this.cardKey, this.machineHash,
      this.activatedAt, this.expiresAt, this.paramVersion,
      [this.status = '', this.code = '', this.message = '']);

  static const inactive =
      CardkeyStatus(false, '', '', 0, 0, 0, 'inactive');

  factory CardkeyStatus.fromJson(Map<String, dynamic> j) {
    final hasStatus = j.containsKey('status');
    final rawStatus = (j['status'] as String? ?? '').trim().toLowerCase();
    final rawActivated = j['activated'] == true;
    // 新协议必须同时明确 status=active 与 activated=true；旧协议仅有
    // activated 时继续兼容。未知状态即使带 activated=true 也不能放行。
    final activated = rawActivated && (!hasStatus || rawStatus == 'active');
    final status = hasStatus
        ? rawStatus
        : (rawActivated ? 'active' : 'inactive');
    return CardkeyStatus(
      activated,
      j['card_key'] as String? ?? '',
      j['machine_hash'] as String? ?? '',
      (j['activated_at'] as num?)?.toInt() ?? 0,
      (j['expires_at'] as num?)?.toInt() ?? 0,
      (j['param_version'] as num?)?.toInt() ?? 0,
      status,
      j['code'] as String? ?? '',
      j['message'] as String? ?? '',
    );
  }

  bool get isActive => activated;
  bool get isInactive => !activated && status == 'inactive';
  bool get isError => !activated && !isInactive;

  String get display => isActive
      ? '已激活'
      : isInactive
          ? '未激活'
          : displayMessage;

  /// 供对话框/状态卡直接展示的简洁错误；优先采用后端消息。
  String get displayMessage {
    if (message.trim().isNotEmpty) return message.trim();
    if (code.trim().isNotEmpty) return cardkeyHint(code.trim());
    return '授权状态查询失败,请重试';
  }

  /// 到期日 yyyy-MM-dd(0 → 空串)。
  String get expiresLabel {
    if (expiresAt <= 0) return '';
    final d = DateTime.fromMillisecondsSinceEpoch(expiresAt * 1000);
    String two(int v) => v.toString().padLeft(2, '0');
    return '${d.year}-${two(d.month)}-${two(d.day)}';
  }

  /// 剩余天数(负数=已过期;expiresAt=0 → null)。
  int? get daysLeft {
    if (expiresAt <= 0) return null;
    return (expiresAt * 1000 - DateTime.now().millisecondsSinceEpoch) ~/
        86400000;
  }
}

/// 错误码 → 中文自救提示(与 Go 侧 codeHints 同表;服务端 409 的 error
/// 已经是映射后的中文,此表用于离线/旧引擎回退与按码判定)。
const cardkeyHints = <String, String>{
  'CARD_NOT_FOUND': '授权码不存在,请核对后重新输入',
  'CARD_NOT_ACTIVATED': '该授权码未激活或已被解绑,请重新激活',
  'CARD_BANNED': '该授权码已被封禁,请联系发行方',
  'CARD_BOUND_OTHER': '该授权码已绑定其他电脑,或本机授权数据已丢失;请联系发行方解绑后重新激活',
  'CARD_EXPIRED': '授权码已到期,请续期或购买新授权码',
  'REPLAY': '请求被拒绝(防重放),请重试',
  'TS_SKEW': '本机时间与服务器偏差过大,请校准系统时间后重试',
  'RATE_LIMITED': '操作过于频繁,请稍后再试',
  'TASK_INFO_INVALID': '任务参数非法(客户端版本过旧),请升级软件',
  'UNAUTHORIZED': '未授权访问',
  'SERVER_BUSY': '服务繁忙,请稍后再试',
  'NO_PARAMS': '参数库未配置,请联系发行方',
  'BAD_REQUEST': '请求非法(客户端版本过旧),请升级软件',
  'DEVICE_PROOF_REQUIRED': '设备身份凭据缺失,请重启软件后重试',
  'DEVICE_PROOF_INVALID': '设备身份校验失败,请联系发行方处理',
  'HARDWARE_UNAVAILABLE': '无法采集有效硬件信息,请检查系统权限后重试',
  'HARDWARE_MISMATCH': '当前硬件与授权记录不匹配,请联系发行方处理',
  'DEVICE_MIGRATION_CONFLICT': '设备身份迁移冲突,请重试或联系发行方',
  'LOCAL_AUTH_ERROR': '本地授权状态异常,请重启软件后重试',
  'CREDENTIAL_INVALID': '本地授权数据无法读取,请联系发行方处理',
};

/// 从错误文本里识别已知错误码前缀("CODE: message" 形态),命中返回中文提示并
/// 在末尾附 [错误码] 供报障定位;未命中原样返回(引擎 409 的 error 通常已是中文,
/// 且已由 Go 侧 Hint 带好码,不再二次追加)。
String cardkeyHint(String raw) {
  final code = raw.split(':').first.trim();
  final hint = cardkeyHints[code];
  if (hint == null) return raw;
  return '$hint [$code]';
}
