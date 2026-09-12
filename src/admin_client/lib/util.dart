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
String statusLabel(String status, {bool expired = false}) => switch (status) {
      'bound' => expired ? '已过期' : '已激活',
      'banned' => '已封禁',
      _ => '未激活',
    };

/// 机器码展示:取前 16 位按 XXXX-XXXX-XXXX-XXXX 分组,与授权码同构
/// (Crockford base32 字母表完整包含 hex 的 0-9A-F,故无需任何转码)。
/// 不足 16 位则按实际长度分组、末组可短,不补零;空串返回空串(未绑定)。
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

/// 机器码脱敏:取前 16 位 → XXXX-****-****-XXXX,首末段与 [groupMachine16] 的
/// 明文分组串逐字对照。短于 16 位无从支撑首末段,统一 '****'。
/// 仅用于把历史审计行里的旧「前4...后4」形态改写成与卡页面一致的形态。
String maskMachine16(String raw) {
  final s = raw.trim().toUpperCase();
  if (s.length < 16) return '****';
  return '${s.substring(0, 4)}-****-****-${s.substring(12, 16)}';
}
