/// 顶层工作模式:切片模式(原 V2 切片)/ 生成模式(原 V3 生成)。
///
/// 单一程序内以进程内换根视图切换,不重启进程、不重建窗口、不更换引擎。
/// [WorkMode.wire] 与引擎 `/api/mode` 的 mode 取值一致(traditional|ai),
/// 切换时直接透传给引擎做进程内模式切换。
/// 生成模式（V3 视频生成）在本版本隐藏并禁用；保留枚举与协议以便未来恢复。
const bool kGenerationModeEnabled = false;

enum WorkMode {
  traditional('traditional', '切片模式', '切片'),
  ai('ai', '生成模式', '生成');

  /// 引擎 `/api/mode` 的 mode 取值(内部标识,勿改)。
  final String wire;

  /// 用户可见文案(需求 2:胶囊与文案展示工作模式,不再展示「产品版本 V2/V3」)。
  final String label;

  /// 胶囊徽章短标签。
  final String badge;

  const WorkMode(this.wire, this.label, this.badge);

  /// 缺省生成模式,与单引擎默认初始模式一致。
  static const WorkMode fallback = WorkMode.ai;

  static WorkMode fromWire(String? value) => WorkMode.values.firstWhere(
        (mode) => mode.wire == value,
        orElse: () => fallback,
      );
}
