enum WorkMode {
  traditional('traditional', '切片模式', '切片'),
  ai('ai', '生成模式', '生成');

  final String wire;
  final String label;
  final String badge;

  const WorkMode(this.wire, this.label, this.badge);

  static const WorkMode fallback = WorkMode.ai;

  static WorkMode fromWire(String? value) => WorkMode.values.firstWhere(
        (mode) => mode.wire == value,
        orElse: () => fallback,
      );
}
