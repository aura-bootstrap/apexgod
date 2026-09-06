import 'dart:math' as math;

/// 统一内联 diff 行类型:上下文 / 新增(绿 +)/ 删除(红 −)。
enum DiffKind { context, added, removed }

/// 对齐后的一行:context 双侧行号齐全;removed 仅旧行号;added 仅新行号。
class DiffRow {
  final DiffKind kind;
  final int? oldLine;
  final int? newLine;
  final String text;
  const DiffRow(this.kind, {this.oldLine, this.newLine, required this.text});
}

/// 行级 LCS 统一 diff:old=基线版本,nu=目标版本。
/// 一段连续差异先整段输出红 −(删除)再整段输出绿 +(新增),与审计视图观感一致。
List<DiffRow> diffLines(List<String> old, List<String> nu) {
  final n = old.length, m = nu.length;
  // dp[i][j] = old[i..] 与 nu[j..] 的最长公共子序列长度
  final dp = List.generate(n + 1, (_) => List<int>.filled(m + 1, 0));
  for (var i = n - 1; i >= 0; i--) {
    for (var j = m - 1; j >= 0; j--) {
      dp[i][j] = old[i] == nu[j]
          ? dp[i + 1][j + 1] + 1
          : math.max(dp[i + 1][j], dp[i][j + 1]);
    }
  }
  final rows = <DiffRow>[];
  var i = 0, j = 0;
  void flushBlock(List<int> del, List<int> add) {
    for (final d in del) {
      rows.add(DiffRow(DiffKind.removed, oldLine: d + 1, text: old[d]));
    }
    for (final a in add) {
      rows.add(DiffRow(DiffKind.added, newLine: a + 1, text: nu[a]));
    }
  }

  final del = <int>[], add = <int>[];
  while (i < n || j < m) {
    if (i < n && j < m && old[i] == nu[j]) {
      flushBlock(del, add);
      del.clear();
      add.clear();
      rows.add(
        DiffRow(DiffKind.context, oldLine: i + 1, newLine: j + 1, text: old[i]),
      );
      i++;
      j++;
    } else if (j < m && (i >= n || dp[i][j + 1] >= dp[i + 1][j])) {
      add.add(j);
      j++;
    } else {
      del.add(i);
      i++;
    }
  }
  flushBlock(del, add);
  return rows;
}
