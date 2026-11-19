/// 内存资源锁。任务/会话结束必须释放;不跨进程持久化。
class LockConflictException implements Exception {
  final String key;
  final String holderId;

  LockConflictException(this.key, this.holderId);

  @override
  String toString() => '资源冲突: $key 正被 $holderId 持有';
}

class ResourceLockManager {
  final Map<String, String> _holders = {};

  static const String repoReleaseKey = 'repo:release';

  String? holderOf(String key) => _holders[key];

  Map<String, String> get holders => Map.unmodifiable(_holders);

  /// 尝试取得一组锁;冲突时抛出 [LockConflictException],不部分持有。
  void acquire(List<String> keys, String owner) {
    final wanted = keys.where((k) => k.isNotEmpty).toSet();
    if (wanted.isEmpty) return;
    if (wanted.contains(repoReleaseKey) && _holders.isNotEmpty) {
      final entry = _holders.entries.first;
      throw LockConflictException(repoReleaseKey, entry.value);
    }
    if (_holders.containsKey(repoReleaseKey)) {
      throw LockConflictException(
          repoReleaseKey, _holders[repoReleaseKey]!);
    }
    for (final key in wanted) {
      final holder = _holders[key];
      if (holder != null && holder != owner) {
        throw LockConflictException(key, holder);
      }
    }
    for (final key in wanted) {
      _holders[key] = owner;
    }
  }

  void releaseAll(String owner) {
    _holders.removeWhere((_, holder) => holder == owner);
  }

  /// 只释放指定键(不影响同一 owner 的其他锁)。
  void release(List<String> keys, String owner) {
    for (final key in keys) {
      if (_holders[key] == owner) _holders.remove(key);
    }
  }

  /// 等待式取得:共享构建(如 engine:build)允许排队而非直接失败。
  Future<void> acquireWaiting(
    List<String> keys,
    String owner, {
    Duration timeout = const Duration(minutes: 15),
    Duration pollInterval = const Duration(milliseconds: 250),
  }) async {
    final deadline = DateTime.now().add(timeout);
    while (true) {
      try {
        acquire(keys, owner);
        return;
      } on LockConflictException {
        if (DateTime.now().isAfter(deadline)) rethrow;
        await Future<void>.delayed(pollInterval);
      }
    }
  }

  bool isHeldBy(String key, String owner) => _holders[key] == owner;
}