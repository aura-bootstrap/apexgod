class AdminEngineBootstrap {
  String get baseUrl => '';
  String get token => '';

  Future<void> start() async {
    throw StateError('当前平台不支持内置引擎，请使用 Windows 管理版');
  }
}
