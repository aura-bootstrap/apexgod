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
